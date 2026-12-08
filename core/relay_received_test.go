package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRelayReceiverCanReadOwnTaskButCannotBorrowSourceAuthority(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	route := "test:b-chat:admin"
	if err := left.rm.bindRemote(context.Background(), "b", relayInbox{Platform: "test", SessionKey: route, UserID: "admin"}, "b@right"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	message := "complete input with \"quotes\" and\nmultiple lines"
	go func() {
		_, err := left.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@right", SessionKey: route, Message: message})
		done <- err
	}()
	liveAwaitPrompt(t, right.as)
	tasks, err := right.rm.tasks.List()
	if err != nil || len(tasks) != 1 {
		t.Fatal(tasks, err)
	}
	id := tasks[0].ID
	got, err := right.rm.ReceivedTask("b", route, id)
	if err != nil || got.Message != message || len(got.SHA256) != 64 {
		t.Fatal(got, err)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "session") || strings.Contains(string(b), "admin") {
		t.Fatal("private route escaped received response")
	}
	for _, actor := range [][2]string{{"a", route}, {"b", "test:other-chat:admin"}} {
		if _, err := right.rm.ReceivedTask(actor[0], actor[1], id); err == nil {
			t.Fatal("unrelated recipient read task")
		}
	}
	if _, err := right.rm.QueryTask("b", route, id); err == nil {
		t.Fatal("receiver inherited source query authority")
	}
	right.as.events <- Event{Type: EventResult, Content: "finished", Done: true}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
