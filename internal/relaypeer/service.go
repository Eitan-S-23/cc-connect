package relaypeer

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaycert"
	"github.com/chenhg5/cc-connect/internal/relaytask"
	"github.com/gorilla/websocket"
)

type Owner struct {
	Project  string `json:"project"`
	Platform string `json:"platform"`
	Session  string `json:"session"`
	User     string `json:"user"`
}

type Invitation struct {
	LinkedID string `json:"linked_id,omitempty"`
	Invite
	Owner           Owner   `json:"owner"`
	Applicant       string  `json:"applicant,omitempty"`
	Request         []Scope `json:"request,omitempty"`
	Code            string  `json:"code,omitempty"`
	State           string  `json:"state"`
	ApprovalExpires int64   `json:"approval_expires,omitempty"`
	FinishedAt      int64   `json:"finished_at,omitempty"`
	Reason          string  `json:"reason,omitempty"`
	ApplicantAlias  string  `json:"applicant_alias,omitempty"`
}

type Peer struct {
	PermissionVersion uint64  `json:"permission_version,omitempty"`
	Generation        string  `json:"generation,omitempty"`
	Paused            bool    `json:"paused,omitempty"`
	Node              string  `json:"node"`
	Alias             string  `json:"alias"`
	URL               string  `json:"url"`
	Dial              bool    `json:"dial"`
	Grants            []Scope `json:"grants"`
	RemoteGrants      []Scope `json:"remote_grants,omitempty"`
	// Incoming grants govern access to this node only.
}

type ListenerConfig struct {
	Automatic    *relaycert.Config `json:"automatic,omitempty"`
	Listen       string            `json:"listen"`
	URL          string            `json:"url"`
	TrustedProxy bool              `json:"trusted_proxy"`
	CertFile     string            `json:"cert_file,omitempty"`
	KeyFile      string            `json:"key_file,omitempty"`
}
type persistent struct {
	OutboundNodes    map[string]string          `json:"outbound_nodes,omitempty"`
	OutboundTerminal map[string]bool            `json:"outbound_terminal,omitempty"`
	RetiredInvites   map[string]map[string]bool `json:"retired_invites,omitempty"`
	Alias            string                     `json:"alias"`
	Listener         ListenerConfig             `json:"listener"`
	Peers            map[string]Peer            `json:"peers"`
	Invites          map[string]Invitation      `json:"invites"`
	Outbound         map[string][]Scope         `json:"outbound,omitempty"`
	OutboundExpires  map[string]int64           `json:"outbound_expires,omitempty"`
}

type Handler func(context.Context, *Connection, string, json.RawMessage) (any, error)
type Service struct {
	mu              sync.Mutex
	store           *relaytask.Store
	state           persistent
	ctx             context.Context
	cancel          context.CancelFunc
	conns           map[string]*Connection
	dialing         map[string]bool
	epoch           uint64
	handler         Handler
	server          *http.Server
	listener        net.Listener
	handshakes      chan struct{}
	pairWatches     chan struct{}
	rpcSlots        chan struct{}
	fileSlots       chan struct{}
	lastHandshake   time.Time
	handshakeTokens int
	changed         chan struct{}
	// Optional injected TLS roots are for administrators and isolated tests.
	TLSConfig         *tls.Config
	OnPair            func(Invitation)
	OnConnected       func(string)
	OnCertificate     func(relaycert.Status)
	ProjectList       func(Owner) []string
	InstanceAuthority func(Owner) bool
	certificates      *relaycert.Manager
	projectCreation   http.Handler
	wg                sync.WaitGroup
}

func New(store *relaytask.Store, handler Handler) (*Service, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{store: store, ctx: ctx, cancel: cancel, handler: handler, conns: map[string]*Connection{}, handshakes: make(chan struct{}, 8), rpcSlots: make(chan struct{}, 16), fileSlots: make(chan struct{}, 4), handshakeTokens: 16}
	s.state = persistent{Alias: "node", Peers: map[string]Peer{}, Invites: map[string]Invitation{}}
	s.changed = make(chan struct{})
	s.pairWatches = make(chan struct{}, 64)
	if err := store.Meta("peer_state", &s.state); err != nil && !errors.Is(err, sql.ErrNoRows) {
		cancel()
		return nil, err
	}
	if s.state.Peers == nil {
		s.state.Peers = map[string]Peer{}
	}
	if s.state.Invites == nil {
		s.state.Invites = map[string]Invitation{}
	}
	if s.state.Outbound == nil {
		s.state.Outbound = map[string][]Scope{}
	}
	return s, nil
}

func (s *Service) Node() string  { return s.store.Node }
func (s *Service) Alias() string { s.mu.Lock(); defer s.mu.Unlock(); return s.state.Alias }
func (s *Service) SetAlias(alias string) error {
	alias = NormalizeAlias(alias)
	if !ValidAlias(alias) {
		return errors.New("relay: invalid instance alias")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cloneLocked()
	next.Alias = alias
	return s.saveLocked(next)
}
func (s *Service) cloneLocked() persistent {
	b, _ := json.Marshal(s.state)
	var next persistent
	_ = json.Unmarshal(b, &next)
	return next
}
func (s *Service) saveLocked(next persistent) error {
	if err := s.store.SetMeta("peer_state", next); err != nil {
		return err
	}
	s.state = next
	close(s.changed)
	s.changed = make(chan struct{})
	return nil
}
func (s *Service) Peers() []Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	var peers []Peer
	for _, p := range s.state.Peers {
		p.Grants = append([]Scope(nil), p.Grants...)
		peers = append(peers, p)
	}
	return peers
}
func (s *Service) Peer(alias string) (Peer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.state.Peers {
		if p.Alias == alias || p.Node == alias {
			return p, true
		}
	}
	return Peer{}, false
}
func (s *Service) Online(node string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[node] != nil
}
func (s *Service) Listener() ListenerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Listener
}
func (s *Service) Pending() []Invitation {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Invitation
	for _, i := range s.state.Invites {
		if i.State == "pending" && time.Now().Unix() < i.ApprovalExpires {
			i.Secret = ""
			out = append(out, i)
		}
	}
	return out
}

func (s *Service) Invite(owner Owner) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Listener.URL == "" {
		return "", errors.New("relay: configure a connection endpoint before generating an invitation")
	}
	if _, err := Endpoint(s.state.Listener.URL); err != nil {
		return "", err
	}
	next := s.cloneLocked()
	for id, i := range next.Invites {
		deadline := i.Expires
		if i.ApprovalExpires > deadline {
			deadline = i.ApprovalExpires
		}
		if i.FinishedAt > deadline {
			deadline = i.FinishedAt
		}
		if time.Now().Unix() > deadline+int64((7*24*time.Hour)/time.Second) {
			delete(next.Invites, id)
		}
	}
	active := 0
	for _, i := range next.Invites {
		if (i.State == "open" && i.Expires > time.Now().Unix()) || (i.State == "pending" && i.ApprovalExpires > time.Now().Unix()) {
			active++
		}
	}
	if active >= 64 || len(next.Invites) >= 512 {
		return "", errors.New("relay: too many pending invitations")
	}
	i := Invitation{Invite: Invite{URL: next.Listener.URL, Node: s.Node(), ID: randomID(), Secret: randomID(), Expires: time.Now().Add(10 * time.Minute).Unix(), Alias: next.Alias, Watch: true}, Owner: owner, State: "open"}
	encoded, err := i.Encode()
	if err != nil {
		return "", err
	}
	next.Invites[i.ID] = i
	if err = s.saveLocked(next); err != nil {
		return "", err
	}
	return encoded, nil
}

// Approve's callback must verify each target's current administrator and bind
// permission using the actual platform actor. It executes under the same lock
// as incoming Guard calls so revocation and final admission have an order.
func (s *Service) Approve(id, alias string, allow bool, authorize func(Owner, []Scope) error) error {
	alias = NormalizeAlias(alias)
	if !ValidAlias(alias) {
		return errors.New("relay: invalid peer alias")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, ok := s.state.Invites[id]
	if !ok {
		return stateError("request_not_found")
	}
	if err := authorize(i.Owner, i.Request); err != nil {
		return err
	}
	want := "rejected"
	if allow {
		want = "approved"
	}
	if i.State == want {
		return nil
	}
	if i.State != "pending" {
		return stateError(i.State)
	}
	if time.Now().Unix() >= i.ApprovalExpires {
		return stateError("approval_expired")
	}
	next := s.cloneLocked()
	if allow {
		if s.Node() < i.Applicant && s.activeOutboundLocked(i.Applicant) != "" {
			return stateError("concurrent_outgoing")
		}
		if _, ok := next.Peers[i.Applicant]; ok {
			return errors.New("relay: peer already paired; change permissions explicitly")
		}
		for _, p := range next.Peers {
			if p.Alias == alias {
				return errors.New("relay: alias already exists")
			}
		}
		if len(next.Peers) >= 64 {
			return errors.New("relay: peer quota reached")
		}
		next.Peers[i.Applicant] = Peer{Node: i.Applicant, Alias: alias, Grants: i.Request, Generation: i.ID}
		i.State = "approved"
	} else {
		i.State = "rejected"
	}
	i.Secret = ""
	i.FinishedAt = time.Now().Unix()
	next.Invites[id] = i
	return s.saveLocked(next)
}

func (s *Service) SetGrants(node string, grants []Scope, authorize func([]Scope) error) error {
	if len(grants) > 0 {
		if err := ValidateScopes(grants); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.state.Peers[node]
	if !ok {
		return errors.New("relay: unknown peer")
	}
	if err := authorize(append(append([]Scope(nil), p.Grants...), grants...)); err != nil {
		return err
	}
	next := s.cloneLocked()
	p.Grants = grants
	p.PermissionVersion++
	next.Peers[node] = p
	return s.saveLocked(next)
}

// Guard uses a daemon-owned connection pointer and epoch. No epoch supplied by
// a remote packet can revive a replaced socket.
func (s *Service) Guard(c *Connection, source, target, op string, fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guardOperationLocked(c, source, target, op, "", false, fn)
}

// GuardProviderSync keeps revocation, pairing generation and permission-version
// checks under the same lock as the bounded configuration commit.
func (s *Service) GuardProviderSync(c *Connection, generation string, version uint64, fn func() error) error {
	return s.guardProvider(c, generation, version, "provider_sync", "provider-sync", fn)
}

// Existing URL/key edit grants never authorize imports or replacements.
func (s *Service) GuardProviderPush(c *Connection, generation string, version uint64, fn func() error) error {
	return s.guardProvider(c, generation, version, "provider_push", "provider-push", fn)
}

func (s *Service) guardProvider(c *Connection, generation string, version uint64, op, binding string, fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil {
		return errors.New("relay: stale connection")
	}
	p, ok := s.state.Peers[c.Node]
	if !ok || p.Generation != generation || p.PermissionVersion != version {
		return errors.New("relay: provider sync authority changed")
	}
	return s.guardOperationLocked(c, "*", "*", op, binding, true, fn)
}

// Task and transfer operations retain the identity of their approved binding.
// A different binding for the same project pair cannot replace a revoked one.
func (s *Service) GuardBindingOperation(c *Connection, source, target, op, bindingID string, fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.guardOperationLocked(c, source, target, op, bindingID, true, fn)
}

func (s *Service) guardOperationLocked(c *Connection, source, target, op, bindingID string, exact bool, fn func() error) error {
	if c == nil || s.conns[c.Node] != c || c.epoch == 0 {
		return errors.New("relay: stale connection")
	}
	if err := s.checkOperationLocked(c.Node, source, target, op, bindingID, exact); err != nil {
		return err
	}
	return fn()
}

// CheckBindingOperation rechecks an invitation after its receiving RPC ended.
// It uses the same exact grant and deny rules without retaining a socket.
func (s *Service) CheckBindingOperation(node, source, target, op, bindingID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkOperationLocked(node, source, target, op, bindingID, true)
}

func (s *Service) checkOperationLocked(node, source, target, op, bindingID string, exact bool) error {
	p, ok := s.state.Peers[node]
	if !ok {
		return errors.New("relay: peer revoked")
	}
	if p.Paused && op != "query" && op != "stop" {
		return errors.New("relay: peer paused")
	}
	allowed, bound := false, bindingID == ""
	for _, g := range p.Grants {
		if scopeMatches(g, source, target) {
			for _, v := range g.Operations {
				if v == op {
					if g.Deny {
						return errors.New("relay: project operation explicitly denied")
					}
					if exact && g.BindingID != "" && g.BindingID != bindingID {
						continue
					}
					if g.BindingID == bindingID {
						bound = true
					}
					allowed = true
				}
			}
		}
	}
	if !allowed || exact && !bound {
		return errors.New("relay: project operation not authorized")
	}
	return nil
}

func scopeMatches(g Scope, source, target string) bool {
	if !g.Instance {
		return g.Source == source && g.Target == target
	}
	return g.Future || slices.Contains(g.Sources, source) && slices.Contains(g.Targets, target)
}
func (s *Service) Current(c *Connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return c != nil && s.conns[c.Node] == c
}
func (s *Service) Call(ctx context.Context, node, op string, input, out any) error {
	s.mu.Lock()
	c := s.conns[node]
	s.mu.Unlock()
	if c == nil {
		return ErrOffline
	}
	return c.Call(ctx, op, input, out)
}

func (s *Service) StartListener(cfg ListenerConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return errors.New("relay: service closed")
	}
	// Check before opening certificate storage or binding another port.
	if s.listener != nil {
		if reflect.DeepEqual(s.state.Listener, cfg) {
			return nil
		}
		return errors.New("relay: listener already running with different settings; reuse the saved endpoint")
	}
	if _, err := Endpoint(cfg.URL); err != nil {
		return err
	}
	if _, _, err := net.SplitHostPort(cfg.Listen); err != nil {
		return errors.New("relay: listener must specify host:port")
	}
	var tlsConfig *tls.Config
	var certificates *relaycert.Manager
	if !cfg.TrustedProxy {
		u, _ := url.Parse(cfg.URL)
		certCfg := relaycert.Config{Identifier: u.Hostname(), CertFile: cfg.CertFile, KeyFile: cfg.KeyFile}
		if cfg.Automatic != nil {
			certCfg = *cfg.Automatic
			if certCfg.Directory == "" || certCfg.Identifier != u.Hostname() {
				return errors.New("relay: automatic certificate identifier must match endpoint hostname")
			}
		}
		var err error
		certificates, err = relaycert.Open(filepath.Join(s.store.Directory, "relay-certificates"), certCfg, s.OnCertificate)
		if err != nil {
			return err
		}
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: certificates.GetCertificate}
	} else if cfg.Automatic != nil {
		return errors.New("relay: proxy TLS and automatic TLS are separate modes")
	}

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	if certificates != nil {
		if err = certificates.Start(s.ctx); err != nil {
			_ = listener.Close()
			return err
		}
	}
	next := s.cloneLocked()
	next.Listener = cfg
	if err = s.saveLocked(next); err != nil {
		_ = listener.Close()
		if certificates != nil {
			certificates.Close()
		}
		return err
	}
	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}
	server := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	s.server, s.listener, s.certificates = server, listener, certificates
	s.wg.Add(1)
	go func() { defer s.wg.Done(); _ = server.Serve(listener) }()
	return nil
}

func (s *Service) StartSaved() error {
	cfg := s.Listener()
	if cfg.Listen != "" {
		if err := s.StartListener(cfg); err != nil {
			return err
		}
	}
	for _, p := range s.Peers() {
		if p.Dial {
			s.StartDial(p.Node)
		}
	}
	return nil
}
func (s *Service) Close() error {
	s.cancel()
	s.mu.Lock()
	if s.server != nil {
		_ = s.server.Close()
	}
	for _, c := range s.conns {
		c.close()
	}
	certificates := s.certificates
	s.mu.Unlock()
	if certificates != nil {
		certificates.Close()
	}
	s.wg.Wait()
	return nil
}

func (s *Service) SetProjectCreationHandler(handler http.Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projectCreation = handler
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == Path && r.URL.RawQuery == "project_batch=1" {
		s.mu.Lock()
		handler := s.projectCreation
		s.mu.Unlock()
		if handler != nil {
			handler.ServeHTTP(w, r)
			return
		}
	}
	if r.URL.Path != Path || r.Method != http.MethodGet || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "WebSocket Upgrade required", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		http.Error(w, "closed", http.StatusServiceUnavailable)
		return
	}
	s.wg.Add(1)
	defer s.wg.Done()
	now := time.Now()
	if now.Sub(s.lastHandshake) >= time.Second {
		s.handshakeTokens = min(16, s.handshakeTokens+int(now.Sub(s.lastHandshake)/time.Second))
		s.lastHandshake = now
	}
	allowed := s.handshakeTokens > 0
	if allowed {
		s.handshakeTokens--
	}
	s.mu.Unlock()
	if !allowed {
		w.Header().Set("Retry-After", "2")
		http.Error(w, "rate limited", http.StatusTooManyRequests)
		return
	}
	var releaseOnce sync.Once
	releaseHandshake := func() { releaseOnce.Do(func() { <-s.handshakes }) }
	select {
	case s.handshakes <- struct{}{}:
		defer releaseHandshake()
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	u := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}
	ws, err := u.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(16 << 10)
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	var generation string
	node, mode, err := s.serverHandshake(ws, releaseHandshake, &generation)
	if err != nil || mode != "connect" {
		_ = ws.Close()
		return
	}
	s.attach(ws, node, generation)
}

func (s *Service) CertificateStatus() *relaycert.Status {
	s.mu.Lock()
	m := s.certificates
	s.mu.Unlock()
	if m == nil {
		return nil
	}
	v := m.Status()
	return &v
}
