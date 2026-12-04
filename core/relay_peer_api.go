package core

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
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
		for _, scope := range req.Scopes {
			if err := rm.authorizeLocalProject(req.Owner.Platform, req.Owner.User, rm.localProject(scope.Source)); err != nil {
				return nil, err
			}
		}
		code, err := rm.peers.Claim(ctx, i, req.Scopes)
		if err != nil {
			return nil, err
		}
		f := peerForm{Owner: req.Owner, Invite: &i}
		rm.peersMu.Lock()
		err = rm.rememberPairRequestLocked(f, req.Alias)
		rm.peersMu.Unlock()
		return struct{ ID, Code string }{i.ID, code}, err
	case "approve", "reject":
		return nil, rm.peers.Approve(req.ID, req.Alias, req.Operation == "approve", func(owner relaypeer.Owner, scopes []relaypeer.Scope) error {
			if owner != req.Owner {
				return errors.New("relay: original invitation owner required")
			}
			return rm.authorizePeerTargets(req.Owner.Platform, req.Owner.User, scopes)
		})
	case "grant":
		return nil, rm.peers.SetGrants(req.Node, req.Scopes, func(scopes []relaypeer.Scope) error {
			return rm.authorizePeerTargets(req.Owner.Platform, req.Owner.User, scopes)
		})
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

// Commit before changing in-memory state. Preserve the live form and its
// credential on failure so the same final request can be retried, idempotently.
func (rm *RelayManager) rememberPairRequestLocked(form peerForm, alias string) error {
	i := *form.Invite
	i.Secret = ""
	form.ID, form.Kind, form.Invite = i.ID, alias, &i
	form.Expires = time.Now().Add(30 * time.Minute)
	next := make(map[string]peerForm, len(rm.pairRequests)+1)
	for id, p := range rm.pairRequests {
		next[id] = p
	}
	next[i.ID] = form
	if err := rm.tasks.SetMeta("pair_requests", next); err != nil {
		return err
	}
	rm.pairRequests = next
	return nil
}

func (rm *RelayManager) forgetPairRequest(id string) {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := make(map[string]peerForm, len(rm.pairRequests))
	for key, p := range rm.pairRequests {
		if key != id {
			next[key] = p
		}
	}
	if err := rm.tasks.SetMeta("pair_requests", next); err != nil {
		slog.Warn("relay: cannot save pairing completion", "request", id, "error", err)
		return
	}
	rm.pairRequests = next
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
	var req struct {
		Operation string `json:"operation"`
		Project   string `json:"project"`
		Session   string `json:"session_key"`
		Task      string `json:"task_id"`
		Path      string `json:"path"`
		Target    string `json:"target"`
		Share     string `json:"share"`
		FileID    string `json:"file_id"`
		Offset    int64  `json:"offset"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid file request", http.StatusBadRequest)
		return
	}
	var out any
	var err error
	switch req.Operation {
	case "export":
		out, err = s.relay.ExportArtifact(req.Project, req.Session, req.Task, req.Path)
	case "get":
		out, err = s.relay.ArtifactPaths(r.Context(), req.Project, req.Session, req.Task)
	case "share_list", "share_stat", "share_open", "share_read":
		rm := s.relay
		err = rm.ensurePeers()
		if err != nil {
			break
		}
		rm.peersMu.Lock()
		binding, ok := rm.remote.Bindings[relaySourceKey(req.Project, req.Session)][req.Target]
		rm.peersMu.Unlock()
		if !ok {
			err = errors.New("relay: target not bound")
			break
		}
		err = rm.sourceAuthorized(req.Project, binding.Source)
		if err != nil {
			break
		}
		var data json.RawMessage
		err = rm.peers.Call(r.Context(), binding.Node, req.Operation, relayWireRequest{Source: binding.SourceProject, Target: binding.Project, Share: req.Share, Path: req.Path, ID: req.FileID, Offset: req.Offset}, &data)
		out = data
	default:
		err = errors.New("relay: unknown file operation")
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	apiJSON(w, 200, out)
}

func (rm *RelayManager) pollPairRequests() {
	rm.peersMu.Lock()
	peers := rm.peers
	var pending []peerForm
	for _, p := range rm.pairRequests {
		pending = append(pending, p)
	}
	rm.peersMu.Unlock()
	if peers == nil {
		return
	}
	for _, p := range pending {
		select {
		case <-rm.taskStop:
			return
		default:
		}
		if time.Now().After(p.Expires) || p.Invite == nil {
			rm.forgetPairRequest(p.ID)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		status, err := peers.CompletePair(ctx, *p.Invite, p.Kind)
		cancel()
		if err != nil || status == "pending" {
			continue
		}
		rm.forgetPairRequest(p.Invite.ID)
	}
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
