package core

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func sharingFixture(t *testing.T) (*liveFixture, *liveFixture, relaypeer.Owner, string, string) {
	t.Helper()
	left, right := newLiveFixture(t), newLiveFixture(t)
	connectFixtures(t, left, right)
	_, owner := workflowOwners(left)
	lroot, rroot := t.TempDir(), t.TempDir()
	left.b.agent = &stubWorkDirAgent{workDir: lroot}
	right.b.agent = &stubWorkDirAgent{workDir: rroot}
	for _, root := range []string{lroot, rroot} {
		if err := os.WriteFile(filepath.Join(root, "review.txt"), []byte("approved content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return left, right, owner, lroot, rroot
}

func TestRelaySharingBothDirectionsRequiresIndependentOwnerApproval(t *testing.T) {
	left, right, owner, _, _ := sharingFixture(t)
	d, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node)
	if err != nil {
		t.Fatal(err)
	}
	card := left.b.sharingDraftCard(d)
	if !strings.Contains(card.RenderText(), "File sharing") {
		t.Fatal("missing native entry")
	}
	d, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: d.ID + ":1", Values: map[string]string{"local": "b", "remote": "b", "direction": "both", "scope": "project"}})
	if err != nil {
		t.Fatal(err)
	}
	d, err = left.rm.confirmSharing(context.Background(), owner, d.ID)
	if err != nil || !d.Applied || d.RemoteState != "pending" {
		t.Fatal(d, err)
	}
	var names []string
	wire := relayWireRequest{Source: "b", Target: "b", SourceGeneration: left.rm.inboxGeneration("b")}
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "share_discover", wire, &names); err != nil || len(names) != 0 {
		t.Fatal("forward confirmation granted reverse files", names, err)
	}
	duplicate := *d.Intent
	duplicate.ID = relaytask.NewID()
	var duplicateStatus map[string]string
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_request", duplicate, &duplicateStatus); err != nil {
		t.Fatal(err)
	}
	beforeApproval, _ := right.rm.managementSnapshot()
	if beforeApproval.ShareRequests[duplicate.ID].Canonical != d.ID {
		t.Fatal("same request created another approval")
	}
	right.command(right.b, right.pb, "b-chat", "/relay manage share-request "+d.ID)
	state, _ := right.rm.managementSnapshot()
	request := state.ShareRequests[d.ID]
	if request.Revision == 0 || !strings.Contains(strings.Join(right.pb.getSent(), "\n"), "review.txt") && !strings.Contains(strings.Join(right.pb.getSent(), "\n"), "Review file access") {
		t.Fatal("native review command did not render the approval")
	}
	if err := right.rm.reviewSharingRequest(owner, d.ID, request.Revision, true); err != nil {
		t.Fatal(err)
	}
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_status", duplicate, &duplicateStatus); err != nil || duplicateStatus["b"] != "approved" {
		t.Fatal("duplicate progress lost canonical outcome", duplicateStatus, err)
	}
	wire.Share, wire.Path = sharingName("project", "b"), "review.txt"
	var meta relayShareFile
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "share_open", wire, &meta); err != nil {
		t.Fatal(err)
	}
	wire.ID = meta.ID
	var content []byte
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "share_read", wire, &content); err != nil || string(content) != "approved content" {
		t.Fatal(string(content), err)
	}
	wire.SourceGeneration = "replacement-project"
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "share_read", wire, &content); err == nil {
		t.Fatal("same-name replacement retained file access")
	}
	if err := right.rm.reviewSharingRequest(owner, d.ID, request.Revision+1, true); err == nil {
		t.Fatal("unreviewed version approved")
	}
}

func TestRelaySharingDirectoryPreviewPreservesScopeUntilConfirmed(t *testing.T) {
	left, right, owner, lroot, _ := sharingFixture(t)
	child := filepath.Join(lroot, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	d, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node)
	if err != nil {
		t.Fatal(err)
	}
	d, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: d.ID + ":1", Values: map[string]string{"local": "b", "remote": "b", "direction": "forward", "scope": "project"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = left.rm.confirmSharing(context.Background(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	left.rm.peersMu.Lock()
	share := left.rm.remote.Shares[0]
	left.rm.peersMu.Unlock()
	meta, err := left.rm.files.SnapshotRoot(shareFileOwner(right.rm.tasks.Node, share), share.Path, "review.txt")
	if err != nil {
		t.Fatal(err)
	}
	card, err := left.b.shareDirectoryCard(owner, bindingValueSnapshot(share))
	if err != nil {
		t.Fatal(err)
	}
	var form CardForm
	for _, element := range card.Elements {
		if value, ok := element.(CardForm); ok {
			form = value
		}
	}
	if _, err := left.b.previewShareDirectory(owner, &CardFormSubmission{ID: form.ID, Values: map[string]string{"directory": "child-" + bindingValueSnapshot("child")[:16], "action": "change"}}); err != nil {
		t.Fatal(err)
	}
	left.rm.peersMu.Lock()
	before := left.rm.remote.Shares[0]
	left.rm.peersMu.Unlock()
	if before.Path != lroot {
		t.Fatal("browsing expanded sharing")
	}
	id := strings.Split(form.ID, ":")[0]
	if _, err := left.rm.confirmSharing(context.Background(), owner, id); err != nil {
		t.Fatal(err)
	}
	left.rm.peersMu.Lock()
	after := left.rm.remote.Shares[0]
	left.rm.peersMu.Unlock()
	if after.Path != child || after.Revision == before.Revision {
		t.Fatal(after)
	}
	if err := left.rm.changeSharedDirectory(before, child, false, id); err != nil {
		t.Fatal("lost journal receipt could not recover the original effect", err)
	}
	if _, err := left.rm.files.Read(shareFileOwner(right.rm.tasks.Node, after), meta.ID, 0); err == nil {
		t.Fatal("old handle survived changed directory")
	}
}

func TestRelaySharingInstanceNeedsRoleAndNativeFilesIncludeReaderGeneration(t *testing.T) {
	left, right, owner, _, _ := sharingFixture(t)
	d, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node)
	if err != nil {
		t.Fatal(err)
	}
	sub := &CardFormSubmission{ID: d.ID + ":" + strconv.Itoa(d.Revision), Values: map[string]string{"local": "b", "remote": "b", "direction": "forward", "scope": "instance"}}
	if _, err := left.rm.previewSharing(owner, sub); err == nil {
		t.Fatal("project administrator granted instance directory")
	}
	left.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	d, err = left.rm.previewSharing(owner, sub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = left.rm.confirmSharing(context.Background(), owner, d.ID); err != nil {
		t.Fatal(err)
	}
	api := &APIServer{relay: right.rm}
	body, _ := json.Marshal(relayFilesRequest{Operation: "share_lines", Project: "b", Session: owner.Session, Target: "b@left", Share: sharingName("instance", "b"), Path: "review.txt", StartLine: 1})
	w := httptest.NewRecorder()
	api.handleRelayFiles(w, httptest.NewRequest("POST", "/relay/files", strings.NewReader(string(body))))
	var page relayfiles.TextPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Lines) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}
