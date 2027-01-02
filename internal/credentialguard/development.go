package credentialguard

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const toolDir = "/run/cc-tools"

// Give libc and language runtimes just the identity used in the namespace.
// The two small records fit in empty pipes and never touch a host file.
func addIdentity(cmd *exec.Cmd, args []string, uid, gid int) ([]string, error) {
	for _, entry := range []struct{ path, record string }{
		{"/etc/passwd", fmt.Sprintf("cc:x:%d:%d:CC Connect:%s:/bin/sh\n", uid, gid, Home)},
		{"/etc/group", fmt.Sprintf("cc:x:%d:\n", gid)},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, ErrUnavailable
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, r)
		_, err = io.WriteString(w, entry.record)
		if closeErr := w.Close(); err != nil || closeErr != nil {
			return nil, ErrUnavailable
		}
		args = append(args, "--ro-bind-data", fmt.Sprint(2+len(cmd.ExtraFiles)), entry.path)
	}
	return args, nil
}

type toolMount struct{ src, dst string }

// The daemon PATH is used for discovery only. A development tool must not
// create an unmasked alias of a workspace, grant, account or private file.
func (c Config) toolExclusions(work string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return []string{"/"}
	}
	paths := []string{home, work, c.DataDir, os.Getenv("CODEX_HOME"), os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("GH_CONFIG_DIR")}
	paths = append(paths, c.PrivatePaths...)
	paths = append(paths, c.Access.PrivateRoots...)
	for _, d := range c.Access.Directories {
		paths = append(paths, d.Path)
	}
	var roots []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		real, err := canonical(p)
		if os.IsNotExist(err) {
			real, err = filepath.Abs(p)
		}
		if err != nil {
			return []string{"/"}
		}
		roots = append(roots, real)
	}
	return roots
}

func toolSource(file string, excluded []string) bool {
	real, err := canonical(file)
	if err != nil || real != file {
		return false
	}
	for _, root := range excluded {
		if contains(file, root) || contains(root, file) {
			return false
		}
	}
	for _, part := range strings.Split(file, "/") {
		if slices.Contains(hidden, part) {
			return false
		}
	}
	for current := file; ; current = filepath.Dir(current) {
		fi, err := os.Lstat(current)
		if err != nil || (!fi.IsDir() && !fi.Mode().IsRegular()) || fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
			return false
		}
		if fi.Mode().Perm()&0022 != 0 && (current == file || !fi.IsDir() || fi.Mode()&os.ModeSticky == 0) {
			return false
		}
		if current == "/" {
			return true
		}
	}
}

func nativeProgram(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0111 == 0 {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var magic [4]byte
	_, err = io.ReadFull(f, magic[:])
	return err == nil && string(magic[:]) == "\x7fELF"
}

// Use only known parts of standalone Node.js and Go distributions. Bind no
// PATH directory, npm prefix, home, user configuration or package cache.
func developmentTools(excluded []string) []toolMount {
	prefix := func(name string) string {
		path, err := exec.LookPath(name)
		if err != nil || !filepath.IsAbs(path) {
			return ""
		}
		path, err = canonical(path)
		if err != nil || !strings.HasSuffix(path, "/bin/"+name) || !toolSource(path, excluded) || !nativeProgram(path) {
			return ""
		}
		if slices.ContainsFunc(runtimeMounts, func(dir string) bool { return contains(dir, path) }) {
			return ""
		}
		return filepath.Dir(filepath.Dir(path))
	}
	var files []toolMount
	// The destination is fixed. Skip a package in full if any component
	// is absent, is a symlink or would expose a reserved path.
	add := func(root, dest string, parts ...string) {
		var group []toolMount
		for _, part := range parts {
			src := filepath.Join(root, part)
			if !toolSource(src, excluded) {
				return
			}
			target := filepath.Join(dest, part)
			if part == "bin/npm-cli.js" {
				target = filepath.Join(dest, "bin/npm")
			}
			group = append(group, toolMount{src, target})
		}
		files = append(files, group...)
	}
	if root := prefix("node"); root != "" {
		add(root, toolDir, "bin/node")
		npm := filepath.Join(root, "lib/node_modules/npm")
		if p, err := exec.LookPath("npm"); err == nil {
			if bin, err := canonical(p); err == nil && bin == filepath.Join(npm, "bin/npm-cli.js") {
				add(npm, toolDir+"/npm", "bin/npm-cli.js", "lib", "node_modules", "package.json")
			}
		}
	}
	if root := prefix("go"); root != "" {
		add(root, toolDir+"/go", "bin/go", "bin/gofmt", "go.env", "VERSION", "src", "lib", "pkg/include", "pkg/tool/"+runtime.GOOS+"_"+runtime.GOARCH)
	}
	return files
}

// npm's Codex launcher finds a platform package relative to its own path.
// Use that same package's executable without mounting the dependency tree.
func packagedCodex(binary string, excluded []string) string {
	const suffix = "/node_modules/@openai/codex/bin/codex.js"
	if !strings.HasSuffix(binary, suffix) {
		return binary
	}
	pkg, triple := "codex-linux-x64", "x86_64-unknown-linux-musl"
	switch runtime.GOARCH {
	case "arm64":
		pkg, triple = "codex-linux-arm64", "aarch64-unknown-linux-musl"
	case "amd64":
	default:
		return binary
	}
	root := filepath.Dir(filepath.Dir(binary))
	for _, dir := range []string{filepath.Join(root, "node_modules/@openai", pkg), filepath.Join(filepath.Dir(root), pkg), root} {
		for _, subdir := range []string{"bin", "codex"} {
			file := filepath.Join(dir, "vendor", triple, subdir, "codex")
			if toolSource(file, excluded) && nativeProgram(file) {
				return file
			}
		}
	}
	return binary
}
