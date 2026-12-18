package core

import (
	"testing"
)

type steerCardWorker struct {
	*liveTestSession
	inputs chan string
}

func (s *steerCardWorker) SteerUserInput(text string) (bool, error) {
	s.inputs <- text
	return true, nil
}

func steerCardPlatform() *peerSetupPlatform {
	p := &peerSetupPlatform{}
	p.n = "test"
	return p
}

func startSteerCardTask(t *testing.T) (*liveFixture, *steerCardWorker, string) {
	t.Helper()
	f := newLiveFixture(t)
	worker := &steerCardWorker{liveTestSession: f.as, inputs: make(chan string, 4)}
	f.agent.override = worker
	f.setup()
	key := f.request().SessionKey
	f.a.sessions.GetOrCreateActive(key)
	done := f.send()
	liveAwaitPrompt(t, f.as)
	t.Cleanup(func() {
		f.as.events <- Event{Type: EventResult, Content: "finished", Done: true}
		liveAwaitResult(t, done)
	})
	return f, worker, waitTask(t, f).ID
}
