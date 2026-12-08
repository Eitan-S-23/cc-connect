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
	"time"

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
	repeated := *d.Intent
	repeated.ID = relaytask.NewID()
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_request", repeated, &duplicateStatus); err != nil || duplicateStatus["b"] != "approved" {
		t.Fatal("effective identical sharing requested another approval", duplicateStatus, err)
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
	right.rm.peersMu.Lock()
	root := right.rm.remote.Shares[0]
	right.rm.peersMu.Unlock()
	if err := right.rm.changeSharedDirectory(root, root.Path, true, "revoke-before-request"); err != nil {
		t.Fatal(err)
	}
	repeated.ID = relaytask.NewID()
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_request", repeated, &duplicateStatus); err != nil || duplicateStatus["b"] != "pending" {
		t.Fatal("revoked sharing reused historical approval", duplicateStatus, err)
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

func TestRelaySharingInstanceSeparatesDirectoryFromMultipleReaders(t *testing.T) {
	left, right, owner, _, _ := sharingFixture(t)
	workflowOwners(right)
	for _, f := range []*liveFixture{left, right} {
		f.a.agent = &stubWorkDirAgent{workDir: t.TempDir()}
		f.command(f.a, f.pa, "a-chat", "/bind here")
		f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	}
	if err := right.rm.peers.EditGrants(left.rm.tasks.Node, []relaypeer.Scope{{Source: "b", Target: "a", Operations: []string{"request"}}}, false, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	d, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node)
	if err != nil {
		t.Fatal(err)
	}
	d, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: d.ID + ":1", Values: map[string]string{"local": "a,b", "remote": "a,b", "local_directory": "b", "remote_directory": "b", "direction": "both", "scope": "instance"}})
	if err != nil {
		t.Fatal("one directory must support multiple readers in each direction", err)
	}
	if !strings.Contains(left.b.sharingDraftCard(d).RenderText(), "4 directed") {
		t.Fatal("preview did not count actual directed reader grants")
	}
	d, err = left.rm.confirmSharing(context.Background(), owner, d.ID)
	if err != nil || d.RemoteState != "pending" {
		t.Fatal("peer directory needs its own approval", d.RemoteState, err)
	}
	left.rm.peersMu.Lock()
	localRoots := append([]relaySharedRoot(nil), left.rm.remote.Shares...)
	left.rm.peersMu.Unlock()
	if len(localRoots) != 2 {
		t.Fatal("directory sources and readers were expanded as a cross product", localRoots)
	}
	for _, root := range localRoots {
		if root.Project != "b" || root.Scope != "instance" || (root.Source != "a" && root.Source != "b") {
			t.Fatal("unselected directory or reader was granted", root)
		}
	}
	if _, err := right.b.sharingRequestCard(owner, d.ID); err != nil {
		t.Fatal(err)
	}
	state, _ := right.rm.managementSnapshot()
	if err := right.rm.reviewSharingRequest(owner, d.ID, state.ShareRequests[d.ID].Revision, true); err != nil {
		t.Fatal(err)
	}
	for _, direction := range [][2]*liveFixture{{left, right}, {right, left}} {
		reader, provider := direction[0], direction[1]
		for _, source := range []string{"a", "b", "unselected"} {
			wire := relayWireRequest{Source: source, Target: "b", SourceGeneration: reader.rm.inboxGeneration(source), Share: sharingName("instance", "b"), Path: "review.txt"}
			var meta relayShareFile
			err := reader.rm.peers.Call(context.Background(), provider.rm.tasks.Node, "share_open", wire, &meta)
			if source == "unselected" {
				if err == nil {
					t.Fatal("unselected reader gained directory access")
				}
				continue
			}
			if err != nil {
				t.Fatal("selected reader cannot open shared directory", source, err)
			}
			wire.ID = meta.ID
			var data []byte
			if err := reader.rm.peers.Call(context.Background(), provider.rm.tasks.Node, "share_read", wire, &data); err != nil || string(data) != "approved content" {
				t.Fatal(string(data), err)
			}
		}
	}
}

func TestRelaySharingInstanceSingleDirectionIgnoresUnusedFields(t *testing.T) {
	for _, mode := range []string{"forward", "reverse"} {
		t.Run(mode, func(t *testing.T) {
			left, right, owner, _, _ := sharingFixture(t)
			if _, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node, "instance"); err == nil {
				t.Fatal("project administrator opened an instance sharing form")
			}
			left.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
			home, err := left.b.sharingHome(owner)
			if err != nil || !strings.Contains(home.RenderText(), "Share instance directory") {
				t.Fatal("instance sharing entry missing", err)
			}
			d, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node, "instance")
			if err != nil {
				t.Fatal(err)
			}
			fields := map[string]CardFormField{}
			for _, element := range left.b.sharingDraftCard(d).Elements {
				if form, ok := element.(CardForm); ok {
					for _, field := range form.Fields {
						fields[field.Name] = field
					}
				}
			}
			if !fields["local"].Multi || !fields["remote"].Multi || fields["local_directory"].Multi || len(fields["remote_directory"].Options) == 0 {
				t.Fatal("directory and reader selectors are not separate")
			}
			values := map[string]string{"direction": mode, "scope": "instance", "remote": "b", "local_directory": "b"}
			if mode == "reverse" {
				values = map[string]string{"direction": mode, "scope": "instance", "local": "b", "remote_directory": "b"}
			}
			d, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: d.ID + ":1", Values: values})
			if err != nil {
				t.Fatal("unused direction required a selection", err)
			}
			d, err = left.rm.confirmSharing(context.Background(), owner, d.ID)
			if err != nil || (mode == "forward" && (!d.Applied || d.Intent != nil)) || (mode == "reverse" && (d.Applied || d.Intent == nil)) {
				t.Fatal("unused direction was applied", d, err)
			}
		})
	}
}

func TestRelaySharingIndependentReviewersKeepSelectionSnapshots(t *testing.T) {
	left, right, owner, _, _ := sharingFixture(t)
	a, b := workflowOwners(right)
	right.a.agent = &stubWorkDirAgent{workDir: t.TempDir()}
	right.command(right.a, right.pa, "a-chat", "/bind here")
	if err := right.rm.peers.EditGrants(left.rm.tasks.Node, []relaypeer.Scope{{Source: "b", Target: "a", Operations: []string{"request"}}}, false, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	peer, _ := left.rm.peers.Peer(right.rm.tasks.Node)
	intent := relaySharingIntent{ID: relaytask.NewID(), Source: "b", Scope: "project", Generation: peer.Generation, Providers: []string{"a", "b"}, Readers: []relaySharingReader{{"b", left.rm.inboxGeneration("b")}}, Expires: time.Now().Add(time.Hour)}
	var status map[string]string
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_request", intent, &status); err != nil {
		t.Fatal(err)
	}
	if _, err := right.b.sharingRequestCard(b, intent.ID); err != nil {
		t.Fatal(err)
	}
	state, _ := right.rm.managementSnapshot()
	first := state.ShareRequests[intent.ID].Revision
	if _, err := right.a.sharingRequestCard(a, intent.ID); err != nil {
		t.Fatal(err)
	}
	state, _ = right.rm.managementSnapshot()
	second := state.ShareRequests[intent.ID].Revision
	if first == second {
		t.Fatal("reviews did not have distinct versions")
	}
	if err := right.rm.reviewSelectedSharingRequest(b, intent.ID, first, true, []string{"a"}); err != nil {
		t.Fatal("other reviewer invalidated this preview", err)
	}
	if err := right.rm.reviewSelectedSharingRequest(a, intent.ID, second, false, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_status", intent, &status); err != nil || status["a"] != "approved" || status["b"] != "rejected" {
		t.Fatal(status, err)
	}
	if err := right.rm.reviewSelectedSharingRequest(b, intent.ID, first, true, []string{"a"}); err != nil {
		t.Fatal("duplicate approval did not recover", err)
	}
	if err := right.rm.reviewSelectedSharingRequest(b, intent.ID, first, true, []string{"unoffered"}); err == nil {
		t.Fatal("unoffered project approved")
	}
	if err := right.rm.reviewSelectedSharingRequest(b, intent.ID, first, true, []string{}); err == nil {
		t.Fatal("empty selection silently approved all")
	}
	if err := right.rm.reviewSelectedSharingRequest(b, intent.ID, first, true, []string{"b"}); err == nil {
		t.Fatal("rejected decision was reversed by an old card")
	}
	card := left.b.sharingDraftCard(relaySharingDraft{Owner: owner, Node: right.rm.tasks.Node, State: "pending", Mode: "reverse", Remote: []string{"a", "b"}, RemoteState: sharingAggregate(status), RemoteStates: status})
	if !strings.Contains(card.RenderText(), "a@right") || !strings.Contains(card.RenderText(), "b@right") || !strings.Contains(card.RenderText(), "rejected") {
		t.Fatal(card.RenderText())
	}
}

func TestRelaySharingHomePaginatesAndLegacyCommandOpensWizard(t *testing.T) {
	left, _, owner, _, _ := sharingFixture(t)
	if err := left.rm.updateManagement(func(s *relayManagementState) error {
		for i := 0; i < 20; i++ {
			id := relaytask.NewID()
			s.Sharing[id] = relaySharingDraft{ID: id, Owner: owner, State: "complete"}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	card, err := left.b.sharingHome(owner)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(card.RenderText(), "Sharing status") > 8 || !strings.Contains(card.RenderText(), "Next page") {
		t.Fatal(card.RenderText())
	}
	last, err := left.b.sharingHome(owner, 100)
	if err != nil || strings.Contains(last.RenderText(), "Next page") {
		t.Fatal(last, err)
	}
	left.command(left.b, left.pb, "b-chat", "/relay peer share")
	text := strings.Join(left.pb.getSent(), "\n")
	if !strings.Contains(text, "File sharing") || strings.Contains(text, "Absolute shared directory") {
		t.Fatal(text)
	}
}

func TestRelaySharingStalePreviewCannotRestoreRevokedDirectory(t *testing.T) {
	left, right, owner, _, _ := sharingFixture(t)
	prepare := func() relaySharingDraft {
		t.Helper()
		d, err := left.rm.newSharingDraft(context.Background(), owner, right.rm.tasks.Node)
		if err != nil {
			t.Fatal(err)
		}
		d, err = left.rm.previewSharing(owner, &CardFormSubmission{ID: d.ID + ":1", Values: map[string]string{"local": "b", "remote": "b", "direction": "forward", "scope": "project"}})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	first := prepare()
	if _, err := left.rm.confirmSharing(context.Background(), owner, first.ID); err != nil {
		t.Fatal(err)
	}
	stale := prepare()
	left.rm.peersMu.Lock()
	root := left.rm.remote.Shares[0]
	left.rm.peersMu.Unlock()
	if err := left.rm.changeSharedDirectory(root, root.Path, true, "revoke-after-preview"); err != nil {
		t.Fatal(err)
	}
	if _, err := left.rm.confirmSharing(context.Background(), owner, stale.ID); err == nil {
		t.Fatal("stale preview restored revoked access")
	}
	left.rm.peersMu.Lock()
	revoked := left.rm.remote.Shares[0]
	left.rm.peersMu.Unlock()
	if !revoked.Revoked {
		t.Fatal("revoked directory changed")
	}
	// Simulate a lost management receipt after the actual share was persisted.
	retry := prepare()
	requested := revoked
	requested.Revoked = false
	if err := left.rm.installSharingRootsCAS([]relaySharedRoot{requested}, retry.Before, retry.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := left.rm.confirmSharing(context.Background(), owner, retry.ID); err != nil {
		t.Fatal("lost receipt did not recover same effect", err)
	}
}

func TestRelaySharingReviewFormReachesEngineAndApprovesOnlySelection(t *testing.T) {
	left, right, owner, _, _ := sharingFixture(t)
	workflowOwners(right)
	right.a.agent = &stubWorkDirAgent{workDir: t.TempDir()}
	right.command(right.a, right.pa, "a-chat", "/bind here")
	if err := right.rm.peers.EditGrants(left.rm.tasks.Node, []relaypeer.Scope{{Source: "b", Target: "a", Operations: []string{"request"}}}, false, func([]relaypeer.Scope) error { return nil }); err != nil {
		t.Fatal(err)
	}
	peer, _ := left.rm.peers.Peer(right.rm.tasks.Node)
	intent := relaySharingIntent{ID: relaytask.NewID(), Source: "b", Scope: "project", Generation: peer.Generation, Providers: []string{"a", "b"}, Readers: []relaySharingReader{{"b", left.rm.inboxGeneration("b")}}, Expires: time.Now().Add(time.Hour)}
	var status map[string]string
	if err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "sharing_request", intent, &status); err != nil {
		t.Fatal(err)
	}
	card, err := right.b.sharingRequestCard(owner, intent.ID)
	if err != nil {
		t.Fatal(err)
	}
	var form CardForm
	for _, element := range card.Elements {
		if value, ok := element.(CardForm); ok {
			form = value
		}
	}
	right.b.ReceiveMessage(right.pb, &Message{Platform: "test", SessionKey: owner.Session, UserID: owner.User, Content: strings.TrimPrefix(form.Submit.Value, "cmd:"), Form: &CardFormSubmission{ID: form.ID, Values: map[string]string{"projects": "b"}}, ReplyCtx: liveTestContext{owner.Session, true}})
	liveWait(t, func() bool {
		state, _ := right.rm.managementSnapshot()
		return state.ShareRequests[intent.ID].States["b"] == "approved"
	})
	state, _ := right.rm.managementSnapshot()
	if state.ShareRequests[intent.ID].States["a"] != "pending" {
		t.Fatal("unselected directory received approval")
	}
	if right.agent.starts.Load() != 0 {
		t.Fatal("sharing form entered model conversation")
	}
}
