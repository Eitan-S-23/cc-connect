package core

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestProjectLanguageExplicitSelectionsOnly(t *testing.T) {
	e := newTestEngine()
	defer e.cancel()
	p := &stubPlatformEngine{n: "test"}
	msg := &Message{SessionKey: "test:chat:owner", UserID: "owner"}
	var writes []Language
	e.SetLanguageSaveFunc(func(l Language) error { writes = append(writes, l); return nil })
	e.cmdLang(p, msg, []string{"zh"})
	e.handleAuthenticatedCardNav("act:/lang ja", msg.SessionKey, msg.UserID)
	e.handleAuthenticatedCardNav("nav:/lang en", msg.SessionKey, msg.UserID)
	e.handleAuthenticatedCardNav("act:/lang en", msg.SessionKey, "")
	if e.i18n.CurrentLang() != LangJapanese {
		t.Error("unverified selection or navigation changed language")
	}
	e.cmdLang(p, msg, []string{"auto"})
	e.i18n.DetectAndSet("你好")
	if len(writes) != 3 || writes[0] != LangChinese || writes[1] != LangJapanese || writes[2] != LangAuto {
		t.Errorf("expected only explicit choices; wrote %q", writes)
	}
	if !strings.Contains(e.renderLangCard().RenderText(), "Auto") {
		t.Error("automatic language choice not visible")
	}
}

func TestProjectSettingsSaveFailureKeepsActiveValues(t *testing.T) {
	e := newTestEngine()
	defer e.cancel()
	p := &stubPlatformEngine{n: "test"}
	msg := &Message{SessionKey: "test:chat:owner", UserID: "owner"}
	fail := errors.New("test write failure")
	e.SetLanguageSaveFunc(func(Language) error { return fail })
	e.SetDisplaySaveFunc(func(*string, *bool, *int, *int, *bool) error { return fail })
	e.SetTTSConfig(&TTSCfg{Enabled: true, TTS: &recordingTTS{}})
	e.tts.SetTTSMode("voice_only")
	e.SetTTSSaveFunc(func(string) error { return fail })
	before := e.display
	e.cmdLang(p, msg, []string{"zh"})
	c := e.handleAuthenticatedCardNav("act:/lang es", msg.SessionKey, msg.UserID)
	if e.i18n.CurrentLang() != LangEnglish || c == nil || !strings.Contains(c.RenderText(), e.i18n.T(MsgAgentPreferencesSaveFailed)) {
		t.Error("language changed or error missing")
	}
	e.cmdQuiet(p, msg, []string{"quiet"})
	e.cmdTTS(p, msg, []string{"always"})
	if e.display != before || e.tts.GetTTSMode() != "voice_only" {
		t.Error("quiet or speech change published after save failure")
	}
	for _, it := range e.configItems() {
		v := map[string]string{"mode": "compact", "thinking_messages": "false", "tool_messages": "false", "thinking_max_len": "9", "tool_max_len": "9"}[it.key]
		if it.setFunc(v) == nil || e.display != before {
			t.Errorf("%s failed to roll back", it.key)
		}
	}
	sw := &stubProviderAgent{active: "old", providers: []ProviderConfig{{Name: "old"}, {Name: "new"}}}
	e.SetProviderSaveFunc(func(string) error { return fail })
	s := e.sessions.GetOrCreateActive(msg.SessionKey)
	s.SetAgentSessionID("thread", "test")
	if err := e.applyProviderSelection(e.sessions, msg.SessionKey, msg.SessionKey, sw, "new"); err == nil || sw.active != "old" || s.GetAgentSessionID() != "thread" {
		t.Error("failed provider save lost previous provider or thread")
	}
}

func TestMgmtProjectOverridesSurviveFailureAndYieldToExplicitEdit(t *testing.T) {
	m, ts, e := testManagementServer(t, "tok")
	file := filepath.Join(t.TempDir(), "state.json")
	ps := NewProjectStateStore(file)
	old, next := t.TempDir(), t.TempDir()
	a := &stubReplyFooterAgent{workDir: old}
	e.agent = a
	ps.SetWorkDirOverride(old)
	if err := ps.updateAgentPreferences(a.Name(), "", func(p *AgentPreferences) { p.Mode = "yolo"; p.SpeedMode = "fast" }); err != nil {
		t.Fatal(err)
	}
	e.SetProjectStateStore(ps)
	url := ts.URL + "/api/v1/projects/test-project"
	body := map[string]any{"work_dir": next, "mode": "default"}
	m.SetSaveProjectSettings(func(string, ProjectSettingsUpdate) error { return errors.New("write failed") })
	if r := mgmtPatch(t, url, "tok", body); r.OK {
		t.Fatal("save error missing")
	}
	restored := NewProjectStateStore(file)
	if restored.WorkDirOverride() != old || restored.AgentPreferences(a.Name(), "").Mode != "yolo" || a.GetWorkDir() != old {
		t.Fatal("failed patch lost overrides")
	}
	m.SetSaveProjectSettings(func(string, ProjectSettingsUpdate) error { return nil })
	if r := mgmtPatch(t, url, "tok", body); !r.OK {
		t.Fatal(r.Error)
	}
	restored = NewProjectStateStore(file)
	pref := restored.AgentPreferences(a.Name(), "")
	if restored.WorkDirOverride() != "" || pref.Mode != "" || pref.SpeedMode != "fast" || a.GetWorkDir() != next || a.GetMode() != "default" {
		t.Fatal("stale override or unrelated settings changed")
	}
}

func TestMgmtProjectSaveFailureDoesNotPublish(t *testing.T) {
	m, ts, e := testManagementServer(t, "tok")
	m.SetSaveProjectSettings(func(string, ProjectSettingsUpdate) error { return errors.New("write failed") })
	r := mgmtPatch(t, ts.URL+"/api/v1/projects/test-project", "tok", map[string]any{"language": "zh", "disabled_commands": []string{"new"}})
	if r.OK || e.i18n.CurrentLang() != LangEnglish || len(e.GetDisabledCommands()) != 0 {
		t.Fatal("web patch returned success or published uncommitted settings")
	}
}

func TestProviderSyncNodeShowsBothDirectionsAndRevocation(t *testing.T) {
	nodes, _ := newBatchNetwork(t, 2)
	owner := relaypeer.Owner{Project: "b", Platform: "test", User: "admin", Session: chainKey}
	for _, f := range nodes {
		f.rm.SetInstanceAdmins([]RelayInstanceAdmin{{Project: owner.Project, Platform: owner.Platform, User: owner.User}})
	}
	a, b := nodes[0], nodes[1]
	grant := relaypeer.Scope{Source: "*", Target: "*", Instance: true, Future: true, BindingID: "provider-sync", Operations: []string{"provider_sync"}}
	_, err := b.rm.ManagePeer(t.Context(), PeerManagementRequest{Operation: "grant", Owner: owner, Node: a.rm.tasks.Node, Scopes: []relaypeer.Scope{grant}})
	if err != nil {
		t.Fatal(err)
	}
	card, err := b.b.relayNodeCard(owner, a.rm.tasks.Node)
	if err != nil {
		t.Fatal(err)
	}
	if countCardActionValues(card, "cmd:/relay manage provider-sync-revoke-check ") != 1 {
		t.Error("already granted edit still offers grant, not revoke")
	}
	other, err := a.b.relayNodeCard(owner, b.rm.tasks.Node)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(other.RenderText(), "Outbound") || !strings.Contains(other.RenderText(), "Edit: allowed") || !strings.Contains(other.RenderText(), "Push: not granted") {
		t.Error("paired receiver's independent decisions not shown", other.RenderText())
	}
	peer, _ := b.rm.peers.Peer(a.rm.tasks.Node)
	old := providerGrantRevision(peer)
	args := []string{"provider-sync-revoke-check", peer.Node, old}
	preview, err := b.b.providerGrantAction(owner, args)
	if err != nil || countCardActionValues(preview, "cmd:/relay manage provider-sync-revoke-confirm ") != 1 {
		t.Fatal("missing confirmation", err)
	}
	args[0] = "provider-sync-revoke-confirm"
	unauthorized := owner
	unauthorized.User = "guest"
	if _, err := b.b.providerGrantAction(unauthorized, args); err == nil {
		t.Fatal("unauthorized revocation")
	}
	if _, err := b.b.providerGrantAction(owner, args); err != nil {
		t.Fatal(err)
	}
	args[0] = "provider-sync-confirm"
	if _, err := b.b.providerGrantAction(owner, args); err == nil {
		t.Fatal("stale confirmation granted permission")
	}
	current, _ := b.rm.peers.Peer(peer.Node)
	if providerGranted(current, "provider-sync") || current.PermissionVersion != peer.PermissionVersion+1 {
		t.Fatal("revocation not persisted")
	}
	if !strings.Contains(other.RenderText(), peer.Alias) {
		t.Error("missing receiver alias")
	}
}

func TestProjectDirFailurePreservesThread(t *testing.T) {
	e := newTestEngine()
	defer e.cancel()
	dir := t.TempDir()
	a := &stubWorkDirAgent{workDir: dir}
	e.SetProjectStateStore(NewProjectStateStore(t.TempDir()))
	s := e.sessions.GetOrCreateActive(chainKey)
	s.SetAgentSessionID("thread", "test")
	s.AddHistory("user", "hello")
	for _, path := range []string{t.TempDir(), "reset"} {
		problem, _ := e.dirApply(a, e.sessions, chainKey, chainKey, []string{path})
		if problem == "" || a.GetWorkDir() != dir || e.projectState.WorkDirOverride() != "" || s.GetAgentSessionID() != "thread" || s.HistoryLen() != 1 {
			t.Error("failed directory change lost context")
		}
	}
}

func TestHeartbeatSaveFailureDoesNotChangeSchedule(t *testing.T) {
	hs := NewHeartbeatScheduler(t.TempDir())
	hs.stateFile = filepath.Join(t.TempDir(), "missing", "state.json")
	hs.Register("proj", HeartbeatConfig{Enabled: true, SessionKey: chainKey, IntervalMins: 40}, nil, "")
	if hs.Pause("proj") || hs.SetInterval("proj", 12) || hs.Status("proj").Paused || hs.Status("proj").IntervalMins != 40 {
		t.Fatal("reported success or changed state on failed save")
	}
}

func TestMgmtProviderSaveFailureDoesNotChangeRuntime(t *testing.T) {
	_, ts, e := testManagementServer(t, "tok")
	a := &stubProviderAgent{active: "old", providers: []ProviderConfig{{Name: "old"}, {Name: "new"}}}
	e.agent = a
	s := e.sessions.GetOrCreateActive(chainKey)
	s.SetAgentSessionID("thread", "test")
	e.SetProviderSaveFunc(func(string) error { return errors.New("write failed") })
	if r := mgmtPost(t, ts.URL+"/api/v1/projects/test-project/providers/new/activate", "tok", nil); r.OK || a.active != "old" || s.GetAgentSessionID() != "thread" {
		t.Fatal("failed activation reset session or changed provider")
	}
}
