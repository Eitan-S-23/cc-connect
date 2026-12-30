package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderQuotaSub2APICoalescesCooldownAndRetainsStale(t *testing.T) {
	var calls atomic.Int32
	var failing atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/usage" || r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("quota endpoint/auth mismatch")
		}
		if failing.Load() {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"balance":12.5,"currency":"USD"}`)
	}))
	defer server.Close()
	service := NewProviderQuotaService(server.Client())
	now := time.Now()
	service.now = func() time.Time { return now }
	c := QuotaCredentials{BaseURL: server.URL + "/v1", APIKey: "fixture-key", API: "sub2api"}
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			value, err := service.Refresh(context.Background(), c, time.Minute)
			if err != nil || value == nil || value.Remaining == nil || *value.Remaining != 12.5 || value.Used != nil || value.Unit != "USD" {
				t.Error("valid balance or unknown used quota was lost", err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal("quota was queried for each card refresh", calls.Load())
	}
	value, _ := service.Cached(c)
	*value.Remaining = 999
	value, _ = service.Cached(c)
	if *value.Remaining != 12.5 {
		t.Fatal("mutable cache snapshot escaped")
	}
	now = now.Add(61 * time.Second)
	failing.Store(true)
	value, err := service.Refresh(context.Background(), c, time.Minute)
	if err == nil || value == nil || !value.Stale || *value.Remaining != 12.5 || calls.Load() != 2 || strings.Contains(err.Error(), "fixture-key") {
		t.Fatal("quota outage invented zero or exposed credentials", value, err)
	}
	_, _ = service.Refresh(context.Background(), c, 0)
	if calls.Load() != 2 {
		t.Fatal("failed requests ignored cooldown")
	}
}

func TestProviderQuotaNewAPIExplicitUnitsAndUnlimited(t *testing.T) {
	for _, metadata := range []bool{false, true} {
		t.Run(fmt.Sprint(metadata), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/status" {
					if r.Header.Get("Authorization") != "" {
						t.Error("key sent to public metadata endpoint")
					}
					if metadata {
						_, _ = fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000,"quota_display_type":"USD"}}`)
					} else {
						_, _ = fmt.Fprint(w, `{"success":true,"data":{"quota_per_unit":500000}}`)
					}
					return
				}
				if r.URL.Path != "/api/usage/token/" || r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("incorrect New API request")
				}
				_, _ = fmt.Fprint(w, `{"success":true,"data":{"total_available":1000000,"total_used":500000,"total_granted":1500000,"unlimited_quota":true,"user_quota":2000000,"expires_at":2000000000}}`)
			}))
			defer server.Close()
			value, err := NewProviderQuotaService(server.Client()).Refresh(context.Background(), QuotaCredentials{BaseURL: server.URL, APIKey: "fixture-key", API: "newapi"}, 0)
			if err != nil || value == nil || !value.Unlimited || value.ExpiresAt.IsZero() || value.Scope != "key" {
				t.Fatal(value, err)
			}
			want := 1000000.0
			if metadata {
				want = 2
				if value.Unit != "USD" {
					t.Fatal("verified metadata ignored")
				}
			}
			if *value.Remaining != want || !metadata && value.Unit != "" {
				t.Fatal("raw New API quotas were silently treated as money", value)
			}
		})
	}
}

func TestProviderQuotaRejectsUnverifiedURLsRedirectsAndMalformedBodies(t *testing.T) {
	for _, address := range []string{"https://unknown.invalid", "http://public.invalid", "https://user:password@windhub.cc", "https://windhub.cc?key=secret", "https://windhub.cc#token"} {
		if _, _, err := quotaEndpoint(QuotaCredentials{BaseURL: address}); !errors.Is(err, errQuotaUnsupported) {
			t.Fatal("unsafe/unknown site was accepted", address)
		}
	}
	var redirected atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	defer destination.Close()
	for _, mode := range []string{"redirect", "huge", "denied", "empty", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "redirect":
					http.Redirect(w, r, destination.URL, http.StatusFound)
				case "huge":
					_, _ = fmt.Fprint(w, strings.Repeat(" ", (1<<20)+2))
				case "denied":
					_, _ = fmt.Fprint(w, `{"success":false,"message":"fixture-key"}`)
				case "empty":
					_, _ = fmt.Fprint(w, `{}`)
				case "unknown":
					_, _ = fmt.Fprint(w, `{"unlimited":100000000}`)
				}
			}))
			defer server.Close()
			value, err := NewProviderQuotaService(server.Client()).Refresh(context.Background(), QuotaCredentials{BaseURL: server.URL, APIKey: "fixture-key", API: "sub2api"}, 0)
			if err == nil || value != nil || strings.Contains(err.Error(), "fixture-key") {
				t.Fatal("invalid quota looked successful or leaked key", value, err)
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatal("quota credentials followed a redirect")
	}
}

func TestProviderQuotaCacheIsolatedByKeyUnitAndInterface(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); _, _ = fmt.Fprint(w, `{"remaining":20}`) }))
	defer server.Close()
	service := NewProviderQuotaService(server.Client())
	for _, key := range []string{"one", "two"} {
		_, err := service.Refresh(context.Background(), QuotaCredentials{BaseURL: server.URL, APIKey: key, API: "sub2api"}, 0)
		if err != nil {
			t.Fatal(err)
		}
	}
	c := QuotaCredentials{BaseURL: server.URL, APIKey: "one", API: "sub2api", Unit: "USD", Scale: 2}
	value, err := service.Refresh(context.Background(), c, 0)
	if err != nil || *value.Remaining != 10 || calls.Load() != 3 {
		t.Fatal("quota cache crossed key/unit boundaries")
	}
	if value, _ := service.Cached(QuotaCredentials{BaseURL: server.URL, APIKey: "three", API: "sub2api"}); value != nil {
		t.Fatal("another provider's balance escaped")
	}
}

func TestProviderQuotaSettingsCASAndNativeFormToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project.json")
	ps := NewProjectStateStore(path)
	if ps.ProviderQuotaSettings() != (ProviderQuotaSettings{IntervalSeconds: 60}) {
		t.Fatal("quota should be off by default")
	}
	e := NewEngine("quota", &stubAgent{}, nil, "", LangEnglish)
	e.SetProjectStateStore(ps)
	e.SetAdminFrom("owner")
	p := &queueTestPlatform{stubPlatformEngine: &stubPlatformEngine{n: "test"}, cards: make(chan *Card, 10)}
	msg := &Message{SessionKey: "test:owner", UserID: "owner", Content: "/usage quota", ReplyCtx: "ctx"}
	card := e.quotaSettingsCard(p, msg, "")
	var form CardForm
	for _, element := range card.Elements {
		if value, ok := element.(CardForm); ok {
			form = value
		}
	}
	if !validQuotaFormID(form.ID) || !IsNativeFormCommand(strings.TrimPrefix(form.Submit.Value, "cmd:")) || !form.StackButtons {
		t.Fatal("settings save was not a native stacked form", form.ID)
	}
	for _, field := range form.Fields {
		if field.Disabled {
			t.Fatal("auto refresh cannot be chosen alongside enabling display")
		}
	}
	msg.Form = &CardFormSubmission{ID: form.ID, Values: map[string]string{"show": "on", "auto": "on", "interval": "120"}}
	e.handleQuotaSettings(p, msg, []string{"save", form.ID})
	if ps.ProviderQuotaSettings() != (ProviderQuotaSettings{Show: true, AutoRefresh: true, IntervalSeconds: 120}) {
		t.Fatal("native form did not save all controls")
	}
	before, _ := os.ReadFile(path)
	msg.UserID = "guest"
	e.handleQuotaSettings(p, msg, []string{"save", form.ID})
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("guest/stale form mutated state")
	}
	if err := ps.SetProviderQuotaSettings(ProviderQuotaSettings{IntervalSeconds: 30}, defaultProviderQuotaSettings()); !errors.Is(err, errQuotaSettingsStale) {
		t.Fatal("CAS ignored a concurrent settings change")
	}
	ps.storePath = path + "/invalid"
	current := ps.ProviderQuotaSettings()
	if err := ps.SetProviderQuotaSettings(ProviderQuotaSettings{IntervalSeconds: 30}, current); err == nil || ps.ProviderQuotaSettings() != current {
		t.Fatal("failed settings save changed runtime")
	}
}

func TestProviderQuotaAndRetryTranslationsAreComplete(t *testing.T) {
	for _, catalog := range []map[MsgKey]map[Language]string{providerQuotaMessages, retryCleanupMessages, handoffReceiptMessages} {
		for key, translations := range catalog {
			for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
				if translations[lang] == "" || NewI18n(lang).T(key) != translations[lang] {
					t.Fatal("new message has no registered translation", key, lang)
				}
			}
		}
	}
}

type quotaUsageAgent struct {
	stubAgent
	config ProviderConfig
}

func (a *quotaUsageAgent) ListProviders() []ProviderConfig    { return []ProviderConfig{a.config} }
func (a *quotaUsageAgent) GetActiveProvider() *ProviderConfig { return &a.config }
func (*quotaUsageAgent) SetActiveProvider(string) bool        { return true }
func (*quotaUsageAgent) SetProviders([]ProviderConfig)        {}
func (*quotaUsageAgent) GetUsage(context.Context) (*UsageReport, error) {
	return nil, errors.New("native usage unavailable")
}

func TestCUJ_Quota1_NativeUsageFailureDoesNotHideBalanceAndDisplayToggle(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, `{"balance":7,"used":3,"currency":"USD"}`)
	}))
	defer server.Close()
	p := &stubPlatformEngine{n: "test"}
	a := &quotaUsageAgent{config: ProviderConfig{Name: "fixture", BaseURL: server.URL, APIKey: "fixture-key", Env: map[string]string{"CC_QUOTA_API": "sub2api"}}}
	e := NewEngine("quota", a, []Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	e.SetAdminFrom("owner")
	e.SetProjectStateStore(NewProjectStateStore(filepath.Join(t.TempDir(), "project.json")))
	e.SetProviderQuotaService(NewProviderQuotaService(server.Client()))
	t.Cleanup(func() { _ = e.Stop() })
	send := func(text string) {
		e.ReceiveMessage(p, &Message{Platform: "test", SessionKey: "test:owner", UserID: "owner", Content: text, ReplyCtx: "ctx"})
	}
	send("/usage")
	if text := strings.Join(p.getSent(), "\n"); !strings.Contains(text, "native usage unavailable") || !strings.Contains(text, "7.00 USD") || !strings.Contains(text, "3.00 USD") || strings.Contains(text, "fixture-key") {
		t.Fatal("independent quota result was lost", text)
	}
	rich := e.newRichQuota(a, nil)
	if rich.line(true) != "" {
		t.Fatal("footer quota enabled itself")
	}
	send("/usage quota show on")
	for range 100 {
		if !strings.Contains(rich.line(true), "7.00 USD") {
			t.Fatal("enabled cache-backed footer is missing")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("auto-off footer repeatedly queried provider")
	}
	send("/usage quota show off")
	if rich.line(true) != "" {
		t.Fatal("display-off footer kept showing quota")
	}
}
