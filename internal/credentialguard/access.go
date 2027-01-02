package credentialguard

import (
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

const (
	ShareRoot     = "/run/cc-shares"
	BridgeRoot    = "/run/cc-delivery"
	BridgeRequest = BridgeRoot + "/request"
	BridgeCLI     = "/run/cc-bin/cc-connect"
)

// Directory is selected from the project administrator's catalog. Nothing
// supplied by a card or agent is ever interpreted as a host path.
type Directory struct {
	Name     string `toml:"name"`
	Path     string `toml:"path"`
	Writable bool   `toml:"writable,omitempty"`
}

// Access is immutable for the lifetime of a protected process.
type Access struct {
	Directories        []Directory
	Hide               []string
	PrivateRoots       []string
	Handler            http.Handler
	MaxAttachmentBytes int64
	InspectTools       func(ToolReport)
}

type ToolReport struct {
	Available, Outside, Missing []string
}

func ValidDirectory(d Directory) bool {
	if d.Name == "" || len(d.Name) > 64 || !filepath.IsAbs(d.Path) || filepath.Clean(d.Path) != d.Path || d.Path == "/" || strings.IndexFunc(d.Path, unicode.IsControl) >= 0 {
		return false
	}
	for i, r := range d.Name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && (i == 0 || !strings.ContainsRune("-_.", r)) {
			return false
		}
	}
	return true
}

func ValidMask(name string) bool {
	return name != "." && filepath.IsLocal(name) && path.Clean(name) == name && !strings.Contains(name, "\\") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (c Config) validateAccess(work, home string) error {
	for _, name := range c.Access.Hide {
		if !ValidMask(name) {
			return ErrWorkspace
		}
	}
	roots := []string{work}
	for _, d := range c.Access.Directories {
		if !ValidDirectory(d) {
			return ErrWorkspace
		}
		dir, err := canonical(d.Path)
		if err != nil || dir != d.Path || !isDir(dir) || contains(dir, home) {
			return ErrWorkspace
		}
		for _, other := range roots {
			if contains(other, dir) || contains(dir, other) {
				return ErrWorkspace
			}
		}
		for _, component := range strings.Split(dir, "/") {
			if slices.Contains(hidden, component) {
				return ErrWorkspace
			}
		}
		for _, private := range append(slices.Clone(c.Access.PrivateRoots), c.DataDir, os.Getenv("CODEX_HOME"), os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("GH_CONFIG_DIR")) {
			if private == "" {
				continue
			}
			resolved, err := canonical(private)
			if os.IsNotExist(err) {
				// Reserve configured locations even before a CLI creates them.
				resolved, err = filepath.Abs(private)
			}
			if err != nil || contains(dir, resolved) || contains(resolved, dir) {
				return ErrWorkspace
			}
		}
		for _, other := range c.Access.Directories {
			if other.Name == d.Name && other.Path != d.Path {
				return ErrWorkspace
			}
		}
		// Apply the same system/runtime, binary and private path exclusions as
		// for a work tree. Do not recursively process grants.
		sub := c
		sub.WorkDir = dir
		sub.Access.Directories = nil
		if _, _, err := sub.validate(); err != nil {
			return ErrWorkspace
		}
		roots = append(roots, dir)
	}
	return nil
}

// Expose individual alternatives only if the complete target already lives
// in a trusted read-only runtime tree. Never mount the system settings folder.
func runtimeAlternatives(args []string) []string {
	for _, name := range []string{"cc", "c++", "cpp", "ld", "f77", "f95", "java", "javac", "javadoc", "jar", "jarsigner", "javap", "jlink", "jshell", "awk", "yacc", "lua", "lua-compiler", "js", "node", "python", "editor"} {
		dest := "/etc/alternatives/" + name
		target, err := canonical(dest)
		if err == nil && strings.HasPrefix(target, "/usr/") && slices.ContainsFunc(runtimeMounts, func(m string) bool { return contains(m, target) }) && trustedRunner(target) {
			args = append(args, "--symlink", target, dest)
		}
	}
	return args
}

func maskPaths(args []string, src, dst string, extra []string) ([]string, error) {
	names := append(slices.Clone(hidden), extra...)
	// Mask parent directories before descendants, even for overlapping rules.
	slices.Sort(names)
	var applied []string
	for _, name := range names {
		if slices.ContainsFunc(applied, func(p string) bool { return contains(p, name) }) {
			continue
		}
		from, to := filepath.Join(src, name), filepath.Join(dst, name)
		fi, err := os.Lstat(from)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return nil, ErrWorkspace
		}
		if real, err := canonical(from); err != nil || real != from {
			return nil, ErrWorkspace
		}
		switch {
		case fi.IsDir():
			args = append(args, "--tmpfs", to, "--remount-ro", to)
		case fi.Mode().IsRegular():
			args = append(args, "--ro-bind", "/dev/null", to)
		default:
			return nil, ErrWorkspace
		}
		applied = append(applied, name)
	}
	return args, nil
}

func (p *Process) Close() {
	if p == nil {
		return
	}
	if p.closeBridge != nil {
		p.closeBridge()
	}
	p.Proxy.Close()
}

const toolCheck = `for t in cc c++ gcc make git node npm python3 go; do
    case "$t" in
      cc|gcc) printf '#include <stdio.h>\n#include <stdint.h>\n' | "$t" -x c -fsyntax-only - ;;
      c++) printf '#include <iostream>\n' | "$t" -x c++ -fsyntax-only - ;;
      go) go version ;;
      *) "$t" --version ;;
    esac >/dev/null 2>&1 && echo "$t"
done
exit 0`

func reportTools(output string) ToolReport {
	visible := strings.Fields(output)
	var r ToolReport
	for _, name := range []string{"cc", "c++", "gcc", "make", "git", "node", "npm", "python3", "go"} {
		if slices.Contains(visible, name) {
			r.Available = append(r.Available, name)
		} else if _, err := exec.LookPath(name); err == nil {
			r.Outside = append(r.Outside, name)
		} else {
			r.Missing = append(r.Missing, name)
		}
	}
	return r
}
