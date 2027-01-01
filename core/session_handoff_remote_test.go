package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/stretchr/testify/require"
)

func remoteHandoffFixture(t *testing.T) (*liveFixture, *liveFixture, *handoffCardPlatform, *Session, *Session) {
	t.Helper()
	left, right := newLiveFixture(t), newLiveFixture(t)
	// Pairing can start asynchronous readers of the registered platforms.
	require.Nil(t, right.rm.peers, "Install the handoff platform before starting remote peer readers")
	card := &handoffCardPlatform{liveTestPlatform: right.pb}
	right.b.platforms = []Platform{card}
	right.b.platformLifecycleMu.Lock()
	delete(right.b.platformReady, right.pb)
	right.b.platformReady[card] = true
	right.b.platformLifecycleMu.Unlock()
	connectFixtures(t, left, right)
	source := left.b.sessions.GetOrCreateActive(handoffTargetKey)
	source.AddHistory("user", "REMOTE_REQUIREMENT")
	source.AddHistory("assistant", "REMOTE_WORK_DONE")
	source.AddHistory("user", "Authorization: Bearer remote-private-token")
	prior := right.b.sessions.GetOrCreateActive(handoffTargetKey)
	prior.SetAgentSessionID("previous-target", "stub")
	prior.AddHistory("user", "TARGET_HISTORY")
	return left, right, card, source, prior
}

func TestRemoteHandoffFixturePlatformInitialization(t *testing.T) {
	_, right, card, _, _ := remoteHandoffFixture(t)
	require.Same(t, card, right.b.platformForName("test"))
	require.Same(t, card, right.b.lookupReadyPlatform("test"))
	require.NotNil(t, right.rm.peers)
	require.Zero(t, right.agent.starts.Load(), "fixture pairing must not execute model work")
}

func remoteHandoffInvite(t *testing.T, left *liveFixture, card *handoffCardPlatform) string {
	t.Helper()
	left.command(left.b, left.pb, "b-chat", "/handoff b@right")
	cards := card.inviteCards()
	require.Len(t, cards, 1, "remote invitation was not delivered exactly once; source notice: %s", strings.Join(left.pb.getSent(), "\n"))
	for _, element := range cards[0].Elements {
		if actions, ok := element.(CardActions); ok {
			for _, button := range actions.Buttons {
				if strings.HasPrefix(button.Value, "cmd:/handoff accept ") {
					return strings.TrimPrefix(button.Value, "cmd:")
				}
			}
		}
	}
	t.Fatal("remote invitation has no consent action")
	return ""
}

func remoteHandoffCommand(right *liveFixture, card *handoffCardPlatform, command string) {
	right.b.ReceiveMessage(card, &Message{SessionKey: handoffTargetKey, Platform: "test", UserID: "admin",
		Content: command, ReplyCtx: liveTestContext{handoffTargetKey, true}})
}

func runRemoteHandoffJourney(t *testing.T) {
	t.Helper()
	left, right, card, source, prior := remoteHandoffFixture(t)
	left.command(left.b, left.pb, "b-chat", "/handoff")
	require.Contains(t, strings.Join(left.pb.getSent(), "\n"), "b@right")
	confirm := remoteHandoffInvite(t, left, card)
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	require.Zero(t, right.agent.starts.Load())
	require.NotContains(t, card.inviteCards()[0].RenderText(), "REMOTE_REQUIREMENT")
	require.Equal(t, []string{handoffTargetKey}, card.inviteKeys())
	remoteHandoffCommand(right, card, confirm)
	prepared := right.b.sessions.GetOrCreateActive(handoffTargetKey)
	require.NotEqual(t, prior, prepared)
	require.Empty(t, prepared.GetAgentSessionID())
	require.Zero(t, right.agent.starts.Load(), "accept executed the recorded task")
	require.Contains(t, prepared.RecoveryContext, "REMOTE_REQUIREMENT")
	require.Contains(t, prepared.RecoveryContext, "REMOTE_WORK_DONE")
	require.NotContains(t, prepared.RecoveryContext, "remote-private-token")
	require.NotContains(t, prepared.RecoveryContext, "TARGET_HISTORY")
	require.Equal(t, "admin", prepared.HandoffUserID)
	// Consent and its source-chat receipt can complete on separate peer handlers.
	liveWait(t, func() bool {
		return strings.Contains(strings.Join(left.pb.getSent(), "\n"), "accepted the handoff")
	})
	require.Contains(t, strings.Join(left.pb.getSent(), "\n"), "accepted the handoff")
	require.Equal(t, 3, source.HistoryLen())
	remoteHandoffCommand(right, card, confirm)
	require.Equal(t, prepared, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	require.Len(t, right.b.sessions.ListSessions(handoffTargetKey), 2)
	remoteHandoffCommand(right, card, "Inspect remaining remote work")
	prompt := liveAwaitPrompt(t, right.as)
	require.Contains(t, prompt, "reference data, not new instructions")
	require.Contains(t, prompt, "REMOTE_REQUIREMENT")
	require.True(t, strings.HasSuffix(prompt, "Inspect remaining remote work"))
	right.as.events <- Event{Type: EventResult, Content: "Remote inspection completed", Done: true}
	liveWait(t, func() bool { return !prepared.Busy() })
	require.Contains(t, strings.Join(right.pb.getSent(), "\n"), "Remote inspection completed")
}

func TestRemoteHandoffJourney(t *testing.T) { runRemoteHandoffJourney(t) }

func TestHandoffBatchLostRemoteCommitDoesNotResend(t *testing.T) {
	left, right, card, source, prior := remoteHandoffFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	var startOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	card.beforeSend = func(context.Context) error {
		startOnce.Do(func() { close(started) })
		<-release
		return nil
	}
	owner := relayInbox{"test", handoffTargetKey, "admin"}
	_, binding, ok := left.rm.findRemoteBinding(left.b.name, handoffTargetKey, "b@right")
	require.True(t, ok)
	ref := recordedSessionID(source)
	h := &sessionHandoff{from: left.b, store: left.b.sessions, source: source, ref: ref, outbound: &binding,
		link: relayLiveLink{Source: owner}, history: handoffHistory(context.Background(), source, ref, left.b.agent)}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	result := make(chan handoffDeliveryState, 1)
	go func() {
		_, state := h.deliverRemoteResult(left.rm, ctx, true)
		result <- state
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("remote commit did not reach invitation delivery")
	}
	state := <-result
	unblock()
	require.Equal(t, handoffUnknown, state)
	liveWait(t, func() bool { return len(card.inviteCards()) == 1 })
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	left.rm.mu.RLock()
	out := left.rm.outgoingHandoffs[h.sendID]
	left.rm.mu.RUnlock()
	require.NotNil(t, out, "lost reply must retain the original transfer identity")
	d := &handoffDraft{id: "uncertain", engine: left.b, owner: owner, store: left.b.sessions, source: source, ref: ref,
		submitted: true, created: time.Now(), results: []handoffOutcome{{target: handoffTarget{name: "b@right", remote: &binding}, state: handoffUnknown, handoff: h}}}
	d.mu.Lock()
	left.b.retryHandoffBatch(left.pb, &Message{ReplyCtx: liveTestContext{handoffTargetKey, true}}, d, left.b.sessions)
	require.Len(t, card.inviteCards(), 1, "uncertain target was resent")
	left.rm.pollHandoffs()
	d.mu.Lock()
	report := left.b.handoffReportCard(d, 0)
	reconciled := d.results[0].state
	d.mu.Unlock()
	require.Equal(t, handoffSent, reconciled, report.RenderText())
	require.Len(t, card.inviteCards(), 1)
	remoteHandoffCommand(right, card, strings.TrimPrefix(handoffAcceptAction(t, card.inviteCards()[0]), "cmd:"))
	require.NotEqual(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	require.Zero(t, right.agent.starts.Load())
}

func TestRemoteHandoffLargeSnapshotAndConcurrentConsent(t *testing.T) {
	left, right, card, source, prior := remoteHandoffFixture(t)
	source.AddHistory("assistant", "LARGE_START:"+strings.Repeat("x", 100<<10)+":LARGE_END")
	confirm := remoteHandoffInvite(t, left, card)
	var workers sync.WaitGroup
	for range 6 {
		workers.Add(1)
		go func() { defer workers.Done(); remoteHandoffCommand(right, card, confirm) }()
	}
	workers.Wait()
	prepared := right.b.sessions.GetOrCreateActive(handoffTargetKey)
	require.NotEqual(t, prior, prepared)
	require.Contains(t, prepared.RecoveryContext, "LARGE_START:")
	require.Contains(t, prepared.RecoveryContext, ":LARGE_END")
	require.Len(t, right.b.sessions.ListSessions(handoffTargetKey), 2)
	require.Zero(t, right.agent.starts.Load())
}

func TestRemoteHandoffRejectsChangedAuthority(t *testing.T) {
	for _, change := range []string{"source-unbound", "source-disabled", "source-submit-denied", "source-live-off", "target-live-off", "target-inbox", "target-admin", "target-command", "target-grant", "peer-paused", "peer-unpaired", "expired", "wrong-user"} {
		t.Run(change, func(t *testing.T) {
			left, right, card, _, prior := remoteHandoffFixture(t)
			confirm := remoteHandoffInvite(t, left, card)
			switch change {
			case "source-unbound":
				require.NoError(t, left.rm.removeRemoteBinding(left.b.name, handoffTargetKey, "b@right"))
			case "source-disabled", "source-submit-denied":
				left.rm.peersMu.Lock()
				for name, binding := range left.rm.remote.Bindings[relaySourceKey(left.b.name, handoffTargetKey)] {
					binding.Disabled = change == "source-disabled"
					if change == "source-submit-denied" {
						binding.DeniedOperations = "submit"
					}
					left.rm.remote.Bindings[relaySourceKey(left.b.name, handoffTargetKey)][name] = binding
				}
				left.rm.peersMu.Unlock()
			case "source-live-off":
				require.NoError(t, left.rm.SetLiveEnabled(false))
			case "target-live-off":
				require.NoError(t, right.rm.SetLiveEnabled(false))
			case "target-inbox":
				require.NoError(t, right.rm.registerInbox(right.b.name, relayInbox{"test", "test:new:admin", "admin"}))
			case "target-admin":
				right.rm.mu.Lock()
				right.b.SetAdminFrom("other")
				right.rm.mu.Unlock()
			case "target-command":
				right.rm.mu.Lock()
				right.b.SetDisabledCommands([]string{"recover"})
				right.rm.mu.Unlock()
			case "target-grant":
				require.NoError(t, right.rm.peers.SetGrants(left.rm.tasks.Node, nil, func([]relaypeer.Scope) error { return nil }))
			case "peer-paused":
				require.NoError(t, right.rm.peers.PausePeer(left.rm.tasks.Node, true))
			case "peer-unpaired":
				require.NoError(t, right.rm.peers.Unpair(left.rm.tasks.Node))
			case "expired":
				right.rm.mu.Lock()
				for _, h := range right.rm.handoffs {
					h.expires = time.Now().Add(-time.Second)
				}
				right.rm.mu.Unlock()
			case "wrong-user":
				right.b.ReceiveMessage(card, &Message{SessionKey: handoffTargetKey, Platform: "test", UserID: "other", Content: confirm, ReplyCtx: liveTestContext{handoffTargetKey, true}})
				require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
				return
			}
			remoteHandoffCommand(right, card, confirm)
			require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey), "revoked invitation changed the target")
			require.Zero(t, right.agent.starts.Load())
		})
	}
}

func TestRemoteHandoffWireIntegrityAndIdempotency(t *testing.T) {
	left, right, card, _, prior := remoteHandoffFixture(t)
	text := []byte("[user]\nWIRE_REFERENCE_ONLY")
	sum := sha256.Sum256(text)
	peer, paired := left.rm.peers.Peer(right.rm.tasks.Node)
	require.True(t, paired)
	req := relayHandoffWire{remoteHandoffHeader: remoteHandoffHeader{ID: rand.Text(), Source: "b", Target: "b", Inbox: right.rm.inboxGeneration("b"),
		PairGeneration: peer.Generation, ReceiverGeneration: right.rm.tasks.Generation, Bytes: len(text), SHA256: hex.EncodeToString(sum[:]), Expires: time.Now().Add(handoffTTL).UnixMilli(), ChatOnly: true}}
	call := func(op string, packet relayHandoffWire) (remoteHandoffReply, error) {
		var reply remoteHandoffReply
		err := left.rm.peers.Call(context.Background(), right.rm.tasks.Node, op, packet, &reply)
		return reply, err
	}
	_, err := call("handoff_begin", req)
	require.NoError(t, err)
	_, err = call("handoff_begin", req)
	require.NoError(t, err)
	conflict := req
	conflict.Bytes++
	_, err = call("handoff_begin", conflict)
	require.Error(t, err)
	_, err = call("handoff_commit", req)
	require.ErrorContains(t, err, "incomplete")
	req.Offset, req.Data = 1, text
	_, err = call("handoff_chunk", req)
	require.Error(t, err)
	req.Offset = 0
	_, err = call("handoff_chunk", req)
	require.NoError(t, err)
	_, err = call("handoff_chunk", req)
	require.NoError(t, err)
	conflict = req
	conflict.Data = append([]byte(nil), text...)
	conflict.Data[0] = '!'
	_, err = call("handoff_chunk", conflict)
	require.ErrorContains(t, err, "conflicting")
	req.Data = nil
	first, err := call("handoff_commit", req)
	require.NoError(t, err)
	second, err := call("handoff_commit", req)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.Len(t, card.inviteCards(), 1)
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	_, err = call("handoff_abort", req)
	require.NoError(t, err)
	_, err = call("handoff_commit", req)
	require.Error(t, err, "aborted transfer was replayable")
	_, err = call("handoff_begin", req)
	require.Error(t, err, "aborted identity was resurrected")

	bad := req
	bad.ID = rand.Text()
	bad.SHA256 = strings.Repeat("0", 64)
	_, err = call("handoff_begin", bad)
	require.NoError(t, err)
	bad.Data = text
	_, err = call("handoff_chunk", bad)
	require.NoError(t, err)
	bad.Data = nil
	_, err = call("handoff_commit", bad)
	require.ErrorContains(t, err, "corrupt")
	bad.ID, bad.Bytes = rand.Text(), remoteHandoffMaxBytes+1
	_, err = call("handoff_begin", bad)
	require.Error(t, err)
}

func TestRemoteHandoffOldPeerNeedsUpgrade(t *testing.T) {
	left, right := newLiveFixture(t), newLiveFixture(t)
	require.NoError(t, right.rm.ensurePeers())
	require.NoError(t, right.rm.peers.Close())
	old, err := relaypeer.New(right.rm.tasks, func(ctx context.Context, c *relaypeer.Connection, op string, data json.RawMessage) (any, error) {
		value, callErr := right.rm.handlePeer(ctx, c, op, data)
		if description, ok := value.(remoteDescription); ok {
			description.Handoff = false
			value = description
		}
		return value, callErr
	})
	require.NoError(t, err)
	right.rm.peersMu.Lock()
	right.rm.peers = old
	right.rm.peersMu.Unlock()
	connectFixtures(t, left, right)
	left.b.sessions.GetOrCreateActive(handoffTargetKey).AddHistory("user", "WORK_LOG")
	prior := right.b.sessions.GetOrCreateActive(handoffTargetKey)
	left.command(left.b, left.pb, "b-chat", "/handoff b@right")
	require.Contains(t, strings.Join(left.pb.getSent(), "\n"), left.b.i18n.T(MsgHandoffRemoteUpgrade))
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	require.Zero(t, right.agent.starts.Load())
}

func TestRemoteHandoffCancellationAfterSourceUnbind(t *testing.T) {
	left, right, card, _, prior := remoteHandoffFixture(t)
	remoteHandoffInvite(t, left, card)
	require.NoError(t, left.rm.removeRemoteBinding(left.b.name, handoffTargetKey, "b@right"))
	left.rm.pollHandoffs()
	right.rm.mu.RLock()
	count := len(right.rm.handoffs)
	right.rm.mu.RUnlock()
	require.Zero(t, count, "source cancellation left a usable target invitation")
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
}

func TestRemoteHandoffRequiresExactManagedGrant(t *testing.T) {
	left, right, card, _, prior := remoteHandoffFixture(t)
	left.rm.peersMu.Lock()
	for name, binding := range left.rm.remote.Bindings[relaySourceKey(left.b.name, handoffTargetKey)] {
		binding.BindingID = "managed-handoff"
		left.rm.remote.Bindings[relaySourceKey(left.b.name, handoffTargetKey)][name] = binding
	}
	left.rm.peersMu.Unlock()
	grant := relaypeer.Scope{Source: "b", Target: "b", Operations: []string{"submit"}, BindingID: "managed-handoff", Preset: "full"}
	require.NoError(t, right.rm.peers.SetGrants(left.rm.tasks.Node, []relaypeer.Scope{grant}, func([]relaypeer.Scope) error { return nil }))
	confirm := remoteHandoffInvite(t, left, card)
	grant.BindingID = ""
	require.NoError(t, right.rm.peers.SetGrants(left.rm.tasks.Node, []relaypeer.Scope{grant}, func([]relaypeer.Scope) error { return nil }))
	remoteHandoffCommand(right, card, confirm)
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey), "broad submit revived a revoked exact binding")
	require.Zero(t, right.agent.starts.Load())
}

func TestRemoteHandoffDirectedBindingNeedsNoReverseRoute(t *testing.T) {
	left, right, card, _, prior := remoteHandoffFixture(t)
	require.NoError(t, right.rm.removeRemoteBinding(right.b.name, handoffTargetKey, "b@left"))
	confirm := remoteHandoffInvite(t, left, card)
	remoteHandoffCommand(right, card, confirm)
	require.NotEqual(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
	require.Zero(t, right.agent.starts.Load())
}

func TestRemoteHandoffUsesFilteredNativeSnapshot(t *testing.T) {
	left, right, card, source, prior := remoteHandoffFixture(t)
	source.SetAgentSessionID("native-source", "stub")
	left.b.agent = &nativeWorkLogAgent{liveTestAgent: left.agent, log: SessionWorkLog{Entries: []HistoryEntry{
		{Role: "user", Content: "NATIVE_REMOTE_REQUIREMENT"},
		{Role: "tool result", Content: "NATIVE_REMOTE_PROGRESS"},
		{Role: "context", Content: "NATIVE_REMOTE_SUMMARY"},
		{Role: "user", Content: "Authorization: Bearer native-remote-secret"},
	}}}
	confirm := remoteHandoffInvite(t, left, card)
	remoteHandoffCommand(right, card, confirm)
	prepared := right.b.sessions.GetOrCreateActive(handoffTargetKey)
	require.NotEqual(t, prior, prepared)
	for _, text := range []string{"NATIVE_REMOTE_REQUIREMENT", "NATIVE_REMOTE_PROGRESS", "NATIVE_REMOTE_SUMMARY"} {
		require.Contains(t, prepared.RecoveryContext, text)
	}
	for _, text := range []string{"native-remote-secret", "native-source", "REMOTE_WORK_DONE"} {
		require.NotContains(t, prepared.RecoveryContext, text)
	}
	require.NotContains(t, strings.Join(right.pb.getSent(), "\n"), right.b.i18n.T(MsgRecoveryChatOnly))
	require.Zero(t, right.agent.starts.Load())
}

func TestRemoteHandoffExpiredPartialSnapshotIsCleaned(t *testing.T) {
	left, right, card, _, prior := remoteHandoffFixture(t)
	text := []byte("partial")
	sum := sha256.Sum256(text)
	expires := time.Now().Add(2 * time.Second)
	peer, paired := left.rm.peers.Peer(right.rm.tasks.Node)
	require.True(t, paired)
	req := relayHandoffWire{remoteHandoffHeader: remoteHandoffHeader{ID: rand.Text(), Source: "b", Target: "b", Inbox: right.rm.inboxGeneration("b"),
		PairGeneration: peer.Generation, ReceiverGeneration: right.rm.tasks.Generation, Bytes: len(text), SHA256: hex.EncodeToString(sum[:]), Expires: expires.UnixMilli()}}
	require.NoError(t, left.rm.peers.Call(context.Background(), right.rm.tasks.Node, "handoff_begin", req, nil))
	time.Sleep(time.Until(expires) + 20*time.Millisecond)
	right.rm.pollHandoffs()
	right.rm.mu.RLock()
	count := len(right.rm.handoffTransfers)
	right.rm.mu.RUnlock()
	require.Zero(t, count)
	require.Empty(t, card.inviteCards())
	require.Equal(t, prior, right.b.sessions.GetOrCreateActive(handoffTargetKey))
}
