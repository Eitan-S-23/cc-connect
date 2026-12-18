package core

import "testing"

type relayModeFixture struct {
	stubAgent
	mode string
}

func (a *relayModeFixture) GetMode() string { return a.mode }

func TestRelayReadonlySourceCannotLaunchUnrestrictedWorker(t *testing.T) {
	f := newLiveFixture(t)
	f.a.agent = &relayModeFixture{mode: "suggest"}
	f.setup()
	r := f.request()
	r.Async = true
	if _, err := f.rm.Send(t.Context(), r); err == nil {
		f.as.events <- Event{Type: EventResult, Done: true, Content: "unexpected launch"}
		t.Fatal("read-only source dispatched work to a receiver without an enforceable sandbox")
	}
	if f.agent.starts.Load() != 0 {
		t.Fatal("unrestricted worker started")
	}
}
