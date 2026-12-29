package core

import (
	"crypto/rand"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	handoffSelectionLimit = 100
	handoffDraftLimit     = 128
	handoffDraftLifetime  = time.Hour
)

type handoffTarget struct {
	token, name string
	to          *Engine
	link        relayLiveLink
	remote      *remoteBinding
}

func (t handoffTarget) identity() string {
	if t.remote != nil {
		return t.remote.Node + ":" + t.remote.Project
	}
	return "local:" + t.name
}

func (t handoffTarget) sameBinding(other handoffTarget) bool {
	if t.remote != nil && other.remote != nil {
		return *t.remote == *other.remote
	}
	return t.remote == nil && other.remote == nil && t.to == other.to && t.link == other.link
}

type handoffDraft struct {
	mu        sync.Mutex
	id        string
	owner     relayInbox
	engine    *Engine
	store     *SessionManager
	source    *Session
	ref       string
	created   time.Time
	revision  int
	nextToken int
	page      int
	filter    string
	targets   map[string]handoffTarget
	selected  map[string]bool
	submitted bool
	running   bool
	cancelled bool
	snapshot  SessionRecoveryContext
	results   []handoffOutcome
}

func isHandoffPickerCommand(command string) bool {
	args := strings.Fields(command)
	if len(args) < 3 || args[0] != "/handoff" || args[1] != "select" {
		return false
	}
	switch args[2] {
	case "submit", "next", "previous":
		return len(args) == 3
	case "clear", "refresh", "cancel":
		return len(args) == 3 || len(args) == 4 && handoffWireID(args[3])
	case "send", "reset", "retry":
		return len(args) == 4 && handoffWireID(args[3])
	case "toggle", "page", "report":
		return len(args) == 5 && handoffWireID(args[3])
	case "find":
		return len(args) >= 4 && handoffWireID(args[3])
	}
	return false
}

func (e *Engine) handoffTargets(actor relayInbox) []handoffTarget {
	rm := e.relayManager
	var targets []handoffTarget
	rm.mu.RLock()
	for name, link := range rm.live.Links[relaySourceKey(e.name, actor.SessionKey)] {
		h := sessionHandoff{from: e, to: rm.engines[name], link: link}
		if link.Source == actor && h.allowedLocked(rm) {
			targets = append(targets, handoffTarget{name: name, to: h.to, link: link})
		}
	}
	rm.mu.RUnlock()
	rm.peersMu.Lock()
	var bindings []remoteBinding
	for _, binding := range rm.remote.Bindings[relaySourceKey(e.name, actor.SessionKey)] {
		bindings = append(bindings, binding)
	}
	peers := rm.peers
	rm.peersMu.Unlock()
	for _, binding := range bindings {
		if rm.remoteHandoffAllowed(e, actor, binding) {
			if peer, ok := peers.Peer(binding.Node); ok {
				copy := binding
				targets = append(targets, handoffTarget{name: binding.Project + "@" + peer.Alias, remote: &copy})
			}
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].name < targets[j].name })
	return targets
}

func (d *handoffDraft) refreshTargets(targets []handoffTarget) {
	old := make(map[string]handoffTarget, len(d.targets))
	for _, target := range d.targets {
		old[target.identity()] = target
	}
	next := make(map[string]handoffTarget, len(targets))
	selected := make(map[string]bool)
	for _, target := range targets {
		if previous, ok := old[target.identity()]; ok && target.sameBinding(previous) {
			target.token = previous.token
			if d.selected[previous.token] {
				selected[target.token] = true
			}
		} else {
			d.nextToken++
			target.token = strconv.Itoa(d.nextToken)
		}
		next[target.token] = target
	}
	d.targets, d.selected = next, selected
}

func (e *Engine) openHandoffPicker(p Platform, msg *Message, _ Agent, sm *SessionManager) {
	owner := relayInbox{p.Name(), msg.SessionKey, msg.UserID}
	targets := e.handoffTargets(owner)
	if len(targets) == 0 {
		e.replyWithCard(p, msg.ReplyCtx, e.handoffCard(p, nil))
		return
	}
	source := sm.FindByID(sm.ActiveSessionID(msg.SessionKey))
	if source == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffUnavailable))
		return
	}
	d := &handoffDraft{id: rand.Text(), owner: owner, engine: e, store: sm, source: source,
		ref: recordedSessionID(source), created: time.Now(), revision: 1,
		targets: map[string]handoffTarget{}, selected: map[string]bool{}}
	d.refreshTargets(targets)
	rm := e.relayManager
	rm.mu.Lock()
	if rm.handoffDrafts == nil {
		rm.handoffDrafts = map[string]*handoffDraft{}
	}
	for id, old := range rm.handoffDrafts {
		if time.Since(old.created) > handoffDraftLifetime {
			delete(rm.handoffDrafts, id)
		}
	}
	if len(rm.handoffDrafts) >= handoffDraftLimit {
		rm.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffUnavailable))
		return
	}
	rm.handoffDrafts[d.id] = d
	rm.mu.Unlock()
	e.replyHandoffCard(p, msg.ReplyCtx, e.handoffPickerCard(p, d))
}

func handoffNativeForms(p Platform) bool {
	forms, ok := p.(CardFormSender)
	return ok && forms.SupportsCardForms()
}

func (e *Engine) replyHandoffCard(p Platform, replyCtx any, card *Card) {
	if _, cards := p.(CardSender); !cards {
		if _, buttons := p.(InlineButtonSender); buttons {
			e.replyWithButtons(p, replyCtx, card.RenderText(), card.CollectButtons())
			return
		}
		text := card.RenderText()
		for _, row := range card.CollectButtons() {
			for _, button := range row {
				text += "\n" + button.Text + ": " + strings.TrimPrefix(button.Data, "cmd:")
			}
		}
		e.reply(p, replyCtx, text)
		return
	}
	e.replyWithCard(p, replyCtx, card)
}

func (d *handoffDraft) visibleTargets(p Platform) ([]handoffTarget, int) {
	var targets []handoffTarget
	for _, target := range d.targets {
		if strings.Contains(strings.ToLower(target.name), strings.ToLower(d.filter)) {
			targets = append(targets, target)
		}
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].name < targets[j].name })
	size := 10
	if handoffNativeForms(p) {
		size = 100
	}
	pages := max(1, (len(targets)+size-1)/size)
	d.page = min(max(0, d.page), pages-1)
	start := min(d.page*size, len(targets))
	return targets[start:min(start+size, len(targets))], pages
}

func (e *Engine) handoffPickerCard(p Platform, d *handoffDraft) *Card {
	visible, pages := d.visibleTargets(p)
	source := d.source.ID
	if name := strings.Join(strings.Fields(d.source.GetName()), " "); name != "" {
		if len([]rune(name)) > 64 {
			name = string([]rune(name)[:64])
		}
		source += " - " + name
	}
	cb := NewCard().Title(e.i18n.T(MsgHandoff), "orange").
		Markdown(e.i18n.Tf(MsgHandoffSource, source)).Note(e.i18n.T(MsgHandoffPickerHelp)).
		Note(e.i18n.Tf(MsgHandoffPickerPage, d.page+1, pages, len(d.selected), handoffSelectionLimit))
	if handoffNativeForms(p) {
		var options []CardSelectOption
		var selected []string
		for _, target := range visible {
			options = append(options, CardSelectOption{Text: target.name, Value: target.token})
			if d.selected[target.token] {
				selected = append(selected, target.token)
			}
		}
		form := CardForm{ID: d.id + ":" + strconv.Itoa(d.revision), StackButtons: true,
			Fields: []CardFormField{
				{Name: "targets", Label: e.i18n.T(MsgHandoffTargets), Options: options, Multi: true, DefaultValue: strings.Join(selected, ",")},
				{Name: "filter", Label: e.i18n.T(MsgHandoffFilter), DefaultValue: d.filter, MaxLength: 80},
			},
			Submit:       PrimaryBtn(e.i18n.T(MsgHandoffSend), "cmd:/handoff select submit"),
			ExtraSubmits: []CardButton{DefaultBtn(e.i18n.T(MsgHandoffClear), "cmd:/handoff select clear"), DefaultBtn(e.i18n.T(MsgHandoffRefresh), "cmd:/handoff select refresh")},
			Cancel:       DefaultBtn(e.i18n.T(MsgHandoffCancel), "cmd:/handoff select cancel")}
		if pages > 1 {
			form.ExtraSubmits = append(form.ExtraSubmits,
				CardButton{Text: e.i18n.T(MsgHandoffPrevious), Type: "default", Value: "cmd:/handoff select previous", Disabled: d.page == 0},
				CardButton{Text: e.i18n.T(MsgHandoffNext), Type: "default", Value: "cmd:/handoff select next", Disabled: d.page+1 == pages})
		}
		return cb.Form(form).Build()
	}
	var rows []string
	var buttons []CardButton
	for _, target := range visible {
		mark := "[ ] "
		if d.selected[target.token] {
			mark = "[x] "
		}
		rows = append(rows, target.token+". "+mark+target.name)
		buttons = append(buttons, DefaultBtn(mark+target.name, "cmd:/handoff select toggle "+d.id+" "+target.token))
	}
	cb.Markdown(strings.Join(rows, "\n")).ButtonsCompact(buttons...)
	cb.ButtonsCompact(PrimaryBtn(e.i18n.T(MsgHandoffSend), "cmd:/handoff select send "+d.id), DefaultBtn(e.i18n.T(MsgHandoffClear), "cmd:/handoff select reset "+d.id))
	cb.ButtonsCompact(DefaultBtn(e.i18n.T(MsgHandoffRefresh), "cmd:/handoff select refresh "+d.id), DefaultBtn(e.i18n.T(MsgHandoffCancel), "cmd:/handoff select cancel "+d.id))
	if pages > 1 {
		cb.ButtonsCompact(
			CardButton{Text: e.i18n.T(MsgHandoffPrevious), Type: "default", Value: fmt.Sprintf("cmd:/handoff select page %s %d", d.id, d.page), Disabled: d.page == 0},
			CardButton{Text: e.i18n.T(MsgHandoffNext), Type: "default", Value: fmt.Sprintf("cmd:/handoff select page %s %d", d.id, d.page+2), Disabled: d.page+1 == pages})
	}
	return cb.Note(e.i18n.Tf(MsgHandoffTextControls, d.id, d.id, d.id)).Build()
}

func (d *handoffDraft) sourceCurrent(sm *SessionManager) bool {
	return sm == d.store && sm.ActiveSessionID(d.owner.SessionKey) == d.source.ID &&
		findRecordedSession(sm, d.owner.SessionKey, d.ref) == d.source && recordedSessionID(d.source) == d.ref
}

func (e *Engine) handoffDraftFor(msg *Message, p Platform, id string, sm *SessionManager) *handoffDraft {
	rm := e.relayManager
	rm.mu.RLock()
	d := rm.handoffDrafts[id]
	rm.mu.RUnlock()
	owner := relayInbox{p.Name(), msg.SessionKey, msg.UserID}
	if d == nil || d.engine != e || d.owner != owner || d.store != sm || time.Since(d.created) > handoffDraftLifetime {
		return nil
	}
	return d
}

func (d *handoffDraft) saveSelection(p Platform, form *CardFormSubmission) bool {
	for name := range form.Values {
		if name != "targets" && name != "filter" {
			return false
		}
	}
	visible, _ := d.visibleTargets(p)
	offered := make(map[string]bool, len(visible))
	for _, target := range visible {
		offered[target.token] = true
	}
	next := make(map[string]bool, len(d.selected))
	for token := range d.selected {
		if !offered[token] {
			next[token] = true
		}
	}
	if raw := form.Values["targets"]; raw != "" {
		for _, token := range strings.Split(raw, ",") {
			if !offered[token] || next[token] {
				return false
			}
			next[token] = true
		}
	}
	query := strings.TrimSpace(form.Values["filter"])
	if len(next) > handoffSelectionLimit || len([]rune(query)) > 80 {
		return false
	}
	d.selected = next
	if query != d.filter {
		d.page = 0
		d.filter = query
	}
	return true
}

func (e *Engine) handleHandoffPicker(p Platform, msg *Message, args []string, agent Agent, sm *SessionManager) bool {
	if len(args) < 2 || args[0] != "select" {
		return false
	}
	action := args[1]
	if !isHandoffPickerCommand("/handoff " + strings.Join(args, " ")) {
		return false
	}
	id := ""
	if len(args) > 2 {
		id = args[2]
	} else if msg.Form != nil {
		id, _, _ = strings.Cut(msg.Form.ID, ":")
	}
	d := e.handoffDraftFor(msg, p, id, sm)
	if d == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffPickerStale))
		return true
	}
	d.mu.Lock()
	if d.cancelled {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffPickerStale))
		return true
	}
	if d.submitted {
		if action == "retry" {
			e.retryHandoffBatch(p, msg, d, sm)
			return true
		}
		page := 0
		if action == "report" {
			page, _ = strconv.Atoi(args[3])
		}
		card := e.handoffReportCard(d, page)
		d.mu.Unlock()
		e.replyHandoffCard(p, msg.ReplyCtx, card)
		return true
	}
	if time.Since(d.created) > handoffTTL || !d.sourceCurrent(sm) {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffPickerStale))
		return true
	}
	if len(args) == 2 && (msg.Form == nil || msg.Form.ID != d.id+":"+strconv.Itoa(d.revision)) {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgHandoffPickerStale))
		return true
	}
	if action == "cancel" {
		d.cancelled = true
		d.mu.Unlock()
		e.relayManager.mu.Lock()
		delete(e.relayManager.handoffDrafts, d.id)
		e.relayManager.mu.Unlock()
		e.replyHandoffCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T(MsgHandoff), "grey").Markdown(e.i18n.T(MsgHandoffCancelled)).Build())
		return true
	}
	if len(args) == 2 && action != "clear" && !d.saveSelection(p, msg.Form) {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNativeFormInvalid))
		return true
	}
	if action == "submit" || action == "send" {
		e.submitHandoffBatch(p, msg, d, agent)
		return true
	}
	if !e.updateHandoffPicker(d, action, args) {
		d.mu.Unlock()
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgNativeFormInvalid))
		return true
	}
	d.revision++
	card := e.handoffPickerCard(p, d)
	d.mu.Unlock()
	e.replyHandoffCard(p, msg.ReplyCtx, card)
	return true
}

func (e *Engine) updateHandoffPicker(d *handoffDraft, action string, args []string) bool {
	switch action {
	case "clear", "reset":
		d.selected = map[string]bool{}
	case "refresh":
		d.refreshTargets(e.handoffTargets(d.owner))
	case "next":
		d.page++
	case "previous":
		d.page--
	case "toggle":
		token := args[3]
		if _, ok := d.targets[token]; !ok || !d.selected[token] && len(d.selected) >= handoffSelectionLimit {
			return false
		}
		if d.selected[token] {
			delete(d.selected, token)
		} else {
			d.selected[token] = true
		}
	case "page":
		page, err := strconv.Atoi(args[3])
		if err != nil {
			return false
		}
		d.page = page - 1
	case "find":
		d.filter = strings.Join(args[3:], " ")
		if len([]rune(d.filter)) > 80 {
			d.filter = string([]rune(d.filter)[:80])
		}
		d.page = 0
	}
	return true
}
