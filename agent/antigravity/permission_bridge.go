package antigravity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
	"github.com/chenhg5/cc-connect/core"
)

const agyPermissionHookName = "cc-connect-permission-bridge"

type agyHookInput struct {
	ConversationID string `json:"conversationId"`
	StepIndex      int    `json:"stepIdx"`
	ToolCall       struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"toolCall"`
}

type agyPermissionBridge struct {
	ctx           context.Context
	cancel        context.CancelFunc
	listener      net.Listener
	address       string
	token         string
	rootDir       string
	configDir     string
	questionsOnly bool
	events        chan<- core.Event

	nextID    atomic.Uint64
	pendingMu sync.Mutex
	pending   map[string]chan core.PermissionResult
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func newAgyPermissionBridge(ctx context.Context, events chan<- core.Event, homeDir string, questionsOnly ...bool) (*agyPermissionBridge, error) {
	onlyQuestions := len(questionsOnly) > 0 && questionsOnly[0]
	bridgeCtx, cancel := context.WithCancel(ctx)
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil {
			cancel()
			return nil, fmt.Errorf("resolve home directory for Agy permission bridge: %w", err)
		}
	}
	tempRoot := filepath.Join(homeDir, ".gemini", "tmp")
	if err := os.MkdirAll(tempRoot, 0o700); err != nil {
		cancel()
		return nil, fmt.Errorf("create Agy permission temporary directory: %w", err)
	}
	rootDir, err := os.MkdirTemp(tempRoot, "cc-connect-agy-permission-")
	if err != nil {
		cancel()
		return nil, fmt.Errorf("create permission bridge directory: %w", err)
	}

	configDir, err := createAgyConfigOverlay(rootDir, homeDir, onlyQuestions)
	if err != nil {
		cancel()
		_ = os.RemoveAll(rootDir)
		return nil, err
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		cancel()
		_ = os.RemoveAll(rootDir)
		return nil, fmt.Errorf("listen for Agy permission hooks: %w", err)
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		cancel()
		_ = listener.Close()
		_ = os.RemoveAll(rootDir)
		return nil, fmt.Errorf("generate permission bridge token: %w", err)
	}

	bridge := &agyPermissionBridge{
		ctx:           bridgeCtx,
		cancel:        cancel,
		listener:      listener,
		address:       listener.Addr().String(),
		token:         base64.RawURLEncoding.EncodeToString(tokenBytes),
		rootDir:       rootDir,
		configDir:     configDir,
		questionsOnly: onlyQuestions,
		events:        events,
		pending:       make(map[string]chan core.PermissionResult),
	}
	bridge.wg.Add(1)
	go bridge.acceptLoop()
	return bridge, nil
}

func createAgyConfigOverlay(rootDir, homeDir string, questionsOnly ...bool) (string, error) {
	// Antigravity currently stores its CLI state under .gemini and exposes it
	// through the --gemini_dir compatibility flag.
	realConfigRoot := filepath.Join(homeDir, ".gemini")
	overlayConfigRoot := filepath.Join(rootDir, "agy-config")
	overlayConfigDir := filepath.Join(overlayConfigRoot, "config")
	if err := os.MkdirAll(overlayConfigDir, 0o700); err != nil {
		return "", fmt.Errorf("create Agy permission overlay: %w", err)
	}

	if err := mirrorDirectoryEntries(realConfigRoot, overlayConfigRoot, map[string]bool{"config": true}); err != nil {
		return "", err
	}
	realConfigDir := filepath.Join(realConfigRoot, "config")
	if err := mirrorDirectoryEntries(realConfigDir, overlayConfigDir, map[string]bool{"hooks.json": true}); err != nil {
		return "", err
	}

	hooks := make(map[string]json.RawMessage)
	hooksPath := filepath.Join(realConfigDir, "hooks.json")
	if data, err := os.ReadFile(hooksPath); err == nil {
		if err := json.Unmarshal(data, &hooks); err != nil {
			return "", fmt.Errorf("parse existing Agy hooks %s: %w", hooksPath, err)
		}
		if hooks == nil {
			hooks = make(map[string]json.RawMessage)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("read existing Agy hooks %s: %w", hooksPath, err)
	}

	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve cc-connect executable for Agy hook: %w", err)
	}
	command, err := agyPermissionHookCommand(executable, runtime.GOOS)
	if err != nil {
		return "", err
	}
	matcher := "*"
	if len(questionsOnly) > 0 && questionsOnly[0] {
		matcher = "ask_question"
	}
	bridgeHook, err := json.Marshal(map[string]any{
		"PreToolUse": []any{
			map[string]any{
				"matcher": matcher,
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": command,
						"timeout": 86400,
					},
				},
			},
		},
	})
	if err != nil {
		return "", fmt.Errorf("marshal Agy permission hook: %w", err)
	}
	hooks[agyPermissionHookName] = bridgeHook

	data, err := json.MarshalIndent(hooks, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal Agy hooks overlay: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(overlayConfigDir, "hooks.json"), data, 0o600); err != nil {
		return "", fmt.Errorf("write Agy hooks overlay: %w", err)
	}
	return overlayConfigRoot, nil
}

func mirrorDirectoryEntries(sourceDir, targetDir string, skip map[string]bool) error {
	entries, err := os.ReadDir(sourceDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Agy config directory %s: %w", sourceDir, err)
	}
	for _, entry := range entries {
		if skip[entry.Name()] {
			continue
		}
		source := filepath.Join(sourceDir, entry.Name())
		target := filepath.Join(targetDir, entry.Name())
		if err := os.Symlink(source, target); err != nil {
			return fmt.Errorf("link Agy config %s: %w", source, err)
		}
	}
	return nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func agyPermissionHookCommand(executable, goos string) (string, error) {
	if goos != "windows" {
		return shellQuote(executable) + " _agy-permission-hook", nil
	}
	// The native Windows hook executor uses cmd.exe, not a POSIX shell.
	// Reject expansion characters rather than invoking a different executable.
	if strings.ContainsAny(executable, "\x00\r\n\"%!") {
		return "", fmt.Errorf("antigravity: executable path cannot be represented safely in a Windows hook command")
	}
	return `"` + executable + `" _agy-permission-hook`, nil
}

func bridgeTokenEqual(got, want string) bool {
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (b *agyPermissionBridge) Env() []string {
	return []string{
		antigravityhook.EnvAddress + "=" + b.address,
		antigravityhook.EnvToken + "=" + b.token,
	}
}

func (b *agyPermissionBridge) AgyConfigDir() string { return b.configDir }

func (b *agyPermissionBridge) acceptLoop() {
	defer b.wg.Done()
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			if b.ctx.Err() == nil {
				select {
				case b.events <- core.Event{Type: core.EventError, Error: fmt.Errorf("antigravity permission bridge: %w", err)}:
				case <-b.ctx.Done():
				}
			}
			return
		}
		b.wg.Add(1)
		go b.handleConnection(conn)
	}
}

func (b *agyPermissionBridge) handleConnection(conn net.Conn) {
	defer b.wg.Done()
	defer func() { _ = conn.Close() }()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))

	var request antigravityhook.BridgeRequest
	if err := json.NewDecoder(io.LimitReader(conn, 4<<20)).Decode(&request); err != nil {
		b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "deny", Reason: "invalid cc-connect permission bridge request"})
		return
	}
	if !bridgeTokenEqual(request.Token, b.token) {
		b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "deny", Reason: "cc-connect permission bridge authentication failed"})
		return
	}
	_ = conn.SetDeadline(time.Time{})

	var input agyHookInput
	if err := json.Unmarshal(request.HookInput, &input); err != nil || strings.TrimSpace(input.ToolCall.Name) == "" {
		b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "deny", Reason: "invalid Agy tool permission request"})
		return
	}
	if input.ToolCall.Args == nil {
		input.ToolCall.Args = make(map[string]any)
	}
	isQuestion := input.ToolCall.Name == "ask_question"
	if b.questionsOnly && !isQuestion {
		b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "allow"})
		return
	}
	var questions []core.UserQuestion
	if isQuestion {
		var err error
		questions, err = agyNativeQuestions(input.ToolCall.Args)
		if err != nil {
			b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "deny", Reason: err.Error()})
			return
		}
	}

	requestID := fmt.Sprintf("agy-perm-%d", b.nextID.Add(1))
	resultCh := make(chan core.PermissionResult, 1)
	b.pendingMu.Lock()
	b.pending[requestID] = resultCh
	b.pendingMu.Unlock()
	defer func() {
		b.pendingMu.Lock()
		delete(b.pending, requestID)
		b.pendingMu.Unlock()
	}()

	preview := formatAgyToolInput(input.ToolCall.Args)
	event := core.Event{
		Type:         core.EventPermissionRequest,
		RequestID:    requestID,
		ToolName:     input.ToolCall.Name,
		ToolInput:    preview,
		ToolInputRaw: input.ToolCall.Args,
	}
	if isQuestion {
		event.ToolName = "AskUserQuestion"
		event.Questions = questions
	}
	select {
	case b.events <- event:
	case <-b.ctx.Done():
		b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "deny", Reason: "cc-connect session closed"})
		return
	}

	select {
	case result := <-resultCh:
		response := antigravityhook.BridgeResponse{Decision: "allow"}
		if isQuestion {
			// The native print-mode question UI otherwise produces empty A1/A2.
			// Return the real bridge answer as a denied-tool control receipt, just
			// like the core's literal relay-ask interception. Never invent consent
			// or execute the native empty-answer fallback after answering.
			response.Decision = "deny"
			response.Reason = "CC Connect did not receive a complete answer. Do not retry this question."
			if result.Behavior == "allow" {
				if answers, ok := result.UpdatedInput["answers"].(map[string]any); ok {
					complete := true
					for _, question := range questions {
						answer, ok := answers[question.Question].(string)
						complete = complete && ok && strings.TrimSpace(answer) != ""
					}
					if complete {
						body, _ := json.Marshal(answers)
						response.Reason = "CC Connect supplied the supervisor/user answers. No native question UI was executed. Do not retry this question. Answers: " + string(body)
					}
				}
			} else if result.Message != "" {
				response.Reason = result.Message
			}
		} else if strings.EqualFold(strings.TrimSpace(result.Behavior), "deny") {
			response.Decision = "deny"
			response.Reason = strings.TrimSpace(result.Message)
			if response.Reason == "" {
				response.Reason = "User denied this tool use."
			}
		}
		b.writeResponse(conn, response)
	case <-b.ctx.Done():
		b.writeResponse(conn, antigravityhook.BridgeResponse{Decision: "deny", Reason: "cc-connect session closed"})
	}
}

func agyNativeQuestions(input map[string]any) ([]core.UserQuestion, error) {
	get := func(object map[string]any, key string) any {
		for name, value := range object {
			if strings.EqualFold(name, key) {
				return value
			}
		}
		return nil
	}
	items, _ := get(input, "questions").([]any)
	if len(items) == 0 {
		if _, ok := get(input, "question").(string); ok {
			items = []any{input}
		}
	}
	if len(items) == 0 || len(items) > 5 {
		return nil, fmt.Errorf("antigravity: native ask_question has no supported questions; no answer or approval was granted")
	}
	var questions []core.UserQuestion
	seen := map[string]bool{}
	for _, item := range items {
		question := core.UserQuestion{}
		switch value := item.(type) {
		case string:
			question.Question = value
		case map[string]any:
			question.Question, _ = get(value, "question").(string)
			if question.Question == "" {
				question.Question, _ = get(value, "title").(string)
			}
			options, _ := get(value, "options").([]any)
			for _, option := range options {
				label, _ := option.(string)
				if object, ok := option.(map[string]any); ok {
					label, _ = get(object, "label").(string)
				}
				if label != "" {
					question.Options = append(question.Options, core.UserQuestionOption{Label: label})
				}
			}
		}
		question.Question = strings.TrimSpace(question.Question)
		if question.Question == "" || seen[question.Question] {
			return nil, fmt.Errorf("antigravity: invalid or duplicate native question; no answer was granted")
		}
		seen[question.Question] = true
		questions = append(questions, question)
	}
	return questions, nil
}

func formatAgyToolInput(input map[string]any) string {
	if command, _ := input["CommandLine"].(string); strings.TrimSpace(command) != "" {
		return command
	}
	data, err := json.MarshalIndent(input, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", input)
	}
	return string(data)
}

func (b *agyPermissionBridge) writeResponse(conn net.Conn, response antigravityhook.BridgeResponse) {
	_ = json.NewEncoder(conn).Encode(response)
}

func (b *agyPermissionBridge) RespondPermission(requestID string, result core.PermissionResult) error {
	behavior := strings.ToLower(strings.TrimSpace(result.Behavior))
	if behavior != "allow" && behavior != "deny" {
		return fmt.Errorf("antigravity: invalid permission behavior %q", result.Behavior)
	}
	result.Behavior = behavior

	b.pendingMu.Lock()
	ch := b.pending[requestID]
	b.pendingMu.Unlock()
	if ch == nil {
		return fmt.Errorf("antigravity: unknown permission request %q", requestID)
	}
	select {
	case ch <- result:
		return nil
	default:
		return fmt.Errorf("antigravity: permission request %q is already resolved", requestID)
	}
}

func (b *agyPermissionBridge) Close() {
	b.closeOnce.Do(func() {
		b.cancel()
		_ = b.listener.Close()
		b.wg.Wait()
		_ = os.RemoveAll(b.rootDir)
	})
}
