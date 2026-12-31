package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// bgIdleGracePeriod is how long to wait after agy reports
// "root agent idle; waiting for N background task(s) to finish" with no
// further stdout activity before reaping the hung process and completing the turn.
var bgIdleGracePeriod = 90 * time.Second

func isRootAgentIdleBackgroundLine(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "root agent idle") && strings.Contains(lower, "background task")
}

// antigravitySession manages multi-turn conversations with the Antigravity CLI (agy).
type antigravitySession struct {
	core.RetrySupport
	cmd              string
	extraArgs        []string // extra args from cmd, prepended before agy args
	workDir          string
	model            string
	resolveEffort    func(context.Context) string
	mode             string
	timeout          time.Duration
	extraEnv         []string
	events           chan core.Event
	closeOnce        sync.Once
	chatID           atomic.Value // stores string
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
	alive            atomic.Bool
	permissionBridge *agyPermissionBridge
	usageMu          sync.Mutex
	usage            *core.ContextUsage
}

func (as *antigravitySession) GetContextUsage() *core.ContextUsage {
	as.usageMu.Lock()
	defer as.usageMu.Unlock()
	if as.usage == nil {
		return nil
	}
	usage := *as.usage
	return &usage
}

func newAntigravitySession(ctx context.Context, cmd string, extraArgs []string, workDir, model, mode, resumeID string, extraEnv []string, timeout time.Duration) (*antigravitySession, error) {
	sessionCtx, cancel := context.WithCancel(ctx)

	as := &antigravitySession{
		cmd:       cmd,
		extraArgs: extraArgs,
		workDir:   workDir,
		model:     model,
		mode:      mode,
		timeout:   timeout,
		extraEnv:  extraEnv,
		events:    make(chan core.Event, 64),
		ctx:       sessionCtx,
		cancel:    cancel,
	}
	as.alive.Store(true)

	if mode == "default" || mode == "yolo" && managedAgyQuestionContext(extraEnv) {
		homeDir, err := resolveAgyHomeDir(extraEnv)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("antigravity: resolve session home: %w", err)
		}
		bridge, err := newAgyPermissionBridge(sessionCtx, as.events, homeDir, mode != "default")
		if err != nil {
			cancel()
			return nil, fmt.Errorf("antigravity: initialize permission bridge: %w", err)
		}
		as.permissionBridge = bridge
	}

	if resumeID != "" && resumeID != core.ContinueSession {
		as.chatID.Store(resumeID)
	}

	return as, nil
}

func managedAgyQuestionContext(env []string) bool {
	project, session := "", ""
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		switch key {
		case "CC_PROJECT":
			project = value
		case "CC_SESSION_KEY":
			session = value
		}
	}
	return project != "" && session != ""
}

func resolveAgyHomeDir(extraEnv []string) (string, error) {
	keys := []string{"HOME", "USERPROFILE"}
	if runtime.GOOS == "windows" {
		keys = []string{"USERPROFILE", "HOME"}
	}
	for _, key := range keys {
		for i := len(extraEnv) - 1; i >= 0; i-- {
			name, value, ok := strings.Cut(extraEnv[i], "=")
			if ok && strings.EqualFold(name, key) && strings.TrimSpace(value) != "" {
				return value, nil
			}
		}
	}
	return os.UserHomeDir()
}

func (as *antigravitySession) Send(prompt string, messageID string, images []core.ImageAttachment, files []core.FileAttachment) error {
	as.BeginRetryWork()
	defer as.EndRetryWork()

	if !as.alive.Load() {
		return fmt.Errorf("session is closed")
	}

	// Save images and files into the workspace
	attachDir := filepath.Join(as.workDir, ".cc-connect", "attachments")
	if (len(images) > 0 || len(files) > 0) && os.MkdirAll(attachDir, 0o755) != nil {
		attachDir = os.TempDir()
	}

	var imageRefs []string
	for i, img := range images {
		ext := ".png"
		switch img.MimeType {
		case "image/jpeg":
			ext = ".jpg"
		case "image/gif":
			ext = ".gif"
		case "image/webp":
			ext = ".webp"
		}
		fname := fmt.Sprintf("img_%d_%d%s", time.Now().UnixMilli(), i, ext)
		fpath := filepath.Join(attachDir, fname)
		if err := os.WriteFile(fpath, img.Data, 0o600); err == nil {
			imageRefs = append(imageRefs, fpath)
		}
	}

	var fileRefs []string
	for i, f := range files {
		fname := filepath.Base(f.FileName)
		if fname == "" || fname == "." || fname == ".." {
			fname = fmt.Sprintf("file_%d_%d", time.Now().UnixMilli(), i)
		}
		fpath := filepath.Join(attachDir, fname)
		if err := os.WriteFile(fpath, f.Data, 0o600); err == nil {
			fileRefs = append(fileRefs, fpath)
		}
	}

	chatID := as.CurrentSessionID()
	isResume := chatID != ""

	// Attach image and file references to prompt
	fullPrompt := prompt
	if len(imageRefs) > 0 {
		if fullPrompt == "" {
			fullPrompt = "Please analyze the attached image(s)."
		}
		fullPrompt += "\n\n[Attached images saved at: " + strings.Join(imageRefs, ", ") + "]"
	}
	if len(fileRefs) > 0 {
		if fullPrompt == "" {
			fullPrompt = "Please analyze the attached file(s)."
		}
		fullPrompt += "\n\n[Attached files saved at: " + strings.Join(fileRefs, ", ") + "]"
	}
	agyConfigDir := ""
	if as.permissionBridge != nil {
		agyConfigDir = as.permissionBridge.AgyConfigDir()
	}
	effort := ""
	if as.resolveEffort != nil {
		effort = as.resolveEffort(as.ctx)
	}
	args := as.buildAntigravityArgs(chatID, isResume, as.mode, agyConfigDir, effort, fullPrompt)

	var ctx context.Context
	var cancel context.CancelFunc
	if as.timeout > 0 {
		ctx, cancel = context.WithTimeout(as.ctx, as.timeout)
	} else {
		ctx, cancel = context.WithCancel(as.ctx)
	}

	started := false
	defer func() {
		if !started {
			cancel()
		}
	}()

	slog.Debug("antigravitySession: launching", "resume", isResume, "args", core.RedactArgs(args))
	cmd := exec.CommandContext(ctx, as.cmd, args...)
	cmd.WaitDelay = 1 * time.Second
	cmd.Dir = as.workDir
	env := os.Environ()
	if len(as.extraEnv) > 0 {
		env = core.MergeEnv(env, as.extraEnv)
	}
	if as.permissionBridge != nil {
		env = core.MergeEnv(env, as.permissionBridge.Env())
	}
	cmd.Env = env

	// Keep stdin disconnected: agy --print consumes piped stdin to EOF before
	// processing the prompt, so an open pipe would deadlock the turn.
	stdout, stderrPipe, err := startAntigravityCommand(cmd)
	if err != nil {
		return err
	}

	started = true
	as.BeginRetryWork()
	as.wg.Add(1)
	go func() {
		defer cancel()
		as.readLoop(ctx, cancel, cmd, stdout, stderrPipe, append(imageRefs, fileRefs...))
	}()

	return nil
}

func (as *antigravitySession) buildAntigravityArgs(chatID string, isResume bool, mode, agyConfigDir, effort, fullPrompt string) []string {
	// Prepend extra args from cmd so wrappers like "timeout 3600 agy" work.
	// Keep "-p <prompt>" at the very end because agy consumes the immediate next arg.
	args := append([]string{}, as.extraArgs...)
	args = append(args, "--output-format", "stream-json")
	if agyConfigDir != "" {
		// Antigravity currently names this compatibility flag --gemini_dir.
		args = append(args, "--gemini_dir="+agyConfigDir, "--print-timeout=24h")
	}
	if isResume {
		args = append(args, "--conversation", chatID)
	}
	if model := strings.TrimSpace(as.model); model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	switch mode {
	case "yolo":
		args = append(args, "--dangerously-skip-permissions")
	case "plan":
		args = append(args, "--sandbox")
	}
	args = append(args, "-p", fullPrompt)
	return args
}

func startAntigravityCommand(cmd *exec.Cmd) (io.ReadCloser, io.ReadCloser, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("antigravitySession: stdout pipe: %w", err)
	}
	// Cmd.Wait closes StderrPipe before a slow reader can consume its tail.
	stderr, stderrWriter, err := os.Pipe()
	if err != nil {
		_ = stdout.Close()
		return nil, nil, fmt.Errorf("antigravitySession: stderr pipe: %w", err)
	}
	defer func() {
		if err := stderrWriter.Close(); err != nil {
			slog.Warn("antigravitySession: close parent stderr writer", "error", err)
		}
	}()
	cmd.Stderr = stderrWriter
	if err = cmd.Start(); err != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, nil, fmt.Errorf("antigravitySession: start: %w", err)
	}
	return stdout, stderr, nil
}

func drainAntigravityStderr(stderr io.Reader, done <-chan struct{}, delay time.Duration) error {
	if delay <= 0 {
		delay = time.Second
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
	}
	// A descendant may retain the write handle after the CLI has exited.
	if closer, ok := stderr.(io.Closer); ok {
		if err := closer.Close(); err != nil {
			return fmt.Errorf("close unconfirmed stderr stream: %w", err)
		}
		<-done
	}
	return fmt.Errorf("stderr did not close after process exit")
}

func (as *antigravitySession) readLoop(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd, stdout io.ReadCloser, stderrPipe io.Reader, tempFiles []string) {
	defer as.EndRetryWork()
	defer as.wg.Done()
	if closer, ok := stderrPipe.(io.Closer); ok {
		defer func() { _ = closer.Close() }()
	}
	var (
		readErr       error
		stderrMu      sync.Mutex
		stderrBuf     bytes.Buffer
		hasStdoutLine atomic.Bool
		lastStdoutAt  atomic.Int64
		idleReaped    atomic.Bool
		idleWatchOnce sync.Once
	)
	lastStdoutAt.Store(time.Now().UnixNano())

	stderrDone := make(chan struct{})
	if _, isBuf := stderrPipe.(*bytes.Buffer); isBuf {
		close(stderrDone)
	} else {
		go func() {
			defer close(stderrDone)
			scanner := bufio.NewScanner(stderrPipe)
			scanner.Buffer(make([]byte, 0, 16*1024), 512*1024)
			for scanner.Scan() {
				line := scanner.Text()
				stderrMu.Lock()
				if stderrBuf.Len() > 0 {
					stderrBuf.WriteByte('\n')
				}
				stderrBuf.WriteString(line)
				stderrMu.Unlock()

				if isRootAgentIdleBackgroundLine(line) && bgIdleGracePeriod > 0 {
					slog.Warn("antigravitySession: root agent idle with background tasks", "stderr", line, "grace_period", bgIdleGracePeriod)
					idleWatchOnce.Do(func() {
						go func() {
							for {
								last := time.Unix(0, lastStdoutAt.Load())
								remaining := bgIdleGracePeriod - time.Since(last)
								if remaining <= 0 {
									if hasStdoutLine.Load() {
										slog.Warn("antigravitySession: reaping idle process waiting on background tasks", "grace_period", bgIdleGracePeriod)
										idleReaped.Store(true)
										cancel()
										return
									}
									remaining = bgIdleGracePeriod
								}
								timer := time.NewTimer(remaining)
								select {
								case <-ctx.Done():
									timer.Stop()
									return
								case <-timer.C:
								}
							}
						}()
					})
				}
			}
		}()
	}

	stream := agyTurnStream{session: as}
	defer func() {
		for _, f := range tempFiles {
			_ = os.Remove(f)
		}

		waitErr := cmd.Wait()
		stderrErr := drainAntigravityStderr(stderrPipe, stderrDone, cmd.WaitDelay)
		if waitErr == nil {
			waitErr = ctx.Err()
		}

		terminal := stream.terminal()
		switch {
		case readErr != nil:
			slog.Error("antigravitySession: read error", "error", readErr)
			terminal = core.Event{Type: core.EventError, SessionID: as.CurrentSessionID(), Error: fmt.Errorf("read stdout: %w", readErr)}
		case idleReaped.Load() && terminal.Type == core.EventError && stream.result == nil:
			// Process was intentionally reaped while waiting on background tasks
			// before emitting a final structured result line; complete the turn cleanly.
			terminal = core.Event{Type: core.EventResult, Done: true, SessionID: as.CurrentSessionID()}
		case waitErr != nil && !idleReaped.Load():
			var stderrMsg string
			if buf, isBuf := stderrPipe.(*bytes.Buffer); isBuf {
				stderrMsg = strings.TrimSpace(buf.String())
			} else {
				stderrMu.Lock()
				stderrMsg = strings.TrimSpace(stderrBuf.String())
				stderrMu.Unlock()
			}
			if stderrMsg == "" {
				stderrMsg = fmt.Sprintf("antigravity CLI failed: %v", waitErr)
			}
			slog.Error("antigravitySession: process failed", "error", waitErr, "stderr", stderrMsg)
			terminal = core.Event{Type: core.EventError, SessionID: as.CurrentSessionID(), Error: fmt.Errorf("%s", stderrMsg)}
		case stderrErr != nil && !idleReaped.Load():
			terminal = core.Event{Type: core.EventError, SessionID: as.CurrentSessionID(), Error: fmt.Errorf("read stderr: %w", stderrErr)}
		}

		select {
		case as.events <- terminal:
		case <-as.ctx.Done():
		}
	}()

	go func() {
		<-ctx.Done()
		_ = stdout.Close()
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		hasStdoutLine.Store(true)
		lastStdoutAt.Store(time.Now().UnixNano())
		if err := stream.line(scanner.Bytes()); err != nil {
			readErr = err
			cancel()
			return
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil && !idleReaped.Load() {
		readErr = err
		cancel()
	}
}

func (as *antigravitySession) RespondPermission(requestID string, result core.PermissionResult) error {
	if !as.alive.Load() {
		return fmt.Errorf("session is closed")
	}
	if as.permissionBridge == nil {
		return fmt.Errorf("antigravity: permission responses are only available in default mode")
	}
	return as.permissionBridge.RespondPermission(requestID, result)
}

func (as *antigravitySession) Events() <-chan core.Event {
	return as.events
}

func (as *antigravitySession) CurrentSessionID() string {
	v, _ := as.chatID.Load().(string)
	return v
}

func (as *antigravitySession) Alive() bool {
	return as.alive.Load()
}

func (as *antigravitySession) Close() error {
	as.alive.Store(false)
	as.cancel()
	if as.permissionBridge != nil {
		as.permissionBridge.Close()
	}
	done := make(chan struct{})
	go func() {
		as.wg.Wait()
		as.closeOnce.Do(func() {
			close(as.events)
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		slog.Warn("antigravitySession: close timed out")
	}
	return nil
}

var _ core.RateLimitRetrySession = (*antigravitySession)(nil)
