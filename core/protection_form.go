package core

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (p protectionPanel) request() (Agent, *ProtectionRequest, error) {
	a, sm := p.e.sessionContextForKey(p.session)
	if sm == nil {
		return nil, nil, errProtectionState
	}
	s := sm.GetOrCreateActive(p.session)
	r, err := p.e.protectionRequest(a, s)
	return a, &r, err
}

func (p protectionPanel) canCron() bool {
	return p.e.cronScheduler != nil && !p.e.relayCommandDisabled("cron", p.user)
}

type accessChoice struct {
	code   string
	label  MsgKey
	chosen bool
}

func (p protectionPanel) choices(v protectionPolicy) []accessChoice {
	opts := []accessChoice{
		{"files", "protect_files", v.Files},
		{"images", "protect_images", v.Images},
		{"media", "protect_media", v.Media},
	}
	if p.canCron() {
		opts = append(opts, accessChoice{"cron", "protect_cron", v.Cron})
	}
	return append(opts, accessChoice{"env", "protect_env", v.HideEnv})
}

func directoryOptions(i *I18n, r *ProtectionRequest) ([]CardSelectOption, map[string]directoryGrant, string) {
	var options []CardSelectOption
	var chosen []string
	grants := map[string]directoryGrant{}
	for idx, d := range r.catalog.Directories {
		add := func(suffix string, label MsgKey, write bool) {
			code := fmt.Sprintf("%s%d", suffix, idx+1)
			g := directoryGrant{ID: directoryID(d), Write: write}
			grants[code] = g
			options = append(options, CardSelectOption{Text: d.Name + " · " + i.T(label), Value: code})
			if slices.Contains(r.policy.Directories, g) {
				chosen = append(chosen, code)
			}
		}
		add("r", "protect_ro", false)
		if d.Writable {
			add("w", "protect_rw", true)
		}
	}
	return options, grants, strings.Join(chosen, ",")
}

func (p protectionPanel) addAccessPanel(b *CardBuilder) {
	i := p.e.i18n
	a, r, err := p.request()
	if err != nil {
		return
	}
	if m, ok := a.(ModeSwitcher); ok {
		b.Note(i.Tf("protect_mode", m.GetMode()))
	}
	if r.suspended {
		b.Markdown(i.T("protect_suspended"))
	}
	if p.e.attachmentSendDisabled.Load() {
		b.Markdown(i.T("protect_global_off"))
	}
	if r.sessionPolicy {
		b.Note(i.T("protect_local"))
	} else {
		b.Note(i.T("protect_inherited"))
	}
	var enabled, labels []string
	features := CardFormField{Name: "features", Label: i.T("protect_choices"), Multi: true}
	for _, opt := range p.choices(r.policy) {
		features.Options = append(features.Options, CardSelectOption{Text: i.T(opt.label), Value: opt.code})
		if opt.chosen {
			enabled = append(enabled, opt.code)
			labels = append(labels, i.T(opt.label))
		}
	}
	features.DefaultValue = strings.Join(enabled, ",")
	options, _, selected := directoryOptions(i, r)
	id := p.token("access", r.formBinding(r.catalog))
	if p.forms {
		fields := []CardFormField{features}
		if len(options) > 0 {
			fields = append(fields, CardFormField{Name: "directories", Multi: true, Label: i.T("protect_dirs"), DefaultValue: selected, Options: options})
		} else {
			b.Note(i.T("protect_no_dirs"))
		}
		fields = append(fields, CardFormField{Name: "scope", Label: i.T("protect_scope"), DefaultValue: "session", Required: true, Options: []CardSelectOption{
			{Text: i.T("protect_scope_session"), Value: "session"}, {Text: i.T("protect_project"), Value: "project"},
		}})
		f := CardForm{ID: id, Fields: fields, Submit: PrimaryBtn(i.T("protect_save_access"), "cmd:/protect save"), Cancel: DefaultBtn(i.T("protect_cancel"), "cmd:/protect cancel-access")}
		f.ExtraSubmits = []CardButton{DefaultBtn(i.T("protect_defaults"), "cmd:/protect defaults")}
		if r.sessionPolicy {
			f.ExtraSubmits = append(f.ExtraSubmits, DefaultBtn(i.T("protect_inherit"), "cmd:/protect inherit"))
		}
		b.Form(f)
	} else {
		var list []string
		for _, op := range features.Options {
			list = append(list, op.Value+"="+op.Text)
		}
		for _, op := range options {
			list = append(list, op.Value+"="+op.Text)
		}
		for _, d := range r.Access.Directories {
			labels = append(labels, d.Name+" · "+i.T(map[bool]MsgKey{true: "protect_rw", false: "protect_ro"}[d.Writable]))
		}
		b.Markdown(i.T("protect_choices") + " · " + strings.Join(labels, " / ") + "\n" + strings.Join(list, " · "))
		b.Note(i.Tf("protect_text_access", id))
	}
	if p.canCron() {
		b.Note(i.T("protect_cron_scope"))
	}
	b.Note(i.T("protect_bound"))
	for _, line := range []struct {
		msg   MsgKey
		names []string
	}{{"protect_tools_ok", p.tools.Available}, {"protect_tools_outside", p.tools.Outside}, {"protect_tools_missing", p.tools.Missing}} {
		if len(line.names) > 0 {
			b.Note(i.Tf(line.msg, strings.Join(line.names, ", ")))
		}
	}
}

func (p protectionPanel) parseGrants(r *ProtectionRequest, features, dirs string) (protectionPolicy, bool) {
	v := protectionPolicy{Provider: providerBinding(&r.Provider)}
	if features != "" && features != "-" {
		for _, name := range strings.Split(features, ",") {
			switch name {
			case "files":
				v.Files = true
			case "images":
				v.Images = true
			case "media":
				v.Media = true
			case "cron":
				if !p.canCron() {
					return v, false
				}
				v.Cron = true
			case "env":
				v.HideEnv = true
			default:
				return v, false
			}
		}
	}
	if dirs == "" || dirs == "-" {
		return v, true
	}
	_, choices, _ := directoryOptions(p.e.i18n, r)
	seen := map[string]bool{}
	for _, key := range strings.Split(dirs, ",") {
		g, ok := choices[key]
		if !ok || seen[g.ID] {
			return v, false
		}
		seen[g.ID] = true
		v.Directories = append(v.Directories, g)
	}
	return v, true
}

func (p protectionPanel) submitAccess(args []string, form *CardFormSubmission) MsgKey {
	var id, verb, scope, features, dirs string
	if form != nil && len(args) == 1 {
		id, verb, scope, features, dirs = form.ID, args[0], form.Values["scope"], form.Values["features"], form.Values["directories"]
	} else if form == nil && len(args) >= 3 && len(args) <= 5 && args[0] == "set" {
		id, scope = args[1], args[2]
		switch {
		case len(args) == 3 && scope == "inherit":
			verb = "inherit"
		case len(args) == 4 && args[3] == "defaults":
			verb = "defaults"
		case len(args) == 5:
			verb, features, dirs = "save", args[3], args[4]
		}
	} else {
		return MsgNativeFormInvalid
	}
	binding, valid := p.consume(id, "access")
	if !valid {
		return "protect_stale"
	}
	a, r, err := p.request()
	if err != nil || binding != r.formBinding(r.catalog) {
		return "protect_stale"
	}
	if verb == "cancel-access" {
		return "protect_cancelled"
	}
	if verb == "inherit" {
		scope = "inherit"
	} else if scope != "session" && scope != "project" {
		return MsgNativeFormInvalid
	}
	var v protectionPolicy
	switch verb {
	case "inherit":
	case "defaults":
		v = defaultProtectionPolicy()
	case "save":
		if form != nil {
			if _, present := form.Values["features"]; !present {
				return MsgNativeFormInvalid
			}
		}
		v, valid = p.parseGrants(r, features, dirs)
		if !valid {
			return MsgNativeFormInvalid
		}
	default:
		return MsgNativeFormInvalid
	}
	if len(v.Directories) > 0 || v.HideEnv {
		_, r.Access, _ = v.resolve(providerBinding(&r.Provider), r.catalog)
		ctx, cancel := context.WithTimeout(p.e.ctx, 5*time.Second)
		defer cancel()
		if err := a.(CredentialProtectionAgent).CheckCredentialProtection(ctx, *r); err != nil {
			return protectionFailure(err)
		}
	}
	_, now, err := p.request()
	if err != nil || binding != now.formBinding(now.catalog) || !p.e.isAdmin(p.user) || p.e.relayCommandDisabled("protect", p.user) {
		return "protect_stale"
	}
	if err := p.e.saveProtectionAccess(r, scope, v, p.revision); err != nil {
		return "protect_save"
	}
	return "protect_access_saved"
}
