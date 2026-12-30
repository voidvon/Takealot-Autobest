package antbrowser

import "sync"

// Each route retains its own pending checks. Serializing publication with
// route changes prevents a late result from pausing or waking the other route.
type verificationRouter struct {
	mu      sync.Mutex
	browser map[string]StoreVerificationState
	native  map[string]StoreVerificationState
	publish VerificationCallback
}

func (m *Manager) NativeVerification(storeID string, required bool, message string) {
	m.setVerification(storeID, false, required, message)
}

func (m *Manager) setVerification(storeID string, browser, required bool, message string) {
	v := &m.verification
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.browser == nil {
		v.browser = make(map[string]StoreVerificationState)
		v.native = make(map[string]StoreVerificationState)
	}
	pending := v.native
	if browser {
		pending = v.browser
	}
	if required {
		pending[storeID] = StoreVerificationState{NeedsVerification: true, Message: message}
	} else {
		delete(pending, storeID)
	}
	if v.publish != nil && m.Config().RouteAPITraffic == browser {
		v.publish(storeID, required, message)
	}
}

func (v *verificationRouter) switchLocked(browser bool) {
	if v.publish == nil {
		return
	}
	active, inactive := v.native, v.browser
	if browser {
		active, inactive = inactive, active
	}
	for id := range inactive {
		if !active[id].NeedsVerification {
			v.publish(id, false, "已切换请求方式，当前通道无需等待验证")
		}
	}
	for id, state := range active {
		v.publish(id, true, state.Message)
	}
}

func (m *Manager) browserVerification(id string) StoreVerificationState {
	m.verification.mu.Lock()
	defer m.verification.mu.Unlock()
	return m.verification.browser[id]
}

func (t *Transport) VerificationStates() map[string]StoreVerificationState {
	v := &t.mgr.verification
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make(map[string]StoreVerificationState, len(v.browser))
	for id, state := range v.browser {
		out[id] = state
	}
	return out
}
