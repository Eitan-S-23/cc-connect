package credentialguard

import (
	"bytes"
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
	Access       Access
}

type Process struct {
	*Proxy
	config      Config
	bridgeDir   string
	closeBridge func()
}

var runtimeMounts = []string{
	"/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/usr/libexec", "/usr/share", "/usr/include",
	"/usr/local/bin", "/usr/local/lib", "/usr/local/share", "/usr/local/go", "/usr/local/include",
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
	sensitive = append(sensitive, c.Access.PrivateRoots...)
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
	if err := c.validateAccess(work, home); err != nil {
		return "", "", err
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
var hidden = []string{".cc-connect", ".codex", ".claude", ".claude.json", ".gemini", ".cursor", ".copilot", ".opencode", ".ssh", ".gnupg", ".aws", ".config", ".docker", ".kube", ".git-credentials", ".netrc", ".npmrc"}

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
	var tools bytes.Buffer
	if c.Access.InspectTools != nil {
		cmd = exec.CommandContext(probeCtx, "/bin/sh", "-c", toolCheck)
		cmd.Stdout = &tools
	}
	if err := c.launch(cmd, runner, work, "", "", nil); err != nil {
		return err
	}
	if err := cmd.Wait(); err != nil {
		if probeCtx.Err() == nil && !namespacesAvailable(probeCtx) {
			return ErrNamespaces
		}
		return ErrIsolation
	}
	if c.Access.InspectTools != nil {
		c.Access.InspectTools(reportTools(tools.String()))
	}
	// Exercise the configured CLI including its interpreter and loader.
	// No host environment, provider route, delivery pipe or network is available.
	if c.Binary != "" {
		cli := exec.CommandContext(probeCtx, c.Binary, "--version")
		if err := c.launch(cli, runner, work, "", "", nil); err != nil {
			return err
		}
		if err := cli.Wait(); err != nil {
			return ErrEntrypoint
		}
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
	proc := &Process{Proxy: p, config: c}
	if c.Access.Handler != nil {
		if err := proc.listen(); err != nil {
			p.Close()
			return nil, err
		}
		context.AfterFunc(p.ctx, proc.closeBridge)
	}
	return proc, nil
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
	return p.config.launch(cmd, runner, work, private, p.bridgeDir, env)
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

func (c Config) launch(cmd *exec.Cmd, runner, work, private, bridge string, env []string) error {
	if len(cmd.ExtraFiles) > 0 {
		return ErrUnavailable
	}
	binary, err := canonical(cmd.Path)
	if err != nil || contains(work, binary) {
		return ErrRuntime
	}
	args := []string{runner, "--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--new-session", "--die-with-parent", "--cap-drop", "ALL",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--tmpfs", "/run"}
	// With all capabilities dropped, Linux does not allow mapping UID 0
	// again in a nested user namespace. Use an unprivileged ID inside this
	// namespace so a native workspace sandbox can keep its own restrictions.
	uid, gid := os.Geteuid(), os.Getegid()
	if uid == 0 {
		uid, gid = 1000, 1000
		args = append(args, "--uid", "1000", "--gid", "1000")
	}
	if private == "" {
		args = append(args, "--unshare-net")
	}
	// Start from an empty mount namespace. Share networking, the system runtime
	// and public trust roots. No host home, daemon socket, agent SSH socket,
	// host process list, host /tmp or blanket bind of /etc is inherited.
	for _, dir := range runtimeMounts {
		if _, err := os.Stat(dir); err == nil {
			args = append(args, "--ro-bind", dir, dir)
		}
	}
	args = runtimeAlternatives(args)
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
	args, err = addIdentity(cmd, args, uid, gid)
	if err != nil {
		return err
	}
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
	args, err = maskPaths(args, work, work, c.Access.Hide)
	if err != nil {
		return err
	}
	for _, d := range c.Access.Directories {
		dest := filepath.Join(ShareRoot, d.Name)
		if err := bind(d.Path, dest, private == "" || !d.Writable); err != nil {
			return err
		}
		args, err = maskPaths(args, d.Path, dest, c.Access.Hide)
		if err != nil {
			return err
		}
	}
	excluded := c.toolExclusions(work)
	for _, file := range developmentTools(excluded) {
		if err := bind(file.src, file.dst, true); err != nil {
			return err
		}
	}
	searchPath := "/usr/local/bin:/usr/bin:/bin:/usr/local/go/bin:" + toolDir + "/bin:" + toolDir + "/npm/bin:" + toolDir + "/go/bin"
	if c.Endpoint.Protocol == Responses {
		binary = packagedCodex(binary, excluded)
	}
	if bridge != "" {
		exe, err := os.Executable()
		if err != nil {
			return ErrRuntime
		}
		exe, err = canonical(exe)
		if err != nil {
			return ErrRuntime
		}
		if err := bind(exe, BridgeCLI, true); err != nil {
			return err
		}
		if err := bind(bridge, BridgeRoot, true); err != nil {
			return err
		}
		searchPath = filepath.Dir(BridgeCLI) + ":" + searchPath
		env = append(env, "CC_CONNECT_BIN="+BridgeCLI, fmt.Sprintf("CC_PROTECTED_MAX_BYTES=%d", c.Access.MaxAttachmentBytes))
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
	cmd.Env = append([]string{"HOME=" + Home, "TMPDIR=/tmp", "PATH=" + searchPath, "LANG=C.UTF-8", "NO_PROXY=127.0.0.1,localhost"}, env...)
	if err := cmd.Start(); err != nil {
		return ErrUnavailable
	}
	return nil
}
