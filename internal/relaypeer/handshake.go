package relaypeer

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"time"

	"github.com/gorilla/websocket"
)

type hello struct {
	Version string `json:"version"`
	Node    string `json:"node"`
	Nonce   string `json:"nonce"`
}
type challenge struct {
	Version   string `json:"version"`
	Node      string `json:"node"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
}
type authentication struct {
	Mode      string  `json:"mode"`
	Invite    string  `json:"invite,omitempty"`
	Scopes    []Scope `json:"scopes,omitempty"`
	Signature string  `json:"signature"`
	Proof     string  `json:"proof,omitempty"`
}
type handshakeResult struct {
	State      string `json:"state"`
	Code       string `json:"code,omitempty"`
	Generation string `json:"generation,omitempty"`
}

func handshakeTranscript(h hello, c challenge) []byte {
	return transcript(Protocol, "server", h.Node, c.Node, h.Nonce, c.Nonce)
}
func authTranscript(h hello, c challenge, a authentication) []byte {
	return transcript(Protocol, "client", h.Node, c.Node, h.Nonce, c.Nonce, a.Mode, a.Invite, a.Scopes)
}

func (s *Service) serverHandshake(ws *websocket.Conn) (string, string, error) {
	var h hello
	if err := ws.ReadJSON(&h); err != nil {
		return "", "", err
	}
	if h.Version != Protocol || len(h.Node) > 64 || len(h.Nonce) != 48 || h.Node == s.Node() {
		return "", "", errors.New("relay: invalid handshake")
	}
	c := challenge{Version: Protocol, Node: s.Node(), Nonce: randomID()}
	c.Signature = sign(s.store.Identity, handshakeTranscript(h, c))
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
	s.mu.Lock()
	result, notify, err := s.authenticateLocked(h, c, a)
	s.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	if err = ws.WriteJSON(result); err != nil {
		return "", "", err
	}
	if notify != nil && s.OnPair != nil {
		s.OnPair(*notify)
	}
	return h.Node, a.Mode, nil
}

func (s *Service) authenticateLocked(h hello, c challenge, a authentication) (handshakeResult, *Invitation, error) {
	fail := func() (handshakeResult, *Invitation, error) {
		return handshakeResult{}, nil, errors.New("relay: authorization rejected")
	}
	if a.Mode == "connect" {
		if _, ok := s.state.Peers[h.Node]; !ok {
			return fail()
		}
		return handshakeResult{State: "connected", Generation: s.store.Generation}, nil, nil
	}
	i, ok := s.state.Invites[a.Invite]
	if !ok {
		return fail()
	}
	if a.Mode == "status" {
		if i.Applicant != h.Node || time.Now().Unix() >= i.ApprovalExpires {
			return fail()
		}
		return handshakeResult{State: i.State, Code: i.Code}, nil, nil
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
		return handshakeResult{State: "verified"}, nil, nil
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
		return handshakeResult{State: i.State, Code: i.Code}, nil, nil
	}
	i.State = "pending"
	i.Applicant = h.Node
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
	return handshakeResult{State: i.State, Code: i.Code}, &i, nil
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
		if response != nil {
			_ = response.Body.Close()
		}
		return nil, result, errors.New("relay: WSS unavailable; verify public port, TLS, login restrictions and proxy upgrade support")
	}
	ok := false
	defer func() {
		if !ok {
			_ = ws.Close()
		}
	}()
	ws.SetReadLimit(16 << 10)
	deadline := time.Now().Add(10 * time.Second)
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
		return nil, result, errors.New("relay: target identity verification failed")
	}
	a.Signature = sign(s.store.Identity, authTranscript(h, c, a))
	if secret != "" {
		a.Proof = proof(secret, a.Mode, h.Node, c.Node, h.Nonce, c.Nonce, a.Invite, a.Scopes)
	}
	if err = ws.WriteJSON(a); err != nil {
		return nil, result, err
	}
	if err = ws.ReadJSON(&result); err != nil {
		return nil, result, errors.New("relay: handshake rejected or expired")
	}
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
		return Invite{}, err
	}
	_ = ws.Close()
	if result.State != "verified" {
		return Invite{}, errors.New("relay: probe not verified")
	}
	return i, nil
}

func (s *Service) Claim(ctx context.Context, i Invite, scopes []Scope) (string, error) {
	if err := ValidateScopes(scopes); err != nil {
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
	return expected, nil
}

func (s *Service) CompletePair(ctx context.Context, i Invite, alias string) (string, error) {
	if !ValidAlias(alias) {
		return "", errors.New("relay: invalid alias")
	}
	ws, result, err := s.clientHandshake(ctx, i.URL, i.Node, authentication{Mode: "status", Invite: i.ID}, "")
	if err != nil {
		return "", err
	}
	_ = ws.Close()
	if result.State != "approved" {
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
	if _, ok := next.Peers[i.Node]; !ok {
		if len(next.Peers) >= 64 {
			s.mu.Unlock()
			return "", errors.New("relay: peer quota reached")
		}
		next.Peers[i.Node] = Peer{Node: i.Node, Alias: alias, URL: i.URL, Dial: true}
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
