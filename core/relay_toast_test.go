package core

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

func TestRelayCardErrorLanguage(t *testing.T) {
	e := &Engine{i18n: NewI18n(LangEnglish)}
	for _, lang := range []Language{LangEnglish, LangChinese, LangTraditionalChinese, LangJapanese, LangSpanish} {
		e.i18n.SetLang(lang)
		for _, tc := range []struct {
			err error
			key MsgKey
		}{
			{relaypeer.ErrOffline, MsgRelayPeerOffline},
			{fmt.Errorf("%w; query the original task ID", relaypeer.ErrDisconnected), MsgRelayCheckStatus},
			{context.DeadlineExceeded, MsgRelayCheckStatus},
			{relaypeer.ErrCallLimit, MsgRelayRequestBusy},
			{errRemoteSubmitBusy, MsgRelayRequestBusy},
			{&relaypeer.Error{Kind: "already_paired"}, MsgRelayAlreadyPaired},
			{&relaypeer.Error{Kind: "unknown_future_state"}, "relay_error_failed"},
			{errors.New("relay: no selected bindings"), MsgRelayNoBindingChanges},
			{errors.New("relay: select 1-100 other projects"), MsgRelaySelectProjects},
			{errors.New("relay: add at most eleven projects at a time"), MsgRelayAddProjectsLimit},
			{errors.New("relay: too many new directions in one batch"), MsgRelayBatchDirectionsLimit},
			{errors.New("relay: select between 1 and 32 sharing projects"), MsgRelaySharingCount},
			{errors.New("relay: invalid selection form"), MsgNativeFormInvalid},
			{errors.New("relay: directory form expired"), MsgRelayPeerFormExpired},
		} {
			want := e.i18n.T(tc.key)
			if got := e.relayPairError(tc.err); got != want || got == string(tc.key) || lang != LangEnglish && got == NewI18n(LangEnglish).T(tc.key) {
				t.Errorf("%s: %v gave %q, want local translation of %s", lang, tc.err, got, tc.key)
			}
		}
	}
}
