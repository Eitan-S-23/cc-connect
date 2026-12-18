package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type batchExecutionAgent struct {
	stubAgent
	started chan *liveTestSession
}

func (*batchExecutionAgent) RelayDelegationCeiling() string { return RelayFullAccess }

func (*batchExecutionAgent) RelayExecutionPresets() []string {
	return []string{RelayReadOnly, RelayWorkspace, RelayFullAccess}
}
func (a *batchExecutionAgent) NewRelayExecutionAgent(string) (Agent, error) {
	s := &liveTestSession{events: make(chan Event, 10), prompts: make(chan string, 1), permissions: make(chan PermissionResult, 1)}
	a.started <- s
	return &liveTestAgent{session: s}, nil
}

func newBatchNetwork(t *testing.T, count int) ([]*liveFixture, []*batchExecutionAgent) {
	t.Helper()
	var fixtures []*liveFixture
	var agents []*batchExecutionAgent
	roots := x509.NewCertPool()
	for range count {
		f := newLiveFixture(t)
		a := &batchExecutionAgent{started: make(chan *liveTestSession, 8)}
		f.b.agent = a
		f.command(f.b, f.pb, "b-chat", "/bind here")
		f.command(f.a, f.pa, "a-chat", "/relay on")
		f.b.sessions.GetOrCreateActive("test:b-chat:admin")
		if err := f.rm.ensurePeers(); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewTLSServer(f.rm.peers)
		t.Cleanup(server.Close)
		roots.AddCert(server.Certificate())
		if err := f.rm.peers.StartListener(relaypeer.ListenerConfig{Listen: "127.0.0.1:0", URL: server.URL, TrustedProxy: true}); err != nil {
			t.Fatal(err)
		}
		fixtures, agents = append(fixtures, f), append(agents, a)
	}
	for _, f := range fixtures {
		f.rm.peers.TLSConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	for i, left := range fixtures {
		for j, right := range fixtures {
			if i >= j {
				continue
			}
			encoded, err := right.rm.peers.Invite(owner)
			if err != nil {
				t.Fatal(err)
			}
			invite, err := left.rm.peers.Probe(context.Background(), encoded)
			if err != nil {
				t.Fatal(err)
			}
			// Pairing alone grants no access to project b.
			scopes := []relaypeer.Scope{{Source: "hidden", Target: "hidden", Operations: []string{"query"}}}
			if _, err = left.rm.peers.Claim(context.Background(), invite, scopes); err != nil {
				t.Fatal(err)
			}
			if err = right.rm.peers.Approve(invite.ID, "node-"+string(rune('a'+i)), true, func(relaypeer.Owner, []relaypeer.Scope) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if _, err = left.rm.peers.CompletePair(context.Background(), invite, "node-"+string(rune('a'+j))); err != nil {
				t.Fatal(err)
			}
			liveWait(t, func() bool {
				return left.rm.peers.Online(right.rm.tasks.Node) && right.rm.peers.Online(left.rm.tasks.Node)
			})
		}
	}
	return fixtures, agents
}

func TestRelayThreeInstancesAllSixDirectionsRequireOwnApprovals(t *testing.T) {
	fixtures, agents := newBatchNetwork(t, 3)
	rm := fixtures[0].rm
	owner := relaypeer.Owner{Project: "b", Platform: "test", Session: "test:b-chat:admin", User: "admin"}
	batch, err := rm.createBindingBatch(owner, []relayProjectRef{{Node: fixtures[1].rm.tasks.Node, Project: "b"}, {Node: fixtures[2].rm.tasks.Node, Project: "b"}}, "all", RelayReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	if err = rm.confirmBindingBatch(batch.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	for _, f := range fixtures {
		f.rm.pollBindingEdges()
	}
	for _, f := range fixtures {
		f.rm.peersMu.Lock()
		bound := len(f.rm.remote.Bindings[relaySourceKey("b", owner.Session)])
		f.rm.peersMu.Unlock()
		if bound != 0 {
			t.Fatal("coordinator supplied another project's consent")
		}
	}
	deadline := time.Now().Add(12 * time.Second)
	complete := false
	for time.Now().Before(deadline) {
		for _, f := range fixtures {
			state, err := f.rm.managementSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			for id, edge := range state.Edges {
				if f.b.canApproveEdge(owner, edge) {
					if err = f.rm.approveBindingEdge(id, owner, true); err != nil {
						t.Fatal(err)
					}
				}
			}
			f.rm.pollBindingEdges()
		}
		state, _ := rm.managementSnapshot()
		complete = state.Batches[batch.ID].State == "ready"
		if complete {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !complete {
		for n, f := range fixtures {
			state, _ := f.rm.managementSnapshot()
			t.Logf("node %d: %+v", n, state.Edges)
		}
		t.Fatal("six independently approved relationships did not converge")
	}
	for i, source := range fixtures {
		for j, target := range fixtures {
			if i == j {
				continue
			}
			peer, _ := source.rm.peers.Peer(target.rm.tasks.Node)
			done := make(chan error, 1)
			go func() {
				_, err := source.rm.Send(context.Background(), RelayRequest{From: "b", To: "b@" + peer.Alias, SessionKey: owner.Session, Message: "six-way isolated test"})
				done <- err
			}()
			var execution *liveTestSession
			select {
			case execution = <-agents[j].started:
			case <-time.After(3 * time.Second):
				t.Fatal("direction did not dispatch", i, j)
			}
			liveAwaitPrompt(t, execution)
			execution.events <- Event{Type: EventResult, Content: "direction complete", Done: true}
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("result missing", i, j)
			}
			liveWait(t, func() bool { return execution.closed.Load() })
		}
	}
}
