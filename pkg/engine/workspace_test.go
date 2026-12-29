package engine

import "testing"

func TestWorkspaceReadsDoNotControlTasks(t *testing.T) {
	e := NewEngine(nil, nil, nil, nil)
	// A simulated worker only. Do not launch a repricing loop.
	e.workers["a"] = &StoreWorker{storeID: "a", isRunning: true, totalChecked: 12}
	for range 5 {
		if e.GetStatus("b").IsRunning || !e.GetStatus("all").IsRunning {
			t.Fatal("status did not respect workspace")
		}
		if e.RepriceState("b").IsRunning || !e.RepriceState("a").IsRunning {
			t.Fatal("list changed task state")
		}
	}
	if len(e.workers) != 1 {
		t.Fatal("opening a workspace allocated a worker")
	}
	for _, id := range []string{"", "all"} {
		if ok, _ := e.StopReprice(id); ok {
			t.Fatal("invalid stop accepted")
		}
		if ok, _ := e.PauseReprice(id); ok {
			t.Fatal("invalid pause accepted")
		}
	}
	if st := e.GetStatus("a"); !st.IsRunning || st.IsPaused || st.TotalChecked != 12 {
		t.Fatalf("changed task %+v", st)
	}
}

func TestManagementStatusIncludesVerificationPauses(t *testing.T) {
	e := NewEngine(nil, nil, nil, nil)
	w := &StoreWorker{storeID: "a", isRunning: true}
	e.workers["a"] = w
	for _, reason := range []string{"member", "session", "manual", "none"} {
		w.membershipVerificationRequired = reason == "member"
		w.verificationRequired = reason == "session"
		w.isPaused = reason == "manual"
		row, detail := e.RepriceState("a"), e.GetStatus("a")
		if !row.IsRunning || row.IsPaused != (reason != "none") || row.IsPaused != detail.IsPaused ||
			row.VerificationRequired != detail.VerificationRequired ||
			row.MembershipVerificationRequired != detail.MembershipVerificationRequired {
			t.Fatalf("management status for %s: %+v, workspace: %+v", reason, row, detail)
		}
	}
}
