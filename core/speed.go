package core

import (
	"log/slog"
	"strings"
)

func (e *Engine) setSpeedPreference(agent Agent, interactiveKey, sessionKey, target string) error {
	e.agentPreferencesMu.Lock()
	defer e.agentPreferencesMu.Unlock()
	switcher := agent.(SpeedModeSwitcher)
	if err := e.saveAgentPreference(agent, interactiveKey, sessionKey, func(p *AgentPreferences) {
		p.SpeedMode = target
	}); err != nil {
		slog.Error("failed to save speed mode", "project", e.name, "error", err)
		return err
	}
	switcher.SetSpeedMode(target)
	return nil
}

func resolveSpeedMode(switcher SpeedModeSwitcher, input string) (string, bool) {
	target := strings.ToLower(strings.TrimSpace(input))
	target = strings.NewReplacer("-", "", "_", "", " ", "").Replace(target)
	for _, mode := range switcher.AvailableSpeedModes() {
		if target == mode {
			return mode, true
		}
	}
	return "", false
}

func (e *Engine) cmdSpeed(p Platform, msg *Message, args []string, command string) {
	if strings.HasPrefix("fast", command) {
		command = "fast"
	} else if strings.HasPrefix("ultrafast", command) {
		command = "ultrafast"
	}
	agent, _, interactiveKey, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}
	switcher, ok := agent.(SpeedModeSwitcher)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgSpeedNotSupported))
		return
	}
	if command == "fast" || command == "ultrafast" {
		target := command
		if len(args) == 0 {
			if switcher.GetSpeedMode() == target {
				target = "standard"
			}
		} else if len(args) == 1 && strings.EqualFold(args[0], "off") {
			target = "standard"
		} else if len(args) != 1 || !strings.EqualFold(args[0], "on") {
			e.reply(p, msg.ReplyCtx, e.i18n.T(MsgSpeedUsage))
			return
		}
		args = []string{target}
	}
	if len(args) == 0 {
		if supportsCards(p) {
			_, inPlace := p.(AuthenticatedCardNavigable)
			e.replyWithCard(p, msg.ReplyCtx, e.renderSpeedCard(agent, inPlace))
		} else {
			var buttons []ButtonOption
			for _, mode := range switcher.AvailableSpeedModes() {
				buttons = append(buttons, ButtonOption{Text: mode, Data: "cmd:/speed " + mode})
			}
			e.replyWithButtons(p, msg.ReplyCtx, e.speedStatus(switcher)+"\n\n"+e.i18n.T(MsgSpeedUsage)+"\n"+e.i18n.T(MsgSpeedHint), [][]ButtonOption{buttons})
		}
		return
	}
	if len(args) != 1 {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgSpeedUsage))
		return
	}
	target, valid := resolveSpeedMode(switcher, args[0])
	if !valid {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgSpeedUsage))
		return
	}
	if err := e.setSpeedPreference(agent, interactiveKey, msg.SessionKey, target); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgAgentPreferencesSaveFailed))
		return
	}
	e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgSpeedNextTurn, target))
}

func (e *Engine) speedStatus(switcher SpeedModeSwitcher) string {
	current := switcher.GetSpeedMode()
	if current == "" {
		current = e.i18n.T(MsgSpeedInherited)
	}
	return e.i18n.Tf(MsgSpeedCurrent, current)
}

func (e *Engine) renderSpeedCard(agent Agent, inPlace bool) *Card {
	switcher, ok := agent.(SpeedModeSwitcher)
	if !ok {
		return e.simpleCard(e.i18n.T(MsgCardTitleSpeed), "orange", e.i18n.T(MsgSpeedNotSupported))
	}
	var opts []CardSelectOption
	var buttons []CardButton
	initial := ""
	for _, mode := range switcher.AvailableSpeedModes() {
		value := "act:/speed " + mode
		opts = append(opts, CardSelectOption{Text: mode, Value: value})
		buttons = append(buttons, DefaultBtn(mode, "cmd:/speed "+mode))
		if mode == switcher.GetSpeedMode() {
			initial = value
		}
	}
	card := NewCard().Title(e.i18n.T(MsgCardTitleSpeed), "orange").Markdown(e.speedStatus(switcher))
	if inPlace {
		card.Select(e.i18n.T(MsgSpeedSelect), opts, initial)
	} else {
		card.ButtonsEqual(buttons...)
	}
	return card.
		Note(e.i18n.T(MsgSpeedUsage) + "\n" + e.i18n.T(MsgSpeedHint)).
		ButtonsEqual(e.cardBackButton()).Build()
}

func (e *Engine) handleSpeedCard(args, sessionKey string, inPlace bool) *Card {
	agent, _, interactiveKey, err := e.agentPreferenceCardContext(sessionKey)
	if err != nil {
		return e.simpleCard(e.i18n.T(MsgCardTitleSpeed), "red", e.i18n.Tf(MsgWsResolutionError, err))
	}
	if args == "" {
		return e.renderSpeedCard(agent, inPlace)
	}
	if !inPlace {
		return nil
	}
	switcher, ok := agent.(SpeedModeSwitcher)
	if !ok {
		return e.renderSpeedCard(agent, inPlace)
	}
	target, valid := resolveSpeedMode(switcher, args)
	if !valid {
		return e.simpleCard(e.i18n.T(MsgCardTitleSpeed), "orange", e.i18n.T(MsgSpeedUsage))
	}
	if err := e.setSpeedPreference(agent, interactiveKey, sessionKey, target); err != nil {
		return e.simpleCard(e.i18n.T(MsgCardTitleSpeed), "red", e.i18n.T(MsgAgentPreferencesSaveFailed))
	}
	card := e.renderSpeedCard(agent, inPlace)
	card.Elements = append(card.Elements, CardMarkdown{Content: e.i18n.Tf(MsgSpeedNextTurn, target)})
	return card
}
