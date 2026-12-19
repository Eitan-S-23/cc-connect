package feishu

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chenhg5/cc-connect/core"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func toastEvent(action string) *callback.CardActionTriggerEvent {
	return &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "admin-a"},
		Action:   &callback.CallBackAction{Value: map[string]any{"action": action}},
		Context:  &callback.Context{OpenChatID: "chat-a", OpenMessageID: "old-card"},
	}}
}

func checkToast(t *testing.T, p *Platform, event *callback.CardActionTriggerEvent, kind, want string) {
	t.Helper()
	res, err := p.onCardAction(event)
	if err != nil || res == nil || res.Toast == nil || res.Card != nil {
		t.Fatalf("expected a toast: %+v, err=%v", res, err)
	}
	if res.Toast.Type != kind || res.Toast.Content != want {
		t.Errorf("got %s %q, want %s %q", res.Toast.Type, res.Toast.Content, kind, want)
	}
}

func TestCardToastFollowsProjectLanguageOnOldAndUnmarkedCards(t *testing.T) {
	f := newNativeFormFixture(t)
	invalid := toastEvent("cmd:/relay manage steer-preview")
	invalid.Event.Action.Value["language"] = "en"
	invalid.Event.Action.FormValue = map[string]any{"targets": []any{42}}
	unverified := toastEvent("cmd:/relay manage tasks")
	unverified.Event.Context = nil
	selection := toastEvent("act:/delete-mode toggle item")
	for _, tc := range []struct {
		lang core.Language
		text string
	}{
		{core.LangChinese, "已记录选择"},
		{core.LangTraditionalChinese, "已記錄選擇"},
		{core.LangJapanese, "選択を記録しました"},
		{core.LangSpanish, "Selección registrada"},
		{core.LangEnglish, "Selection recorded"},
	} {
		t.Run(string(tc.lang), func(t *testing.T) {
			if card := f.p.authenticatedCardNavHandler("act:/lang "+string(tc.lang), f.key, "admin-a"); card == nil {
				t.Fatal("language switch did not return a card")
			}
			i18n := core.NewI18n(tc.lang)
			checkToast(t, f.p.Platform, selection, "info", tc.text)
			checkToast(t, f.p.Platform, invalid, "error", i18n.T(core.MsgNativeFormInvalid))
			checkToast(t, f.p.Platform, unverified, "error", i18n.T(core.MsgNativeFormChatUnverified))
			checkToast(t, f.p.Platform, toastEvent("cmd:/relay manage node missing"), "error", i18n.T(core.MsgRelayInstanceUnavailable))
			checkToast(t, f.p.Platform, toastEvent("cmd:/relay manage node-check pause missing old"), "error", i18n.T(core.MsgRelayActionChanged))
		})
	}
	invalid.Event.Action.Value["language"] = "ja"
	checkToast(t, &Platform{}, invalid, "error", core.NewI18n(core.LangJapanese).T(core.MsgNativeFormInvalid))
	checkToast(t, f.p.Platform, invalid, "error", core.NewI18n(core.LangEnglish).T(core.MsgNativeFormInvalid))
}

type toastClient struct{ body string }

func (c *toastClient) Do(req *http.Request) (*http.Response, error) {
	result := `{"code":0}`
	if strings.Contains(req.URL.Path, "tenant_access_token") {
		result = `{"code":0,"expire":7200,"tenant_access_token":"fixture"}`
	} else {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		c.body = string(data)
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(result))}, nil
}

func TestCardToastSlowCallbacksUseCurrentProjectLanguage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &toastClient{}
		p := &Platform{platformName: "feishu", client: lark.NewClient("toast-test", "fixture", lark.WithHttpClient(client)), privateChats: map[string]bool{"chat-a": true}}
		e := core.NewEngine("a", &readinessRelayAgent{session: &readinessRelaySession{}}, []core.Platform{p}, "", core.LangChinese)
		e.OnPlatformReady(p)
		defer func() {
			if err := e.Stop(); err != nil {
				t.Errorf("stop test engine: %v", err)
			}
		}()
		p.authenticatedCardNavHandler = func(action, key, user string) *core.Card {
			time.Sleep(cardNavTimeout + time.Second)
			return nil
		}
		checkToast(t, p, toastEvent("nav:/list"), "info", "加载中...")
		// No handler response: the initial toast and the later timeout reply
		// must each use the language selected at delivery time.
		checkToast(t, p, toastEvent("cmd:/relay manage tasks"), "info", core.NewI18n(core.LangChinese).T(core.MsgNativeFormPending))
		e.ReloadProjectPreferences(core.LangJapanese, "voice_only")
		time.Sleep(2*time.Minute + time.Second)
		synctest.Wait()
		if !strings.Contains(client.body, core.NewI18n(core.LangJapanese).T(core.MsgNativeFormTimeout)) {
			t.Errorf("timeout reply did not follow the language change: %s", client.body)
		}
	})
}
