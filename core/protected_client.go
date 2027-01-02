package core

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"unicode"
)

// The receiver is chosen at spawn and never reconstructed from caller data.
// Both the process generation and the active CC session must still match.
type protectedClient struct {
	engine                                 *Engine
	session                                *Session
	interactiveKey, chat, accessKey, scope string
	policy                                 protectionPolicy
	attachmentsDisabled                    bool
	limit                                  int64
	inFlight                               atomic.Bool
}

func (e *Engine) bindProtectedClient(r *ProtectionRequest, key, chat string, s *Session) *protectedClient {
	c := &protectedClient{engine: e, session: s, interactiveKey: key, chat: chat, accessKey: r.accessKey, scope: r.Scope, policy: r.policy,
		attachmentsDisabled: e.attachmentSendDisabled.Load(), limit: e.protectedLimit(nil)}
	deliver := !c.attachmentsDisabled && (c.policy.Files || c.policy.Images || c.policy.Media)
	if (deliver || c.policy.Cron) && key != "" && chat != "" && !strings.HasPrefix(key, "relay-execution:") && !strings.Contains(key, "#cron:") {
		r.Access.Handler = c
		r.Access.MaxAttachmentBytes = c.limit
	}
	r.ToolInstructions = r.instructions(c.attachmentsDisabled)
	return c
}

// Give the model only the current capabilities and sandbox paths. Keep host
// directories, project configuration and recipient identifiers out of prompts.
func (r *ProtectionRequest) instructions(attachmentsDisabled bool) string {
	parts := []string{"CC Connect protected session. Follow the native tool approval policy."}
	var flags []string
	if r.Access.Handler != nil && !attachmentsDisabled {
		if r.policy.Files {
			flags = append(flags, "--file")
		}
		if r.policy.Images {
			flags = append(flags, "--image")
		}
		if r.policy.Media {
			flags = append(flags, "--audio", "--video")
		}
	}
	if len(flags) > 0 {
		parts = append(parts, "For requested attachments to this chat, use /run/cc-bin/cc-connect send <flag> <absolute sandbox path> [-m caption]. Allowed flags are "+strings.Join(flags, ", ")+". The destination is fixed. No project, session, account file or platform credentials are required. Check the command result before reporting delivery.")
	} else {
		parts = append(parts, "Attachment delivery is disabled.")
	}
	if r.Access.Handler != nil && r.policy.Cron {
		parts = append(parts, "On request, use cc-connect cron add/list/info/edit/del for this session's scheduled prompts only. Shell jobs are disabled.")
	}
	for _, d := range r.Access.Directories {
		mode := "read-only"
		if d.Writable {
			mode = "read-write"
		}
		parts = append(parts, "Extra directory /run/cc-shares/"+d.Name+" ("+mode+").")
	}
	return strings.Join(parts, " ")
}

// Native IDs can still be empty at startup. A live process must also belong
// to this exact CC session, provider, work tree and set of permissions.
func (c *protectedClient) matches(a Agent, s *Session, chat string, job *CronJob) bool {
	if c == nil || c.session != s || c.chat != chat || job != nil && c.grant() != job.ProtectedGrant {
		return false
	}
	if c.attachmentsDisabled != c.engine.attachmentSendDisabled.Load() || c.limit != c.engine.protectedLimit(nil) {
		return false
	}
	r, err := c.engine.protectionRequest(a, s)
	return err == nil && r.Scope == c.scope && reflect.DeepEqual(r.policy, c.policy)
}

type protectedTarget struct {
	sendTarget
	turn          uint64
	message, user string
}

func (c *protectedClient) target() (protectedTarget, bool) {
	e := c.engine
	e.interactiveMu.Lock()
	state := e.interactiveStates[c.interactiveKey]
	e.interactiveMu.Unlock()
	if state == nil || !e.protectionRequired() {
		return protectedTarget{}, false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.stopped || state.protectionRestart || !state.protected || state.protectedClient != c ||
		state.busySession != c.session || state.ccSessionKey != c.chat || state.platform == nil || state.replyCtx == nil || !c.session.ownsTurn(state.protectedTurn) {
		return protectedTarget{}, false
	}
	return protectedTarget{sendTarget: sendTarget{state: state, platform: state.platform, replyCtx: state.replyCtx, sessionKey: c.chat}, turn: state.protectedTurn, message: state.currentMessageID, user: state.currentUserID}, true
}

func (c *protectedClient) current(start protectedTarget) bool {
	t, ok := c.target()
	return ok && t.state == start.state && t.turn == start.turn && t.message == start.message && t.user == start.user
}

func (e *Engine) protectedLimit(p Platform) int64 {
	n := e.maxAttachmentBytes.Load()
	if n <= 0 {
		n = DefaultMaxAttachmentSize
	}
	if l, ok := p.(interface{ MaxFileSize() int64 }); ok {
		if v := l.MaxFileSize(); v > 0 && v < n {
			n = v
		}
	}
	return n
}

func decodeProtectedBody(r *http.Request, limit int64, dst any) bool {
	if r.ContentLength < 0 || r.ContentLength > limit {
		return false
	}
	d := json.NewDecoder(io.LimitReader(r.Body, limit+1))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}

func (c *protectedClient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	deny := func() { http.Error(w, c.engine.i18n.T("protect_client_denied"), http.StatusForbidden) }
	if !c.inFlight.CompareAndSwap(false, true) {
		deny()
		return
	}
	defer c.inFlight.Store(false)
	target, ok := c.target()
	if !ok || r.URL.IsAbs() || r.URL.RawPath != "" || r.Host != "unix" || r.Context().Err() != nil {
		deny()
		return
	}
	if c.policy.Cron && strings.HasPrefix(r.URL.Path, "/cron/") {
		if c.engine.relayCommandDisabled("cron", target.user) || !c.cron(w, r, target) {
			deny()
		}
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/send" || r.URL.RawQuery != "" || c.engine.attachmentSendDisabled.Load() {
		deny()
		return
	}
	var req SendRequest
	limit := c.engine.protectedLimit(target.platform)
	if !decodeProtectedBody(r, limit*4/3+sendBodyEnvelope, &req) || !c.permits(req, limit) {
		deny()
		return
	}
	// The request may have streamed a large file. Do not switch recipients
	// if a new turn or revised policy took over in the meantime.
	if !c.current(target) || r.Context().Err() != nil {
		deny()
		return
	}
	if err := c.deliver(target.sendTarget, req); err != nil {
		http.Error(w, c.engine.i18n.T("protect_client_failed"), http.StatusBadGateway)
		return
	}
	apiJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (c *protectedClient) permits(req SendRequest, limit int64) bool {
	if req.Project != "" || req.SessionKey != "" || req.WorkDir != "" || req.CWD != "" || req.TTSText != "" || req.AtAll || len(req.AtUsers) != 0 || len(req.Message) > 4096 {
		return false
	}
	n := len(req.Files) + len(req.Images) + len(req.Audios) + len(req.Videos)
	if n == 0 || n > 32 || len(req.Files) > 0 && !c.policy.Files || len(req.Images) > 0 && !c.policy.Images ||
		(len(req.Audios) > 0 || len(req.Videos) > 0) && !c.policy.Media {
		return false
	}
	check := func(name, kind string, data []byte) bool {
		return len(data) > 0 && int64(len(data)) <= limit && name != "" && name != "." && name != ".." && len(name) <= 255 && filepath.Base(name) == name && !strings.Contains(name, "\\") && len(kind) <= 256 && strings.IndexFunc(name+kind, unicode.IsControl) < 0
	}
	for _, img := range req.Images {
		if !strings.HasPrefix(img.MimeType, "image/") || !check(img.FileName, img.MimeType, img.Data) {
			return false
		}
	}
	for _, group := range []struct {
		kind  string
		files []FileAttachment
	}{
		{"", req.Files}, {"audio", req.Audios}, {"video", req.Videos},
	} {
		for _, f := range group.files {
			if f.FromQuote || !check(f.FileName, f.MimeType, f.Data) {
				return false
			}
			if group.kind != "" && !AttachmentMatchesMediaType(f.MimeType, f.FileName, group.kind) {
				return false
			}
		}
	}
	return true
}

func (c *protectedClient) deliver(t sendTarget, q SendRequest) error {
	if t.platform == nil {
		return errors.New("missing protected target")
	}
	e := c.engine
	if q.Message != "" || len(q.Images)+len(q.Files) > 0 {
		if err := e.sendResolved(t.state, t.platform, t.replyCtx, q.Message, q.Images, q.Files, SendOptions{}); err != nil {
			return err
		}
	}
	if len(q.Audios) > 0 {
		if err := e.sendResolvedAudios(t.platform, t.replyCtx, q.Audios); err != nil {
			return err
		}
	}
	if len(q.Videos) > 0 {
		return e.sendResolvedVideos(t.platform, t.replyCtx, q.Videos)
	}
	return nil
}
