package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

const (
	remoteHandoffMaxBytes = 128 << 10
	remoteHandoffChunk    = 8 << 10
	remoteHandoffLimit    = 32
)

// Headers are immutable for the lifetime of an offer. Routes, provider keys
// and backend resume identifiers never cross this protocol.
// PairGeneration pins the pairing; ReceiverGeneration pins the journal epoch.
type remoteHandoffHeader struct {
	ID, Source, Target, BindingID, Inbox, PairGeneration, ReceiverGeneration string
	Bytes                                                                    int
	SHA256                                                                   string
	Expires                                                                  int64
	ChatOnly, Truncated                                                      bool
}

type relayHandoffWire struct {
	remoteHandoffHeader
	Offset int
	Data   []byte
	State  string
}

type remoteHandoffReply struct {
	State, Code string
}

type remoteHandoffTransfer struct {
	header remoteHandoffHeader
	node   string
	data   []byte
	state  string
	code   string
	invite *sessionHandoff
}

type outgoingHandoff struct {
	header   remoteHandoffHeader
	handoff  *sessionHandoff
	accepted bool
	ready    bool
}

func handoffWireID(id string) bool {
	return len(id) >= 20 && len(id) <= 64 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func (rm *RelayManager) remoteHandoffAllowed(e *Engine, actor relayInbox, expected remoteBinding) bool {
	if e == nil || expected.Source != actor || expected.Disabled || operationDenied(expected.DeniedOperations, "submit") || !e.allowsHandoff(actor.UserID) {
		return false
	}
	rm.mu.RLock()
	local := rm.liveEnabledLocked() && rm.engines[e.name] == e
	rm.mu.RUnlock()
	if !local {
		return false
	}
	rm.peersMu.Lock()
	peers := rm.peers
	bound := false
	for _, current := range rm.remote.Bindings[relaySourceKey(e.name, actor.SessionKey)] {
		if current == expected {
			bound = true
			break
		}
	}
	rm.peersMu.Unlock()
	if !bound || peers == nil {
		return false
	}
	peer, ok := peers.Peer(expected.Node)
	return ok && !peer.Paused && peer.Generation == expected.PeerGeneration
}

func remoteHandoffError(e *Engine, err error) string {
	switch {
	case errors.Is(err, relaypeer.ErrOffline), errors.Is(err, relaypeer.ErrDisconnected):
		return e.i18n.T(MsgHandoffRemoteOffline)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return e.i18n.T(MsgHandoffRemoteTimeout)
	default:
		return e.i18n.T(MsgHandoffUnavailable)
	}
}

func (h *sessionHandoff) deliverRemote(rm *RelayManager) string {
	notice, _ := h.deliverRemoteResult(rm, h.from.ctx, false)
	return notice
}

func (h *sessionHandoff) deliverRemoteResult(rm *RelayManager, parent context.Context, keepUnknown bool) (notice string, state handoffDeliveryState) {
	state = handoffFailed
	b := *h.outbound
	denied := h.from.i18n.T(MsgHandoffUnavailable)
	if len(h.history.Text) == 0 || len(h.history.Text) > remoteHandoffMaxBytes || !rm.remoteHandoffAllowed(h.from, b.Source, b) {
		return denied, state
	}
	ctx, cancel := rm.taskContext(parent, 30*time.Second)
	defer cancel()
	var description remoteDescription
	if err := rm.peers.Call(ctx, b.Node, "describe", relayWireRequest{Source: b.SourceProject, Target: b.Project}, &description); err != nil {
		return remoteHandoffError(h.from, err), state
	}
	if !description.Handoff {
		return h.from.i18n.T(MsgHandoffRemoteUpgrade), state
	}
	if description.Node != b.Node || description.Project != b.Project || description.Generation == "" || description.Inbox != b.Inbox || !rm.remoteHandoffAllowed(h.from, b.Source, b) {
		return denied, state
	}
	sum := sha256.Sum256([]byte(h.history.Text))
	h.expires = time.Now().Add(handoffTTL)
	header := remoteHandoffHeader{ID: rand.Text(), Source: b.SourceProject, Target: b.Project, BindingID: b.BindingID,
		Inbox: b.Inbox, PairGeneration: b.PeerGeneration, ReceiverGeneration: description.Generation, Bytes: len(h.history.Text), SHA256: hex.EncodeToString(sum[:]),
		Expires: h.expires.UnixMilli(), ChatOnly: h.history.ChatOnly, Truncated: h.history.Truncated}
	out := &outgoingHandoff{header: header, handoff: h}
	h.sendID = header.ID
	rm.mu.Lock()
	if rm.outgoingHandoffs == nil {
		rm.outgoingHandoffs = make(map[string]*outgoingHandoff)
	}
	var retired []*outgoingHandoff
	for id, old := range rm.outgoingHandoffs {
		previous := old.handoff
		if old.header.Expires <= time.Now().UnixMilli() || previous.from == h.from && previous.link.Source == h.link.Source && previous.outbound.Node == b.Node && previous.outbound.Project == b.Project {
			delete(rm.outgoingHandoffs, id)
			if !old.accepted {
				retired = append(retired, old)
			}
		}
	}
	if len(rm.outgoingHandoffs) >= remoteHandoffLimit {
		rm.mu.Unlock()
		return denied, state
	}
	rm.outgoingHandoffs[header.ID] = out
	rm.mu.Unlock()
	for _, old := range retired {
		rm.abortRemoteHandoff(old)
	}
	committed := false
	defer func() {
		if !committed && !(keepUnknown && state == handoffUnknown) {
			rm.mu.Lock()
			delete(rm.outgoingHandoffs, header.ID)
			rm.mu.Unlock()
			rm.abortRemoteHandoff(out)
		}
	}()
	req := relayHandoffWire{remoteHandoffHeader: header}
	if err := rm.peers.Call(ctx, b.Node, "handoff_begin", req, nil); err != nil {
		return remoteHandoffError(h.from, err), state
	}
	for offset := 0; offset < header.Bytes; offset += remoteHandoffChunk {
		if !rm.outgoingHandoffCurrent(out) || !rm.remoteHandoffAllowed(h.from, b.Source, b) {
			return denied, state
		}
		req.Offset = offset
		req.Data = []byte(h.history.Text[offset:min(offset+remoteHandoffChunk, header.Bytes)])
		if err := rm.peers.Call(ctx, b.Node, "handoff_chunk", req, nil); err != nil {
			return remoteHandoffError(h.from, err), state
		}
	}
	if !rm.outgoingHandoffCurrent(out) || !rm.remoteHandoffAllowed(h.from, b.Source, b) {
		return denied, state
	}
	req.Offset, req.Data = 0, nil
	var reply remoteHandoffReply
	// A lost commit reply can hide an already visible invitation. Retain the
	// batch's transfer identity so status reconciliation cannot create a duplicate.
	state = handoffUnknown
	if err := rm.peers.Call(ctx, b.Node, "handoff_commit", req, &reply); err != nil {
		return remoteHandoffError(h.from, err), state
	}
	if reply.State != "ready" || reply.Code == "" {
		return denied, state
	}
	committed = true
	rm.mu.Lock()
	out.ready = true
	rm.mu.Unlock()
	return h.from.i18n.Tf(MsgHandoffSent, b.Project+"@"+rm.peerDisplayName(b.Node)), handoffSent
}

func (rm *RelayManager) abortRemoteHandoff(out *outgoingHandoff) {
	ctx, cancel := context.WithTimeout(rm.taskCtx, 2*time.Second)
	defer cancel()
	_ = rm.peers.Call(ctx, out.handoff.outbound.Node, "handoff_abort", relayHandoffWire{remoteHandoffHeader: out.header}, nil)
}

func (rm *RelayManager) outgoingHandoffCurrent(out *outgoingHandoff) bool {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.outgoingHandoffs[out.header.ID] == out && rm.liveEnabledLocked()
}

func (rm *RelayManager) handlePeerHandoff(ctx context.Context, c *relaypeer.Connection, op string, data json.RawMessage) (any, error) {
	var req relayHandoffWire
	if json.Unmarshal(data, &req) != nil || !handoffWireID(req.ID) || c == nil {
		return nil, errors.New("handoff: invalid request")
	}
	if op == "handoff_check" || op == "handoff_result" {
		return rm.handleSourceHandoff(ctx, c, op, req)
	}
	peer, ok := rm.peers.Peer(c.Node)
	if !ok || peer.Generation != req.PairGeneration || req.ReceiverGeneration != rm.tasks.Generation || !relaypeer.ValidAlias(req.Source) || !relaypeer.ValidAlias(req.Target) {
		return nil, errors.New("handoff: peer or project changed")
	}
	project := rm.localProject(req.Target)
	key := c.Node + "\n" + req.ID
	var reply remoteHandoffReply
	var invite *sessionHandoff
	err := rm.peers.GuardBindingOperation(c, req.Source, req.Target, "submit", req.BindingID, func() error {
		rm.mu.Lock()
		defer rm.mu.Unlock()
		t := rm.handoffTransfers[key]
		if op == "handoff_abort" {
			if t != nil && t.header == req.remoteHandoffHeader && t.state != "accepted" {
				rm.cancelIncomingHandoffLocked(t)
			}
			return nil
		}
		if t != nil && t.header != req.remoteHandoffHeader {
			return errors.New("handoff: conflicting offer")
		}
		e := rm.engines[project]
		inbox, registered := rm.live.Inboxes[project]
		if !registered || e == nil || !rm.liveEnabledLocked() || !e.allowsHandoff(inbox.UserID) || rm.live.InboxGenerations[project] != req.Inbox {
			return errors.New("handoff: receiver or inbox changed")
		}
		if time.Now().UnixMilli() >= req.Expires {
			return errors.New("handoff: expired offer")
		}
		switch op {
		case "handoff_begin":
			if t == nil {
				decoded, hashErr := hex.DecodeString(req.SHA256)
				if req.Bytes < 1 || req.Bytes > remoteHandoffMaxBytes || hashErr != nil || len(decoded) != sha256.Size || req.Expires > time.Now().Add(handoffTTL+5*time.Second).UnixMilli() {
					return errors.New("handoff: invalid snapshot limits")
				}
				if len(rm.handoffTransfers) >= remoteHandoffLimit {
					return errors.New("handoff: invitation capacity reached")
				}
				if rm.handoffTransfers == nil {
					rm.handoffTransfers = make(map[string]*remoteHandoffTransfer)
				}
				t = &remoteHandoffTransfer{header: req.remoteHandoffHeader, node: c.Node, state: "receiving"}
				rm.handoffTransfers[key] = t
			}
		case "handoff_chunk":
			if t == nil || t.state != "receiving" || len(req.Data) == 0 || len(req.Data) > remoteHandoffChunk || req.Offset < 0 || req.Offset > len(t.data) || req.Offset+len(req.Data) > req.Bytes {
				return errors.New("handoff: invalid chunk")
			}
			if req.Offset < len(t.data) {
				if req.Offset+len(req.Data) > len(t.data) || !bytes.Equal(t.data[req.Offset:req.Offset+len(req.Data)], req.Data) {
					return errors.New("handoff: conflicting chunk")
				}
			} else {
				t.data = append(t.data, req.Data...)
			}
		case "handoff_commit":
			if t == nil {
				return errors.New("handoff: unknown offer")
			}
			switch t.state {
			case "receiving":
				sum := sha256.Sum256(t.data)
				if len(t.data) != req.Bytes || hex.EncodeToString(sum[:]) != req.SHA256 || !utf8.Valid(t.data) {
					return errors.New("handoff: incomplete or corrupt snapshot")
				}
				t.code, t.state = rand.Text(), "delivering"
				t.invite = &sessionHandoff{to: e, link: relayLiveLink{Target: inbox}, remote: t,
					history: SessionRecoveryContext{Text: string(t.data), ChatOnly: req.ChatOnly, Truncated: req.Truncated}, expires: time.UnixMilli(req.Expires)}
				t.data = nil
				if rm.handoffs == nil {
					rm.handoffs = make(map[string]*sessionHandoff)
				}
				rm.handoffs[t.code] = t.invite
				invite = t.invite
			case "delivering":
				return errors.New("handoff: invitation delivery pending")
			}
		case "handoff_status":
			if t == nil {
				return errors.New("handoff: unknown offer")
			}
		default:
			return errors.New("handoff: unsupported operation")
		}
		if t.state == "cancelled" || t.state == "claimed" {
			return errors.New("handoff: offer no longer available")
		}
		reply = remoteHandoffReply{State: t.state}
		if t.state == "ready" {
			reply.Code = t.code
		}
		return nil
	})
	if err != nil || invite == nil {
		return reply, err
	}
	// Platform I/O never holds the peer service lock or the relay state lock.
	label := req.Source + "@" + rm.peerDisplayName(c.Node)
	sendErr := invite.to.sendRemoteHandoffInvite(ctx, invite.link.Target, label, invite.remote.code)
	current := rm.peers.Current(c) && rm.peers.CheckBindingOperation(c.Node, req.Source, req.Target, "submit", req.BindingID) == nil
	rm.mu.Lock()
	defer rm.mu.Unlock()
	t := invite.remote
	if sendErr != nil || ctx.Err() != nil || !current || t.state != "delivering" || !invite.allowedLocked(rm) {
		rm.cancelIncomingHandoffLocked(t)
		return nil, errors.New("handoff: invitation delivery failed or authority changed")
	}
	t.state = "ready"
	return remoteHandoffReply{State: "ready", Code: t.code}, nil
}

func (rm *RelayManager) cancelIncomingHandoffLocked(t *remoteHandoffTransfer) {
	if t.state == "accepted" || t.state == "claimed" {
		return
	}
	t.state, t.data = "cancelled", nil
	if rm.handoffs[t.code] == t.invite {
		delete(rm.handoffs, t.code)
	}
}

func (e *Engine) sendRemoteHandoffInvite(ctx context.Context, inbox relayInbox, label, code string) error {
	p := e.platformForName(inbox.Platform)
	rc, ok := p.(ReplyContextReconstructor)
	if !ok {
		return errors.New("handoff: receiver route unavailable")
	}
	e.platformLifecycleMu.Lock()
	ready := e.platformReady[p] && !e.stopping
	e.platformLifecycleMu.Unlock()
	if !ready {
		return errors.New("handoff: receiver offline")
	}
	replyCtx, err := rc.ReconstructReplyCtx(inbox.SessionKey)
	if err != nil {
		return err
	}
	if sender, ok := p.(CardSender); ok {
		if err := e.waitOutgoing(p); err != nil {
			return err
		}
		return sender.SendCard(ctx, replyCtx, e.renderCardForPlatform(p, e.handoffInviteCard(label, code)))
	}
	return e.sendWithError(p, replyCtx, e.i18n.Tf(MsgHandoffInvite, label, code))
}

func (rm *RelayManager) handleSourceHandoff(ctx context.Context, c *relaypeer.Connection, op string, req relayHandoffWire) (any, error) {
	if !rm.peers.Current(c) {
		return nil, errors.New("handoff: stale source check")
	}
	rm.mu.RLock()
	out := rm.outgoingHandoffs[req.ID]
	accepted := out != nil && out.accepted
	rm.mu.RUnlock()
	if out == nil || out.header != req.remoteHandoffHeader || out.handoff.outbound.Node != c.Node {
		return nil, errors.New("handoff: unknown source offer")
	}
	peer, ok := rm.peers.Peer(c.Node)
	if !ok || peer.Paused || peer.Generation != out.handoff.outbound.PeerGeneration {
		return nil, errors.New("handoff: pairing changed")
	}
	if op == "handoff_result" {
		if req.State != "accepted" {
			return nil, errors.New("handoff: invalid receipt")
		}
		rm.recordRemoteHandoffAccepted(out)
		return remoteHandoffReply{State: "accepted"}, nil
	}
	h := out.handoff
	valid := !accepted && ctx.Err() == nil && time.Now().Before(h.expires) && rm.remoteHandoffAllowed(h.from, h.link.Source, *h.outbound) &&
		findRecordedSession(h.store, h.link.Source.SessionKey, h.ref) == h.source
	if !valid {
		return nil, errors.New("handoff: source authorization changed")
	}
	return remoteHandoffReply{State: "valid"}, nil
}

func (rm *RelayManager) recordRemoteHandoffAccepted(out *outgoingHandoff) {
	rm.mu.Lock()
	if rm.outgoingHandoffs[out.header.ID] != out || out.accepted {
		rm.mu.Unlock()
		return
	}
	out.accepted = true
	rm.mu.Unlock()
	h := out.handoff
	p := h.from.platformForName(h.link.Source.Platform)
	if rc, ok := p.(ReplyContextReconstructor); ok {
		if replyCtx, err := rc.ReconstructReplyCtx(h.link.Source.SessionKey); err == nil {
			label := h.outbound.Project + "@" + rm.peerDisplayName(h.outbound.Node)
			if err := h.from.sendWithError(p, replyCtx, h.from.i18n.Tf(MsgHandoffAccepted, label)); err != nil {
				slog.Warn("handoff: source receipt notification failed", "error", err)
			}
		}
	}
}

func (e *Engine) acceptRemoteHandoff(actor relayInbox, code string, agent Agent, sm *SessionManager, key string, h *sessionHandoff) string {
	rm := e.relayManager
	denied := e.i18n.T(MsgHandoffUnavailable)
	t := h.remote
	peer, ok := rm.peers.Peer(t.node)
	if !ok || peer.Paused || peer.Generation != t.header.PairGeneration || t.header.ReceiverGeneration != rm.tasks.Generation || rm.peers.CheckBindingOperation(t.node, t.header.Source, t.header.Target, "submit", t.header.BindingID) != nil {
		return denied
	}
	ctx, cancel := rm.taskContext(e.ctx, 5*time.Second)
	defer cancel()
	var check remoteHandoffReply
	req := relayHandoffWire{remoteHandoffHeader: t.header}
	if err := rm.peers.Call(ctx, t.node, "handoff_check", req, &check); err != nil {
		return remoteHandoffError(e, err)
	}
	if check.State != "valid" {
		return denied
	}
	if starter, ok := agent.(RecoverySessionStarter); ok && starter.ValidateRecoverySession() != nil {
		return denied
	}
	active := sm.GetOrCreateActive(actor.SessionKey)
	gen, ok := active.TryLock()
	if !ok {
		return e.i18n.T(MsgPreviousProcessing)
	}
	defer active.UnlockWithoutUpdate(gen)
	id, selection := active.GetAgentSessionID(), active.GetExplicitActivatedAt()
	e.interactiveMu.Lock()
	previous := e.interactiveStates[key]
	e.interactiveMu.Unlock()
	// Recheck after the remote round trip and claim once. No peer RPC runs under mu.
	peer, ok = rm.peers.Peer(t.node)
	if !ok || peer.Paused || peer.Generation != t.header.PairGeneration || t.header.ReceiverGeneration != rm.tasks.Generation || rm.peers.CheckBindingOperation(t.node, t.header.Source, t.header.Target, "submit", t.header.BindingID) != nil {
		return denied
	}
	rm.mu.Lock()
	if rm.handoffs[code] != h || t.state != "ready" || !time.Now().Before(h.expires) || !h.allowedLocked(rm) {
		rm.mu.Unlock()
		return denied
	}
	delete(rm.handoffs, code)
	t.state = "claimed"
	rm.mu.Unlock()
	label := t.header.Source + "@" + rm.peerDisplayName(t.node)
	target := recoveryTarget{ID: "handoff:" + t.node + ":" + t.header.ID, Name: e.i18n.Tf(MsgHandoffName, label), recipient: actor.UserID}
	replacement := sm.newRecoverySession(actor.SessionKey, active, id, target, h.history, selection)
	if replacement == nil {
		return denied
	}
	replacement.mu.Lock()
	replacementGen := replacement.lockGen
	replacement.mu.Unlock()
	defer replacement.UnlockWithoutUpdate(replacementGen)
	e.cancelAutoRetry(actor.SessionKey)
	if previous != nil {
		e.cleanupInteractiveState(key, previous)
	}
	rm.mu.Lock()
	t.state = "accepted"
	rm.mu.Unlock()
	req.State = "accepted"
	_ = rm.peers.Call(ctx, t.node, "handoff_result", req, nil)
	notice := e.i18n.Tf(MsgRecoveryReady, target.Name)
	if h.history.ChatOnly {
		notice += "\n" + e.i18n.T(MsgRecoveryChatOnly)
	}
	if h.history.Truncated {
		notice += "\n" + e.i18n.T(MsgRecoveryTruncated)
	}
	return notice
}

// The worker owns cancellation/reconciliation. Close cancels taskCtx and waits
// for this worker before closing peer connections or the journal.
func (rm *RelayManager) pollHandoffs() {
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers == nil {
		return
	}
	rm.mu.RLock()
	var incoming []*remoteHandoffTransfer
	for _, t := range rm.handoffTransfers {
		incoming = append(incoming, t)
	}
	var outgoing []*outgoingHandoff
	for _, out := range rm.outgoingHandoffs {
		outgoing = append(outgoing, out)
	}
	rm.mu.RUnlock()
	for _, t := range incoming {
		peer, ok := rm.peers.Peer(t.node)
		authorized := ok && !peer.Paused && peer.Generation == t.header.PairGeneration && t.header.ReceiverGeneration == rm.tasks.Generation &&
			rm.peers.CheckBindingOperation(t.node, t.header.Source, t.header.Target, "submit", t.header.BindingID) == nil
		rm.mu.Lock()
		if t.header.Expires <= time.Now().UnixMilli() {
			rm.cancelIncomingHandoffLocked(t)
			delete(rm.handoffTransfers, t.node+"\n"+t.header.ID)
		} else if !authorized || t.invite != nil && !t.invite.allowedLocked(rm) {
			rm.cancelIncomingHandoffLocked(t)
		}
		rm.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(rm.taskCtx, 2*time.Second)
	defer cancel()
	checked := 0
	for _, out := range outgoing {
		h := out.handoff
		valid := time.Now().Before(h.expires) && rm.remoteHandoffAllowed(h.from, h.link.Source, *h.outbound)
		rm.mu.Lock()
		accepted := out.accepted
		if !valid {
			delete(rm.outgoingHandoffs, out.header.ID)
		}
		rm.mu.Unlock()
		if !valid {
			if !accepted && ctx.Err() == nil {
				_ = peers.Call(ctx, h.outbound.Node, "handoff_abort", relayHandoffWire{remoteHandoffHeader: out.header}, nil)
			}
			continue
		}
		if accepted || checked >= 8 || ctx.Err() != nil {
			continue
		}
		checked++
		var reply remoteHandoffReply
		if rm.peers.Call(ctx, h.outbound.Node, "handoff_status", relayHandoffWire{remoteHandoffHeader: out.header}, &reply) == nil {
			if reply.State == "accepted" {
				rm.recordRemoteHandoffAccepted(out)
			} else if reply.State == "ready" {
				rm.mu.Lock()
				if rm.outgoingHandoffs[out.header.ID] == out {
					out.ready = true
				}
				rm.mu.Unlock()
			}
		}
	}
}
