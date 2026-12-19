package core

import (
	"log/slog"
	"strings"
	"time"
)

func (e *Engine) effectiveCardMode() string {
	if e.projectState != nil {
		if mode := e.projectState.CardMode(); mode == "legacy" || mode == "rich" {
			return mode
		}
	}
	if e.displaySnapshot().CardMode == "rich" {
		return "rich"
	}
	return "legacy"
}

func (e *Engine) cmdDisplay(p Platform, msg *Message, args []string) {
	_, inPlace := p.(AuthenticatedCardNavigable)
	e.replyWithCard(p, msg.ReplyCtx, e.displayCommandCard(args, msg.UserID, inPlace))
}

func (e *Engine) displayCommandCard(args []string, userID string, inPlace bool) *Card {
	e.userRolesMu.RLock()
	disabled, roles := e.disabledCmds["display"], e.userRoles
	e.userRolesMu.RUnlock()
	if roles != nil {
		if role := roles.ResolveRole(userID); role != nil {
			disabled = role.DisabledCmds["display"]
		}
	}
	if disabled {
		return e.simpleCard(e.i18n.T(MsgDisplayTitle), "grey", e.i18n.Tf(MsgCommandDisabled, "/display"))
	}
	feedback := ""
	if len(args) > 0 {
		mode := strings.ToLower(args[0])
		if len(args) != 1 || (mode != "legacy" && mode != "rich" && mode != "reset") {
			feedback = e.i18n.T(MsgDisplayUsage)
		} else if userID == "" || !e.isAdmin(userID) {
			feedback = e.i18n.Tf(MsgAdminRequired, "/display")
		} else {
			if mode == "reset" {
				mode = ""
			}
			if e.projectState == nil {
				feedback = e.i18n.T(MsgDisplaySaveFailed)
			} else if err := e.projectState.SetCardMode(mode); err != nil {
				slog.Error("display: save mode", "project", e.name, "error", err)
				feedback = e.i18n.T(MsgDisplaySaveFailed)
			} else {
				feedback = e.i18n.T(MsgDisplaySaved)
			}
		}
	}
	mode := e.effectiveCardMode()
	cb := NewCard().Title(e.i18n.T(MsgDisplayTitle), "turquoise").
		Markdown(e.i18n.Tf(MsgDisplayStatus, e.name, mode)).
		Markdown(e.i18n.T(MsgDisplayDescription))
	if feedback != "" {
		cb.Markdown(feedback)
	}
	prefix := "cmd:"
	if inPlace {
		prefix = "act:"
	}
	legacy := DefaultBtn(e.i18n.T(MsgDisplayLegacy), prefix+"/display legacy")
	rich := DefaultBtn(e.i18n.T(MsgDisplayRich), prefix+"/display rich")
	if mode == "rich" {
		rich.Type = "primary"
	} else {
		legacy.Type = "primary"
	}
	return cb.ButtonsEqual(legacy, rich).
		Buttons(DefaultBtn(e.i18n.T(MsgDisplayReset), prefix+"/display reset")).
		Note(e.i18n.T(MsgDisplayUsage)).Build()
}

func (e *Engine) completionTimeFooter(completed time.Time) string {
	return e.i18n.Tf(MsgReplyCompletedAt, completed.In(e.completionLocation()).Format("2006-01-02 15:04:05 (UTC-07:00)"))
}

func (e *Engine) updatedTimeFooter(started, updated time.Time) string {
	start, now := started.In(e.completionLocation()), updated.In(e.completionLocation())
	format := "15:04:05"
	if start.Format("2006-01-02") != now.Format("2006-01-02") {
		format = "2006-01-02 15:04:05"
	}
	return e.i18n.Tf("reply_updated_at", now.Format(format))
}

func (e *Engine) completionLocation() *time.Location {
	if loc := e.displaySnapshot().CompletionLocation; loc != nil {
		return loc
	}
	return time.FixedZone("UTC+08:00", 8*60*60)
}
