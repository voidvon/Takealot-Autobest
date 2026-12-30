package proxypool

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

func TestRefreshCannotUndoDeletion(t *testing.T) {
	for _, whole := range []bool{true, false} {
		t.Run(fmt.Sprintf("subscription=%t", whole), func(t *testing.T) {
			var seq atomic.Int32
			ready, release := make(chan struct{}), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if seq.Add(1) == 2 {
					close(ready)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				fmt.Fprint(w, "http://127.0.0.1:8088#Example")
			}))
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			m, err := NewManager(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()
			res, err := m.ImportSubscription(ctx, "test", srv.URL, "")
			if err != nil {
				t.Fatal(err)
			}
			id := res.Subscription.ID
			done := make(chan error, 1)
			go func() { _, e := m.RefreshSubscription(ctx, id); done <- e }()
			select {
			case <-ready:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if whole {
				err = m.DeleteSubscription(id)
			} else {
				err = m.DeleteNode(m.Status().Nodes[0].ID)
			}
			close(release)
			if err != nil {
				t.Fatal(err)
			}
			if err = <-done; err == nil {
				t.Fatal("stale refresh accepted")
			}
			reloaded, err := NewManager(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reloaded.Close()
			for _, mgr := range []*Manager{m, reloaded} {
				st := mgr.Status()
				if len(st.Nodes) != 0 || (len(st.Subscriptions) == 0) != whole {
					t.Fatalf("deleted data restored: %+v", st)
				}
			}
		})
	}
}

func TestRefreshPreservesLegacyAssignmentsAcrossReordering(t *testing.T) {
	var phase atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		a := "http://route-a@127.0.0.1:8765"
		b := "http://route-b@127.0.0.1:8765"
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, a+"\n"+b)
		case 1:
			fmt.Fprint(w, b+"\n"+a)
		case 2:
			fmt.Fprint(w, b)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	dir := t.TempDir()
	m, err := NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	res, err := m.ImportSubscription(ctx, "sample", server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.state.Nodes) != 2 {
		t.Fatal("test import incorrect")
	}
	// Simulate assignments saved by a version that derived IDs from order.
	m.state.Nodes[0].ID, m.state.Nodes[1].ID = "node_old_a", "node_old_b"
	m.state.Nodes[0].LatencyMs = 21
	m.state.Nodes[1].LatencyMs = 34
	if err := m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	idA, idB := m.state.Nodes[0].ID, m.state.Nodes[1].ID
	for _, idx := range []int32{1, 2} {
		phase.Store(idx)
		if _, err = m.RefreshSubscription(ctx, res.Subscription.ID); err != nil {
			t.Fatal(err)
		}
		re, err := NewManager(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer re.Close()
		selected := map[string]string{}
		for _, n := range re.state.Nodes {
			selected[n.ID] = asString(n.Outbound["username"])
			if (n.ID == idA && n.LatencyMs != 21) || (n.ID == idB && n.LatencyMs != 34) {
				t.Error("wrong measurement retained")
			}
		}
		if selected[idB] != "route-b" || (idx == 1 && selected[idA] != "route-a") || (idx == 2 && re.NodeExists(idA)) {
			t.Fatalf("unexpected assignments after refresh %d: %v", idx, selected)
		}
	}
}

func TestProbeDoesNotStopConcurrentStore(t *testing.T) {
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Skip("requires local sing-box")
	}
	ready, release := make(chan struct{}, 1), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case ready <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-req.Context().Done():
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	m, err := NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	m.runtime.probeURL = "http://127.0.0.1:18089/probe"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err = m.ImportSubscription(ctx, "test", "", srv.URL+"#example"); err != nil {
		t.Fatal(err)
	}
	id := m.Status().Nodes[0].ID
	done := make(chan error, 1)
	go func() { _, e := m.runtime.testNode(ctx, bin, m.state.Nodes[0]); done <- e }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("probe did not reach upstream: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, _, err = m.ResolveStoreProxy(ctx, id, "")
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	port := m.runtime.runningPorts()[id]
	if e := <-done; e == nil {
		t.Fatal("expected a failed probe")
	}
	ports := m.runtime.runningPorts()
	if len(ports) != 1 || port == 0 || ports[id] != port || !tcpPortReachable(port, time.Second) {
		t.Fatalf("expected store port %d to survive probe cleanup, got %v", port, ports)
	}
}
