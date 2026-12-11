package antigravity

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestAgyAutomaticModelRoute(t *testing.T) {
	if os.Getenv("CC_AGY_ROUTE_FIXTURE") == "1" {
		if os.Args[len(os.Args)-1] == "models" {
			data, err := os.ReadFile(os.Getenv("CC_AGY_ROUTE_CATALOG"))
			if err != nil || string(data) == "FAIL" {
				os.Exit(1)
			}
			fmt.Print(string(data))
			os.Exit(0)
		}
		if os.Args[len(os.Args)-1] == "/effort" {
			i := slices.Index(os.Args, "--model")
			if i < 0 || i+1 >= len(os.Args) {
				os.Exit(2)
			}
			if os.Args[i+1] == "native-base" || strings.Contains(os.Args[i+1], "://") {
				fmt.Println(`{"status":"SUCCESS","num_turns":0,"response":"high"}`)
				os.Exit(0)
			}
			fmt.Println(`{"status":"ERROR","num_turns":0,"error":"invalid model selection (--model): model is not recognized as a known model or custom model in settings"}`)
			os.Exit(1)
		}
		fmt.Println(strings.Join(os.Args, " "))
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	catalog := filepath.Join(dir, "native-catalog.txt")
	if err = os.WriteFile(catalog, []byte("native-base-high\tNative base high\nnative-new\tNative new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &Agent{cmd: self, cliExtraArgs: []string{"-test.run=^TestAgyAutomaticModelRoute$", "--"}, workDir: dir, activeIdx: 0, configEnv: []string{"CC_AGY_ROUTE_FIXTURE=1", "CC_AGY_ROUTE_CATALOG=" + catalog}, providers: []core.ProviderConfig{{Name: "gateway", BaseURL: "http://127.0.0.1:1", APIKey: "fixture", Models: []core.ModelOption{{Name: "grok4.7", Alias: "grok"}}}}}
	a.mu.RLock()
	command := a.catalogCommandLocked()
	a.mu.RUnlock()
	for _, test := range []struct{ model, want string }{{"native-new", "native-new"}, {"native-base", "native-base"}, {"grok4.7", "gemini-api://grok4.7"}, {"gemini-api://grok4.7", "gemini-api://grok4.7"}, {"other://explicit", "other://explicit"}} {
		got, err := a.routeModel(t.Context(), test.model, command)
		if err != nil || got != test.want {
			t.Fatalf("route %s: %s, %v", test.model, got, err)
		}
	}
	a.SetModel("grok")
	s, err := a.StartSession(t.Context(), "original-conversation")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err = s.Send("one turn", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	text := readAgyFixtureTurn(t, t.Context(), s)
	if !strings.Contains(text, "--model gemini-api://grok4.7") || !strings.Contains(text, "--conversation original-conversation") || a.GetModel() != "grok4.7" {
		t.Fatal("invocation route changed UI model or original conversation", text)
	}
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if _, err := a.routeModel(context.Background(), "concurrent", command); err != nil {
				t.Error(err)
			}
		}()
	}
	workers.Wait()
	if err = os.WriteFile(catalog, []byte("grok4.7\tNow supported\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.invalidateNativeModels()
	if got, err := a.routeModel(t.Context(), "grok4.7", command); err != nil || got != "grok4.7" {
		t.Fatal("native refresh retained an obsolete custom route", got, err)
	}
	if err = os.WriteFile(catalog, []byte("FAIL"), 0600); err != nil {
		t.Fatal(err)
	}
	a.invalidateNativeModels()
	if got, err := a.routeModel(t.Context(), "grok4.7", command); err != nil || got != "grok4.7" {
		t.Fatal("transient catalog failure erased the last good catalog", got, err)
	}
	other := &Agent{}
	if _, err := other.routeModel(t.Context(), "grok4.7", command); err == nil {
		t.Fatal("an unavailable catalog classified every model as custom")
	}
}
