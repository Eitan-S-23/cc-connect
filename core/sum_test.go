package core

import (
	"github.com/chenhg5/cc-connect/internal/sumstore"
	"github.com/rivo/uniseg"
	"strings"
	"testing"
	"time"
)

func setupSum(t *testing.T, e *Engine) *sumstore.Store {
	t.Helper()
	s, err := sumstore.Open(t.TempDir(), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	e.SetSumStore(s)
	e.SetAdminFrom("owner")
	return s
}
func TestSumRetryAndScope(t *testing.T) {
	e, _, a := newRefreshTestEngine(t)
	s := setupSum(t, e)
	now := time.Now()
	var turn sumTurn
	turn.begin(e, a, nil, nil, now)
	u := &TurnUsage{Input: 100, Output: 10, Read: 80, Write: 0, Reasoning: 5, Calls: 1}
	turn.observe(Event{Type: EventToolUse})
	turn.observe(Event{Type: EventResult, TurnUsage: u})
	turn.observe(Event{Type: EventError, TurnUsage: u})
	turn.retry(now)
	turn.observe(Event{Type: EventResult, Done: true, TurnUsage: u})
	turn.finish()
	turn.finish()
	s.Record(now, sumstore.Key{Project: "secret", Agent: "hidden"}, sumstore.Stats{Turns: 3})
	card := func(user string) string { return e.sumCard("plain", user, []string{"all"}, true).RenderText() }
	got := card("owner")
	for _, want := range []string{"Tokens 220", "Turns 1", "Calls 2", "Retries 1", "Hit 80.0%", "Tools 1", "Failed 0", "Write 0"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	if strings.Contains(got, "hidden") || strings.Contains(card("other"), "220") {
		t.Fatal("scope leak")
	}
	rm := NewRelayManager("")
	rm.RegisterEngine(e.name, e)
	e.SetRelayManager(rm)
	rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: e.name, Platform: "plain", User: "owner"}})
	if got = card("owner"); !strings.Contains(got, "hidden") || !strings.Contains(got, "Tokens 220*") {
		t.Fatal(got)
	}
	rm.SetInstanceAdmins(nil)
	if strings.Contains(card("owner"), "hidden") {
		t.Fatal("revocation ignored")
	}
}
func TestSumMobile(t *testing.T) {
	for _, l := range sumTranslations {
		b := NewCard()
		var buttons []CardButton
		for _, name := range append(l.dims[:], "一段特别长的按钮文字", l.detail, l.refresh) {
			buttons = append(buttons, DefaultBtn(name, "act:/sum today"))
		}
		b.ButtonsCompact(buttons...)
		n := 0
		for _, el := range b.Build().Elements {
			row := el.(CardActions)
			n += len(row.Buttons)
			for _, btn := range row.Buttons {
				if len(row.Buttons) > 2 || (uniseg.StringWidth(btn.Text) > 10 && len(row.Buttons) != 1) {
					t.Fatal(row)
				}
			}
		}
		if n != len(buttons) {
			t.Fatal(n)
		}
	}
}
func TestSumFilters(t *testing.T) {
	v, ok := parseSum([]string{"7d", "by=model", "Bot-5", "page=2", "detail"})
	if !ok {
		t.Fatal(v)
	}
	a, b := v.days("2026-01-03")
	if a != "2025-12-28" || b != "2026-01-03" {
		t.Fatal(a, b)
	}
	if other, ok := parseSum(strings.Fields(strings.TrimPrefix(v.action(), "act:/sum "))); !ok || other != v {
		t.Fatal(other)
	}
}
