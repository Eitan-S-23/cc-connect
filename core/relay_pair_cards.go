package core

import (
	"errors"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func normalizePairDecision(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "approve", "批准", "核准", "同意", "承認", "aprobar":
		return "approve"
	case "reject", "拒绝", "拒絕", "拒否", "rechazar":
		return "reject"
	}
	return ""
}

func relayOperationOptions(i *I18n) []CardSelectOption {
	var options []CardSelectOption
	for _, op := range []string{"submit", "query", "stop", "input", "artifact", "read", "request"} {
		options = append(options, CardSelectOption{Text: i.T(MsgKey("relay_operation_" + op)), Value: op})
	}
	return options
}

func (e *Engine) pairSummary(i relaypeer.Invitation) string {
	source := i.ApplicantAlias
	if source == "" {
		source = "peer-" + i.Applicant[:min(len(i.Applicant), 8)]
	}
	var scopes []string
	for _, s := range i.Request {
		scopes = append(scopes, e.peerScopeText(s))
	}
	return e.i18n.Tf("relay_pair_summary", source, e.relayManager.peers.Alias(), strings.Join(scopes, "\n"), i.Code, time.Unix(i.ApprovalExpires, 0).Local().Format(time.RFC3339))
}

func (e *Engine) pairApprovalCard(i relaypeer.Invitation) *Card {
	cb := NewCard().Title(e.i18n.T("relay_pair_incoming"), "blue").Markdown(e.pairSummary(i))
	cb.Note(e.i18n.T(MsgKey("relay_pair_" + i.State)))
	if i.State == "linked" {
		cb.Note(e.i18n.T("relay_error_concurrent_scope_review")).ButtonsEqual(DefaultBtn(e.i18n.T("relay_projects"), "cmd:/relay manage select"))
	}
	if i.State == "pending" {
		cb.ButtonsEqual(PrimaryBtn(e.i18n.T("relay_pair_approve"), "cmd:/relay peer decide "+i.ID+" approve"))
		cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_pair_reject"), "cmd:/relay peer decide "+i.ID+" reject"))
	}
	return cb.Build()
}

func (e *Engine) decidePair(msg *Message, id, decision string) error {
	rm := e.relayManager
	i, ok := rm.peers.PairRequest(id)
	if !ok {
		return errors.New(e.i18n.T(MsgRelayPairNotFound))
	}
	owner := e.peerOwner(msg)
	if i.Owner != owner {
		return errors.New(e.i18n.T(MsgRelayPeerOwner))
	}
	decision = normalizePairDecision(decision)
	if decision == "" {
		return errors.New(e.i18n.T(MsgRelayPeerDecision))
	}
	alias := i.ApplicantAlias
	if !relaypeer.ValidAlias(alias) {
		alias = "peer-" + i.Applicant[:8]
	}
	if peer, ok := rm.peers.Peer(alias); ok && peer.Node != i.Applicant {
		alias += "-" + i.Applicant[:6]
	}
	if decision == "reject" {
		return rm.peers.EndPair(id, "rejected", "", func(relaypeer.Owner, []relaypeer.Scope) error { return nil })
	}
	if err := rm.authorizePeerScopes(owner, i.Request, false); err != nil {
		if endErr := rm.peers.EndPair(id, "failed", "target_authority", func(relaypeer.Owner, []relaypeer.Scope) error { return nil }); endErr != nil {
			return endErr
		}
		return err
	}
	return rm.peers.Approve(id, alias, true, func(actual relaypeer.Owner, scopes []relaypeer.Scope) error {
		if actual != owner {
			return errors.New(e.i18n.T(MsgRelayPeerOwner))
		}
		return rm.authorizePeerScopes(owner, scopes, false)
	})
}
