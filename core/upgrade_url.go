package core

import (
	"fmt"
	"strings"
)

func (e *Engine) cmdUpgradeURL(p Platform, msg *Message, address string) {
	if e.restartValidator != nil {
		if err := e.restartValidator(); err != nil {
			e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err))
			return
		}
	}
	current := CurrentVersion
	if current == "" || strings.HasPrefix(current, "dev") {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeDevBuild))
		return
	}
	service, ok := e.releaseUpdates().(releaseURLUpdateService)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, fmt.Errorf("URL updates are unavailable")))
		return
	}
	e.reply(p, msg.ReplyCtx, e.i18n.T(MsgUpgradeURLChecking))
	tag, err := service.InstallURL(current, address)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err))
		return
	}
	e.finishUpgrade(p, msg, tag)
}
