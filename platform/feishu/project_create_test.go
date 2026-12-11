package feishu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/projectcreate"
)

type nativeCreationRegistrar struct{ calls atomic.Int32 }

func (f *nativeCreationRegistrar) Begin(_ context.Context, name string) (core.ProjectRegistration, error) {
	f.calls.Add(1)
	return core.ProjectRegistration{Code: name, URL: "https://accounts.feishu.cn/authorize?name=" + name, Expires: time.Now().Add(time.Hour)}, nil
}
func (*nativeCreationRegistrar) Poll(_ context.Context, r core.ProjectRegistration) (core.ProjectRegistration, string, error) {
	r.Credentials = &projectcreate.Credentials{AppID: "new-app-" + r.Code, AppSecret: "native-creation-secret", Owner: "new-app-owner", Platform: "feishu"}
	return r, "approved", nil
}

func TestProjectCreationNativeFormEngineFiltersTemplatesEditsAndAuthorizesBatch(t *testing.T) {
	var restartNotices atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			writeJSON(t, w, map[string]any{"code": 0, "expire": 7200, "tenant_access_token": "creation-notice-fixture"})
			return
		}
		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/im/v1/messages") {
			restartNotices.Add(1)
			writeJSON(t, w, map[string]any{"code": 0, "data": map[string]any{"message_id": "one-creation-restart"}})
			return
		}
		t.Errorf("unexpected creation notification request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	old := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = old })
	if err := os.WriteFile(config.ConfigPath, []byte("[[projects]]\nname='source'\n[projects.agent]\ntype='native-creation'\n[projects.agent.options]\nmodel='keep-model'\n[[projects]]\nname='wrong-type'\n[projects.agent]\ntype='another-agent'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	core.RegisterAgent("native-creation", func(map[string]any) (core.Agent, error) { return &providerNativeAgent{}, nil })
	rm := core.NewRelayManager(t.TempDir())
	t.Cleanup(func() { _ = rm.Close() })
	platform, err := New(map[string]any{"app_id": "creation-fixture", "app_secret": "fixture", "domain": server.URL, "enable_feishu_card": true, "allow_from": "admin-a"})
	if err != nil {
		t.Fatal(err)
	}
	p := platform.(*interactivePlatform)
	p.privateChats = map[string]bool{"chat-a": true}
	e := core.NewEngine("a", &providerNativeAgent{}, []core.Platform{p}, "", core.LangEnglish)
	e.SetAdminFrom("admin-a")
	e.SetRelayManager(rm)
	rm.RegisterEngine("a", e)
	p.handler = e.ReceiveMessage
	t.Cleanup(func() { _ = e.Stop() })
	rm.SetInstanceAdmins([]core.RelayInstanceAdmin{{Project: "a", Platform: "feishu", User: "admin-a"}})
	registrar := &nativeCreationRegistrar{}
	dataDir := t.TempDir()
	applied := make(chan struct{}, 2)
	err = rm.SetProjectCreation(core.ProjectCreationCallbacks{
		Options: func(agent string) (projectcreate.Options, error) {
			return config.ProjectCreationOptions(dataDir, agent)
		},
		Preview: func(plan projectcreate.Plan) (projectcreate.Plan, error) {
			return config.PreviewProjectCreation(dataDir, plan)
		},
		Apply: func(id string, spec projectcreate.Spec, credentials projectcreate.Credentials) error {
			err := config.ApplyProjectCreation(dataDir, id, spec, credentials)
			if err == nil {
				applied <- struct{}{}
			}
			return err
		},
	}, registrar, "")
	if err != nil {
		t.Fatal(err)
	}
	f := &nativeFormFixture{p: p, engine: e, key: "feishu:chat-a:admin-a"}
	start := f.command(t, "/project new")
	chosen := f.click(t, start, "/project choose", map[string]any{"agent": "native-creation"})
	if chosen.Card == nil {
		t.Fatal("agent callback lost", chosen.Toast)
	}
	details := nativeFormJSON(t, chosen.Card.Data)
	templates := nativeFormFind(details, func(v map[string]any) bool { return v["name"] == "template" })
	b, _ := json.Marshal(templates)
	if !strings.Contains(string(b), "source") || strings.Contains(string(b), "wrong-type") {
		t.Fatal("wrong template catalog", string(b))
	}
	values := map[string]any{"template": "source", "name": "created-", "bot": "Robot-", "count": "2", "start": "1", "work": "", "provider": "none"}
	preview := f.click(t, details, "/project preview", values)
	if preview.Card == nil {
		t.Fatal("preview did not reach Engine", preview.Toast)
	}
	card := nativeFormJSON(t, preview.Card.Data)
	edit := f.click(t, card, "/project edit-item", map[string]any{"item": "1"})
	if edit.Card == nil {
		t.Fatal("item edit callback lost", edit.Toast)
	}
	values["name"], values["bot"], values["model"] = "renamed", "RenamedBot", "override-model"
	saved := f.click(t, nativeFormJSON(t, edit.Card.Data), "/project save-item", values)
	if saved.Card == nil {
		t.Fatal("item save callback lost", saved.Toast)
	}
	card = nativeFormJSON(t, saved.Card.Data)
	button := nativeFormFind(card, func(v map[string]any) bool {
		value, _ := v["value"].(map[string]any)
		action, _ := value["action"].(string)
		return strings.HasPrefix(action, "cmd:/project confirm ")
	})
	if button == nil || registrar.calls.Load() != 0 {
		t.Fatal("preview authorized prematurely")
	}
	action := strings.TrimPrefix(button["value"].(map[string]any)["action"].(string), "cmd:")
	if response := f.click(t, card, action, nil); response.Card == nil {
		t.Fatal("confirm callback lost", response.Toast)
	}
	f.click(t, card, action, nil)
	for range 2 {
		select {
		case <-applied:
		case <-time.After(20 * time.Second):
			t.Fatal("native batch did not save authorized robot")
		}
	}
	data, _ := os.ReadFile(config.ConfigPath)
	if strings.Count(string(data), "native-creation-secret") != 2 || !strings.Contains(string(data), "override-model") || registrar.calls.Load() != 2 {
		t.Fatal("batch save repeated or lost settings")
	}
	batchID := strings.TrimPrefix(action, "/project confirm ")
	var restartCard map[string]any
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		restartCard = f.command(t, "/project status "+batchID)
		if nativeFormFind(restartCard, func(v map[string]any) bool {
			value, _ := v["value"].(map[string]any)
			return value["action"] == "cmd:/project restart-confirm "+batchID
		}) != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if nativeFormFind(restartCard, func(v map[string]any) bool {
		value, _ := v["value"].(map[string]any)
		return value["action"] == "cmd:/project restart-confirm "+batchID
	}) == nil {
		t.Fatal("completed native batch did not offer restart confirmation")
	}
	for deadline := time.Now().Add(3 * time.Second); restartNotices.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if restartNotices.Load() != 1 {
		t.Fatal("completed native batch did not send exactly one restart prompt", restartNotices.Load())
	}
	response := f.click(t, restartCard, "/project restart-cancel "+batchID, nil)
	cancelledJSON, _ := json.Marshal(response.Card)
	if response.Card == nil || !strings.Contains(string(cancelledJSON), "Immediate restart cancelled") {
		t.Fatal("native restart cancellation did not preserve pending activation")
	}
	response = f.click(t, restartCard, "/project restart-confirm "+batchID, nil)
	cancelledJSON, _ = json.Marshal(response.Card)
	if response.Card == nil || !strings.Contains(string(cancelledJSON), "Immediate restart cancelled") {
		t.Fatal("old confirmation overrode the saved cancellation")
	}
	after, _ := os.ReadFile(config.ConfigPath)
	if string(after) != string(data) || registrar.calls.Load() != 2 {
		t.Fatal("restart prompt changed the saved batch or repeated registration")
	}
}
