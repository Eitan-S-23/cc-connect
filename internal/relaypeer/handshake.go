package relaypeer

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

type hello struct {
	Version string `json:"version"`
	Node    string `json:"node"`
	Nonce   string `json:"nonce"`
}
type challenge struct {
	Version        string `json:"version"`
	Node           string `json:"node"`
	Nonce          string `json:"nonce"`
	Signature      string `json:"signature"`
	Alias          string `json:"alias,omitempty"`
	AliasSignature string `json:"alias_signature,omitempty"`
	Watch          bool   `json:"watch,omitempty"`
}
type authentication struct {
	Mode           string  `json:"mode"`
	Invite         string  `json:"invite,omitempty"`
	Scopes         []Scope `json:"scopes,omitempty"`
	Signature      string  `json:"signature"`
	Proof          string  `json:"proof,omitempty"`
	Alias          string  `json:"alias,omitempty"`
	AliasSignature string  `json:"alias_signature,omitempty"`
}
type handshakeResult struct {
	PairGeneration string   `json:"pair_generation,omitempty"`
	State          string   `json:"state"`
	Code           string   `json:"code,omitempty"`
	Generation     string   `json:"generation,omitempty"`
	Alias          string   `json:"alias,omitempty"`
	Watch          bool     `json:"watch,omitempty"`
	Expires        int64    `json:"expires,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	Scopes         []Scope  `json:"scopes,omitempty"`
	Projects       []string `json:"projects,omitempty"`
	Instances      bool     `json:"instances,omitempty"`
}

func handshakeTranscript(h hello, c challenge) []byte {
	return transcript(Protocol, "server", h.Node, c.Node, h.Nonce, c.Nonce)
}
func authTranscript(h hello, c challenge, a authentication) []byte {
	return transcript(Protocol, "client", h.Node, c.Node, h.Nonce, c.Nonce, a.Mode, a.Invite, a.Scopes)
}

func (s *Service) serverHandshake(ws *websocket.Conn, releaseHandshake func(), generation *string) (string, string, error) {
	var h hello
	if err := ws.ReadJSON(&h); err != nil {
		return "", "", err
	}
	if h.Version != Protocol || len(h.Node) > 64 || len(h.Nonce) != 48 || h.Node == s.Node() {
		return "", "", errors.New("relay: invalid handshake")
	}
	c := challenge{Version: Protocol, Node: s.Node(), Nonce: randomID(), Alias: s.Alias(), Watch: true}
	c.Signature = sign(s.store.Identity, handshakeTranscript(h, c))
	c.AliasSignature = sign(s.store.Identity, transcript(handshakeTranscript(h, c), c.Alias, c.Watch))
	if err := ws.WriteJSON(c); err != nil {
		return "", "", err
	}
	var a authentication
	if err := ws.ReadJSON(&a); err != nil {
		return "", "", err
	}
	if !verify(h.Node, a.Signature, authTranscript(h, c, a)) {
		return "", "", errors.New("relay: invalid peer proof")
	}
	if a.Alias != "" && (!ValidAlias(a.Alias) || !verify(h.Node, a.AliasSignature, transcript(authTranscript(h, c, a), a.Alias))) {
		return "", "", stateError("identity_invalid")
	}
	s.mu.Lock()
	result, notify, err := s.authenticateLocked(h, c, a)
	s.mu.Unlock()
	if err != nil {
		var detail *Error
		if errors.As(err, &detail) {
			_ = ws.WriteJSON(handshakeResult{State: "error", Reason: detail.Kind})
		}
		return "", "", err
	}
	if a.Mode == "watch" && result.State == "pending" {
		select {
		case s.pairWatches <- struct{}{}:
			defer func() { <-s.pairWatches }()
		default:
			return "", "", stateError("unavailable")
		}
		releaseHandshake()
		_ = ws.SetWriteDeadline(time.Now().Add(25 * time.Second))
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
	watch:
		for {
			s.mu.Lock()
			changed := s.changed
			result, notify, err = s.authenticateLocked(h, c, a)
			s.mu.Unlock()
			if err != nil || result.State != "pending" {
				break
			}
			select {
			case <-changed:
			case <-deadline.C:
				break watch
			case <-s.ctx.Done():
				return "", "", s.ctx.Err()
			}
		}
		if err != nil {
			return "", "", err
		}
	}
	err = ws.WriteJSON(result)
	if notify != nil && s.OnPair != nil {
		s.OnPair(*notify)
	}
	if err != nil {
		return "", "", err
	}
	*generation = result.PairGeneration
	return h.Node, a.Mode, nil
}

func (s *Service) authenticateLocked(h hello, c challenge, a authentication) (handshakeResult, *Invitation, error) {
	fail := func() (handshakeResult, *Invitation, error) {
		return handshakeResult{}, nil, stateError("authorization_rejected")
	}
	if a.Mode == "connect" {
		peer, ok := s.state.Peers[h.Node]
		if !ok || peer.Paused {
			return fail()
		}
		return handshakeResult{State: "connected", Generation: s.store.Generation, PairGeneration: peer.Generation}, nil, nil
	}
	i, ok := s.state.Invites[a.Invite]
	if s.state.RetiredInvites[h.Node][a.Invite] {
		return fail()
	}
	if !ok {
		return handshakeResult{}, nil, stateError("request_not_found")
	}
	if a.Mode == "status" || a.Mode == "watch" || a.Mode == "cancel" {
		var notify *Invitation
		if i.Applicant != h.Node {
			return fail()
		}
		if i.State == "pending" && (a.Mode == "cancel" || time.Now().Unix() >= i.ApprovalExpires) {
			i.State = "expired"
			if a.Mode == "cancel" {
				i.State = "cancelled"
			}
			i.Secret, i.FinishedAt = "", time.Now().Unix()
			next := s.cloneLocked()
			next.Invites[i.ID] = i
			if err := s.saveLocked(next); err != nil {
				return handshakeResult{}, nil, err
			}
			notify = &i
		}
		return handshakeResult{State: i.State, Code: i.Code, Expires: i.ApprovalExpires, Reason: i.Reason, Scopes: i.Request}, notify, nil
	}
	if a.Mode != "probe" && a.Mode != "claim" {
		return fail()
	}
	if i.State != "open" && (i.State != "pending" || i.Applicant != h.Node) {
		return fail()
	}
	if i.State == "open" && time.Now().Unix() >= i.Expires || i.State == "pending" && time.Now().Unix() >= i.ApprovalExpires {
		return fail()
	}
	expected := proof(i.Secret, a.Mode, h.Node, c.Node, h.Nonce, c.Nonce, a.Invite, a.Scopes)
	if !hmac.Equal([]byte(expected), []byte(a.Proof)) {
		return fail()
	}
	if a.Mode == "probe" {
		result := handshakeResult{State: "verified", Alias: s.state.Alias, Watch: true}
		if s.ProjectList != nil {
			result.Projects = s.ProjectList(i.Owner)
		}
		if s.InstanceAuthority != nil {
			result.Instances = s.InstanceAuthority(i.Owner)
		}
		return result, nil, nil
	}
	if err := ValidateScopes(a.Scopes); err != nil {
		return fail()
	}
	if _, ok := s.state.Peers[h.Node]; ok {
		return fail()
	}
	if i.State == "pending" {
		previous, _ := json.Marshal(i.Request)
		current, _ := json.Marshal(a.Scopes)
		if !hmac.Equal(previous, current) {
			return fail()
		}
		return handshakeResult{State: i.State, Code: i.Code, Expires: i.ApprovalExpires}, nil, nil
	}
	i.State = "pending"
	i.Applicant = h.Node
	i.ApplicantAlias = a.Alias
	i.Request = a.Scopes
	i.ApprovalExpires = time.Now().Add(30 * time.Minute).Unix()
	// Both nodes derive this from the authenticated final request. Nonces are
	// bound by signatures; stable scope digest allows idempotent recovery.
	i.Code = shortCode(transcript(Protocol, i.ID, h.Node, c.Node, a.Scopes))
	next := s.cloneLocked()
	next.Invites[i.ID] = i
	if err := s.saveLocked(next); err != nil {
		return handshakeResult{}, nil, err
	}
	return handshakeResult{State: i.State, Code: i.Code, Expires: i.ApprovalExpires}, &i, nil
}

func (s *Service) clientHandshake(ctx context.Context, address, node string, a authentication, secret string) (*websocket.Conn, handshakeResult, error) {
	var result handshakeResult
	endpoint, err := Endpoint(address)
	if err != nil {
		return nil, result, err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second, TLSClientConfig: s.TLSConfig, Proxy: httpProxy}
	ws, response, err := dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		proxyReq, _ := http.NewRequest(http.MethodGet, endpoint, nil)
		proxyURL, _ := httpProxy(proxyReq)
		detail := transportError(err, response, proxyURL != nil)
		if response != nil {
			_ = response.Body.Close()
		}
		return nil, result, detail
	}
	ok := false
	defer func() {
		if !ok {
			_ = ws.Close()
		}
	}()
	ws.SetReadLimit(16 << 10)
	deadline := time.Now().Add(10 * time.Second)
	if a.Mode == "watch" {
		deadline = time.Now().Add(25 * time.Second)
	}
	if limit, exists := ctx.Deadline(); exists && limit.Before(deadline) {
		deadline = limit
	}
	_ = ws.SetReadDeadline(deadline)
	_ = ws.SetWriteDeadline(deadline)
	// DialContext covers only the HTTP upgrade. Close a stalled application
	// handshake on cancellation too, and detach before handing off a live socket.
	stopCancel := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stopCancel()
	h := hello{Version: Protocol, Node: s.Node(), Nonce: randomID()}
	if err = ws.WriteJSON(h); err != nil {
		return nil, result, err
	}
	var c challenge
	if err = ws.ReadJSON(&c); err != nil {
		return nil, result, err
	}
	// No invitation material is submitted before proof of the pinned node.
	if c.Version != Protocol || c.Node != node || len(c.Nonce) != 48 || !verify(c.Node, c.Signature, handshakeTranscript(h, c)) {
		return nil, result, stateError("identity_invalid")
	}
	if c.Alias != "" && (!ValidAlias(c.Alias) || !verify(c.Node, c.AliasSignature, transcript(handshakeTranscript(h, c), c.Alias, c.Watch))) {
		return nil, result, stateError("identity_invalid")
	}
	a.Signature = sign(s.store.Identity, authTranscript(h, c, a))
	a.Alias = s.Alias()
	a.AliasSignature = sign(s.store.Identity, transcript(authTranscript(h, c, a), a.Alias))
	if secret != "" {
		a.Proof = proof(secret, a.Mode, h.Node, c.Node, h.Nonce, c.Nonce, a.Invite, a.Scopes)
	}
	if err = ws.WriteJSON(a); err != nil {
		return nil, result, err
	}
	if err = ws.ReadJSON(&result); err != nil {
		return nil, result, &Error{Kind: "handshake_interrupted", Stage: "handshake", Temporary: true}
	}
	if result.State == "error" {
		return nil, result, stateError(result.Reason)
	}
	switch result.State {
	case "verified", "pending", "approved", "connected", "rejected", "cancelled", "expired", "failed", "linked":
	default:
		return nil, result, stateError("invalid_state")
	}
	result.Alias, result.Watch = c.Alias, c.Watch
	if !stopCancel() || ctx.Err() != nil {
		return nil, result, ctx.Err()
	}
	ok = true
	return ws, result, nil
}

func (s *Service) Probe(ctx context.Context, encoded string) (Invite, error) {
	i, err := DecodeInvite(encoded)
	if err != nil {
		return i, err
	}
	ws, result, err := s.clientHandshake(ctx, i.URL, i.Node, authentication{Mode: "probe", Invite: i.ID}, i.Secret)
	if err != nil {
		return i, err
	}
	_ = ws.Close()
	if result.State != "verified" {
		return Invite{}, errors.New("relay: probe not verified")
	}
	i.Alias, i.Watch = result.Alias, result.Watch
	i.Projects, i.Instances = result.Projects, result.Instances
	return i, nil
}

func (s *Service) Claim(ctx context.Context, i Invite, scopes []Scope) (string, error) {
	if err := ValidateScopes(scopes); err != nil {
		return "", err
	}
	// Persist the destination before the handshake so simultaneous requests can
	// choose one coordinator even if a response is delayed or lost.
	if err := s.rememberOutbound(i, scopes); err != nil {
		return "", err
	}
	ws, result, err := s.clientHandshake(ctx, i.URL, i.Node, authentication{Mode: "claim", Invite: i.ID, Scopes: scopes}, i.Secret)
	if err != nil {
		return "", err
	}
	_ = ws.Close()
	expected := shortCode(transcript(Protocol, i.ID, s.Node(), i.Node, scopes))
	if result.Code != expected {
		return "", errors.New("relay: approval code mismatch")
	}
	s.mu.Lock()
	next := s.cloneLocked()
	if next.Outbound == nil {
		next.Outbound = map[string][]Scope{}
	}
	next.Outbound[i.ID] = scopes
	if next.OutboundExpires == nil {
		next.OutboundExpires = map[string]int64{}
	}
	expires := result.Expires
	if expires == 0 {
		expires = time.Now().Add(30 * time.Minute).Unix()
	}
	next.OutboundExpires[i.ID] = expires
	err = s.saveLocked(next)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	return expected, nil
}

func (s *Service) CompletePair(ctx context.Context, i Invite, alias string) (string, error) {
	return s.completePair(ctx, i, alias, false)
}

func (s *Service) WaitPair(ctx context.Context, i Invite, alias string) (string, error) {
	return s.completePair(ctx, i, alias, i.Watch)
}

func (s *Service) completePair(ctx context.Context, i Invite, alias string, wait bool) (string, error) {
	if !ValidAlias(alias) {
		return "", errors.New("relay: invalid alias")
	}
	mode := "status"
	if wait {
		mode = "watch"
	}
	ws, result, err := s.clientHandshake(ctx, i.URL, i.Node, authentication{Mode: mode, Invite: i.ID}, "")
	if err != nil {
		return "", err
	}
	_ = ws.Close()
	if result.State == "linked" {
		return "needs_attention", nil
	}
	if result.State != "approved" {
		if result.State == "cancelled" || result.State == "rejected" || result.State == "expired" || result.State == "failed" {
			if err := s.retireOutbound(i.ID); err != nil {
				return "", err
			}
		}
		if result.State == "failed" && result.Reason != "" {
			return result.State, stateError(result.Reason)
		}
		return result.State, nil
	}
	s.mu.Lock()
	next := s.cloneLocked()
	for _, p := range next.Peers {
		if p.Alias == alias && p.Node != i.Node {
			s.mu.Unlock()
			return "", errors.New("relay: alias already used")
		}
	}
	if next.RetiredInvites[i.Node][i.ID] {
		s.mu.Unlock()
		return "", stateError("cancelled")
	}
	if _, ok := next.Peers[i.Node]; !ok {
		if len(next.Peers) >= 64 {
			s.mu.Unlock()
			return "", errors.New("relay: peer quota reached")
		}
		expected := next.Outbound[i.ID]
		if len(result.Scopes) > 0 && len(expected) > 0 {
			got, _ := json.Marshal(result.Scopes)
			want, _ := json.Marshal(expected)
			if !hmac.Equal(got, want) {
				s.mu.Unlock()
				return "", stateError("scope_mismatch")
			}
		}
		var reverse []Scope
		for _, scope := range expected {
			if scope.Bidirectional && len(result.Scopes) > 0 {
				scope.Source, scope.Target = scope.Target, scope.Source
				scope.Sources, scope.Targets = scope.Targets, scope.Sources
				reverse = append(reverse, scope)
			}
		}
		next.Peers[i.Node] = Peer{Node: i.Node, Alias: alias, URL: i.URL, Dial: true, Grants: reverse, RemoteGrants: expected, Generation: i.ID}
		for id, incoming := range next.Invites {
			if incoming.Applicant != i.Node || incoming.State != "pending" {
				continue
			}
			incoming.LinkedID, incoming.Secret = i.ID, ""
			incoming.State, incoming.Reason, incoming.FinishedAt = "linked", "concurrent_scope_review", time.Now().Unix()
			if samePairScopes(incoming.Request, reverse) {
				incoming.State, incoming.Reason, incoming.FinishedAt = "approved", "", time.Now().Unix()
			}
			next.Invites[id] = incoming
		}
		err = s.saveLocked(next)
	}
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	s.StartDial(i.Node)
	return "approved", nil
}

func (s *Service) UpdateAddress(node, address string) error {
	if _, err := Endpoint(address); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	ws, _, err := s.clientHandshake(ctx, address, node, authentication{Mode: "connect"}, "")
	if err != nil {
		return err
	}
	_ = ws.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	p, ok := next.Peers[node]
	if !ok {
		return errors.New("relay: unknown peer")
	}
	p.URL = address
	next.Peers[node] = p
	return s.saveLocked(next)
}
