package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func nativeRetrySmokeArgs(baseURL string) []string {
	// History maintenance does not need plugin bootstrap or update downloads.
	return []string{"-c", fmt.Sprintf("model_providers.retry_smoke.base_url=%q", baseURL),
		"-c", "model_providers.retry_smoke.request_max_retries=0", "-c", "model_providers.retry_smoke.stream_max_retries=0",
		"-c", "model_providers.retry_smoke.name=\"local-fixture\"", "-c", "model_providers.retry_smoke.wire_api=\"responses\"",
		"-c", "model_providers.retry_smoke.env_key=\"OPENAI_API_KEY\"", "-c", "model_providers.retry_smoke.requires_openai_auth=false",
		"-c", "model_providers.retry_smoke.supports_websockets=false", "-c", "features.shell_snapshot=false", "-c", "features.shell_tool=false",
		"-c", "analytics.enabled=false", "-c", "feedback.enabled=false",
		"-c", "features.plugins=false", "-c", "features.plugin_discovery_prefetch=false", "-c", "features.recommended_plugins=false",
		"-c", "features.apps=false", "-c", "plugins._default.enabled=false", "-c", "check_for_update_on_startup=false"}
}

func TestRetryHistoryNativeSmokeDisablesBackgroundPluginDiscovery(t *testing.T) {
	args := nativeRetrySmokeArgs("http://127.0.0.1:1/v1")
	settings := make(map[string]bool)
	for i := 0; i+1 < len(args); i += 2 {
		if args[i] != "-c" {
			t.Fatal("unexpected native smoke argument")
		}
		settings[args[i+1]] = true
	}
	for _, setting := range []string{"features.plugins=false", "features.plugin_discovery_prefetch=false", "features.recommended_plugins=false",
		"features.apps=false", "plugins._default.enabled=false", "check_for_update_on_startup=false"} {
		if !settings[setting] {
			t.Error("native history fixture must disable unrelated background work:", setting)
		}
	}
}

func TestRetryHistoryNativeCodexResumesShortenedInputsWithoutWorkPrompt(t *testing.T) {
	cli := os.Getenv("CC_RETRY_NATIVE_CODEX")
	if cli == "" {
		t.Skip("real native CLI is required by the dedicated release gate")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("native smoke requires an explicit CLI path")
	}
	var networkRequests, failedTurn atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		n := networkRequests.Add(1)
		var body struct{ Model string }
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "gpt-5.4" {
			t.Errorf("unexpected local model request: %q", body.Model)
		}
		if failedTurn.Load() != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			if _, err := fmt.Fprint(w, "{\"error\":{\"code\":\"rate_limit_exceeded\",\"message\":\"HTTP 429 Too Many Requests\"}}"); err != nil {
				t.Errorf("write local rate limit: %v", err)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_%d\",\"status\":\"in_progress\"}}\n\n"+
			"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"id\":\"msg_%d\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"fixture answer\",\"annotations\":[]}]}}\n\n"+
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"status\":\"completed\"}}\n\n", n, n, n); err != nil {
			t.Errorf("write local response stream: %v", err)
		}
	}))
	defer server.Close()
	args := nativeRetrySmokeArgs(server.URL + "/v1")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	home, work := t.TempDir(), t.TempDir()
	start := func(id string) *appServerSession {
		t.Helper()
		s, err := newAppServerSession(ctx, cli, args, "stdio://", work, "gpt-5.4", "low", "relay-readonly", id, "", "retry_smoke",
			[]string{"OPENAI_API_KEY=local-test-only", "CODEX_API_KEY=local-test-only"}, home, "", "", "", 0)
		if err != nil {
			t.Fatal("real native start/resume failed", err)
		}
		var config struct {
			Config struct{ Features map[string]json.RawMessage }
		}
		if err := s.requestContext(ctx, "config/read", map[string]any{"includeLayers": false}, &config, 10*time.Second); err != nil {
			t.Fatal("read isolated native configuration", err)
		}
		for _, feature := range []string{"plugins", "plugin_discovery_prefetch", "recommended_plugins", "apps"} {
			value, exists := config.Config.Features[feature]
			var enabled bool
			if !exists || json.Unmarshal(value, &enabled) != nil || enabled {
				t.Fatal("native history fixture background feature was not disabled:", feature)
			}
		}
		return s
	}
	s := start("")
	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()
	id := s.CurrentSessionID()
	if id == "" {
		t.Fatal("real native start returned no thread")
	}
	send := func(prompt string, fail bool) {
		t.Helper()
		if err := s.Send(prompt, "local-smoke", nil, nil); err != nil {
			t.Fatal("send local fixture turn", err)
		}
		for {
			select {
			case event, ok := <-s.Events():
				if !ok {
					t.Fatal("native fixture ended before terminal result")
				}
				if event.Type == core.EventError {
					if _, recognized := core.RateLimitRetryDelay(event.Error); !fail || !recognized || event.Synthetic {
						t.Fatal("unexpected native terminal failure", event.Error)
					}
					if err := s.PrepareRetry(ctx); err != nil {
						t.Fatal("native failure did not settle", err)
					}
					return
				}
				if event.Type == core.EventResult && event.Done {
					if fail {
						t.Fatal("local HTTP 429 became native success")
					}
					return
				}
			case <-ctx.Done():
				t.Fatal("timed out waiting for local native turn")
			}
		}
	}
	send("seed", false)
	request := core.RetryHistoryRequest{NativeTerminal: true}
	for i := 0; i < 4; i++ {
		cp, err := s.CaptureRetryHistory(ctx, "\u4f60\u597d")
		if err != nil {
			t.Fatal("real native checkpoint", err)
		}
		cp.ChainID, cp.AttemptID = "native-smoke-chain", fmt.Sprintf("native-attempt-%d", i)
		cp.LocalInputID, cp.LocalInputDigest = fmt.Sprintf("native-local-input-%d", i), core.RecoveryContextDigest("\u4f60\u597d")
		cp.KeepRequest = i == 0
		if i < 3 {
			failedTurn.Store(1)
			send("\u4f60\u597d", true)
			cp.FailureKind = "rate_limit"
			request.Failed = append(request.Failed, cp)
		} else {
			failedTurn.Store(0)
			send("\u4f60\u597d", false)
			cp.Succeeded = true
			request.Succeeded = cp
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	settled, err := s.CaptureRetryHistory(ctx, "")
	if err != nil {
		t.Fatal("capture real settled native history after teardown", err)
	}
	request.Settled = &settled
	s = nil
	name := findSessionFile(id, home)
	original, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	beforeMaintenance := networkRequests.Load()
	if beforeMaintenance != 5 {
		t.Fatal("fixture should send exactly five local model requests", beforeMaintenance)
	}
	if info, err := os.Stat(filepath.Join(home, contextProjectionDatabase)); err != nil || info.Size() == 0 {
		t.Fatal("real native fixture did not create its SQLite projection", err)
	}
	a := &Agent{codexHome: home, workDir: work}
	result, err := a.CleanRetryHistory(ctx, id, request)
	if err != nil || result.Requests != 2 || result.Bytes != 10 {
		t.Fatal("real emitted native history was not cleaned", result, err)
	}
	if len(result.LocalHistoryEdits) != 2 {
		t.Fatal("real native cleanup did not authorize the two exact local automatic inputs", result.LocalHistoryEdits)
	}
	for i, edit := range result.LocalHistoryEdits {
		if edit.EntryID != fmt.Sprintf("native-local-input-%d", i+1) || edit.AttemptID != fmt.Sprintf("native-attempt-%d", i+1) || edit.Role != "user" || edit.Content != "" || edit.BeforeDigest != core.RecoveryContextDigest("\u4f60\u597d") {
			t.Fatal("real native cleanup authorized an original, successful or unrelated local record", edit)
		}
	}
	after, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	beforeLines, afterLines := bytes.SplitAfter(original, []byte{'\n'}), bytes.SplitAfter(after, []byte{'\n'})
	if len(beforeLines) != len(afterLines) {
		t.Fatal("cleanup changed native record count")
	}
	for i := range beforeLines {
		if len(beforeLines[i]) != len(afterLines[i]) {
			t.Fatal("cleanup changed native record offsets", i)
		}
	}
	backup, err := os.ReadFile(result.BackupPath)
	if err != nil || !bytes.Equal(backup, original) {
		t.Fatal("real native history backup was not exact", err)
	}
	s = start(id)
	var response struct {
		Thread struct {
			ID    string
			Turns []struct {
				Items []struct {
					Type    string
					Content []struct{ Type, Text string }
				}
			}
		}
	}
	if err := s.requestContext(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": true}, &response, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, turn := range response.Thread.Turns {
		for _, item := range turn.Items {
			if strings.EqualFold(item.Type, "userMessage") {
				for _, part := range item.Content {
					if part.Type == "text" {
						counts[part.Text]++
					}
				}
			}
		}
	}
	if response.Thread.ID != id || s.CurrentSessionID() != id || counts["."] != 2 || counts["\u4f60\u597d"] != 2 || counts["seed"] != 1 {
		t.Fatal("real native read did not preserve original ID and shortened inputs", counts)
	}
	if networkRequests.Load() != beforeMaintenance {
		t.Fatal("maintenance sent a model work request")
	}
}

func waitNativeRetryFixture(t *testing.T, ctx context.Context, session *appServerSession, failed bool) {
	t.Helper()
	for {
		select {
		case event, ok := <-session.Events():
			if !ok {
				t.Fatal("native retry fixture ended before a terminal result")
			}
			if event.Type == core.EventError {
				if _, recognized := core.RateLimitRetryDelay(event.Error); !failed || !recognized || event.Synthetic {
					t.Fatal("unexpected native fixture error", event.Error)
				}
				if err := session.PrepareRetry(ctx); err != nil {
					t.Fatal("native failure did not settle", err)
				}
				return
			}
			if event.Type == core.EventResult && event.Done {
				if failed || event.Synthetic {
					t.Fatal("unconfirmed native terminal result")
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for native retry fixture")
		}
	}
}

func TestRetryHistoryNativeCodexSteeredSuccessPreservesSupplement(t *testing.T) {
	cli := os.Getenv("CC_RETRY_NATIVE_CODEX")
	if cli == "" {
		t.Skip("real native CLI is required by the dedicated release gate")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("native smoke requires an explicit CLI path")
	}
	var requests atomic.Int32
	var fail, hold atomic.Bool
	entered, release := make(chan struct{}, 1), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		n := requests.Add(1)
		if fail.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			if _, err := fmt.Fprint(w, `{"error":{"code":"rate_limit_exceeded","message":"HTTP 429 Too Many Requests"}}`); err != nil {
				t.Errorf("write fixture failure: %v", err)
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_%d\",\"status\":\"in_progress\"}}\n\n", n); err != nil {
			t.Errorf("write fixture start: %v", err)
			return
		}
		if hold.CompareAndSwap(true, false) {
			w.(http.Flusher).Flush()
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if _, err := fmt.Fprintf(w,
			"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"id\":\"msg_%d\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"fixture answer\",\"annotations\":[]}]}}\n\n"+
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"status\":\"completed\"}}\n\n", n, n); err != nil {
			t.Errorf("write fixture completion: %v", err)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	home, work := t.TempDir(), t.TempDir()
	args := nativeRetrySmokeArgs(server.URL + "/v1")
	start := func(id string) *appServerSession {
		t.Helper()
		s, err := newAppServerSession(ctx, cli, args, "stdio://", work, "gpt-5.4", "low", "relay-readonly", id, "", "retry_smoke",
			[]string{"OPENAI_API_KEY=local-test-only", "CODEX_API_KEY=local-test-only"}, home, "", "", "", 0)
		if err != nil {
			t.Fatal("start/resume native steering fixture", err)
		}
		return s
	}
	s := start("")
	defer func() {
		if s != nil {
			_ = s.Close()
		}
	}()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	if err := s.Send("seed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	waitNativeRetryFixture(t, ctx, s, false)
	id := s.CurrentSessionID()
	prompt := strings.Repeat("original retry requirement ", 5)
	request := core.RetryHistoryRequest{NativeTerminal: true}
	for i := 0; i < 3; i++ {
		checkpoint, err := s.CaptureRetryHistory(ctx, prompt)
		if err != nil {
			t.Fatal("capture steering fixture", err)
		}
		checkpoint.ChainID, checkpoint.AttemptID = "native-steered-chain", fmt.Sprintf("steered-attempt-%d", i)
		checkpoint.KeepRequest = i == 0
		fail.Store(i < 2)
		hold.Store(i == 2)
		if err := s.Send(prompt, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			waitNativeRetryFixture(t, ctx, s, true)
			checkpoint.FailureKind = "rate_limit"
			request.Failed = append(request.Failed, checkpoint)
			continue
		}
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("native successful turn did not reach local API")
		}
		if sent, err := s.SteerUserInput("keep native manual supplement"); err != nil || !sent {
			t.Fatal("native same-turn steering was not accepted", err)
		}
		close(release)
		waitNativeRetryFixture(t, ctx, s, false)
		checkpoint.Succeeded = true
		request.Succeeded = checkpoint
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	settled, err := s.CaptureRetryHistory(ctx, "")
	if err != nil {
		t.Fatal("capture settled steering fixture", err)
	}
	request.Settled = &settled
	s = nil
	beforeRequests := requests.Load()
	a := &Agent{codexHome: home, workDir: work}
	result, err := a.CleanRetryHistory(ctx, id, request)
	if err != nil || result.Requests != 1 || result.Bytes <= 0 {
		t.Fatal("real same-turn supplement prevented retry cleanup", result, err)
	}
	s = start(id)
	var response struct {
		Thread struct {
			ID    string
			Turns []struct {
				Items []struct {
					Type    string
					Content []struct{ Type, Text string }
				}
			}
		}
	}
	if err := s.requestContext(ctx, "thread/read", map[string]any{"threadId": id, "includeTurns": true}, &response, 10*time.Second); err != nil {
		t.Fatal("read cleaned steering fixture", err)
	}
	counts := make(map[string]int)
	for _, turn := range response.Thread.Turns {
		for _, item := range turn.Items {
			if strings.EqualFold(item.Type, "userMessage") {
				for _, part := range item.Content {
					if part.Type == "text" {
						counts[part.Text]++
					}
				}
			}
		}
	}
	if response.Thread.ID != id || s.CurrentSessionID() != id || counts["keep native manual supplement"] != 1 || counts[prompt] != 2 || counts["[retry]"] != 1 || requests.Load() != beforeRequests {
		t.Fatal("maintenance lost input/ID or sent model work", counts)
	}
}
