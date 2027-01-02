package credentialguard

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	Home     = "/run/cc-home"
	RouteKey = "CC_PROTECTED_API_TOKEN"
)

// Config is created only by a trusted adapter. Sensitive paths are used to
// reject an unsafe work tree, never to construct a list of host mounts.
type Config struct {
	Endpoint     Endpoint
	WorkDir      string
	Binary       string
	DataDir      string
	Scope        string
	PrivatePaths []string
}

type Process struct {
	*Proxy
	config Config
}

var runtimeMounts = []string{
	"/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/usr/libexec", "/usr/share",
	"/usr/local/bin", "/usr/local/lib", "/usr/local/share", "/usr/local/go",
	"/etc/ssl/certs", "/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf",
	"/etc/ld.so.cache", "/etc/localtime",
}
var runtimeLinks = []string{"/bin", "/lib", "/lib64", "/sbin"}

type processKey struct{}

func WithProcess(ctx context.Context, p *Process) context.Context {
	return context.WithValue(ctx, processKey{}, p)
}
func FromContext(ctx context.Context) *Process {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(processKey{}).(*Process)
	return p
}

func (c Config) validate() (string, string, error) {
	if runtime.GOOS != "linux" {
		return "", "", ErrPlatform
	}
	if _, err := c.Endpoint.target(); err != nil {
		return "", "", err
	}
	if c.WorkDir == "" || c.DataDir == "" || c.Scope == "" {
		return "", "", ErrWorkspace
	}
	work, err := canonical(c.WorkDir)
	if err != nil || work == "/" || !isDir(work) {
		return "", "", ErrWorkspace
	}
	for _, reserved := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/sys", "/dev", "/proc", "/etc", "/run"} {
		if contains(reserved, work) {
			return "", "", ErrWorkspace
		}
	}
	if work == "/tmp" || work == "/home" || work == "/var" || work == "/root" {
		return "", "", ErrWorkspace
	}
	if c.Binary != "" {
		path, err := exec.LookPath(c.Binary)
		if err != nil {
			return "", "", ErrRuntime
		}
		binary, err := canonical(path)
		if err != nil || contains(work, binary) {
			return "", "", ErrRuntime
		}
	}
	data, err := canonical(c.DataDir)
	if err != nil || !isDir(data) {
		return "", "", ErrWorkspace
	}
	// An entire login home can hold credentials under arbitrary filenames.
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", "", ErrWorkspace
	}
	home, err := canonical(userHome)
	if err != nil || contains(work, home) {
		return "", "", ErrWorkspace
	}
	var shared []string
	for _, dir := range append(append([]string{}, runtimeMounts...), runtimeLinks...) {
		real, err := canonical(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || contains(real, home) || contains(home, real) {
			return "", "", ErrWorkspace
		}
		shared = append(shared, real)
	}
	sensitive := append([]string{data, os.Getenv("CODEX_HOME"), os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("GH_CONFIG_DIR")}, c.PrivatePaths...)
	for _, entry := range hidden {
		sensitive = append(sensitive, filepath.Join(home, entry))
	}
	for _, entry := range sensitive {
		if entry == "" {
			continue
		}
		file, err := canonical(entry)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || contains(file, work) {
			return "", "", ErrWorkspace
		}
		if contains(work, file) && !masked(work, file) {
			return "", "", ErrWorkspace
		}
		for _, root := range shared {
			if contains(root, file) || contains(file, root) {
				return "", "", ErrWorkspace
			}
		}
	}
	sum := sha256.Sum256([]byte(c.Scope))
	return work, filepath.Join(data, "protected", fmt.Sprintf("%x", sum[:])), nil
}

func canonical(s string) (string, error) {
	name, err := filepath.Abs(s)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(name)
}

func contains(parent, name string) bool {
	rel, err := filepath.Rel(parent, name)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func isDir(s string) bool {
	fi, err := os.Stat(s)
	return err == nil && fi.IsDir()
}

// A workspace may have a local bridge data directory, or CLI configuration
// next to source. Mask these even when they aren't the configured locations.
var hidden = []string{".cc-connect", ".codex", ".claude", ".claude.json", ".ssh", ".gnupg", ".aws", ".config", ".docker", ".kube", ".git-credentials", ".netrc", ".npmrc"}

func masked(work, file string) bool {
	for _, entry := range hidden {
		if contains(filepath.Join(work, entry), file) {
			return true
		}
	}
	return false
}

func (c Config) Check(ctx context.Context) error {
	work, _, err := c.validate()
	if err != nil {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	runner, err := probeRunner(probeCtx, work)
	if err != nil {
		return err
	}
	// Run an inert system binary with the real namespace and work tree.
	// Probe runs read-only, with a throwaway home and no API listener.
	cmd := exec.CommandContext(probeCtx, "/usr/bin/true")
	if err := launch(cmd, runner, work, "", nil); err != nil {
		return err
	}
	if err := cmd.Wait(); err != nil {
		if probeCtx.Err() == nil && !namespacesAvailable(probeCtx) {
			return ErrNamespaces
		}
		return ErrIsolation
	}
	return nil
}

func Prepare(ctx context.Context, c Config) (*Process, error) {
	if err := c.Check(ctx); err != nil {
		return nil, err
	}
	p, err := Open(ctx, c.Endpoint)
	if err != nil {
		return nil, err
	}
	return &Process{Proxy: p, config: c}, nil
}

// Start is the only place a configured protected command can reach exec.
// Replace the environment in full, regardless of prior adapter overrides.
func Start(ctx context.Context, cmd *exec.Cmd) error {
	p := FromContext(ctx)
	if p == nil {
		return cmd.Start()
	}
	work, private, err := p.config.validate()
	if err != nil {
		return err
	}
	if p.ctx.Err() != nil {
		return ErrUnavailable
	}
	if err := ensurePrivateHome(private); err != nil {
		return err
	}
	var env []string
	switch p.endpoint.Protocol {
	case Responses:
		env = []string{"CODEX_HOME=" + Home, RouteKey + "=" + p.token}
	case Messages:
		env = []string{"CLAUDE_CONFIG_DIR=" + Home, "ANTHROPIC_BASE_URL=" + p.URL(), "ANTHROPIC_AUTH_TOKEN=" + p.token, "CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "CC_CONNECT_PERMISSION_HOOK_SKIP=1"}
	default:
		return ErrEndpoint
	}
	runner, err := findRunner(work)
	if err != nil {
		return err
	}
	return launch(cmd, runner, work, private, env)
}

func ensurePrivateHome(private string) error {
	for _, dir := range []string{filepath.Dir(private), private} {
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return ErrWorkspace
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return ErrWorkspace
		}
	}
	return nil
}

func (p *Process) StoreInput(name string, data []byte) (string, error) {
	if p.ctx.Err() != nil {
		return "", ErrUnavailable
	}
	return p.config.StoreInput(name, data)
}

// Stage only the user's inputs in this scope. The caller receives a path in
// the mount namespace, never the daemon's host path or another chat's files.
func (c Config) StoreInput(name string, data []byte) (string, error) {
	_, dir, err := c.validate()
	if err != nil {
		return "", err
	}
	if err := ensurePrivateHome(dir); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", ErrWorkspace
	}
	defer func() { _ = root.Close() }()
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == ".." || name == "/" || len(name) > 192 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		name = "attachment"
	}
	name = "input-" + rand.Text() + "-" + name
	file, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return "", ErrWorkspace
	}
	_, writeErr := file.Write(data)
	if err := file.Close(); err != nil || writeErr != nil {
		_ = root.Remove(name)
		return "", ErrWorkspace
	}
	return filepath.Join(Home, name), nil
}

func launch(cmd *exec.Cmd, runner, work, private string, env []string) error {
	if len(cmd.ExtraFiles) > 0 {
		return ErrUnavailable
	}
	binary, err := canonical(cmd.Path)
	if err != nil || contains(work, binary) {
		return ErrRuntime
	}
	args := []string{runner, "--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--new-session", "--die-with-parent", "--cap-drop", "ALL",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--tmpfs", "/run"}
	// Start from an empty mount namespace. Share networking, the system runtime
	// and public trust roots. No host home, daemon socket, agent SSH socket,
	// host process list, host /tmp or blanket bind of /etc is inherited.
	for _, dir := range runtimeMounts {
		if _, err := os.Stat(dir); err == nil {
			args = append(args, "--ro-bind", dir, dir)
		}
	}
	for _, dir := range runtimeLinks {
		if target, err := os.Readlink(dir); err == nil {
			args = append(args, "--symlink", target, dir)
		} else if isDir(dir) {
			args = append(args, "--ro-bind", dir, dir)
		}
	}
	defer func() {
		for _, f := range cmd.ExtraFiles {
			_ = f.Close()
		}
	}()
	bind := func(src, dst string, readonly bool) error {
		f, err := os.Open(src)
		if err != nil {
			return ErrWorkspace
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, f)
		actual, err := canonical(src)
		if err != nil || actual != src {
			return ErrWorkspace
		}
		opened, openErr := f.Stat()
		current, statErr := os.Lstat(src)
		if openErr != nil || statErr != nil || !os.SameFile(opened, current) {
			return ErrWorkspace
		}
		flag := "--bind-fd"
		if readonly {
			flag = "--ro-bind-fd"
		}
		args = append(args, flag, fmt.Sprint(2+len(cmd.ExtraFiles)), dst)
		return nil
	}
	if err := bind(work, work, private == ""); err != nil {
		return err
	}
	if private != "" {
		if err := bind(private, Home, false); err != nil {
			return err
		}
	} else {
		args = append(args, "--tmpfs", Home)
	}
	for _, entry := range hidden {
		dest := filepath.Join(work, entry)
		info, err := os.Lstat(dest)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return ErrWorkspace
		}
		if info.IsDir() {
			args = append(args, "--tmpfs", dest, "--remount-ro", dest)
		} else if info.Mode().IsRegular() {
			args = append(args, "--ro-bind", "/dev/null", dest)
		} else {
			return ErrWorkspace
		}
	}
	if !slices.ContainsFunc(runtimeMounts, func(dir string) bool { return contains(dir, binary) }) {
		inside := "/run/cc-cli/" + filepath.Base(binary)
		if err := bind(binary, inside, true); err != nil {
			return err
		}
		binary = inside
	}
	args = append(args, "--chdir", work, "--", binary)
	cmd.Path = runner
	cmd.Dir = "/"
	cmd.Args = append(args, cmd.Args[1:]...)
	cmd.Env = append([]string{"HOME=" + Home, "TMPDIR=/tmp", "PATH=/usr/local/bin:/usr/bin:/bin:/usr/local/go/bin", "LANG=C.UTF-8", "NO_PROXY=127.0.0.1,localhost"}, env...)
	if err := cmd.Start(); err != nil {
		return ErrUnavailable
	}
	return nil
}
