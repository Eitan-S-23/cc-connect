package antigravity

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/stretchr/testify/assert"
)

func TestAntigravityCatalogAndTurnFlags(t *testing.T) {
	if os.Getenv("CC_AGY_TURN_FIXTURE") == "1" {
		i := slices.Index(os.Args, "--")
		if i < 0 {
			os.Exit(2)
		}
		args := os.Args[i+1:]
		if args[len(args)-1] == "/effort" {
			idx := slices.Index(args, "--effort")
			if idx < 0 || idx+1 >= len(args) {
				os.Exit(2)
			}
			if slices.Contains(args, "all-levels") && canonicalEffort(args[idx+1]) != "" {
				fmt.Printf(`{"status":"SUCCESS","response":%q,"num_turns":0}`, args[idx+1])
				os.Exit(0)
			}
			if !slices.Contains(args, "model-selected") {
				os.Exit(2)
			}
			switch args[idx+1] {
			case "max":
				fmt.Println(`{"status":"ERROR","response":"","num_turns":0,"error":"invalid model selection (--model \"model-selected\" --effort \"max\"): model-selected has no \"max\" effort (available: low, high)"}`)
				os.Exit(1)
			case "high":
				fmt.Println(`{"status":"SUCCESS","response":"high\n","num_turns":0}`)
			default:
				os.Exit(2)
			}
		} else {
			fmt.Println(strings.Join(args, " "))
		}
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{
		cmd: self, cliExtraArgs: []string{"-test.run=^TestAntigravityCatalogAndTurnFlags$", "--"},
		workDir: t.TempDir(), configEnv: []string{"CC_AGY_TURN_FIXTURE=1"},
		mode: "plan", activeIdx: 0,
		providers: []core.ProviderConfig{{Name: "profile", Model: "model-default", Models: []core.ModelOption{{Name: "model-selected", Alias: "pick"}}}},
	}
	a.SetModel("pick")
	if got := a.GetModel(); got != "model-selected" || a.GetActiveProvider().Model != "model-default" {
		t.Fatalf("runtime model=%s, provider=%+v", got, a.GetActiveProvider())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	a.SetReasoningEffort("high")
	if got := a.turnEffort(ctx, "model-selected"); got != "high" {
		t.Fatalf("saved effort did not pass a single native probe: %q", got)
	}
	if err := a.RefreshReasoningEfforts(ctx); err != nil {
		t.Fatal(err)
	}
	if got := a.AvailableReasoningEfforts(); !slices.Equal(got, []string{"low", "high"}) {
		t.Fatalf("effective efforts=%v", got)
	}
	for _, id := range []string{"", "conversation-1"} {
		s, err := a.StartSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { assert.NoError(t, s.Close()) }()
		for _, effort := range []string{"low", "high", "max"} {
			a.SetReasoningEffort(effort)
			if err := s.Send("a turn", "", nil, nil); err != nil {
				t.Fatal(err)
			}
			output := readAgyFixtureTurn(t, ctx, s)
			if !strings.Contains(output, "--model model-selected") || s.CurrentSessionID() != id ||
				(id != "" && !strings.Contains(output, "--conversation "+id)) || (id == "" && strings.Contains(output, "--conversation")) {
				t.Fatalf("turn used wrong model or conversation: %s", output)
			}
			if (effort == "max" && strings.Contains(output, "--effort")) ||
				(effort != "max" && !strings.Contains(output, "--effort "+effort)) {
				t.Fatalf("turn used wrong effort: %s", output)
			}
		}
	}
	a.SetModel("all-levels")
	if err := a.RefreshReasoningEfforts(ctx); err != nil {
		t.Fatal(err)
	}
	if got := a.AvailableReasoningEfforts(); !slices.Equal(got, effortNames) {
		t.Fatalf("effort options for a model that accepts max: %v", got)
	}
}

func readAgyFixtureTurn(t *testing.T, ctx context.Context, session core.AgentSession) string {
	t.Helper()
	var output strings.Builder
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case event := <-session.Events():
			switch event.Type {
			case core.EventError:
				t.Fatal(event.Error)
			case core.EventText:
				output.WriteString(event.Content)
			case core.EventResult:
				return output.String()
			}
		}
	}
}
