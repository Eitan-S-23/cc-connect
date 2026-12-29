package relaytask

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRelaySourceRouteKeepsMessageIDPrivateAndDurable(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var route Route
	if err := json.Unmarshal([]byte(`{"project":"a","platform":"feishu","session":"private-source-chat","user":"private-source-actor","conversation":"original-conversation","thread":"original-thread","message_id":"original-user-message"}`), &route); err != nil {
		t.Fatal(err)
	}
	task, err := s.Allocate(Request{SourceProject: "a", TargetProject: "b", TargetNode: "peer", Generation: "peer-generation", Message: "work"}, route, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(task.ID, "completed", "done", "", false); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Get(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(saved.SourceRoute)
	if err != nil || !strings.Contains(string(data), `"message_id":"original-user-message"`) {
		t.Fatalf("original message ID did not survive the journal reload: %s, %v", data, err)
	}
	wire, err := json.Marshal(saved.Request)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"message_id", "original-user-message", "private-source-chat", "private-source-actor", "original-conversation", "original-thread"} {
		if strings.Contains(string(wire), private) {
			t.Fatalf("private source route leaked onto the request wire: %s", private)
		}
	}
}

func TestRelaySourceRouteLegacyJSONOmitsMessageID(t *testing.T) {
	var route Route
	if err := json.Unmarshal([]byte(`{"platform":"feishu","session":"old-chat","user":"admin","conversation":"old-conversation"}`), &route); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(route)
	if err != nil || strings.Contains(string(data), "message_id") || route.Conversation != "old-conversation" {
		t.Fatalf("legacy route was changed or given an invented message ID: %s, %v", data, err)
	}
}
