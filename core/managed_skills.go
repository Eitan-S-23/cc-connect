package core

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// Discovery roots can include repositories, plugins and other agents' homes.
// Only an adapter can opt in to a specific writable native user directory.
type ManagedSkillProvider interface {
	ManagedSkillDir(provider string) string
}

type ManagedSkills struct {
	mu      sync.Mutex
	version string
	roots   map[string]map[string]string
}

func NewManagedSkills(version string) *ManagedSkills {
	return &ManagedSkills{version: version, roots: make(map[string]map[string]string)}
}

var bridgeSkills = []Skill{
	{Name: "cc-connect", Description: "Send chat attachments and messages or schedule reminders and jobs in a CC Connect session.", Prompt: "Use cc-connect skills get cc-connect for the current chat tools."},
	{Name: "cc-connect-relay", Description: "Delegate to bound agents, coordinate workers, supervise questions, queue follow-ups and recover CC Connect tasks.", Prompt: "Use cc-connect skills get relay, then --reference delegation, worker, permissions, queue or recovery as needed. Claude currently supports only --limit full (inherited native permissions), not --limit readonly or --limit workspace. Check capabilities and existing authorization first. Full does not expand the authorized task scope; never silently broaden after rejection."},
}

func bridgeSkillBody(s Skill) string {
	return "---\nname: " + s.Name + "\ndescription: " + s.Description + "\n---\n\n" + s.Prompt + " Only in a CC Connect chat with the injected project and session. Prefer the executable at CC_CONNECT_BIN to an older cc-connect on PATH. Never print credentials or session keys. Do not perform unrequested actions.\n"
}

const skillMarker = "<!-- cc-connect-managed:v1 sha256="

func managedSkillBytes(skill Skill, version string) []byte {
	body := bridgeSkillBody(skill) + fmt.Sprintf("\n<!-- release: %q -->\n", version)
	return []byte(fmt.Sprintf("%s%s%x -->\n", body, skillMarker, sha256.Sum256([]byte(body))))
}

func unmodifiedSkill(data []byte) bool {
	body, footer, ok := bytes.Cut(data, []byte(skillMarker))
	return ok && string(footer) == fmt.Sprintf("%x -->\n", sha256.Sum256(body))
}

func (e *Engine) EnableManagedSkills(m *ManagedSkills) {
	e.managedSkills = m
	e.skills.mu.Lock()
	e.skills.bundled = true
	e.skills.cache = nil
	e.skills.mu.Unlock()
	m.ensure(e.agent, "", false)
}

func nativeSkillDir(agent Agent, provider string) string {
	target, ok := agent.(ManagedSkillProvider)
	if !ok {
		return ""
	}
	root := target.ManagedSkillDir(provider)
	if !filepath.IsAbs(root) || filepath.Base(root) != "skills" {
		return ""
	}
	root = filepath.Clean(root)
	if filepath.Dir(root) == filepath.Dir(filepath.Dir(root)) {
		return ""
	}
	if w, ok := agent.(interface{ GetWorkDir() string }); ok {
		if work, err := filepath.Abs(w.GetWorkDir()); err == nil && (work == filepath.Dir(root) || runtime.GOOS == "windows" && strings.EqualFold(work, filepath.Dir(root))) {
			return ""
		}
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(root)
	}
	return root
}

func (m *ManagedSkills) ensure(agent Agent, provider string, refresh bool) map[string]string {
	root := nativeSkillDir(agent, provider)
	return m.ensureRoot(agent, root, refresh)
}

func (m *ManagedSkills) ensureRoot(agent Agent, root string, refresh bool) map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if previous := m.roots[root]; previous != nil && !refresh {
		return previous
	}
	result := make(map[string]string)
	for _, skill := range bridgeSkills {
		status := "embedded"
		if root != "" {
			var err error
			status, err = installBridgeSkill(root, skill, m.version)
			if err != nil {
				status = "unavailable"
				slog.Warn("managed skill unavailable; using embedded guide", "skill", skill.Name, "agent", agent.Name(), "error", err)
			} else if status == "custom" {
				slog.Info("keeping custom skill; built-in guide available via skills get", "skill", skill.Name, "agent", agent.Name())
			}
		}
		result[skill.Name] = status
	}
	m.roots[root] = result
	return result
}

// Pin the nearest existing ancestor, then open one directory at a time. Never
// follow a symlink from a native skill into another project or plugin tree.
func openSkillDir(dir string) (*os.Root, error) {
	var missing []string
	for {
		info, err := os.Lstat(dir)
		if err == nil {
			if !info.IsDir() {
				return nil, errors.New("skill path is not a directory")
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
			return nil, err
		}
		missing = append(missing, filepath.Base(dir))
		dir = filepath.Dir(dir)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	if filepath.Clean(real) != dir && (runtime.GOOS != "windows" || !strings.EqualFold(real, dir)) {
		return nil, errors.New("linked skill path")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	for i := len(missing) - 1; i >= 0; i-- {
		part := missing[i]
		if err := root.Mkdir(part, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			_ = root.Close()
			return nil, err
		}
		child, err := root.OpenRoot(part)
		_ = root.Close()
		if err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}

const skillFilename = "SKILL.md"

func readBridgeSkill(dir *os.Root) ([]byte, error) {
	info, err := dir.Lstat(skillFilename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, nil
	}
	f, err := dir.Open(skillFilename)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

func installBridgeSkill(root string, skill Skill, version string) (string, error) {
	dir, err := openSkillDir(filepath.Join(root, skill.Name))
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Close() }()
	desired := managedSkillBytes(skill, version)
	old, err := readBridgeSkill(dir)
	missing := errors.Is(err, os.ErrNotExist)
	switch {
	case missing:
		entries, err := fs.ReadDir(dir.FS(), ".")
		if err != nil {
			return "", err
		}
		if len(entries) > 0 {
			return "custom", nil
		}
	case err != nil:
		return "", err
	case bytes.Equal(old, desired):
		return "current", nil
	case !unmodifiedSkill(old):
		return "custom", nil
	}
	tmp := ".cc-connect-" + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer func() { _ = dir.Remove(tmp) }()
	_, err = f.Write(desired)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if missing {
		// Link is a no-replace publish, even if another installer won the race.
		return "installed", dir.Link(tmp, skillFilename)
	}
	current, err := readBridgeSkill(dir)
	if err != nil {
		return "", err
	}
	if !bytes.Equal(current, old) {
		return "custom", nil
	}
	return "updated", dir.Rename(tmp, skillFilename)
}
