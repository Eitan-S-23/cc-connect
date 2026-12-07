package core

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func (e *Engine) cmdProject(p Platform, msg *Message, args []string) {
	if e.peerAuthority(p, msg) != nil || e.relayManager == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T("project_create_authority"))
		return
	}
	rm := e.relayManager
	owner := e.peerOwner(msg)
	rm.mu.RLock()
	creator := rm.creation
	rm.mu.RUnlock()
	if creator == nil || !rm.instanceAuthority(owner) {
		e.reply(p, msg.ReplyCtx, e.i18n.T("project_create_authority"))
		return
	}
	if sender, ok := p.(CardFormSender); !ok || !sender.SupportsCardForms() {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderManageUnsupported))
		return
	}
	action := "home"
	if len(args) > 0 {
		action = args[0]
	}
	var card *Card
	var err error
	switch action {
	case "home":
		card, err = e.projectCreationHome(creator, owner)
	case "new":
		creator.mu.Lock()
		form := projectCreationForm{ID: rand.Text(), Step: "agent", Expires: time.Now().Add(providerFormTTL)}
		creator.forms[owner] = form
		creator.mu.Unlock()
		var options []CardSelectOption
		agents := ListRegisteredAgents()
		sort.Strings(agents)
		for _, agent := range agents {
			options = append(options, CardSelectOption{Text: agent, Value: agent})
		}
		card = NewCard().Title(e.i18n.T("project_create_title"), "blue").Markdown(e.i18n.T("project_create_agent_help")).Form(CardForm{ID: form.ID, StackButtons: true,
			Fields: []CardFormField{{Name: "agent", Label: e.i18n.T("project_create_agent"), Required: true, Options: options}},
			Submit: PrimaryBtn(e.i18n.T("relay_next"), "cmd:/project choose"), Cancel: DefaultBtn(e.i18n.T(MsgProviderManageCancelButton), "cmd:/project discard")}).Build()
	case "choose":
		creator.mu.Lock()
		form, ok := creator.forms[owner]
		if !ok || msg.Form == nil || form.ID != msg.Form.ID || form.Step != "agent" || time.Now().After(form.Expires) || !slices.Contains(ListRegisteredAgents(), msg.Form.Values["agent"]) {
			err = errors.New("invalid project agent selection")
		} else {
			form.ID, form.Step, form.Agent = rand.Text(), "details", msg.Form.Values["agent"]
			creator.forms[owner] = form
			card, err = e.projectCreationDetails(creator, form, projectcreate.Spec{})
		}
		creator.mu.Unlock()
	case "preview":
		creator.mu.Lock()
		form, ok := creator.forms[owner]
		if !ok || msg.Form == nil || form.ID != msg.Form.ID || form.Step != "details" || time.Now().After(form.Expires) {
			creator.mu.Unlock()
			err = errors.New("invalid creation form")
			break
		}
		plan, parseErr := creationPlanFromForm(form.Agent, msg.Form.Values)
		if parseErr != nil {
			creator.mu.Unlock()
			err = parseErr
			break
		}
		form.Step = "saving"
		creator.forms[owner] = form
		creator.mu.Unlock()
		var batch projectCreationBatch
		batch, err = creator.create(owner, plan)
		creator.mu.Lock()
		if current := creator.forms[owner]; current.ID == form.ID {
			if err == nil {
				delete(creator.forms, owner)
			} else {
				form.Step = "details"
				creator.forms[owner] = form
			}
		}
		creator.mu.Unlock()
		if err == nil {
			card = e.projectCreationCard(creator, batch)
		}
	case "confirm", "cancel", "status", "retry", "restart":
		if len(args) != 2 {
			err = errors.New("project batch required")
			break
		}
		var batch projectCreationBatch
		if action == "confirm" || action == "cancel" {
			batch, err = creator.confirm(args[1], owner, action == "cancel")
		} else if action == "retry" {
			batch, err = creator.retry(args[1], owner)
		} else {
			batch, err = creator.batch(args[1], owner)
		}
		if err != nil {
			break
		}
		if action == "restart" {
			if batch.State != "complete" && batch.State != "cancelled" {
				err = errors.New("finish the creation batch before restart")
				break
			}
			for _, engine := range rm.providerSyncEngines() {
				engine.relayActivity.mu.Lock()
				busy := engine.relayActivity.active != 0 || engine.relayActivity.reserved
				engine.relayActivity.mu.Unlock()
				if busy {
					e.reply(p, msg.ReplyCtx, e.i18n.T("project_create_busy"))
					return
				}
			}
			e.cmdRestart(p, msg)
			return
		}
		card = e.projectCreationCard(creator, batch)
	case "edit-item", "save-item":
		card, err = e.editCreationItem(creator, owner, msg.Form, action)
	case "discard":
		creator.mu.Lock()
		if form, ok := creator.forms[owner]; ok && msg.Form != nil && form.ID == msg.Form.ID {
			delete(creator.forms, owner)
		} else {
			err = errors.New("invalid project form")
		}
		creator.mu.Unlock()
		if err == nil {
			card, err = e.projectCreationHome(creator, owner)
		}
	default:
		err = errors.New("unknown project operation")
	}
	if err != nil {
		// Never echo config parser errors or registration responses.
		key := MsgKey("project_create_invalid")
		for _, candidate := range []struct {
			err error
			key MsgKey
		}{
			{projectcreate.ErrName, "project_create_error_name"},
			{projectcreate.ErrTemplate, "project_create_error_template"},
			{projectcreate.ErrDirectory, "project_create_error_directory"},
			{projectcreate.ErrAgent, "project_create_error_agent"},
			{projectcreate.ErrEndpoint, "project_create_error_endpoint"},
			{projectcreate.ErrActiveBatch, "project_create_error_active"},
		} {
			if errors.Is(err, candidate.err) {
				key = candidate.key
				break
			}
		}
		e.reply(p, msg.ReplyCtx, e.i18n.T(key))
		return
	}
	e.replyWithCard(p, msg.ReplyCtx, card)
}

func (e *Engine) projectCreationDetails(p *ProjectCreator, form projectCreationForm, item projectcreate.Spec) (*Card, error) {
	options, err := p.callbacks.Options(form.Agent)
	if err != nil {
		return nil, err
	}
	templates := []CardSelectOption{{Text: e.i18n.T("project_create_empty_template"), Value: "none"}}
	for _, name := range options.Templates {
		templates = append(templates, CardSelectOption{Text: name, Value: name})
	}
	providers := []CardSelectOption{{Text: e.i18n.T("project_create_keep_provider"), Value: "none"}}
	for _, name := range options.Providers {
		providers = append(providers, CardSelectOption{Text: name, Value: name})
	}
	fields := []CardFormField{
		{Name: "template", Label: e.i18n.T("project_create_template"), Options: templates, DefaultValue: "none"},
		{Name: "name", Label: e.i18n.T("project_create_name"), Required: true, MaxLength: 64, DefaultValue: item.Name},
		{Name: "bot", Label: e.i18n.T("project_create_bot"), Required: true, MaxLength: 60, DefaultValue: item.BotName},
		{Name: "count", Label: e.i18n.T("project_create_count"), DefaultValue: "1", Required: true, MaxLength: 2},
		{Name: "start", Label: e.i18n.T("project_create_start"), DefaultValue: "1", MaxLength: 6},
		{Name: "work", Label: e.i18n.T("project_create_work"), DefaultValue: options.WorkRoot, MaxLength: 500},
		{Name: "provider", Label: e.i18n.T(MsgProviderManageProviderLabel), Options: providers, DefaultValue: "none"},
		{Name: "model", Label: e.i18n.T(MsgProviderFormModel), DefaultValue: item.Model, MaxLength: 200},
		{Name: "command", Label: e.i18n.T("project_create_command"), DefaultValue: item.Command, MaxLength: 500},
	}
	if item.Template != "" {
		fields[0].DefaultValue = item.Template
	}
	if item.Provider != "" {
		fields[6].DefaultValue = item.Provider
	}
	if options.ServiceEndpoint {
		fields = append(fields, CardFormField{Name: "endpoint", Label: e.i18n.T("project_create_endpoint"), Required: true, DefaultValue: item.Endpoint, MaxLength: 500})
	}
	action := "preview"
	if form.Step == "item" {
		action = "save-item"
		fields[3].Disabled, fields[4].Disabled = true, true
		fields[5].DefaultValue = item.WorkDir
	}
	return NewCard().Title(e.i18n.T("project_create_title")+" · "+form.Agent, "blue").Markdown(e.i18n.T("project_create_details_help")).Form(CardForm{ID: form.ID, StackButtons: true, Fields: fields,
		Submit: PrimaryBtn(e.i18n.T(MsgProviderManagePreviewButton), "cmd:/project "+action), Cancel: DefaultBtn(e.i18n.T(MsgProviderManageCancelButton), "cmd:/project discard")}).Build(), nil
}

func creationPlanFromForm(agent string, values map[string]string) (projectcreate.Plan, error) {
	count, err := strconv.Atoi(values["count"])
	if err != nil || count < 1 || count > projectcreate.MaxItems {
		return projectcreate.Plan{}, errors.New("invalid project count")
	}
	start, _ := strconv.Atoi(values["start"])
	if start < 0 || start > 999999 {
		return projectcreate.Plan{}, errors.New("invalid start index")
	}
	template, provider := values["template"], values["provider"]
	if template == "none" {
		template = ""
	}
	if provider == "none" {
		provider = ""
	}
	var plan projectcreate.Plan
	for index := 0; index < count; index++ {
		name, bot := strings.TrimSpace(values["name"]), strings.TrimSpace(values["bot"])
		if count > 1 {
			name += strconv.Itoa(start + index)
			bot += strconv.Itoa(start + index)
		}
		work := strings.TrimSpace(values["work"])
		if work != "" {
			work = filepath.Join(work, name, "work")
		}
		endpoint := strings.ReplaceAll(strings.TrimSpace(values["endpoint"]), "{n}", strconv.Itoa(start+index))
		plan.Items = append(plan.Items, projectcreate.Spec{Name: name, BotName: bot, Agent: agent, Template: template, WorkDir: work, Provider: provider, Model: strings.TrimSpace(values["model"]), Command: strings.TrimSpace(values["command"]), Endpoint: endpoint})
	}
	return plan, projectcreate.Validate(plan)
}

func (e *Engine) projectCreationHome(p *ProjectCreator, owner relaypeer.Owner) (*Card, error) {
	journal, err := p.journal()
	if err != nil {
		return nil, err
	}
	cb := NewCard().Title(e.i18n.T("project_create_title"), "blue").ButtonsEqual(PrimaryBtn(e.i18n.T("project_create_new"), "cmd:/project new"))
	var batches []projectCreationBatch
	for _, batch := range journal.Batches {
		if batch.Owner == owner {
			batches = append(batches, batch)
		}
	}
	sort.Slice(batches, func(i, j int) bool { return batches[i].Created.After(batches[j].Created) })
	for _, batch := range batches[:min(20, len(batches))] {
		cb.ButtonsEqual(DefaultBtn(batch.Created.Format("01-02 15:04")+" · "+e.i18n.T(MsgKey("project_create_"+batch.State)), "cmd:/project status "+batch.ID))
	}
	return cb.Build(), nil
}

func (e *Engine) projectCreationCard(p *ProjectCreator, batch projectCreationBatch) *Card {
	cb := NewCard().Title(e.i18n.T("project_create_title"), "blue").Markdown(e.i18n.T("project_create_lifecycle"))
	cb.Note(e.i18n.T(MsgKey("project_create_" + batch.State)))
	var options []CardSelectOption
	allReady := true
	anySaved := false
	for i, item := range batch.Items {
		state := item.State
		if state == "saved" && p.runtimeReady(item.Spec.Name, item.Platform) {
			state = "ready"
		}
		allReady = allReady && state == "ready"
		anySaved = anySaved || state == "saved"
		cb.Markdown(fmt.Sprintf("%d. **%s** · %s\n%s · %s\n%s", i+1, item.Spec.Name, item.Spec.BotName, item.Spec.Agent, item.Spec.Template, e.i18n.T(MsgKey("project_create_"+state))))
		options = append(options, CardSelectOption{Text: item.Spec.Name, Value: strconv.Itoa(i)})
		if state == "waiting" && batch.State == "active" && time.Now().Before(batch.Expires) {
			var registration ProjectRegistration
			if p.unseal(batch.ID, item.Secrets, &registration) == nil && validProjectAuthorizationURL(registration.URL) && time.Now().Before(registration.Expires) {
				cb.Markdown("[" + e.i18n.T("project_create_authorize") + "](" + registration.URL + ")")
			}
		}
	}
	if batch.State == "preview" {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("project_create_begin"), "cmd:/project confirm "+batch.ID))
		cb.Form(CardForm{ID: batch.ID, StackButtons: true, Fields: []CardFormField{{Name: "item", Label: e.i18n.T("project_create_edit_item"), Options: options, Required: true, DefaultValue: "0"}},
			Submit: DefaultBtn(e.i18n.T("project_create_edit_item"), "cmd:/project edit-item"), Cancel: DefaultBtn(e.i18n.T("project_create_back"), "cmd:/project")})
	} else if batch.State == "active" || batch.State == "cancelling" {
		if link := p.pageURL(batch); link != "" {
			cb.Markdown("[" + e.i18n.T("project_create_batch_link") + "](" + link + ")")
			if p.rm.peers.Listener().URL == "" {
				cb.Note(e.i18n.T("project_create_local_link"))
			}
		}
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("project_create_retry"), "cmd:/project retry "+batch.ID))
	}
	if batch.State != "cancelled" && batch.State != "complete" {
		cb.ButtonsEqual(DefaultBtn(e.i18n.T(MsgProviderManageCancelButton), "cmd:/project cancel "+batch.ID))
	}
	if (batch.State == "complete" || batch.State == "cancelled") && !allReady && anySaved {
		cb.Note(e.i18n.T("project_create_restart_help")).ButtonsEqual(PrimaryBtn(e.i18n.T("project_create_restart"), "cmd:/project restart "+batch.ID))
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_refresh"), "cmd:/project status "+batch.ID)).ButtonsEqual(DefaultBtn(e.i18n.T("project_create_back"), "cmd:/project")).Build()
}

func (p *ProjectCreator) runtimeReady(name, platformName string) bool {
	p.rm.mu.RLock()
	e := p.rm.engines[name]
	p.rm.mu.RUnlock()
	if e == nil {
		return false
	}
	e.platformLifecycleMu.Lock()
	defer e.platformLifecycleMu.Unlock()
	for platform, ready := range e.platformReady {
		if ready && platform != nil && platform.Name() == platformName {
			return true
		}
	}
	return false
}

func (p *ProjectCreator) retry(id string, owner relaypeer.Owner) (projectCreationBatch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	batch, err := p.batch(id, owner)
	if err != nil || batch.State != "active" && batch.State != "cancelling" || time.Now().After(batch.Expires) {
		return batch, errors.New("creation batch unavailable")
	}
	for i := range batch.Items {
		item := &batch.Items[i]
		switch item.State {
		case "saved", "ready", "cancelled":
			continue
		case "begin_failed", "starting", "expired", "denied":
			if p.inflight[batch.ID] {
				break
			}
			item.State, item.Secrets, item.Next = "queued", "", time.Time{}
			if batch.State == "cancelling" {
				item.State = "cancelled"
			}
		case "save_failed":
			item.State, item.Next = "approved", time.Time{}
		}
		break
	}
	return batch, p.save(batch)
}

func (e *Engine) editCreationItem(p *ProjectCreator, owner relaypeer.Owner, submission *CardFormSubmission, action string) (*Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if submission == nil {
		return nil, errors.New("missing creation form")
	}
	if action == "edit-item" {
		batch, err := p.batch(submission.ID, owner)
		index, indexErr := strconv.Atoi(submission.Values["item"])
		if err != nil || indexErr != nil || batch.State != "preview" || index < 0 || index >= len(batch.Items) {
			return nil, errors.New("invalid creation item")
		}
		form := projectCreationForm{ID: rand.Text(), Step: "item", Batch: batch.ID, Item: index, Agent: batch.Items[index].Spec.Agent, Expires: time.Now().Add(providerFormTTL)}
		p.forms[owner] = form
		return e.projectCreationDetails(p, form, batch.Items[index].Spec)
	}
	form, ok := p.forms[owner]
	if !ok || form.ID != submission.ID || form.Step != "item" || time.Now().After(form.Expires) {
		return nil, errors.New("invalid item edit")
	}
	batch, err := p.batch(form.Batch, owner)
	if err != nil || batch.State != "preview" {
		return nil, errors.New("batch no longer editable")
	}
	submission.Values["count"] = "1"
	plan, err := creationPlanFromForm(form.Agent, submission.Values)
	if err != nil {
		return nil, err
	}
	plan.Items[0].WorkDir = strings.TrimSpace(submission.Values["work"])
	batch.Items[form.Item].Spec = plan.Items[0]
	plan.Items = nil
	for _, item := range batch.Items {
		plan.Items = append(plan.Items, item.Spec)
	}
	plan, err = p.callbacks.Preview(plan)
	if err != nil {
		return nil, err
	}
	for i := range plan.Items {
		batch.Items[i].Spec = plan.Items[i]
	}
	if err := p.save(batch); err != nil {
		return nil, err
	}
	delete(p.forms, owner)
	return e.projectCreationCard(p, batch), nil
}
