package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func peerScopeID(scope relaypeer.Scope) string {
	b, _ := json.Marshal(scope)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (e *Engine) peerScopeText(scope relaypeer.Scope) string {
	source, target := scope.Source, scope.Target
	if scope.Instance && !scope.Future {
		source = strings.Join(scope.Sources, ", ")
		target = strings.Join(scope.Targets, ", ")
	}
	direction := " -> "
	if scope.Bidirectional {
		direction = " <-> "
	}
	var ops []string
	for _, op := range scope.Operations {
		ops = append(ops, e.i18n.T(MsgKey("relay_operation_"+op)))
	}
	text := source + direction + target + "\n" + strings.Join(ops, ", ")
	preset := scope.Preset
	if preset == "" {
		preset = "legacy"
	}
	if !scope.Deny {
		text += "\n" + e.i18n.T(MsgKey("relay_"+preset))
	}
	if scope.Instance {
		text = e.i18n.T("relay_pair_instance") + "\n" + text
		future := MsgKey("relay_future_no")
		if scope.Future {
			future = "relay_future_yes"
		}
		text += "\n" + e.i18n.T(future)
	}
	if scope.Deny {
		text = e.i18n.T("relay_grant_denied") + "\n" + text
	}
	return text
}

func (e *Engine) peerPermissionsCard(owner ...relaypeer.Owner) *Card {
	cb := NewCard().Title(e.i18n.T(MsgRelayPeerPermissions), "blue")
	for _, peer := range e.relayManager.peers.Peers() {
		for _, scope := range peer.Grants {
			cb.Markdown(peer.Alias + "\n" + e.peerScopeText(scope))
			if !scope.Deny && len(owner) > 0 && e.relayManager.authorizePeerScopes(owner[0], []relaypeer.Scope{scope}, false) == nil {
				cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_grant_remove"), "cmd:/relay peer revoke "+peer.Node+" "+peerScopeID(scope)))
			}
		}
	}
	return cb.ButtonsEqual(DefaultBtn(e.i18n.T("relay_grant_add"), "cmd:/relay peer grant-add")).Note(e.i18n.T("relay_grant_exception_hint")).Build()
}

func (e *Engine) revokePeerScope(owner relaypeer.Owner, alias, id string) error {
	rm := e.relayManager
	peer, ok := rm.peers.Peer(alias)
	if !ok {
		return errors.New(e.i18n.T(MsgRelayPeerUnknown))
	}
	for _, scope := range peer.Grants {
		if peerScopeID(scope) == id {
			return rm.peers.EditGrants(peer.Node, []relaypeer.Scope{scope}, true, func(scopes []relaypeer.Scope) error { return rm.authorizePeerScopes(owner, scopes, false) })
		}
	}
	return nil // Repeating the same removal is idempotent.
}
