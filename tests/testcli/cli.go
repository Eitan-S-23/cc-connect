// Package testcli runs native, isolated CLI fixtures by re-executing the test
// binary. Tests exercise real process I/O on Windows as well as Unix, without
// depending on a shell, an installed agent or live credentials.
package testcli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type Fixture struct {
	Args       []string
	Stdout     []string
	Stderr     string
	ExitCode   int
	CountPath  string
	GatePath   string
	RequireEnv string
	DrainStdin bool
	// RPC emits Stdout at startup, then responds to matching stdin lines.
	RPC     bool
	Replies map[string]string
}

const fixtureExecutableName = "fake-cli.exe"

// New returns a real executable with a fixture definition beside it. The
// importing test package must call Main from its TestMain.
func New(t *testing.T, fixture Fixture) string {
	t.Helper()
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), fixtureExecutableName)
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { assert.NoError(t, in.Close()) }()
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil {
		t.Fatalf("copy native fixture: %v; close: %v", copyErr, closeErr)
	}
	data, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".fixture.json", data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Keep the race detector enabled; only remove its one-second exit delay
	// from these short-lived subprocesses.
	t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
	return path
}

// Main runs the fixture when this is a copied helper executable, or the normal
// suite otherwise. No Go test flags are parsed by a fixture subprocess.
func Main(m *testing.M) int {
	path, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fixture, err := readFixture(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if fixture == nil {
		return m.Run()
	}
	code, err := run(*fixture, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return code
}

func readFixture(path string) (*Fixture, error) {
	data, err := os.ReadFile(path + ".fixture.json")
	// Test cleanup can remove the sidecar while a child is starting. A copied
	// CLI must fail rather than recursively run its parent's test suite.
	if os.IsNotExist(err) && filepath.Base(path) != fixtureExecutableName {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fixture Fixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		return nil, err
	}
	return &fixture, nil
}

func run(f Fixture, stdout, stderr io.Writer) (int, error) {
	if len(f.Args) > 0 && !slices.Equal(os.Args[1:], f.Args) {
		return 2, fmt.Errorf("unexpected fixture args: %q; want %q", os.Args[1:], f.Args)
	}
	if f.CountPath != "" {
		data, err := os.ReadFile(f.CountPath)
		if err != nil && !os.IsNotExist(err) {
			return 2, err
		}
		count := 0
		if len(data) != 0 {
			count, err = strconv.Atoi(string(data))
			if err != nil {
				return 2, err
			}
		}
		if err := os.WriteFile(f.CountPath, []byte(strconv.Itoa(count+1)), 0o600); err != nil {
			return 2, err
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for f.GatePath != "" {
		if _, err := os.Stat(f.GatePath); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return 2, err
		}
		if time.Now().After(deadline) {
			return 2, fmt.Errorf("fixture gate did not open: %s", f.GatePath)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.RequireEnv != "" && os.Getenv(f.RequireEnv) == "" {
		return 0, nil
	}
	if f.DrainStdin {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			return 2, err
		}
	}
	for _, line := range f.Stdout {
		if _, err := fmt.Fprintln(stdout, line); err != nil {
			return 2, err
		}
	}
	if f.Stderr != "" {
		if _, err := fmt.Fprintln(stderr, f.Stderr); err != nil {
			return 2, err
		}
	}
	if f.RPC {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			for key, reply := range f.Replies {
				if strings.Contains(scanner.Text(), key) {
					if _, err := fmt.Fprintln(stdout, reply); err != nil {
						return 2, err
					}
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return 2, err
		}
	}
	return f.ExitCode, nil
}
