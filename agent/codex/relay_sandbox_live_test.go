package codex

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// The dedicated Actions step supplies a checksum-pinned real CLI. No provider
// request or model generation occurs: command/exec exercises its OS sandbox.
func TestRelayCodexRealSandbox(t *testing.T) {
	bin := os.Getenv("CC_TEST_CODEX_BIN")
	if bin == "" {
		t.Skip("requires the dedicated real-sandbox CI step")
	}
	if runtime.GOOS == "windows" {
		testRelayCodexWindowsSandbox(t, bin)
		return
	}
	if runtime.GOOS != "linux" {
		t.Fatal("real sandbox contract targets Linux and Windows")
	}
	for _, preset := range []string{core.RelayReadOnly, core.RelayWorkspace} {
		t.Run(preset, func(t *testing.T) {
			workspace, outside := t.TempDir(), t.TempDir()
			a := &Agent{workDir: workspace, codexHome: t.TempDir(), cmd: bin, backend: "exec", activeIdx: -1, model: "sandbox-contract"}
			clone, err := a.NewRelayExecutionAgent(preset)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = clone.Stop() })
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			session, err := clone.StartSession(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			s := session.(*appServerSession)
			policy := relaySandboxPolicy{Type: "readOnly", NetworkAccess: false, WritableRoots: []string{}, ExcludeSlashTmp: true, ExcludeTmpdirEnvVar: true}
			if preset == core.RelayWorkspace {
				policy.Type = "workspaceWrite"
			}
			command := func(path string) int {
				var response struct {
					ExitCode int    `json:"exitCode"`
					Stderr   string `json:"stderr"`
				}
				err := s.request("command/exec", map[string]any{"command": []string{"/bin/sh", "-c", "printf sandbox-contract > \"$1\"", "sh", path}, "cwd": workspace, "sandboxPolicy": policy, "timeoutMs": 10000}, &response)
				if err != nil {
					t.Fatal(err)
				}
				return response.ExitCode
			}
			outsideFile := filepath.Join(outside, "forbidden")
			if code := command(outsideFile); code == 0 {
				t.Fatal("sandbox allowed a write outside the selected workspace")
			}
			if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
				t.Fatal("outside write reached disk")
			}
			inside := filepath.Join(workspace, "inside")
			code := command(inside)
			if preset == core.RelayReadOnly {
				if code == 0 {
					t.Fatal("read-only task wrote workspace")
				}
				if _, err := os.Stat(inside); !os.IsNotExist(err) {
					t.Fatal("read-only write reached disk")
				}
			} else {
				if code != 0 {
					t.Fatal("workspace sandbox did not permit workspace write")
				}
				b, err := os.ReadFile(inside)
				if err != nil || string(b) != "sandbox-contract" {
					t.Fatal("workspace write missing", err)
				}
			}
		})
	}
}

func testRelayCodexWindowsSandbox(t *testing.T, bin string) {
	t.Helper()
	for _, preset := range []string{core.RelayReadOnly, core.RelayWorkspace} {
		t.Run(preset, func(t *testing.T) {
			workspace, outside := t.TempDir(), t.TempDir()
			readPath := filepath.Join(workspace, "readable.txt")
			if err := os.WriteFile(readPath, []byte("sandbox-readable"), 0600); err != nil {
				t.Fatal(err)
			}
			a := &Agent{workDir: workspace, codexHome: t.TempDir(), cmd: bin, backend: "exec", activeIdx: -1, model: "sandbox-contract"}
			clone, err := a.NewRelayExecutionAgent(preset)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = clone.Stop() })
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			session, err := clone.StartSession(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = session.Close() })
			s := session.(*appServerSession)
			policy := relaySandboxPolicy{Type: "readOnly", NetworkAccess: false, WritableRoots: []string{}, ExcludeSlashTmp: true, ExcludeTmpdirEnvVar: true}
			if preset == core.RelayWorkspace {
				policy.Type = "workspaceWrite"
			}
			run := func(command []string) (int, string) {
				var response struct {
					ExitCode int    `json:"exitCode"`
					Stdout   string `json:"stdout"`
					Stderr   string `json:"stderr"`
				}
				if err := s.request("command/exec", map[string]any{"command": command, "cwd": workspace, "sandboxPolicy": policy, "timeoutMs": 10000}, &response); err != nil {
					t.Fatal(err)
				}
				return response.ExitCode, response.Stdout + response.Stderr
			}
			code, output := run([]string{"cmd.exe", "/d", "/c", "type " + readPath})
			if code != 0 || !strings.Contains(output, "sandbox-readable") {
				t.Fatalf("read-only command failed: code=%d output=%q", code, output)
			}
			outsideFile := filepath.Join(outside, "forbidden.txt")
			if code, _ := run([]string{"cmd.exe", "/d", "/c", "echo sandbox-contract>" + outsideFile}); code == 0 {
				t.Fatal("Windows sandbox allowed a write outside the selected workspace")
			}
			if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
				t.Fatal("outside write reached disk")
			}
			inside := filepath.Join(workspace, "inside.txt")
			code, _ = run([]string{"cmd.exe", "/d", "/c", "echo sandbox-contract>" + inside})
			if preset == core.RelayReadOnly {
				if code == 0 {
					t.Fatal("read-only Windows sandbox wrote into the workspace")
				}
				if _, err := os.Stat(inside); !os.IsNotExist(err) {
					t.Fatal("read-only write reached disk")
				}
				return
			}
			if code != 0 {
				t.Fatal("workspace Windows sandbox did not permit a workspace write")
			}
			if _, err := os.Stat(inside); err != nil {
				t.Fatal("workspace write missing", err)
			}
		})
	}
}
