package core

import (
	"context"
	"encoding/json"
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
