package core

import (
	"context"
	"errors"
	"strings"
)

const (
	queuePauseError   = "error"
	queuePauseSuccess = "success"
	queuePauseNever   = "never"
	queueNoticeOff    = "off"
	queueNoticeCustom = "custom"
)

type queueNoticeEvent uint8

const (
	queueNoticeAdmitted queueNoticeEvent = 1 << iota
	queueNoticeStarted
	queueNoticeSucceeded
	queueNoticeFailed
	queueNoticePaused
	queueNoticeCompleted
	queueNoticeAll = queueNoticeAdmitted | queueNoticeStarted | queueNoticeSucceeded | queueNoticeFailed | queueNoticePaused | queueNoticeCompleted
)

type queueNoticeSelection struct {
	Mode   string           `json:"mode,omitempty"`
	Events queueNoticeEvent `json:"events,omitempty"`
}

type queueNotificationPolicy struct {
	Message queueNoticeSelection `json:"message,omitempty"`
	Mention queueNoticeSelection `json:"mention,omitempty"`
}

func (s queueNoticeSelection) valid() bool {
	return (s.Mode == "" || s.Mode == queueNoticeOff || s.Mode == queueNoticeCustom) && s.Events&^queueNoticeAll == 0
}

func (s queueNoticeSelection) enabled(event queueNoticeEvent, inherited bool) bool {
	switch s.Mode {
	case "":
		return inherited
	case queueNoticeCustom:
		return s.Events&event != 0
	default:
		return false
	}
}

func (v queueItem) pauseCondition() string {
	if v.PauseOn != "" {
		return v.PauseOn
	}
	if v.Continue {
		return queuePauseNever
	}
	return queuePauseError
}

func (v queueItem) validPolicy() bool {
	pause := v.pauseCondition()
	return (pause == queuePauseError || pause == queuePauseSuccess || pause == queuePauseNever) && v.Notifications.Message.valid() && v.Notifications.Mention.valid()
}

func parseQueueNoticeSelection(mode, events string) (queueNoticeSelection, bool) {
	s := queueNoticeSelection{Mode: mode}
	if mode == "inherit" {
		s.Mode = ""
	} else if mode != queueNoticeOff && mode != queueNoticeCustom {
		return queueNoticeSelection{}, false
	}
	for _, value := range strings.Split(events, ",") {
		switch strings.TrimSpace(value) {
		case "":
		case "admitted":
			s.Events |= queueNoticeAdmitted
		case "started":
			s.Events |= queueNoticeStarted
		case "succeeded":
			s.Events |= queueNoticeSucceeded
		case "failed":
			s.Events |= queueNoticeFailed
		case "paused":
			s.Events |= queueNoticePaused
		case "completed":
			s.Events |= queueNoticeCompleted
		default:
			return queueNoticeSelection{}, false
		}
	}
	return s, true
}

func applyQueueNotifications(v *queueItem, fields map[string]string, required bool) bool {
	messageMode, messagePresent := fields["notify_mode"]
	mentionMode, mentionPresent := fields["mention_mode"]
	_, messageEventsPresent := fields["notify_events"]
	_, mentionEventsPresent := fields["mention_events"]
	if !required && !messagePresent && !mentionPresent && !messageEventsPresent && !mentionEventsPresent {
		return true // Old creation forms retain their inherited policy.
	}
	if !messagePresent || !mentionPresent {
		return false
	}
	message, ok := parseQueueNoticeSelection(messageMode, fields["notify_events"])
	if !ok {
		return false
	}
	mention, ok := parseQueueNoticeSelection(mentionMode, fields["mention_events"])
	if !ok {
		return false
	}
	v.Notifications = queueNotificationPolicy{Message: message, Mention: mention}
	return true
}

// Only this turn's real, nonempty completion is eligible for success pausing.
func queueCompletionOutcome(event Event, response string) int32 {
	if event.Synthetic || event.Type != EventResult || !event.Done {
		return 0
	}
	if event.Error != nil {
		if errors.Is(event.Error, context.Canceled) {
			return 0
		}
		return queueFailed
	}
	text := strings.TrimSpace(response)
	if text == "" || isSilentReply(text) {
		return 0
	}
	if isSilentReply(strings.TrimSpace(event.Content)) {
		return 0
	}
	if queueErrorReply(event.Content) || queueErrorReply(text) {
		return queueFailed
	}
	return queueSucceeded
}

func queueErrorReply(text string) bool {
	text = strings.TrimLeft(strings.ToLower(text), " \t\r\n\u274c\u26a0\ufe0f")
	for _, prefix := range []string{"api error:", "error:", "\u9519\u8bef:", "\u9519\u8bef\uff1a"} {
		if strings.HasPrefix(text, prefix) {
			return true
		}
	}
	return false
}

func (st *interactiveState) recordQueueCompletion(event Event, response string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.stopped || st.attentionStopRequested {
		return
	}
	if event.Synthetic {
		if st.queueReceipt != nil {
			st.queueReceipt.result.Store(0)
		}
		return
	}
	if st.queueReceipt == nil {
		st.finishRetryHistoryLocked(true)
		return
	}
	result := queueCompletionOutcome(event, response)
	st.finishRetryHistoryLocked(result == queueSucceeded)
	st.queueReceipt.result.Store(result)
}

func (st *interactiveState) recordQueueFailure(event Event, proof error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.stopped || st.attentionStopRequested {
		return
	}
	if event.Synthetic && st.queueReceipt != nil {
		st.queueReceipt.result.Store(0)
		return
	}
	st.finishRetryHistoryLocked(false, proof)
	if st.queueReceipt != nil {
		st.queueReceipt.result.Store(queueFailed)
	}
}
