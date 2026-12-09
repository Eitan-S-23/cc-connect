package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaycert"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// PeerManagementRequest is accepted only on the existing restricted local
// management socket. Local OS identity is the trust boundary; it is never
// routed over the public peer transport.
type PeerManagementRequest struct {
	Cloud      string                   `json:"cloud"`
	Operation  string                   `json:"operation"`
	Owner      relaypeer.Owner          `json:"owner"`
	Alias      string                   `json:"alias"`
	Node       string                   `json:"node"`
	ID         string                   `json:"id"`
	Invitation string                   `json:"invitation"`
	Scopes     []relaypeer.Scope        `json:"scopes"`
	Listener   relaypeer.ListenerConfig `json:"listener"`
	Share      relaySharedRoot          `json:"share"`
	URL        string                   `json:"url"`
	Project    string                   `json:"project"`
}

func (rm *RelayManager) ManagePeer(ctx context.Context, req PeerManagementRequest) (any, error) {
	if err := rm.ensurePeers(); err != nil {
		return nil, err
	}
	if err := rm.authorizeLocalProject(req.Owner.Platform, req.Owner.User, req.Owner.Project); err != nil {
		return nil, err
	}
	switch req.Operation {
	case "catalog":
		node := req.Node
		if node == "" {
			node = rm.tasks.Node
		}
		return rm.projectCatalog(ctx, req.Owner, node)
	case "pause", "resume", "unpair", "rename":
		if !rm.instanceAuthority(req.Owner) {
			return nil, errors.New("relay: instance administrator required")
		}
		switch req.Operation {
		case "pause", "resume":
			return nil, rm.pauseManagedPeer(req.Node, req.Operation == "pause")
		case "rename":
			return nil, rm.peers.RenamePeer(req.Node, req.Alias)
		default:
			return nil, rm.unpairManagedPeer(req.Node)
		}
	case "bind", "inbox":
		if err := rm.authorizeManagementRoute(req.Owner); err != nil {
			return nil, err
		}
		route := relayInbox{Platform: req.Owner.Platform, SessionKey: req.Owner.Session, UserID: req.Owner.User}
		if req.Operation == "inbox" {
			return nil, rm.registerInbox(req.Owner.Project, route)
		}
		if !rm.LiveEnabled() {
			return nil, errors.New("relay: live relay must be enabled")
		}
		return nil, rm.bindRemote(ctx, req.Owner.Project, route, req.Project)
	case "instance-admin-add", "instance-admin-remove":
		return nil, rm.setManagedInstanceAdmin(req.Owner, req.Operation == "instance-admin-add")
	case "directory-access-add", "directory-access-remove":
		return nil, rm.updateAccess(func(s *relayAccessState) error {
			setAccessRole(s, RelayInstanceAdmin{Project: req.Owner.Project, Platform: req.Owner.Platform, User: req.Owner.User}, "directory", req.Operation == "directory-access-add")
			return nil
		})
	case "discover":
		return relaycert.Discover(ctx, req.URL, req.Cloud == "tencent-cvm")
	case "status":
		return struct {
			Certificate *relaycert.Status
			Node, Alias string
			Listener    relaypeer.ListenerConfig
			Peers       []relaypeer.Peer
			Pending     []relaypeer.Invitation
		}{rm.peers.CertificateStatus(), rm.peers.Node(), rm.peers.Alias(), rm.peers.Listener(), rm.peers.Peers(), rm.peers.Pending()}, nil
	case "listen":
		if err := rm.tasks.SetMeta("endpoint_owner", req.Owner); err != nil {
			return nil, err
		}
		if err := rm.peers.SetAlias(req.Alias); err != nil {
			return nil, err
		}
		return nil, rm.peers.StartListener(req.Listener)
	case "invite":
		return rm.peers.Invite(req.Owner)
	case "probe":
		i, err := rm.peers.Probe(ctx, req.Invitation)
		return struct{ Node, ID string }{i.Node, i.ID}, err
	case "claim":
		if !relaypeer.ValidAlias(req.Alias) {
			return nil, errors.New("relay: valid peer alias required")
		}
		i, err := rm.peers.Probe(ctx, req.Invitation)
		if err != nil {
			return nil, err
		}
		if err := rm.authorizePeerScopes(req.Owner, req.Scopes, true); err != nil {
			return nil, err
		}
		code, err := rm.peers.Claim(ctx, i, req.Scopes)
		if err != nil {
			return nil, err
		}
		f := peerForm{Owner: req.Owner, Invite: &i, Scopes: req.Scopes, Expires: rm.peers.PairDeadline(i.ID)}
		rm.peersMu.Lock()
		err = rm.rememberPairRequestLocked(f, req.Alias)
		rm.peersMu.Unlock()
		return struct{ ID, Code string }{i.ID, code}, err
	case "approve", "reject":
		return nil, rm.peers.Approve(req.ID, req.Alias, req.Operation == "approve", func(owner relaypeer.Owner, scopes []relaypeer.Scope) error {
			if owner != req.Owner {
				return errors.New("relay: original invitation owner required")
			}
			return rm.authorizePeerScopes(req.Owner, scopes, false)
		})
	case "grant":
		return nil, rm.peers.EditGrants(req.Node, req.Scopes, false, func(scopes []relaypeer.Scope) error {
			return rm.authorizePeerScopes(req.Owner, scopes, false)
		})
	case "revoke":
		return nil, rm.peers.EditGrants(req.Node, req.Scopes, true, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(req.Owner, scopes, false) })
	case "revoke-all":
		return nil, rm.peers.SetGrants(req.Node, nil, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(req.Owner, scopes, false) })
	case "share":
		if err := rm.authorizeLocalProject(req.Owner.Platform, req.Owner.User, rm.localProject(req.Share.Project)); err != nil {
			return nil, err
		}
		return nil, rm.addShare(req.Share)
	case "address":
		return nil, rm.peers.UpdateAddress(req.Node, req.URL)
	case "alias":
		if !relaypeer.ValidAlias(req.Alias) {
			return nil, errors.New("relay: invalid alias")
		}
		if err := rm.authorizeLocalProject(req.Owner.Platform, req.Owner.User, req.Project); err != nil {
			return nil, err
		}
		return nil, rm.setProjectAlias(req.Alias, req.Project)
	}
	return nil, errors.New("relay: unknown management operation")
}

// Local OS access and an authorized project administrator explicitly select
// an existing route. Chat commands retain their separate private-chat check.
func (rm *RelayManager) authorizeManagementRoute(owner relaypeer.Owner) error {
	if err := rm.authorizeLocalProject(owner.Platform, owner.User, owner.Project); err != nil {
		return err
	}
	if owner.Session == "" || !strings.HasPrefix(owner.Session, owner.Platform+":") {
		return errors.New("relay: existing platform session required")
	}
	rm.mu.RLock()
	e := rm.engines[owner.Project]
	rm.mu.RUnlock()
	_, sessions := e.sessionContextForKey(owner.Session)
	if sessions == nil || sessions.ActiveSessionID(owner.Session) == "" {
		return errors.New("relay: existing platform session required")
	}
	rc, ok := e.platformForName(owner.Platform).(ReplyContextReconstructor)
	if !ok {
		return errors.New("relay: platform cannot reconstruct the selected session")
	}
	_, err := rc.ReconstructReplyCtx(owner.Session)
	return err
}

// Commit before changing in-memory state. Preserve the live form and its
// credential on failure so the same final request can be retried, idempotently.
func (rm *RelayManager) rememberPairRequestLocked(form peerForm, alias string) error {
	i := *form.Invite
	i.Secret = ""
	form.FormID = form.ID
	form.ID, form.Kind, form.Invite = i.ID, alias, &i
	if form.Expires.IsZero() {
		form.Expires = time.Now().Add(30 * time.Minute)
	}
	form.State = "pending"
	form.Next = time.Now()
	next := make(map[string]peerForm, len(rm.pairRequests)+1)
	for id, p := range rm.pairRequests {
		if p.Invite != nil && p.Invite.Node == i.Node && id != i.ID && !pairTerminal(p.State) {
			p.State, p.Finished, p.CancelPending, p.Notified, p.Next = "cancelled", time.Now(), true, false, time.Now()
			if rm.pairFlights[p.Invite.Node] != nil {
				rm.pairFlights[p.Invite.Node]()
			}
		}
		if !p.Finished.IsZero() && time.Since(p.Finished) > 7*24*time.Hour && (!p.CancelPending || p.CancelAttempts >= 4) {
			continue
		}
		next[id] = p
	}
	next[i.ID] = form
	if err := rm.tasks.SetMeta("pair_requests", next); err != nil {
		return err
	}
	rm.pairRequests = next
	return nil
}

func (s *APIServer) handleRelayPeer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.relay == nil {
		http.Error(w, "relay unavailable", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req PeerManagementRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid peer configuration", http.StatusBadRequest)
		return
	}
	out, err := s.relay.ManagePeer(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	apiJSON(w, 200, out)
}

func (s *APIServer) handleRelayFiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	if s.relay == nil {
		http.Error(w, "relay unavailable", http.StatusServiceUnavailable)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var req relayFilesRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		http.Error(w, "invalid file request: use operation, project, session_key, target, share, path, file_id, offset, length, start_line, end_line, file_index, query, paths or task_id; see relay share --help", http.StatusBadRequest)
		return
	}
	var out any
	var err error
	switch req.Operation {
	case "targets":
		out, err = s.relay.BoundTargets(req.Project, req.Session)
	case "input_info", "input_read":
		out, err = s.relay.receivedInput(req)
	case "export":
		out, err = s.relay.ExportArtifact(req.Project, req.Session, req.Task, req.Path)
	case "get":
		out, err = s.relay.ArtifactPaths(r.Context(), req.Project, req.Session, req.Task)
	case "share_list", "share_stat", "share_open", "share_read", "share_info", "share_lines", "share_grep", "share_search", "share_manifest", "share_manifest_get", "share_discover", "share_capabilities":
		rm := s.relay
		err = rm.ensurePeers()
		if err != nil {
			break
		}
		_, binding, ok := rm.findRemoteBinding(req.Project, req.Session, req.Target)
		if !ok {
			err = rm.fileTargetError(req.Project, req.Session, req.Target)
			break
		}
		err = rm.sourceAuthorized(req.Project, binding.Source)
		if err != nil {
			break
		}
		if binding.Disabled || operationDenied(binding.DeniedOperations, "read") {
			err = errors.New("relay: shared-file reading is blocked for this project binding; review /relay project bindings")
			break
		}
		var data json.RawMessage
		err = rm.peers.Call(r.Context(), binding.Node, req.Operation, relayWireRequest{Source: binding.SourceProject, Target: binding.Project, SourceGeneration: rm.inboxGeneration(req.Project), Share: req.Share, Path: req.Path, ID: req.FileID, Offset: req.Offset, Length: req.Length, StartLine: req.StartLine, EndLine: req.EndLine, FileIndex: req.FileIndex, Query: req.Query, Paths: req.Paths}, &data)
		err = relaySharedReadError(err, req.Project, req.Target)
		out = data
	default:
		err = errors.New("relay: unknown file operation; expected targets, export, get, input_info, input_read, share_discover, share_capabilities, share_list, share_stat, share_open, share_info, share_read, share_lines, share_grep, share_search, share_manifest or share_manifest_get")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	apiJSON(w, 200, out)
}

func (rm *RelayManager) pollPairRequests() {
	rm.schedulePairRequests()
	rm.retryPairNotices()
	rm.deliverPendingInvitation()
}

func (rm *RelayManager) StartRemote() error {
	if err := rm.ensurePeers(); err != nil {
		return err
	}
	// Existing local inbox JSON remains readable. Add opaque generations without
	// moving routes or changing an existing authorization.
	if err := rm.updateLive(func(s *relayLiveState) error {
		if s.InboxGenerations == nil {
			s.InboxGenerations = map[string]string{}
		}
		for name := range s.Inboxes {
			if s.InboxGenerations[name] == "" {
				s.InboxGenerations[name] = relaytask.NewID()
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return rm.peers.StartSaved()
}
