package core

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

const relaySetupVersion = "relay-guide-1"

type relaySetupOperation struct {
	Next                                                           string
	ID, State, Run, SessionID, AgentSessionID, Workspace, Snapshot string
	Owner                                                          relaypeer.Owner
	Created, Updated                                               time.Time
	Prompt, PromptHash, Expected, ResponseHash, Problem            string
}

type relaySetupDelivery struct {
	rm   *RelayManager
	op   relaySetupOperation
	once sync.Once
}

func (d *relaySetupDelivery) valid(session *Session, sessions *SessionManager) bool {
	return session.ID == d.op.SessionID && sessions.ActiveSessionID(d.op.Owner.Session) == session.ID &&
		session.GetAgentSessionID() == d.op.AgentSessionID && d.rm.setupSnapshot(d.op.Owner) == d.op.Snapshot &&
		d.rm.authorizeManagementRoute(d.op.Owner) == nil
}

func (d *relaySetupDelivery) finish(session *Session, response string, terminal bool) {
	d.once.Do(func() {
		state, problem := "unknown", "interrupted"
		if terminal {
			state, problem = "failed", "ack_missing"
			if session.ID == d.op.SessionID && session.GetAgentSessionID() == d.op.AgentSessionID && d.rm.setupSnapshot(d.op.Owner) == d.op.Snapshot && d.rm.authorizeManagementRoute(d.op.Owner) == nil && strings.TrimSpace(response) == d.op.Expected {
				state, problem = "confirmed", ""
			}
		}
		if err := d.rm.updateManagement(func(s *relayManagementState) error {
			op, ok := s.Setups[d.op.ID]
			if ok && op.State == "submitted" && op.Run == d.op.Run {
				op.State, op.Problem, op.ResponseHash, op.Updated = state, problem, bindingValueSnapshot(response), time.Now()
				s.Setups[op.ID] = op
			}
			return nil
		}); err != nil {
			slog.Warn("relay: cannot persist instruction result", "request", d.op.ID)
		}
	})
}

func (rm *RelayManager) setupSnapshot(owner relaypeer.Owner) string {
	bindings := rm.selectionBindings(owner)
	var peers []relaypeer.Peer
	if rm.peers != nil {
		for _, binding := range bindings {
			if binding.Remote != nil {
				if peer, ok := rm.peers.Peer(binding.Remote.Node); ok {
					peers = append(peers, peer)
				}
			}
		}
	}
	return bindingValueSnapshot(struct {
		Version  string
		Bindings []relayBindingRemoval
		Peers    []relaypeer.Peer
	}{relaySetupVersion, bindings, peers})
}

func (rm *RelayManager) setupContext(owner relaypeer.Owner) (*Engine, Agent, *SessionManager, *Session, Platform, any, string, string, error) {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return nil, nil, nil, nil, nil, nil, "", "", err
	}
	rm.mu.RLock()
	e := rm.engines[owner.Project]
	rm.mu.RUnlock()
	if e == nil || e.relayCommandDisabled("relay", owner.User) {
		return nil, nil, nil, nil, nil, nil, "", "", errors.New("relay: setup is not authorized")
	}
	p := e.platformForName(owner.Platform)
	route, ok := p.(ReplyContextReconstructor)
	if !ok {
		return nil, nil, nil, nil, nil, nil, "", "", errors.New("relay: setup route unavailable")
	}
	rc, err := route.ReconstructReplyCtx(owner.Session)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, "", "", err
	}
	msg := &Message{Platform: owner.Platform, SessionKey: owner.Session, UserID: owner.User, ReplyCtx: rc}
	agent, sessions, key, workspace, err := e.commandContextWithWorkspace(p, msg)
	if forced := e.sendWorkDirForSession(owner.Session); forced != "" && err == nil {
		agent, sessions, err = e.getOrCreateWorkspaceAgent(forced)
		workspace, key = forced, forced+":"+owner.Session
	}
	if err != nil || sessions == nil {
		return nil, nil, nil, nil, nil, nil, "", "", errors.New("relay: current workspace unavailable")
	}
	session := sessions.FindByID(sessions.ActiveSessionID(owner.Session))
	if session == nil || session.GetAgentSessionID() == "" || session.GetAgentSessionID() == ContinueSession {
		return nil, nil, nil, nil, nil, nil, "", "", errors.New("relay: no saved agent conversation; send a normal message first")
	}
	if wd, ok := agent.(WorkDirSwitcher); ok && workspace == "" {
		workspace = wd.GetWorkDir()
	}
	return e, agent, sessions, session, p, rc, key, workspace, nil
}

func (rm *RelayManager) prepareRelaySetup(owner relaypeer.Owner) (relaySetupOperation, error) {
	_, _, _, session, _, _, _, workspace, err := rm.setupContext(owner)
	if err != nil {
		return relaySetupOperation{}, err
	}
	op := relaySetupOperation{ID: relaytask.NewID(), State: "draft", Owner: owner, SessionID: session.ID, AgentSessionID: session.GetAgentSessionID(), Workspace: workspace, Snapshot: rm.setupSnapshot(owner), Created: time.Now(), Updated: time.Now()}
	err = rm.updateManagement(func(s *relayManagementState) error {
		for id, old := range s.Setups {
			if old.Owner == owner && old.SessionID == op.SessionID && old.AgentSessionID == op.AgentSessionID && old.Workspace == op.Workspace && old.Snapshot == op.Snapshot && time.Since(old.Created) < 30*time.Minute {
				op = old
				return nil
			}
			if time.Since(old.Updated) > 7*24*time.Hour && old.State != "submitted" {
				delete(s.Setups, id)
			}
		}
		if len(s.Setups) >= 256 {
			return errors.New("relay: instruction history limit reached")
		}
		s.Setups[op.ID] = op
		return nil
	})
	return op, err
}

func (e *Engine) relaySetupAction(ctx context.Context, owner relaypeer.Owner, action string, args []string) (*Card, error) {
	rm := e.relayManager
	var op relaySetupOperation
	var err error
	if len(args) == 0 {
		op, err = rm.prepareRelaySetup(owner)
	} else {
		var state relayManagementState
		state, err = rm.managementSnapshot()
		op = state.Setups[args[0]]
		if err == nil && (op.ID == "" || op.Owner != owner) {
			err = errors.New("relay: instruction request unavailable")
		}
	}
	if err != nil {
		return nil, err
	}
	if action == "setup-new" {
		_, _, _, session, _, _, _, workspace, err := rm.setupContext(owner)
		if err != nil {
			return nil, err
		}
		fresh := relaySetupOperation{ID: relaytask.NewID(), State: "draft", Owner: owner, SessionID: session.ID, AgentSessionID: session.GetAgentSessionID(), Workspace: workspace, Snapshot: rm.setupSnapshot(owner), Created: time.Now(), Updated: time.Now()}
		err = rm.updateManagement(func(s *relayManagementState) error {
			parent := s.Setups[op.ID]
			if parent.Owner != owner || parent.State == "queued" || parent.State == "submitted" {
				return errors.New("relay: current instruction must finish before creating another")
			}
			if parent.Next != "" {
				op = s.Setups[parent.Next]
				return nil
			}
			if len(s.Setups) >= 256 {
				return errors.New("relay: instruction history limit reached")
			}
			parent.Next = fresh.ID
			s.Setups[parent.ID] = parent
			s.Setups[fresh.ID] = fresh
			op = fresh
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if action == "setup-inject" || action == "setup-cancel" {
		err = rm.updateManagement(func(s *relayManagementState) error {
			op = s.Setups[op.ID]
			if op.Owner != owner {
				return errors.New("relay: instruction owner changed")
			}
			if action == "setup-cancel" {
				if op.State == "draft" || op.State == "queued" {
					op.State = "cancelled"
				}
			} else if op.State == "draft" {
				if time.Since(op.Created) > 30*time.Minute {
					return errors.New("relay: instruction card expired; reopen /relay")
				}
				queued := 0
				for _, other := range s.Setups {
					if other.State == "queued" || other.State == "submitted" {
						queued++
						if other.Owner == owner {
							return errors.New("relay: this chat already has a pending instruction request")
						}
					}
				}
				if queued >= 32 {
					return errors.New("relay: instruction queue is full")
				}
				op.State = "queued"
			}
			op.Updated = time.Now()
			s.Setups[op.ID] = op
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	cb := NewCard().Title(e.i18n.T("relay_setup_title"), "blue").Note(e.i18n.T("relay_setup_help")).Markdown(e.i18n.T(MsgKey("relay_setup_" + op.State)))
	if op.Problem != "" {
		cb.Note(e.i18n.T(MsgKey("relay_setup_problem_" + op.Problem)))
	}
	if action == "setup-view" {
		if rm.setupSnapshot(owner) != op.Snapshot {
			return nil, errors.New("relay: bindings changed; reopen /relay for current instructions")
		}
		if op.Prompt == "" {
			op.Prompt, _, err = rm.buildRelaySetupGuide(ctx, op)
			if err != nil {
				return nil, err
			}
		}
		cb.Markdown(op.Prompt)
	}
	if op.State == "queued" || op.State == "draft" {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_cancel"), "cmd:/relay manage setup-cancel "+op.ID))
	}
	if op.State == "draft" {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_setup_inject"), "cmd:/relay manage setup-inject "+op.ID))
	}
	if op.State != "draft" && op.State != "queued" && op.State != "submitted" {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_setup_new"), "cmd:/relay manage setup-new "+op.ID))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/relay manage setup-status "+op.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_setup_view"), "cmd:/relay manage setup-view "+op.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("relay_home"), "cmd:/relay manage home")).Build(), nil
}

func (rm *RelayManager) failRelaySetup(id, problem string) {
	_ = rm.updateManagement(func(s *relayManagementState) error {
		op, ok := s.Setups[id]
		if ok && op.State == "queued" {
			op.State, op.Problem, op.Updated = "failed", problem, time.Now()
			s.Setups[id] = op
		}
		return nil
	})
}

func (rm *RelayManager) pollRelaySetups() {
	if !rm.setupMu.TryLock() {
		return
	}
	defer rm.setupMu.Unlock()
	if rm.setupRun == "" {
		rm.setupRun = relaytask.NewID()
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return
	}
	var ids []string
	for id, op := range state.Setups {
		if op.State == "submitted" && op.Run != rm.setupRun {
			_ = rm.updateManagement(func(s *relayManagementState) error {
				current := s.Setups[id]
				if current.State == "submitted" && current.Run != rm.setupRun {
					current.State, current.Problem, current.Updated = "unknown", "restart", time.Now()
					s.Setups[id] = current
				}
				return nil
			})
		}
		if op.State == "queued" {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return state.Setups[ids[i]].Created.Before(state.Setups[ids[j]].Created) })
	for range min(4, len(ids)) {
		id := ids[rm.setupCursor%len(ids)]
		rm.setupCursor++
		rm.dispatchRelaySetup(state.Setups[id])
	}
}

func (rm *RelayManager) dispatchRelaySetup(op relaySetupOperation) {
	if time.Since(op.Created) > 30*time.Minute {
		rm.failRelaySetup(op.ID, "expired")
		return
	}
	e, agent, sessions, session, p, rc, key, workspace, err := rm.setupContext(op.Owner)
	if err != nil {
		rm.failRelaySetup(op.ID, "authority")
		return
	}
	if session.ID != op.SessionID || session.GetAgentSessionID() != op.AgentSessionID || workspace != op.Workspace || rm.setupSnapshot(op.Owner) != op.Snapshot {
		rm.failRelaySetup(op.ID, "changed")
		return
	}
	if session.Busy() || e.relayActivity.isReserved() {
		return
	}
	e.closingMu.Lock()
	closing := len(e.closingSessions) > 0 || len(e.unsafeResume) > 0
	e.closingMu.Unlock()
	if closing {
		return
	}
	e.platformLifecycleMu.Lock()
	ready := e.platformReady[p] && !e.stopping
	e.platformLifecycleMu.Unlock()
	if !ready {
		return
	}
	ctx, cancel := context.WithTimeout(rm.taskCtx, 5*time.Second)
	op.Prompt, op.Expected, err = rm.buildRelaySetupGuide(ctx, op)
	cancel()
	if err != nil {
		rm.failRelaySetup(op.ID, "guide")
		return
	}
	lockGen, locked := session.TryLock()
	if !locked {
		return
	}
	delivery := &relaySetupDelivery{rm: rm, op: op}
	if !delivery.valid(session, sessions) {
		session.Unlock(lockGen)
		rm.failRelaySetup(op.ID, "changed")
		return
	}
	op.Run, op.State, op.PromptHash, op.Updated = rm.setupRun, "submitted", bindingValueSnapshot(op.Prompt), time.Now()
	err = rm.updateManagement(func(s *relayManagementState) error {
		current, ok := s.Setups[op.ID]
		if !ok || current.State != "queued" {
			return errors.New("relay: instruction no longer queued")
		}
		s.Setups[op.ID] = op
		return nil
	})
	if err != nil {
		session.Unlock(lockGen)
		return
	}
	delivery.op = op
	// There is no inbound platform message to recall or attach files to.
	msg := &Message{SessionKey: op.Owner.Session, Platform: op.Owner.Platform, UserID: op.Owner.User, Content: op.Prompt, ReplyCtx: rc, relaySetup: delivery}
	e.ensureInteractiveStateForQueueing(key, p, rc)
	go e.processInteractiveMessageWith(p, msg, session, agent, sessions, key, workspace, op.Owner.Session, lockGen)
}
