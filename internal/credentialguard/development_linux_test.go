//go:build linux

package credentialguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProtectedPreflightChecksInterpreter(t *testing.T) {
	c := realGuardFixture(t)
	c.Binary = filepath.Join(t.TempDir(), "agent")
	require.NoError(t, os.WriteFile(c.Binary, []byte("#!/usr/bin/env absent-interpreter-fixture\n"), 0700))
	require.ErrorIs(t, c.Check(t.Context()), ErrRuntime)
	require.NoError(t, os.WriteFile(c.Binary, []byte(`#!/bin/sh
set -eu
test "$1" = --version
test -z "${CC_PROTECTED_API_TOKEN-}${ANTHROPIC_AUTH_TOKEN-}${CC_CONNECT_BIN-}"
test ! -w .
test ! -e /run/cc-delivery/request
`), 0700))
	require.NoError(t, c.Check(t.Context()))
}

func TestProtectedLocalIdentity(t *testing.T) {
	c := realGuardFixture(t)
	guardShell(t, c, `test "$(whoami)" = cc
test "$(id -gn)" = cc
test "$(wc -l </etc/passwd)" = 1
test "$(wc -l </etc/group)" = 1
test ! -w /etc/passwd
test ! -w /etc/group
if command -v python3 >/dev/null; then
    python3 -c 'import os,pwd,getpass; u=pwd.getpwuid(os.geteuid()); assert u.pw_name==getpass.getuser()=="cc" and u.pw_gid==os.getegid() and u.pw_dir==os.environ["HOME"]'
fi`)
}

func TestProtectedCompileWithSystemHeaders(t *testing.T) {
	c := realGuardFixture(t)
	if _, err := exec.LookPath("c++"); err != nil {
		t.Skip("requires host C and C++ compilers")
	}
	guardShell(t, c, `test ! -w /usr/include/stdio.h
printf '#include <stdio.h>\n#include <stdint.h>\nint main(void) { int32_t n=0; puts("C"); return n; }\n' | cc -x c -o a -
test "$(./a)" = C
printf '#include <iostream>\nint main() { std::cout << "C++"; }\n' | c++ -x c++ -o b -
test "$(./b)" = C++`)
}

func TestProtectedNonstandardTools(t *testing.T) {
	c := realGuardFixture(t)
	var report ToolReport
	c.Access.InspectTools = func(r ToolReport) { report = r }
	for _, tc := range []struct{ name, script string }{
		{"node", `node -e 'if (3 + 2 !== 5) process.exit(1)'`},
		{"npm", `npm --version >/dev/null`},
		{"go", `go version >/dev/null
printf 'package main\nfunc main(){}\n' > demo.go
go build -o demo demo.go
./demo`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := exec.LookPath(tc.name); err != nil {
				t.Skip("not available on host")
			}
			guardShell(t, c, tc.script)
			require.Contains(t, report.Available, tc.name)
		})
	}
}

func TestProtectedToolMountsExcludePrivateRoots(t *testing.T) {
	c := testConfig(t)
	home, shared, private, tool := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	c.Access.Directories = []Directory{{Name: "docs", Path: shared}}
	c.Access.PrivateRoots = []string{private}
	c.PrivatePaths = []string{filepath.Join(tool, "private")}
	excluded := c.toolExclusions(c.WorkDir)
	sample, err := os.ReadFile("/usr/bin/true")
	require.NoError(t, err)
	for _, dir := range []string{home, shared, private, c.WorkDir, c.DataDir, c.PrivatePaths[0], filepath.Join(tool, ".config"), tool} {
		bin := filepath.Join(dir, "bin")
		require.NoError(t, os.MkdirAll(bin, 0755))
		node := filepath.Join(bin, "node")
		require.NoError(t, os.WriteFile(node, sample, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(bin, "unrelated"), nil, 0600))
		t.Setenv("PATH", bin)
		mounts := developmentTools(excluded)
		if dir == tool {
			require.Equal(t, []toolMount{{src: node, dst: toolDir + "/bin/node"}}, mounts)
			require.NoError(t, os.Chmod(node, 0777))
			require.Empty(t, developmentTools(excluded))
		} else {
			require.Empty(t, mounts)
		}
	}
	link := filepath.Join(tool, "link")
	require.NoError(t, os.Symlink(private, link))
	require.False(t, toolSource(link, excluded))
	require.False(t, toolSource(tool, excluded))
}

func TestProtectedNpmCodexUsesOnlyMatchingNativeBinary(t *testing.T) {
	root := filepath.Join(t.TempDir(), "node_modules", "@openai", "codex")
	entry := filepath.Join(root, "bin", "codex.js")
	require.Equal(t, entry, packagedCodex(entry, nil))
	pkg, triple := "codex-linux-x64", "x86_64-unknown-linux-musl"
	switch runtime.GOARCH {
	case "arm64":
		pkg, triple = "codex-linux-arm64", "aarch64-unknown-linux-musl"
	case "amd64":
	default:
		t.Skip("no packaged binary on this architecture")
	}
	native := filepath.Join(root, "node_modules", "@openai", pkg, "vendor", triple, "bin", "codex")
	require.NoError(t, os.MkdirAll(filepath.Dir(native), 0755))
	bin, err := os.ReadFile("/usr/bin/true")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(native, bin, 0755))
	require.Equal(t, native, packagedCodex(entry, nil))
	require.Equal(t, entry, packagedCodex(entry, []string{root}))
	other := filepath.Join(root, "bin", "custom.js")
	require.Equal(t, other, packagedCodex(other, nil))
	require.NoError(t, os.WriteFile(native, []byte("#!/bin/sh\n"), 0755))
	require.Equal(t, entry, packagedCodex(entry, nil))
}
