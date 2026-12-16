package core

import (
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/sumstore"
)

// Input includes cache reads/writes, output includes reasoning. Negative fields
// are unavailable. A context window snapshot is never a turn total.
type TurnUsage struct{ Input, Output, Read, Write, Reasoning, Calls int }

func (e *Engine) SetSumStore(s *sumstore.Store) { e.sumStore = s }

type sumTurn struct {
	store          *sumstore.Store
	key            sumstore.Key
	stats          sumstore.Stats
	session        AgentSession
	start, attempt time.Time
	usage          *TurnUsage
	success        bool
}

func (t *sumTurn) begin(e *Engine, a Agent, s AgentSession, chat *Session, start time.Time) {
	if e.sumStore == nil {
		return
	}
	if a == nil {
		a = e.agent
	}
	model := replyFooterModel(nil, a)
	var actual string
	if cache, ok := s.(interface{ CachedTurnSettings() (string, string) }); ok {
		actual, _ = cache.CachedTurnSettings()
	} else {
		actual = replyFooterModel(s, nil)
	}
	if actual != "" {
		model = actual
	}
	*t = sumTurn{store: e.sumStore, session: s, start: start, attempt: start, key: sumstore.Key{Project: e.name, Agent: a.Name(), Provider: turnProvider(a, chat), Model: model}}
}
func (t *sumTurn) observe(ev Event) {
	if t.store == nil || ev.Synthetic {
		return
	}
	if ev.Type == EventToolUse {
		t.stats.Tools++
	}
	if ev.Type == EventError || (ev.Type == EventResult && ev.Done) {
		t.success = ev.Type == EventResult && ev.Error == nil
		if ev.TurnUsage != nil {
			t.usage = ev.TurnUsage
		}
	}
}
func (t *sumTurn) aggregate(now time.Time) {
	if u := t.usage; u != nil {
		t.stats.Input.Observe(u.Input)
		t.stats.Output.Observe(u.Output)
		t.stats.Read.Observe(u.Read)
		t.stats.Write.Observe(u.Write)
		t.stats.Reasoning.Observe(u.Reasoning)
		t.stats.Calls.Observe(u.Calls)
		if u.Input >= 0 && u.Output >= 0 {
			t.stats.Total.Observe(u.Input + u.Output)
		}
		if u.Read >= 0 && u.Input >= u.Read {
			t.stats.Hits.Observe(u.Read)
			t.stats.CacheBase += int64(u.Input)
		}
		if u.Output >= 0 && now.After(t.attempt) {
			t.stats.TimedOutput += int64(u.Output)
			t.stats.Elapsed += now.Sub(t.attempt)
		}
	}
}
func (t *sumTurn) retry(at time.Time) {
	if t.store == nil {
		return
	}
	t.aggregate(at)
	t.stats.Retries++
	t.usage = nil
	t.success = false
	t.attempt = at
}
func (t *sumTurn) finish() {
	if t.store == nil {
		return
	}
	t.aggregate(time.Now())
	t.stats.Turns++
	if !t.success {
		t.stats.Failures++
	}
	if reporter, ok := t.session.(interface {
		ReportedSettingsSince(time.Time) (string, string)
	}); ok {
		if model, _ := reporter.ReportedSettingsSince(t.start); model != "" {
			t.key.Model = model
		}
	}
	if strings.Contains(t.key.Model, "://") || strings.ContainsAny(t.key.Model, "\r\n") {
		t.key.Model = ""
	}
	t.store.Record(t.start, t.key, t.stats)
	t.store = nil
}
