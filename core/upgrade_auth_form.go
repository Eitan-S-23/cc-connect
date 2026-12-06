package core

import (
	"context"
	"crypto/rand"
	"strings"
	"time"
)

type upgradeAuthForm struct {
	Owner    providerImportScope
	Expires  time.Time
	Saving   bool
	Revision string
}

func (e *Engine) upgradeAuthCard() *Card {
	mode, _, err := loadUpdateAuth(e.dataDir)
	label := e.i18n.T(MsgUpgradeAnonymous)
	if mode == updateAuthToken {
		label = e.i18n.T(MsgUpgradeToken)
	}
	if err != nil {
		label = e.i18n.T(MsgUpgradeAuthFailed)
	}
	return NewCard().Title(e.i18n.T(MsgCardTitleUpgrade), "blue").
		Markdown(e.i18n.Tf(MsgUpgradeAuthCurrent, label)).
		ButtonsEqual(DefaultBtn(e.i18n.T(MsgUpgradeAnonymous), "cmd:/upgrade auth anonymous")).
		ButtonsEqual(DefaultBtn(e.i18n.T(MsgUpgradeToken), "cmd:/upgrade auth token")).
		ButtonsEqual(DefaultBtn(e.i18n.T(MsgUpgradeCheckButton), "cmd:/upgrade check")).
		ButtonsEqual(PrimaryBtn(e.i18n.T(MsgUpgradeInstallButton), "cmd:/upgrade confirm")).
		ButtonsEqual(DefaultBtn(e.i18n.T(MsgUpgradeClearToken), "cmd:/upgrade auth clear")).Build()
}

func (e *Engine) cmdUpgradeAuth(p Platform, msg *Message, args []string) {
	if msg.UserID == "" || !e.isAdmin(msg.UserID) {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgAdminRequired, "/upgrade"))
		return
	}
	private, ok := p.(PrivateChatDetector)
	if !ok || !private.IsPrivateChat(msg.ReplyCtx) {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgRelayLivePrivateOnly))
		return
	}
	if len(args) == 0 {
		e.replyWithCard(p, msg.ReplyCtx, e.upgradeAuthCard())
		return
	}
	if len(args) != 1 {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeAuthUsage))
		return
	}
	owner := providerImportScope{platform: msg.Platform, session: msg.SessionKey, user: msg.UserID}
	switch args[0] {
	case "anonymous", "clear":
		if err := saveUpdateAuth(e.dataDir, updateAuthAnonymous, ""); err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeAuthFailed))
			return
		}
		e.upgradeFormMu.Lock()
		e.upgradeForms = nil
		e.upgradeFormMu.Unlock()
		e.replyWithCard(p, msg.ReplyCtx, e.upgradeAuthCard())
	case "token":
		forms, ok := p.(CardFormSender)
		if !ok || !forms.SupportsCardForms() {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeAuthUnsupported))
			return
		}
		id := rand.Text()
		e.upgradeFormMu.Lock()
		if e.upgradeForms == nil {
			e.upgradeForms = make(map[string]upgradeAuthForm)
		}
		for key, f := range e.upgradeForms {
			if time.Now().After(f.Expires) || f.Owner == owner {
				delete(e.upgradeForms, key)
			}
		}
		if len(e.upgradeForms) >= 32 {
			e.upgradeFormMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeAuthFailed))
			return
		}
		e.upgradeForms[id] = upgradeAuthForm{Owner: owner, Expires: time.Now().Add(30 * time.Minute), Revision: updateAuthRevision(e.dataDir)}
		e.upgradeFormMu.Unlock()
		card := NewCard().Title(e.i18n.T(MsgUpgradeToken), "blue").Markdown(e.i18n.T(MsgUpgradeTokenHint)).Markdown(e.i18n.Tf("relay_upgrade_token_help", UpdateRepository)).Form(CardForm{
			ID: id, Fields: []CardFormField{{Name: "token", Label: "GitHub token", Secret: true, Required: true, MaxLength: 1000}},
			Submit: PrimaryBtn(e.i18n.T(MsgUpgradeTokenSave), "cmd:/upgrade auth submit"),
			Cancel: DefaultBtn(e.i18n.T(MsgRelayPeerCancel), "cmd:/upgrade auth cancel"),
		}).Build()
		e.replyWithCard(p, msg.ReplyCtx, card)
	case "submit", "cancel":
		if msg.Form == nil {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderFormExpired))
			return
		}
		e.upgradeFormMu.Lock()
		f, ok := e.upgradeForms[msg.Form.ID]
		if !ok || f.Owner != owner || f.Saving || time.Now().After(f.Expires) {
			e.upgradeFormMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderFormExpired))
			return
		}
		if args[0] == "cancel" {
			delete(e.upgradeForms, msg.Form.ID)
			e.upgradeFormMu.Unlock()
			e.replyWithCard(p, msg.ReplyCtx, e.upgradeAuthCard())
			return
		}
		f.Saving = true
		e.upgradeForms[msg.Form.ID] = f
		e.upgradeFormMu.Unlock()
		token := strings.TrimSpace(msg.Form.Values["token"])
		ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
		validate := e.updateTokenValidator
		if validate == nil {
			validate = newReleaseUpdater().validateToken
		}
		err := validate(ctx, token)
		cancel()
		e.upgradeFormMu.Lock()
		current, exists := e.upgradeForms[msg.Form.ID]
		// A concurrent clear or replacement must not be undone by a late check.
		if !exists || current.Owner != owner {
			e.upgradeFormMu.Unlock()
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgProviderFormExpired))
			return
		}
		if err == nil {
			err = saveUpdateAuthRevision(e.dataDir, updateAuthToken, token, &f.Revision)
		}
		if err == nil {
			delete(e.upgradeForms, msg.Form.ID)
		} else {
			f.Saving = false
			e.upgradeForms[msg.Form.ID] = f
		}
		e.upgradeFormMu.Unlock()
		if err != nil {
			e.reply(p, msg.ReplyCtx, e.updateErrorText(err))
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.upgradeAuthCard())
	default:
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeAuthUsage))
	}
}
