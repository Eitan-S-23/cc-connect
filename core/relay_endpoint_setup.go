package core

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaycert"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (e *Engine) preparePeerInvitation(p Platform, msg *Message) (bool, error) {
	rm := e.relayManager
	if rm.peers.Listener().URL != "" {
		status := rm.peers.CertificateStatus()
		if status != nil && status.State != "ready" {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgRelayCertificate, status.Identifier, relayStateText(e.i18n, status.State), status.NotAfter.UTC().Format(time.RFC3339), status.LastError))
			return false, nil
		}
		return true, nil
	}
	port := 9000
	if configured := os.Getenv("CC_RELAY_PORT"); configured != "" {
		value, err := strconv.Atoi(configured)
		if err != nil || value < 1 || value > 65535 {
			return false, fmt.Errorf("%s", e.i18n.T(MsgRelayPeerPort))
		}
		port = value
	}
	if address, err := relaypeer.CloudStudioURL(os.Getenv, port); err == nil {
		if err := rm.tasks.SetMeta("endpoint_owner", e.peerOwner(msg)); err != nil {
			return false, err
		}
		return true, rm.peers.StartListener(relaypeer.ListenerConfig{Listen: fmt.Sprintf("0.0.0.0:%d", port), URL: address, TrustedProxy: true})
	}
	if os.Getenv("X_IDE_SPACE_KEY") != "" || os.Getenv("IDE_APP_ACCESS_URL_DOMAIN") != "" || os.Getenv("X_IDE_SPACE_HOST") != "" {
		e.openPeerForm(p, msg, "listen_proxy", nil, e.i18n.T("relay_endpoint_cloudstudio_incomplete"))
		return false, nil
	}
	ctx, cancel := context.WithTimeout(e.ctx, 3*time.Second)
	defer cancel()
	candidate, discoverErr := relaycert.AutoDiscover(ctx)
	values := map[string]string{"url": candidate.Address, "alias": rm.peers.Alias()}
	var saved relaycert.Config
	_ = rm.tasks.Meta("automatic_endpoint", &saved)
	values["email"] = saved.Email
	if saved.AgreeTerms {
		values["agree_terms"] = "yes"
	}
	rm.peersMu.Lock()
	var draft peerForm
	for _, previous := range rm.peerForms {
		if previous.Kind == "auto_endpoint" && previous.Owner == e.peerOwner(msg) && previous.Edited && previous.Updated.After(draft.Updated) {
			draft = previous
		}
	}
	for key, value := range draft.Values {
		if value != "" {
			values[key] = value
		}
	}
	rm.peersMu.Unlock()
	if values["url"] != "" {
		candidate.Address = values["url"]
	}
	saved.Email, saved.AgreeTerms = values["email"], values["agree_terms"] == "yes"
	form := peerForm{ID: relaytask.NewID(), Kind: "auto_endpoint", Owner: e.peerOwner(msg), Expires: time.Now().Add(30 * time.Minute), Fields: []string{"url", "email", "agree_terms"}, Values: values}
	if candidate.Address != "" && saved.Email != "" && saved.AgreeTerms {
		if err := e.submitAutomaticEndpoint(msg, form, nil); err != nil {
			return false, err
		}
		e.reply(p, msg.ReplyCtx, e.i18n.T("relay_endpoint_preparing"))
		return false, nil
	}
	native := CardForm{ID: form.ID, Submit: PrimaryBtn(e.i18n.T("relay_endpoint_prepare"), "cmd:/relay peer submit"), Cancel: DefaultBtn(e.i18n.T(MsgRelayPeerCancel), "cmd:/relay peer cancel")}
	native.StackButtons = true
	if candidate.Address == "" {
		native.Fields = append(native.Fields, CardFormField{Name: "url", Label: e.i18n.T("relay_endpoint_address"), Required: true, MaxLength: 256})
	}
	if saved.Email == "" {
		native.Fields = append(native.Fields, CardFormField{Name: "email", Label: e.i18n.T("relay_endpoint_email"), Required: true, MaxLength: 256})
	}
	if !saved.AgreeTerms {
		native.Fields = append(native.Fields, CardFormField{Name: "agree_terms", Label: e.i18n.T("relay_endpoint_terms"), Required: true, Options: []CardSelectOption{{Text: e.i18n.T("relay_endpoint_agree"), Value: "yes"}}})
	}
	rm.peersMu.Lock()
	if rm.peerForms == nil {
		rm.peerForms = map[string]peerForm{}
	}
	err := rm.savePeerFormLocked(form)
	rm.peersMu.Unlock()
	if err != nil {
		return false, err
	}
	card := NewCard().Title(e.i18n.T(MsgRelayPeerTitle), "blue").Markdown(e.i18n.T("relay_endpoint_ca_info"))
	if discoverErr != nil {
		card.Note(e.i18n.T("relay_endpoint_discovery_missing"))
	} else {
		card.Markdown(candidate.Address)
	}
	card.Form(native)
	e.replyWithCard(p, msg.ReplyCtx, card.Build())
	return false, nil
}

func (e *Engine) submitAutomaticEndpoint(msg *Message, form peerForm, values map[string]string) error {
	settings := map[string]string{}
	for k, v := range form.Values {
		settings[k] = v
	}
	for k, v := range values {
		settings[k] = strings.TrimSpace(v)
	}
	if _, err := relaypeer.Endpoint(settings["url"]); err != nil {
		return err
	}
	u, _ := url.Parse(settings["url"])
	port := u.Port()
	if port == "" {
		port = "443"
	}
	cfg := relaycert.Config{Identifier: u.Hostname(), Directory: "https://acme-v02.api.letsencrypt.org/directory", Email: settings["email"], AgreeTerms: settings["agree_terms"] == "yes", ChallengeListen: "0.0.0.0:80"}
	if cfg.Email == "" || !strings.Contains(cfg.Email, "@") || !cfg.AgreeTerms {
		return fmt.Errorf("%s", e.i18n.T("relay_endpoint_required"))
	}
	rm := e.relayManager
	if err := rm.tasks.SetMeta("automatic_endpoint", cfg); err != nil {
		return err
	}
	if err := rm.tasks.SetMeta("endpoint_owner", e.peerOwner(msg)); err != nil {
		return err
	}
	if err := rm.tasks.SetMeta("endpoint_invitation_pending", true); err != nil {
		return err
	}
	if err := rm.tasks.SetMeta("endpoint_invitation_delivery", struct {
		Attempts int
		Next     time.Time
	}{}); err != nil {
		return err
	}
	err := rm.peers.StartListener(relaypeer.ListenerConfig{Listen: "0.0.0.0:" + port, URL: settings["url"], Automatic: &cfg})
	if err != nil {
		_ = rm.tasks.SetMeta("endpoint_invitation_pending", false)
	}
	return err
}
