package core

import (
	"context"
	"errors"
	"time"
)

// i18nT is the free-function form of (*I18n).T used by AgentSystemPromptForLang.
// It looks up the message in the same messages bundle and applies the same
// fallback chain (zh-TW → zh → en) so behaviour stays consistent with the
// engine-driven path. Returning the key itself on total miss matches (*I18n).T.
//
// Keeping this here (rather than reusing (*I18n).T) lets AgentSystemPromptForLang
// stay a pure function that takes only a Language — callers like the Claude
// Code agent that don't already hold an *I18n can still get a localized
// prompt without constructing a throwaway I18n.
func i18nT(lang Language, key MsgKey) string {
	m, ok := messages[key]
	if !ok {
		return string(key)
	}
	if v, ok := m[lang]; ok && v != "" {
		return v
	}
	// Fallback chain: zh-TW → zh → en. Mirrors (*I18n).T.
	if lang == LangTraditionalChinese {
		if v, ok := m[LangChinese]; ok && v != "" {
			return v
		}
	}
	if v, ok := m[LangEnglish]; ok && v != "" {
		return v
	}
	return string(key)
}

// Platform abstracts a messaging platform (Feishu, DingTalk, Slack, etc.).
type Platform interface {
	Name() string
	Start(handler MessageHandler) error
	Reply(ctx context.Context, replyCtx any, content string) error
	Send(ctx context.Context, replyCtx any, content string) error
	Stop() error
}

// ErrNotSupported indicates a platform doesn't support a particular operation.
var ErrNotSupported = errors.New("operation not supported by this platform")

// ErrPreviewUpdateSkipped means no content was committed (for example, throttling).
var ErrPreviewUpdateSkipped = errors.New("preview update skipped")

// ReplyContextReconstructor is an optional interface for platforms that can
// recreate a reply context from a session key. This is needed for cron jobs
// to send messages to users without an incoming message.
type ReplyContextReconstructor interface {
	ReconstructReplyCtx(sessionKey string) (any, error)
}

// PrivateChatDetector verifies a direct conversation using trusted inbound
// platform metadata. Unknown chat types must return false.
type PrivateChatDetector interface {
	IsPrivateChat(replyCtx any) bool
}

// RelayGroupVisibilityTarget is an optional interface for platforms that
// want to customise the session key used when echoing relay request /
// response messages into the group chat for visibility.  Platforms that
// understand the concept of a thread, topic, or sub-conversation can
// return a thread-scoped session key so the visibility echoes land in
// the same conversation that triggered the relay; platforms without
// such a concept simply don't implement this interface and core falls
// back to the legacy "<platform>:<chatID>:relay" target.
//
// Returning (key, true) → core uses key verbatim as the group session
// key for visibility echoes.
// Returning ("", false) → core falls back to the legacy default.
type RelayGroupVisibilityTarget interface {
	RelayGroupVisibilityKey(callerSessionKey string) (groupSessionKey string, ok bool)
}

// ChannelScopedSessionKey is an optional interface for platforms whose session
// keys encode a per-thread channel scope, such as a Feishu topic or a Discord
// thread. Such platforms can bind one workspace per thread, and the binding key
// must carry that scope.
//
// Core cannot parse platform-private session-key layouts, so platforms convert
// their own format via this interface. Implementations return the channel scope
// WITHOUT the platform name — core prepends it. Returning ("", false) makes
// core fall back to its generic parsing, which keeps the chat-level key and is
// correct for platforms without per-thread scoping.
type ChannelScopedSessionKey interface {
	ChannelKeyFromSessionKey(sessionKey string) (channelKey string, ok bool)
}

// MessageRecallDetector is an optional interface for platforms that can check
// whether the message targeted by a reply context was recalled/deleted.
type MessageRecallDetector interface {
	IsMessageRecalled(ctx context.Context, replyCtx any) (bool, error)
}

// CronReplyTargetResolver is an optional interface for platforms that need to
// map a logical cron session key to the actual reply target used at execution
// time. This is useful for platforms where proactive replies may need to create
// or switch to a thread before the cron run starts.
//
// Implementations that do not need special handling should return
// ErrNotSupported so callers can fall back to ReconstructReplyCtx(sessionKey).
type CronReplyTargetResolver interface {
	ResolveCronReplyTarget(sessionKey string, title string) (resolvedSessionKey string, replyCtx any, err error)
}

// SessionEnvInjector is an optional interface for agents that accept
// per-session environment variables (e.g. CC_PROJECT, CC_SESSION_KEY).
type SessionEnvInjector interface {
	SetSessionEnv(env []string)
}

// FormattingInstructionProvider is an optional interface for platforms that
// provide platform-specific formatting instructions for the agent system prompt
// (e.g., Slack mrkdwn vs standard Markdown).
type FormattingInstructionProvider interface {
	FormattingInstructions() string
}

// PlatformPromptInjector is an optional interface for agents that can receive
// platform-specific prompt fragments (e.g., formatting instructions).
// The engine calls this before StartSession when the platform provides formatting.
type PlatformPromptInjector interface {
	SetPlatformPrompt(prompt string)
}

// AgentSystemPrompt returns the system prompt fragment that informs agents about
// cc-connect capabilities (cron scheduling, etc.).
// The prompt is designed to be appended to the agent's existing system prompt.
//
// This is a back-compat wrapper that always returns English; the underlying
// source of truth is AgentSystemPromptForLang, which the engine and the
// Claude Code agent call when they know the operator's configured language
// (Issue #1655: zh + en are the first two localized tool sections).
func AgentSystemPrompt() string {
	return AgentSystemPromptForLang(LangEnglish)
}

// agentSystemPromptHeader is the static English preamble that introduces the
// cc-connect bridge and the ## Available tools heading. It is not localized:
// the preamble is infrastructure wording ("You are running inside cc-connect…")
// rather than tool documentation, and keeping it stable across languages
// preserves the meaning of the marker the engine searches for when refreshing
// the prompt file across upgrades.
const agentSystemPromptHeader = `You are running inside cc-connect, a bridge that connects you to messaging platforms.
Your normal text responses are automatically delivered to the user — just reply normally, do NOT use cc-connect send for ordinary text replies.

## Available tools
`

// agentSystemPromptFooter is the static English closing section (silent reply
// / NO_REPLY semantics). Like the header, it is shared infrastructure rather
// than per-tool documentation, so it stays in English. The agent's behaviour
// here depends on the marker being exactly ` + "`NO_REPLY`" + `; translating
// the token would break detection.
const agentSystemPromptFooter = `
### Silent reply (suppress delivery)
If the current turn warrants no user-visible response — e.g. a scheduled trigger
found nothing worth reporting, the incoming message was an acknowledgement that
needs no reaction, or it was clearly directed at another participant — end your
reply with the token ` + "`NO_REPLY`" + ` on its own line (case-insensitive). cc-connect strips
the trailing marker before delivery:
- If the whole reply is just ` + "`NO_REPLY`" + ` (or the text becomes empty after the
  marker is stripped), nothing is delivered — no preview, no done reaction, no
  TTS. Prefer this for group-chat gate decisions where silence is the whole point.
- If you wrote reasoning before the marker, the stripped reasoning is still
  delivered as a normal reply (the marker only suppresses itself, not the
  surrounding text).
Use this sparingly; when in doubt, send a brief reply instead.
`

// AgentSystemPromptForLang returns the cc-connect system prompt with the
// four user-facing tool sections (send / cron / timer / relay) rendered in
// the given language. The header, the "## Available tools" heading, and the
// silent-reply footer stay in English on purpose — see the comments on
// agentSystemPromptHeader / agentSystemPromptFooter.
//
// If a language key is missing for one of the four tool sections (e.g. an
// unsupported language code, or a future PR that adds a new language
// without translating every tool yet), that section silently falls back to
// the English version via messages[key][LangEnglish]. This matches the
// fallback behaviour of (*I18n).T so cc-connect never refuses to start
// because of an incomplete translation (per the owner decision in
// doc-20260823-ws0eux).
//
// Pass LangEnglish for the historical English-only behaviour, which
// AgentSystemPrompt() is a thin wrapper around.
//
// See Issue #1655 for the original feature request and the owner-approved
// scope: zh + en translations on these four tools; other languages come
// later as follow-up PRs.
func AgentSystemPromptForLang(lang Language) string {
	return agentSystemPromptHeader +
		i18nT(lang, MsgAgentSendToolPrompt) +
		"\n\n" + i18nT(lang, MsgAgentCronToolPrompt) +
		"\n\n" + i18nT(lang, MsgAgentTimerToolPrompt) +
		"\n\n" + i18nT(lang, MsgAgentRelayToolPrompt) +
		agentSystemPromptFooter
}

// SystemPromptSupporter is an optional marker interface for agents that
// natively inject AgentSystemPrompt() (e.g., via --append-system-prompt).
// Agents that do NOT implement this need the instructions written to their
// memory/instruction file for relay and cron to work.
type SystemPromptSupporter interface {
	HasSystemPromptSupport() bool
}

// SessionIDValidator is an optional interface for agents that can validate
// whether a stored session ID actually belongs to the current project's
// session store. The engine uses this to prevent cross-project session
// context leakage (issue #599): a stale ID from another project's workspace
// would otherwise resume the wrong conversation history.
//
// Implementations should return false when:
//   - the session ID is empty
//   - the session file does not exist under the agent's per-project store
//   - the agent cannot determine the current project directory
//
// The engine treats a false return as "clear the stored ID and start fresh".
type SessionIDValidator interface {
	ValidateSessionID(ctx context.Context, sessionID string) bool
}

// TypingIndicator is an optional interface for platforms that can show a
// "processing" indicator (typing bubble, emoji reaction, etc.) while the
// agent is working. StartTyping is called when processing begins and returns
// a stop function that the caller must invoke when processing ends.
type TypingIndicator interface {
	StartTyping(ctx context.Context, replyCtx any) (stop func())
}

// TypingIndicatorDone is an optional interface for platforms that can show a
// "done" reaction after processing completes. The engine calls AddDoneReaction
// when the agent finishes a multi-round turn in quiet mode, so the user gets
// a push notification (e.g. Feishu card edits don't trigger pushes).
type TypingIndicatorDone interface {
	AddDoneReaction(replyCtx any)
}

// AtMentionSender is an optional interface for platforms that support @mention in
// reply messages (e.g. DingTalk). Platforms that implement this interface can
// include @user notifications when replying in group chats.
type AtMentionSender interface {
	ReplyWithAt(ctx context.Context, replyCtx any, content string, atUsers []string, atAll bool) error
}

// AttentionNotifier is an optional interface for platforms whose normal reply
// path does not reach the user's device as a notification. Feishu is the
// motivating case: it pushes only for a newly created message that really
// mentions the user, so streaming card edits and reaction emoji stay silent
// even when the app is backgrounded.
//
// Implementations send a short standalone message that carries a real mention
// of userID, so the alert triggers a push. userID is a platform-native
// identifier (for Feishu, the sender's open_id); an empty userID means the
// caller wants the alert without a mention, and the implementation should fall
// back to a plain send.
type AttentionNotifier interface {
	NotifyAttention(ctx context.Context, replyCtx any, userID, userName, text string) error
}

// WorkCardLinker returns a platform-formatted link to this exact card receipt.
// An unavailable link must not prevent delivery of the terminal notification.
type WorkCardLinker interface {
	WorkCardLink(ctx context.Context, previewHandle any, label string) (string, error)
}

// AttentionRecipientResolver identifies an unambiguous recipient for a
// proactive notification. It must not guess a user in shared conversations.
type AttentionRecipientResolver interface {
	ResolveAttentionRecipient(replyCtx any) (userID, userName string, err error)
}

// ImageSender is an optional interface for platforms that support sending images.
type ImageSender interface {
	SendImage(ctx context.Context, replyCtx any, img ImageAttachment) error
}

// FileSender is an optional interface for platforms that support sending files.
type FileSender interface {
	SendFile(ctx context.Context, replyCtx any, file FileAttachment) error
}

// MessageUpdater is an optional interface for platforms that support updating messages.
type MessageUpdater interface {
	UpdateMessage(ctx context.Context, replyCtx any, content string) error
}

// StatusFooterSender is an optional Platform extension for sending a reply
// with a structured per-turn status footer rendered using platform-specific
// dim/small styling (e.g. Lark `text_size: "notation"`). Platforms that do
// not implement it fall back to receiving the footer appended inline to the
// content via Send/SendWithButtons/...
type StatusFooterSender interface {
	SendWithStatusFooter(ctx context.Context, replyCtx any, content, footer string) error
}

// StatusFooterUpdater is the streaming-preview counterpart of
// StatusFooterSender: it patches an existing preview message with a final
// content + structured status footer block.
type StatusFooterUpdater interface {
	UpdateMessageWithStatusFooter(ctx context.Context, replyCtx any, content, footer string) error
}

// ProgressStyleProvider is an optional interface for platforms that expose
// a preferred style for intermediate progress rendering.
// Typical values: "legacy", "compact", "card".
type ProgressStyleProvider interface {
	ProgressStyle() string
}

// ProgressCardPayloadSupport is an optional interface for platforms that can
// parse and render structured progress-card payloads.
type ProgressCardPayloadSupport interface {
	SupportsProgressCardPayload() bool
}

// ProgressUpdateThrottler is an optional interface for platforms that need
// rate-limited progress edits (e.g. Discord's ~5 edits / 5s per channel).
type ProgressUpdateThrottler interface {
	ProgressUpdateInterval() time.Duration
}

// ButtonOption represents a clickable inline button.
type ButtonOption struct {
	Text string // display text on the button
	Data string // callback data returned when clicked (≤64 bytes for Telegram)
}

// InlineButtonSender is an optional interface for platforms that support
// sending messages with clickable inline buttons (e.g. Telegram Inline Keyboard).
// Buttons is a 2D slice: each inner slice is one row of buttons.
type InlineButtonSender interface {
	SendWithButtons(ctx context.Context, replyCtx any, content string, buttons [][]ButtonOption) error
}

// CardSender is an optional interface for platforms that support sending
// structured rich cards (e.g. Feishu Interactive Card). Platforms that do not
// implement this interface will receive a plain-text fallback via Card.RenderText().
type CardSender interface {
	SendCard(ctx context.Context, replyCtx any, card *Card) error
	ReplyCard(ctx context.Context, replyCtx any, card *Card) error
}

// DurableCardSender updates an exact previously returned message. New messages
// use a caller-persisted delivery ID, including retries after an uncertain send.
// Implementations must preserve the original verified destination on fallback.
type DurableCardSender interface {
	SendOrUpdateCard(ctx context.Context, replyCtx any, messageID, deliveryID string, card *Card) (string, error)
}

// CardChartSender renders native charts alongside ordinary card elements.
type CardChartSender interface {
	CardSender
	SupportsCardCharts() bool
}

// CardFormSender advertises support for native inputs and structured submissions.
type CardFormSender interface {
	CardSender
	SupportsCardForms() bool
}

// CardFormReplyDetacher preserves the original route for results arriving after
// a native form callback has already returned its immediate response.
type CardFormReplyDetacher interface {
	DetachCardFormReply(replyCtx any) any
}

// CardLocalizer lets a platform translate callback feedback at delivery time,
// even for cards created before the project changed its language.
type CardLocalizer interface {
	SetCardTranslator(translate func(MsgKey) string)
}

// CardNavigationHandler is called by platforms to render a card for in-place
// card updates (e.g. Feishu card.action.trigger callback). The action string
// uses prefixes like "nav:/model" or "act:/model 3".
type CardNavigationHandler func(action string, sessionKey string) *Card

// CardNavigable is an optional interface for platforms that support in-place
// card navigation (updating the existing card instead of sending a new message).
type CardNavigable interface {
	SetCardNavigationHandler(h CardNavigationHandler)
}

// AuthenticatedCardNavigationHandler receives the verified callback actor,
// which may differ from the owner encoded in a shared card's session key.
type AuthenticatedCardNavigationHandler func(action, sessionKey, userID string) *Card

type AuthenticatedCardNavigable interface {
	SetAuthenticatedCardNavigationHandler(h AuthenticatedCardNavigationHandler)
}

// CardRefresher is an optional interface for platforms that can update a
// previously rendered card in-place after the original callback has returned.
// This is used when async operations (e.g. delete-mode deletion) need to
// refresh a "loading" card with the final result. Platforms that implement
// this interface should track the message ID from card action callbacks and
// use it to patch the card content.
type CardRefresher interface {
	RefreshCard(ctx context.Context, sessionKey string, card *Card) error
}

// PlatformLifecycleHandler receives readiness state transitions from async
// recoverable platforms.
type PlatformLifecycleHandler interface {
	OnPlatformReady(p Platform)
	OnPlatformUnavailable(p Platform, err error)
}

// AsyncRecoverablePlatform is an optional interface for platforms that start
// a background recovery loop and later report readiness or unavailability.
//
// Platforms implementing this interface may return from Start() before they are
// actually ready to receive traffic. Callers must treat OnPlatformReady as the
// signal that deferred platform capabilities may be initialized and the
// platform is usable. A nil Start() return therefore means the recovery loop
// was launched successfully, not necessarily that an initial connection was
// established.
type AsyncRecoverablePlatform interface {
	Platform
	SetLifecycleHandler(h PlatformLifecycleHandler)
}

// MessageHandler is called by platforms when a new message arrives.
type MessageHandler func(p Platform, msg *Message)

// Agent abstracts an AI coding assistant (Claude Code, Cursor, Gemini CLI, etc.).
// All agents must support persistent bidirectional sessions via StartSession.
type Agent interface {
	Name() string
	// StartSession creates or resumes an interactive session with a persistent process.
	StartSession(ctx context.Context, sessionID string) (AgentSession, error)
	// ListSessions returns sessions known to the agent backend.
	ListSessions(ctx context.Context) ([]AgentSessionInfo, error)
	Stop() error
}

// AgentSession represents a running interactive agent session with a persistent process.
type AgentSession interface {
	// Send sends a user message (with optional images and files) to the running
	// agent process. messageID is the platform message ID; agents thread it
	// into SaveFilesToDisk so attachments from different messages land in
	// distinct per-message subdirectories (issue #1552). It may be empty for
	// synthesized messages, in which case SaveFilesToDisk falls back to a
	// best-effort atomic-write path that refuses to overwrite.
	Send(prompt string, messageID string, images []ImageAttachment, files []FileAttachment) error
	// RespondPermission sends a permission decision back to the agent process.
	RespondPermission(requestID string, result PermissionResult) error
	// Events returns the channel that emits agent events (kept open across turns).
	Events() <-chan Event
	// CurrentSessionID returns the current agent-side session ID.
	CurrentSessionID() string
	// Alive returns true if the underlying process is still running.
	Alive() bool
	// Close terminates the session and its underlying process.
	Close() error
}

// PermissionResult represents the user's decision on a permission request.
type PermissionResult struct {
	Behavior     string         `json:"behavior"`               // "allow" or "deny"
	UpdatedInput map[string]any `json:"updatedInput,omitempty"` // echoed back for allow
	Message      string         `json:"message,omitempty"`      // reason for deny
}

// UserInputSteerer delivers an answer to a non-blocking question while the agent
// continues working. False means there is no active turn; use normal Send instead.
type UserInputSteerer interface {
	SteerUserInput(prompt string) (bool, error)
}

// AttachmentUserInputSteerer delivers a supplement carrying images and/or files
// to the active turn. Implementations attach the payload natively when the
// protocol supports it (for example base64 image blocks or localImage input);
// adapters without such support must fall back to saved absolute paths.
type AttachmentUserInputSteerer interface {
	SteerUserInputWithAttachments(prompt, messageID string, images []ImageAttachment, files []FileAttachment) (bool, error)
}

// ToolAuthorizer is an optional interface for agents that support dynamic tool authorization.
type ToolAuthorizer interface {
	AddAllowedTools(tools ...string) error
	GetAllowedTools() []string
}

// HistoryProvider is an optional interface for agents that can retrieve
// conversation history from their backend session files.
type HistoryProvider interface {
	GetSessionHistory(ctx context.Context, sessionID string, limit int) ([]HistoryEntry, error)
}

// SessionRecoveryProvider exports readable context without resuming or modifying
// the original backend session. Opaque backend state must never be returned.
type SessionRecoveryProvider interface {
	CanRecoverSession(err error) bool
	GetSessionRecoveryContext(ctx context.Context, sessionID string) (SessionRecoveryContext, error)
}

// EncryptedContentCleanupResult reports an in-place history repair, never a new thread.
type EncryptedContentCleanupResult struct {
	Removed    int
	BackupPath string
}

// SessionEncryptedContentCleaner removes opaque reasoning after the owning runtime
// has been closed. Implementations must back up first and preserve readable history.
type SessionEncryptedContentCleaner interface {
	CleanSessionEncryptedContent(ctx context.Context, sessionID string) (EncryptedContentCleanupResult, error)
}

// SessionWorkLog is a readable work-log snapshot exported for handoff:
// visible messages, tool calls/results and native compaction summaries.
type SessionWorkLog struct {
	Entries   []HistoryEntry
	Truncated bool
}

// SessionWorkLogProvider exports a readable work-log snapshot without resuming
// or modifying the original backend session. Raw thinking, encrypted payloads,
// attachments and opaque backend state must never be returned.
type SessionWorkLogProvider interface {
	GetSessionWorkLog(ctx context.Context, sessionID string) (SessionWorkLog, error)
}

// ErrSessionResumeUnsafe prevents automatic fresh-start fallback when an
// adapter cannot safely attach the requested identity to its shared backend.
// The user can explicitly prepare readable history with /recover instead.
var ErrSessionResumeUnsafe = errors.New("backend session identity cannot be verified")

// TurnCompletionWaiter confirms the producer has finished emitting events.
// Unlike retry readiness, this also applies to a successfully completed turn.
type TurnCompletionWaiter interface {
	WaitForTurnCompletion(context.Context) error
}

// RecoverySessionStarter is needed only by adapters whose normal empty-ID
// start attaches to an existing shared backend (for example a terminal pane).
// Validation must be read-only; creation happens on the user's next message.
type RecoverySessionStarter interface {
	ValidateRecoverySession() error
	StartRecoverySession(context.Context) (AgentSession, error)
}

type SessionRecoveryContext struct {
	ChatOnly  bool // export contains readable chat, not complete tool/backend state
	Text      string
	Truncated bool
}

// ProviderConfig holds API provider settings for an agent.
type ProviderConfig struct {
	Name     string
	APIKey   string
	BaseURL  string
	Model    string
	Models   []ModelOption     // pre-configured list of available models for this provider
	Thinking string            // override thinking type sent to this provider ("disabled", "enabled", or "" for no rewrite)
	Env      map[string]string // arbitrary extra env vars (e.g. CLAUDE_CODE_USE_BEDROCK=1)
	// Codex-specific provider config (maps to Codex model_providers.<name>)
	CodexWireAPI     string            // wire API format (e.g. "responses")
	CodexHTTPHeaders map[string]string // custom HTTP headers
}

// ThreadProviderSwitcher binds the provider snapshot to this chat's next process.
type ThreadProviderSwitcher interface {
	ProviderSwitcher
	ValidateThreadProvider(thread string, provider ProviderConfig) error
	StartProviderSession(ctx context.Context, thread, provider string) (AgentSession, error)
}

// ThreadResumeFallback 由无法在切换前完整校验跨 provider 续接的适配器实现。
// 返回 true 时，续接失败会清空旧会话 ID 并回退到新会话；未实现或返回 false
// 的适配器（如 Codex）保持严格失败语义，不自动丢弃原会话。
type ThreadResumeFallback interface {
	AllowThreadResumeFallback() bool
}

// threadResumeFallbackAllowed 判断线程 provider 适配器是否允许续接失败回退。
func threadResumeFallbackAllowed(agent Agent) bool {
	if fallback, ok := agent.(ThreadResumeFallback); ok {
		return fallback.AllowThreadResumeFallback()
	}
	return false
}

// ProviderSwitcher is an optional interface for agents that support multiple API providers.
type ProviderSwitcher interface {
	SetProviders(providers []ProviderConfig)
	SetActiveProvider(name string) bool
	GetActiveProvider() *ProviderConfig
	ListProviders() []ProviderConfig
}

// MemoryFileProvider is an optional interface for agents that support
// persistent instruction files (CLAUDE.md, AGENTS.md, GEMINI.md, etc.).
// The engine uses these paths for the /memory command.
type MemoryFileProvider interface {
	ProjectMemoryFile() string // project-level instruction file (e.g., <work_dir>/CLAUDE.md)
	GlobalMemoryFile() string  // user-level instruction file (e.g., ~/.claude/CLAUDE.md)
}

// ModelSwitcher is an optional interface for agents that support runtime model switching.
// Model changes take effect on the next session (existing sessions keep their model).
type ModelSwitcher interface {
	SetModel(model string)
	GetModel() string
	// AvailableModels tries to fetch models from the provider API.
	// Falls back to a built-in list on failure.
	AvailableModels(ctx context.Context) []ModelOption
}

// ModelFallbackRestorer restores a project selection without overriding a
// provider that has its own explicit model.
type ModelFallbackRestorer interface {
	RestoreModelFallback(model string)
}

// ModelRefresher supports explicit provider discovery, bypassing local catalogs.
// The key covers effective endpoint/auth settings and must not contain secrets.
type ModelRefresher interface {
	RefreshModels(ctx context.Context) ([]ModelOption, error)
	ModelCatalogKey() string
}

// ReasoningEffortSwitcher is an optional interface for agents that support
// runtime switching of reasoning effort.
type ReasoningEffortSwitcher interface {
	SetReasoningEffort(effort string)
	GetReasoningEffort() string
	AvailableReasoningEfforts() []string
}

// ReasoningEffortRefresher discovers levels for the effective model on demand.
// Its setter must accept a saved preference before discovery; the adapter is
// responsible for validating it before applying it to a turn.
type ReasoningEffortRefresher interface {
	RefreshReasoningEfforts(context.Context) error
}

// PerTurnReasoningEffort is implemented when a selection takes effect on the
// next turn of an existing session without touching the running turn.
type PerTurnReasoningEffort interface {
	ReasoningEffortAppliesPerTurn() bool
}

// SessionPreservingReasoningEffort 由推理强度需在进程重启后生效、但重启时可
// 沿用原会话（resume）的适配器实现。引擎保留 Agent session ID 与历史，仅在
// 需要时延迟重启进程；当前回复不会被中断。
type SessionPreservingReasoningEffort interface {
	ReasoningEffortPreservesSession() bool
}

// SpeedModeSwitcher applies an explicit speed selection to the next turn of
// an existing session. It must preserve the active turn and conversation.
type SpeedModeSwitcher interface {
	SetSpeedMode(mode string)
	GetSpeedMode() string
	AvailableSpeedModes() []string
}

// ModelOption describes a selectable model.
type ModelOption struct {
	Name  string // model identifier passed to CLI
	Desc  string // short description (display_name or empty)
	Alias string // optional short alias for the /model command (e.g. "codex" for "gpt-5.3-codex")
}

// UsageReporter is an optional interface for agents that can report account or
// model quota usage from their backing provider.
type UsageReporter interface {
	GetUsage(ctx context.Context) (*UsageReport, error)
}

// UsageReport is a provider-neutral quota snapshot returned by UsageReporter.
type UsageReport struct {
	Provider  string
	AccountID string
	UserID    string
	Email     string
	Plan      string
	Buckets   []UsageBucket
	Credits   *UsageCredits
}

// UsageBucket groups one logical quota, such as standard requests or code review.
type UsageBucket struct {
	Name         string
	Allowed      bool
	LimitReached bool
	Windows      []UsageWindow
}

// UsageWindow describes a single quota window.
type UsageWindow struct {
	Name              string
	UsedPercent       int
	WindowSeconds     int
	ResetAfterSeconds int
	ResetAtUnix       int64
}

// UsageCredits contains optional credit/balance metadata.
type UsageCredits struct {
	HasCredits bool
	Unlimited  bool
	Balance    string
}

// ContextUsageReporter is an optional interface for running agent sessions that
// can report real runtime context usage for the active conversation.
type ContextUsageReporter interface {
	GetContextUsage() *ContextUsage
}

// ContextUsage describes runtime context consumption for the active session.
type ContextUsage struct {
	// ObservedAt distinguishes fresh samples from a previous turn on a reused session.
	ObservedAt time.Time `json:"-"`
	// TurnOutputTokens is a verified per-turn count, independent of the last context snapshot.
	TurnOutputTokens int `json:"-"`
	// UsedTokens is the current token load to compare against ContextWindow when
	// computing remaining context capacity for the next turn.
	UsedTokens int
	// BaselineTokens is the portion of the context window always occupied by
	// fixed runtime/system instructions and therefore excluded from user-visible
	// "left" calculations when the agent provides it.
	BaselineTokens           int
	TotalTokens              int
	InputTokens              int
	CachedInputTokens        int // cache-read tokens (prior context retrieved from cache)
	CacheCreationInputTokens int // cache-write tokens (new content written to cache)
	OutputTokens             int
	ReasoningOutputTokens    int
	ContextWindow            int
}

// ContextCompressor is an optional interface for agents that support
// compressing/compacting the conversation context within a running session.
// CompressCommand returns the native slash command (e.g. "/compact", "/compress")
// that will be forwarded to the agent process. Return "" if not supported.
type ContextCompressor interface {
	CompressCommand() string
}

// NativeCompressionSupport distinguishes an idle backend from one that
// cannot compact at all. Only a live session can perform the operation.
type NativeCompressionSupport interface {
	SupportsNativeCompression() bool
}

// NativeContextCompressor is a manual operation on a live session. It owns
// its protocol notifications and returns only when the outcome is known.
type NativeContextCompressor interface {
	CompactContext(context.Context) error
}

// AgentSessionCanceller is an optional interface for agent sessions that support
// cancelling the current turn without terminating the session or its underlying
// process. When implemented, the engine calls CancelTurn instead of Close() for
// /stop, allowing the session to remain alive for the next user message.
type AgentSessionCanceller interface {
	CancelTurn() error
}

// CommandProvider is an optional interface for agents that expose custom slash
// commands via local files (e.g. .claude/commands/*.md). The engine scans the
// returned directories for *.md files and registers them as slash commands.
type CommandProvider interface {
	CommandDirs() []string
}

// SkillProvider is an optional interface for agents that expose skills via
// local directories (e.g. .claude/skills/<name>/SKILL.md). Only the depth-1
// layout is recognised: each immediate subdirectory of the returned dirs
// that contains a SKILL.md is registered as a skill. Nested SKILL.md files
// (e.g. inside `<name>/references/...`) are treated as skill assets and
// ignored — they match the Claude Code CLI convention (issue #1304) and
// prevent phantom slash commands from leaking into platform command menus.
// Skills are project-level and agent-specific — they are NOT shared across
// different agent types.
type SkillProvider interface {
	SkillDirs() []string
}

// SessionDeleter is an optional interface for agents that support deleting sessions.
type SessionDeleter interface {
	DeleteSession(ctx context.Context, sessionID string) error
}

type SessionTitleProvider interface {
	GetSessionTitle(sessionID string) string
}

// WorkDirSwitcher is an optional interface for agents that support runtime
// work directory switching. The change takes effect on the next session start;
// the current running session is terminated automatically by the engine.
type WorkDirSwitcher interface {
	SetWorkDir(dir string)
	GetWorkDir() string
}

// AgentOptsProvider is an optional interface for agents that need to carry
// their full configuration options when the engine clones a per-workspace
// agent instance in multi-workspace mode. The engine merges the returned map
// into the workspace opts before calling the agent factory, giving workspace
// agents access to agent-specific options (e.g. "session" for the tmux agent)
// that are not covered by the standard GetModel / GetMode accessors.
// work_dir is always overridden by the engine and must not be returned here.
type AgentOptsProvider interface {
	BaseOpts() map[string]any
}

// ModeSwitcher is an optional interface for agents that support runtime permission mode switching.
type ModeSwitcher interface {
	SetMode(mode string)
	GetMode() string
	PermissionModes() []PermissionModeInfo
}

// WorkspaceAgentOptionSnapshotter is an optional interface for agents that can
// export reusable constructor options needed to recreate an equivalent agent in
// a different workspace. Snapshot values should omit work_dir; the caller is
// responsible for setting the target workspace explicitly. Provider wiring and
// run_as propagation may still be handled separately by the engine.
type WorkspaceAgentOptionSnapshotter interface {
	WorkspaceAgentOptions() map[string]any
}

// LiveModeSwitcher is an optional interface for running agent sessions that can
// apply a mode change immediately without restarting the process.
type LiveModeSwitcher interface {
	SetLiveMode(mode string) bool
}

// StartupWarner is an optional interface for agent sessions that need to surface
// a one-time warning to the IM user at session start (e.g. when a requested
// permission mode was silently downgraded due to OS constraints). The engine
// sends the returned message to the IM platform immediately after starting the
// session. Returns empty string when no warning is needed.
type StartupWarner interface {
	StartupWarning() string
}

// PermissionModeInfo describes a permission mode for display.
type PermissionModeInfo struct {
	Key    string
	Name   string
	NameZh string
	Desc   string
	DescZh string
}

// BotCommandInfo represents a command for bot menu registration (e.g. Telegram setMyCommands).
type BotCommandInfo struct {
	Command     string // command name without leading "/"
	Description string // short description for the menu
	IsSkill     bool   // whether this entry comes from a skill
}

// CommandRegistrar is an optional interface for platforms that support
// registering commands to the platform's native menu (e.g. Telegram's setMyCommands).
type CommandRegistrar interface {
	RegisterCommands(commands []BotCommandInfo) error
}

// ChannelNameResolver is an optional interface for platforms that can resolve
// channel IDs to human-readable names.
type ChannelNameResolver interface {
	ResolveChannelName(channelID string) (string, error)
}

// StreamingCard represents an active streaming card that aggregates
// an entire agent turn (tool calls, thinking, text) into a single
// updatable message.
type StreamingCard interface {
	// Update replaces the card content with the given markdown.
	// Implementations should throttle calls internally.
	Update(ctx context.Context, content string) error
	// Finalize sends the final content and marks the card as complete.
	Finalize(ctx context.Context, content string) error
	// Failed returns true if the card has entered a failed state.
	Failed() bool
}

// StreamingCardPlatform is an optional interface for platforms that support
// aggregating an entire agent turn into a single updatable card message
// (e.g. DingTalk AI Card). When the engine detects this interface, it
// creates a streaming card at the start of each turn and routes all
// events through it instead of sending individual messages.
type StreamingCardPlatform interface {
	CreateStreamingCard(ctx context.Context, replyCtx any) (StreamingCard, error)
}

// CardStatus represents the visual status of a card header.
type CardStatus string

const (
	CardStatusThinking CardStatus = "thinking" // grey
	CardStatusWorking  CardStatus = "working"  // blue
	CardStatusDone     CardStatus = "done"     // green
	CardStatusError    CardStatus = "error"    // red
)

// PreviewStatusUpdater is an optional interface for platforms that support
// updating the visual status of a preview card header.
type PreviewStatusUpdater interface {
	SetPreviewStatus(previewHandle any, status CardStatus)
}
