package core

import (
	"context"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayNativeComposeDoubleSubmitUsesOneDurableTask(t *testing.T) {
	f := newLiveFixture(t)
	f.setup()
	if err := f.rm.ensurePeers(); err != nil {
		t.Fatal(err)
	}
	owner := relaypeer.Owner{Project: "a", Platform: "test", Session: "test:a-chat:admin", User: "admin"}
	f.a.sessions.GetOrCreateActive(owner.Session)
	card, err := f.a.relayComposeCard(owner)
	if err != nil {
		t.Fatal(err)
	}
	form := providerFormFromCard(t, card)
	submission := &CardFormSubmission{ID: form.ID, Values: map[string]string{"target": "b", "message": "one native task"}}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	id, err := f.rm.submitComposedTask(ctx, owner, submission)
	if err != nil || id == "" {
		t.Fatal("no durable task receipt", id, err)
	}
	liveAwaitPrompt(t, f.as)
	duplicate, err := f.rm.submitComposedTask(context.Background(), owner, submission)
	if err != nil || duplicate != id {
		t.Fatal("duplicate form lost original task", duplicate, err)
	}
	tasks, err := f.rm.tasks.List()
	if err != nil || len(tasks) != 1 {
		t.Fatal("duplicate form created another task", err)
	}
	f.as.events <- Event{Type: EventResult, Content: "native task done", Done: true}
	liveWait(t, func() bool {
		task, err := f.rm.QueryTask(owner.Project, owner.Session, id)
		return err == nil && task.Terminal()
	})
}
