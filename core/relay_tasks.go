package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

// relayTurn is never reused, including across retries, cancellations and queued
// human messages. No completion callback is read from mutable session state.
type relayTurn struct {
	question       chan struct{}
	mu             sync.Mutex
	id             string
	request        relaytask.Request
	boundary       string
	reviewing      atomic.Bool
	asyncReviewIDs map[string]bool
	partial        string
	rm             *RelayManager
	done           chan relayOutcome
	closed         bool
	stopping       bool
	engine         *Engine
	key            string
	workspace      string
	session        *Session
	lockGen        uint64
	authorize      func() error
}

func (rm *RelayManager) ensureTasks() error {
	rm.tasksMu.Lock()
	defer rm.tasksMu.Unlock()
	if rm.tasks != nil {
		return nil
	}
	if rm.tasksErr != nil {
		return rm.tasksErr
	}
	dir := ""
	if rm.livePath != "" {
		dir = filepath.Dir(rm.livePath)
	}
	rm.tasks, rm.tasksErr = relaytask.Open(dir)
	if rm.tasksErr != nil {
		return rm.tasksErr
	}
	rm.turns = make(map[string]*relayTurn)
	rm.taskWake = make(chan struct{}, 1)
	rm.taskStop = make(chan struct{})
	rm.taskStopped = make(chan struct{})
	rm.taskCtx, rm.taskCancel = context.WithCancel(context.Background())
	go rm.taskDeliveryLoop()
	return nil
}

// Close stops only this manager's local workers and journal, never a daemon or
// an agent. The owner must stop its engines before closing the manager.
func (rm *RelayManager) Close() error {
	rm.mu.RLock()
	creation := rm.creation
	rm.mu.RUnlock()
	if creation != nil {
		creation.cancel()
		<-creation.stopped
	}
	rm.tasksMu.Lock()
	if rm.tasks == nil {
		rm.tasksMu.Unlock()
		return nil
	}
	if !rm.tasksClosed {
		close(rm.taskStop)
		rm.taskCancel()
		rm.tasksClosed = true
	}
	stopped := rm.taskStopped
	rm.tasksMu.Unlock()
	<-stopped
	rm.handoffWorkers.Wait()
	rm.reviews.close()
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers != nil {
		_ = peers.Close()
	}
	return rm.tasks.Close()
}

// Bulk transfers have a budget independent of short control RPCs. Manager
// shutdown cancels both immediately, even if their owning engine is still up.
func (rm *RelayManager) taskContext(parent context.Context, budget time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(parent, budget)
	stop := context.AfterFunc(rm.taskCtx, cancel)
	return ctx, func() { stop(); cancel() }
}

func (rm *RelayManager) wakeTasks() {
	select {
	case rm.taskWake <- struct{}{}:
	default:
	}
}

func (t *relayTurn) dispatch() error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.stopping || t.session != nil && !t.session.ownsTurn(t.lockGen) {
		return context.Canceled
	}
	if t.authorize != nil {
		if err := t.authorize(); err != nil {
			return err
		}
	}
	return t.rm.tasks.Dispatch(t.id)
}

// Keep evidence until retries settle. A successful attempt uses its own result.
func (t *relayTurn) rememberFailure(parts []string) {
	if t == nil {
		return
	}
	text := strings.Join(parts, "")
	if stripped, ok := stripTrailingSilent(text); ok {
		text = stripped
	}
	if strings.TrimSpace(text) == "" || isSilentReply(text) {
		return
	}
	t.mu.Lock()
	t.partial = text
	t.mu.Unlock()
}

func (t *relayTurn) finish(text string, err error, silent bool) error {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	state, problem := "completed", ""
	if err != nil {
		state = "interrupted"
		problem = err.Error()
		if text == "" && !t.stopping && !errors.Is(err, context.Canceled) {
			text = t.partial
		}
	}
	if t.stopping || t.session != nil && !t.session.ownsTurn(t.lockGen) {
		state = "interrupted"
		err = context.Canceled
		problem = "stop requested; execution outcome not confirmed"
	}
	if silent {
		text = ""
	}
	saveErr := t.rm.tasks.Finish(t.id, state, text, problem, silent)
	if saveErr != nil {
		err = fmt.Errorf("relay: result persistence failed; execution will not be repeated: %w", saveErr)
		text = ""
		slog.Error("relay: result persistence failed; new tasks disabled", "task", t.id, "error", saveErr)
	}
	t.closed = true
	t.rm.tasksMu.Lock()
	delete(t.rm.turns, t.id)
	t.rm.tasksMu.Unlock()
	t.done <- relayOutcome{text, err}
	t.rm.wakeTasks()
	return saveErr
}

func (t *relayTurn) requestStop() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	if err := t.rm.tasks.Update(t.id, func(task *relaytask.Task) error {
		if !task.Terminal() {
			task.StopRequested = true
			task.State = "stop_requested"
		}
		return nil
	}); err != nil {
		return false
	}
	t.stopping = true
	return true
}

func (t *relayTurn) active() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.closed && !t.stopping && (t.session == nil || t.session.ownsTurn(t.lockGen))
}

func relayStateText(i18n *I18n, state string) string {
	key := MsgKey("relay_state_" + state)
	if _, exists := messages[key]; exists {
		return i18n.T(key)
	}
	return state
}

func taskRoute(inbox relayInbox) relaytask.Route {
	return relaytask.Route{Platform: inbox.Platform, Session: inbox.SessionKey, User: inbox.UserID}
}

func (rm *RelayManager) taskResponse(task *relaytask.Task) *RelayResponse {
	if rm.taskOperationAllowed(task, "query") != nil {
		return &RelayResponse{TaskID: task.ID, State: task.State, Response: "Result access is blocked for this project binding."}
	}
	return &RelayResponse{Response: relayResultText(task), TaskID: task.ID, State: task.State,
		ExecutionWorkDir: task.ExecutionWorkDir, ExecutionBoundary: task.ExecutionBoundary,
		SourceReceived: task.SourceReceived, ChatDelivered: task.SourceChat == "delivered",
		ModelRead: task.ModelRead, ToolReturned: task.ToolReturned}
}

// Queries check the original source route and its current authority; removing a
// binding does not erase accepted tasks or allow a different chat to read them.
func (rm *RelayManager) ownedTask(from, session, id string) (*relaytask.Task, error) {
	if err := rm.ensureTasks(); err != nil {
		return nil, err
	}
	t, err := rm.tasks.Get(id)
	if err != nil {
		return nil, err
	}
	rm.mu.RLock()
	e := rm.engines[from]
	rm.mu.RUnlock()
	localSource := t.SourceRoute.Project
	if localSource == "" {
		localSource = t.SourceProject
	}
	if localSource != from || t.SourceRoute.Session != session || e == nil ||
		!e.isAdmin(t.SourceRoute.User) || e.relayCommandDisabled("bind", t.SourceRoute.User) {
		return nil, errors.New("relay: task not authorized for this source")
	}
	return t, nil
}

func (rm *RelayManager) QueryTask(from, session, id string) (*relaytask.Task, error) {
	t, err := rm.ownedTask(from, session, id)
	if err == nil {
		err = rm.taskOperationAllowed(t, "query")
	}
	return t, err
}

func (rm *RelayManager) StopTask(from, session, id string) (*relaytask.Task, error) {
	t, err := rm.ownedTask(from, session, id)
	if err == nil {
		err = rm.taskOperationAllowed(t, "stop")
	}
	if err == nil && t.TargetNode != rm.tasks.Node && !t.Terminal() {
		if err := rm.ensurePeers(); err != nil {
			return nil, err
		}
		var result relayWireResult
		if err := rm.tasks.Update(id, func(task *relaytask.Task) error {
			if !task.Terminal() {
				task.StopRequested = true
				task.State = "stop_requested"
			}
			return nil
		}); err != nil {
			return t, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := rm.peers.Call(ctx, t.TargetNode, "stop", relayWireRequest{Source: t.SourceProject, Target: t.TargetProject, ID: id}, &result); err != nil {
			return rm.tasks.Get(id)
		}
		if err := rm.receiveRemoteResult(result); err != nil {
			return t, err
		}
		return rm.tasks.Get(id)
	}
	if err != nil || t.Terminal() {
		return t, err
	}
	rm.tasksMu.Lock()
	turn := rm.turns[id]
	rm.tasksMu.Unlock()
	if turn != nil {
		turn.mu.Lock()
		key := turn.key
		turn.mu.Unlock()
		if key != "" {
			if !turn.engine.stopInteractiveSessionTask(key, false, turn) {
				turn.requestStop()
			}
		} else {
			turn.requestStop()
		}
	} else if t.State == relayWaitingChildren {
		if err := rm.stopWaitingParent(id); err != nil {
			return nil, err
		}
	}
	return rm.tasks.Get(id)
}

func (rm *RelayManager) stopReceivingTask(engine *Engine, platform, session, user string) (bool, error) {
	rm.tasksMu.Lock()
	var turns []*relayTurn
	for _, turn := range rm.turns {
		if turn.engine == engine {
			turns = append(turns, turn)
		}
	}
	rm.tasksMu.Unlock()
	stopped := false
	for _, turn := range turns {
		task, err := rm.tasks.Get(turn.id)
		if err != nil || task.Terminal() || task.TargetRoute.Platform != platform || task.TargetRoute.Session != session {
			continue
		}
		if task.TargetRoute.User != user || !engine.isAdmin(user) || engine.relayCommandDisabled("bind", user) {
			return false, errors.New("relay: receiving task administrator required")
		}
		turn.mu.Lock()
		key := turn.key
		turn.mu.Unlock()
		if !engine.stopInteractiveSessionTask(key, false, turn) {
			stopped = turn.requestStop() || stopped
		} else {
			stopped = true
		}
	}
	return stopped, nil
}

func (rm *RelayManager) PendingTasks(from, session string) ([]relaytask.Task, error) {
	if err := rm.ensureTasks(); err != nil {
		return nil, err
	}
	tasks, err := rm.tasks.List()
	if err != nil {
		return nil, err
	}
	var result []relaytask.Task
	for _, t := range tasks {
		if t.SourceRoute.Session == session && !t.ModelRead {
			if _, err := rm.QueryTask(from, session, t.ID); err == nil {
				result = append(result, t)
			}
		}
	}
	return result, nil
}

func (rm *RelayManager) taskDeliveryLoop() {
	defer close(rm.taskStopped)
	defer func() {
		rm.peersMu.Lock()
		for _, cancel := range rm.pairFlights {
			cancel()
		}
		rm.peersMu.Unlock()
		rm.pairWorkers.Wait()
	}()
	var workers sync.WaitGroup
	// Remote recovery, file delivery and pairing have independent budgets; a slow
	// remote or file transfer cannot suppress an already durable chat notice.
	for _, fn := range []func(){rm.pollPairRequests, rm.pollRemote, rm.pollHandoffs, rm.deliverTaskFiles, rm.enforceRelayExecution, rm.pollBindingEdges, rm.deliverBindingNotices, rm.deliverAccessNotices, rm.pollRelaySetups, rm.deliverSharingNotices, rm.pollFollowups} {
		workers.Add(1)
		go func(fn func()) {
			defer workers.Done()
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-rm.taskStop:
					return
				case <-tick.C:
					fn()
				}
			}
		}(fn)
	}
	defer workers.Wait()
	gc := time.NewTicker(time.Minute)
	defer gc.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-rm.taskStop:
			return
		case <-gc.C:
			if err := rm.tasks.Prune(time.Now()); err != nil {
				slog.Warn("relay: journal cleanup", "error", err)
			}
			rm.fileGC()
			continue
		case <-ticker.C:
		case <-rm.taskWake:
		}
		rm.deliverTasks()
	}
}

func (rm *RelayManager) deliverTasks() {
	tasks, err := rm.tasks.List()
	if err != nil {
		return
	}
	rm.settleChains(tasks)
	rm.resumeRelaySources(tasks)
	attempted := 0
	for n := 0; n < len(tasks); n++ {
		task := tasks[rm.deliveryCursor%len(tasks)]
		rm.deliveryCursor++
		select {
		case <-rm.taskStop:
			return
		default:
		}
		if !task.Terminal() {
			if rm.needsRelayProgressCard(task, time.Now()) {
				if err := rm.deliverProgressCard(task); err != nil {
					if saveErr := rm.tasks.Update(task.ID, func(t *relaytask.Task) error { t.SourceCardRetry = time.Now().Add(time.Minute); return nil }); saveErr != nil {
						slog.Warn("relay: cannot defer progress card", "error", saveErr)
					}
				}
				attempted++
				if attempted >= 32 {
					return
				}
			}
			continue
		}
		if time.Now().After(task.Expires) {
			continue
		}
		if task.SourceNode == rm.tasks.Node && task.SourceRoute.Session != "" {
			if !task.SourceReceived {
				if err := rm.tasks.Update(task.ID, func(t *relaytask.Task) error { t.SourceReceived = true; return nil }); err != nil {
					continue
				}
			}
			if rm.pollDelivery(task, deliverySource) {
				attempted++
			}
		}
		if task.TargetNode == rm.tasks.Node && task.TargetRoute.Session != "" && rm.pollDelivery(task, deliveryTarget) {
			attempted++
		}
		if attempted >= 32 {
			return
		}
	}
}

func (rm *RelayManager) deliverTaskFiles() {
	tasks, err := rm.tasks.List()
	if err != nil {
		return
	}
	attempted := 0
	for n := 0; n < len(tasks); n++ {
		t := tasks[rm.fileCursor%len(tasks)]
		rm.fileCursor++
		select {
		case <-rm.taskStop:
			return
		default:
		}
		if !t.Terminal() || t.SourceNode != rm.tasks.Node || t.SourceChat != "delivered" || len(t.Artifacts) == 0 || time.Now().After(t.Expires) {
			continue
		}
		if rm.pollDelivery(t, deliveryArtifacts) {
			attempted++
		}
		if attempted >= 4 {
			return
		}
	}
}
