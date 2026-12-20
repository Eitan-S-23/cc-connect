package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayFileAPIReportsFieldsAndOnlyCurrentChatTargets(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	api := &APIServer{relay: left.rm}
	call := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/relay/files", strings.NewReader(body))
		w := httptest.NewRecorder()
		api.handleRelayFiles(w, r)
		return w
	}
	w := call(`{"action":"share_list"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "operation") || !strings.Contains(w.Body.String(), "file_id") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(`{"operation":"share_list","project":"b","session_key":"test:b-chat:admin","target":"b","share":"docs"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "b@right") {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := left.rm.updateLive(func(state *relayLiveState) error {
		key := relaySourceKey("b", "test:b-chat:admin")
		state.Links[key] = map[string]relayLiveLink{"local-target": {Source: relayInbox{Platform: "test", SessionKey: "test:b-chat:admin", UserID: "admin"}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w = call(`{"operation":"share_capabilities","project":"b","session_key":"test:b-chat:admin","target":"local-target"}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "bound locally") || !strings.Contains(w.Body.String(), "remote project@instance") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(`{"operation":"targets","project":"b","session_key":"test:unrelated:admin"}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), "b@right") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestRelayShareReviewRangesDiscoveryAndAuthorizationRevision(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "code.txt"), []byte("one\r\ntwo needle\nthree"), 0600); err != nil {
		t.Fatal(err)
	}
	share := relaySharedRoot{Node: left.rm.peers.Node(), Source: "b", Project: "b", Name: "docs", Path: root}
	if err := right.rm.addShare(share); err != nil {
		t.Fatal(err)
	}
	wire := relayWireRequest{Source: "b", Target: "b", Share: "docs", Path: "code.txt"}
	call := func(op string, out any) error {
		return left.rm.peers.Call(context.Background(), right.rm.peers.Node(), op, wire, out)
	}
	var names []string
	if err := call("share_discover", &names); err != nil || len(names) != 1 || names[0] != "docs" {
		t.Fatal(names, err)
	}
	var meta relayShareFile
	if err := call("share_open", &meta); err != nil || meta.Expires.IsZero() {
		t.Fatal(meta, err)
	}
	wire.ID = meta.ID
	length := int64(3)
	wire.Offset, wire.Length = 5, &length
	var bytes []byte
	if err := call("share_read", &bytes); err != nil || string(bytes) != "two" {
		t.Fatal(string(bytes), err)
	}
	var page relayfiles.TextPage
	wire.StartLine, wire.EndLine, wire.Query = 1, 0, "needle"
	if err := call("share_grep", &page); err != nil || len(page.Lines) != 1 || page.Lines[0].Number != 2 {
		t.Fatal(page, err)
	}
	fileID := wire.ID
	wire.ID, wire.Path = "", "."
	var search relayfiles.SearchPage
	if err := call("share_search", &search); err != nil || len(search.Hits) != 1 || search.Hits[0].Path != "code.txt" || search.Hits[0].Number != 2 {
		t.Fatal(search, err)
	}
	wire.ID, wire.Path = fileID, "code.txt"
	share.Path = t.TempDir()
	if err := right.rm.addShare(share); err != nil {
		t.Fatal(err)
	}
	if err := call("share_read", &bytes); err == nil {
		t.Fatal("directory replacement retained old handle access")
	}
	share.Path = root
	if err := right.rm.addShare(share); err != nil {
		t.Fatal(err)
	}
	if err := call("share_info", &meta); err == nil {
		t.Fatal("changing back resurrected old authorization")
	}
	if err := right.rm.peers.SetGrants(left.rm.peers.Node(), []relaypeer.Scope{{Source: "b", Target: "b", Operations: []string{"submit"}}}, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"share_discover", "share_open", "share_info", "share_read", "share_lines", "share_grep", "share_search", "share_manifest", "share_manifest_get"} {
		var response json.RawMessage
		if err := call(op, &response); err == nil {
			t.Fatalf("read revoke did not stop %s", op)
		}
	}
}

func TestRelayFilePermissionDenialNamesTargetAndAuthorizationEntry(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	privateRoot := t.TempDir()
	if err := right.rm.addShare(relaySharedRoot{Node: left.rm.peers.Node(), Source: "other", Project: "b", Name: "private-share", Path: privateRoot}); err != nil {
		t.Fatal(err)
	}
	api := &APIServer{relay: left.rm}
	for _, denied := range []bool{false, true} {
		grants := []relaypeer.Scope{{Source: "b", Target: "b", Operations: []string{"submit"}}}
		if denied {
			grants = append(grants, relaypeer.Scope{Source: "b", Target: "b", Operations: []string{"read"}, Deny: true})
		}
		if err := right.rm.peers.SetGrants(left.rm.peers.Node(), grants, func([]relaypeer.Scope) error { return nil }); err != nil {
			t.Fatal(err)
		}
		for _, operation := range []string{"share_capabilities", "share_discover", "share_open", "share_read", "share_lines", "share_search", "share_manifest"} {
			body, err := json.Marshal(map[string]any{"operation": operation, "project": "b", "session_key": "test:b-chat:admin", "target": "b@right", "share": "requested-share", "path": "example.txt"})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			api.handleRelayFiles(w, httptest.NewRequest("POST", "/relay/files", strings.NewReader(string(body))))
			message := w.Body.String()
			for _, expected := range []string{"shared-file read", "b@right", "administrator of b@right", "/relay -> File sharing", "catalog access does not grant file access"} {
				if w.Code != 400 || !strings.Contains(message, expected) {
					t.Fatalf("%s denied=%v: missing %q in HTTP %d: %s", operation, denied, expected, w.Code, message)
				}
			}
			if strings.Contains(message, "private-share") || strings.Contains(message, privateRoot) || strings.Contains(message, "test:b-chat:admin") {
				t.Fatalf("authorization guidance disclosed private state: %s", message)
			}
			if denied && !strings.Contains(message, "explicitly denied") {
				t.Fatalf("explicit denial was hidden: %s", message)
			}
		}
	}
}

func TestRelayFileReadGuidancePreservesOtherFailures(t *testing.T) {
	if relaySharedReadError(nil, "a", "b@right") != nil {
		t.Fatal("successful read became an error")
	}
	for _, message := range []string{"relay: peer offline", "relay: stale connection", "relay: unknown share operation", "relay: share not authorized", "relay: invalid file ID"} {
		err := errors.New(message)
		if got := relaySharedReadError(err, "a", "b@right"); got != err {
			t.Fatalf("unrelated failure was mislabeled as missing read permission: %v", got)
		}
	}
}
