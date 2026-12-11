package core

import (
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type pairNoticeReceipt struct {
	State              string
	Fingerprint        string
	FingerprintVersion int `json:",omitempty"`
	MessageID          string
	DeliveryID         string
	FirstAttempt       time.Time
	Attempts           int
	Next               time.Time
	Sent               bool
	Updated            time.Time
	LastNotified       time.Time `json:",omitempty"`
	RequestSeen        time.Time `json:",omitempty"`
}

func (rm *RelayManager) deliverDurablePairNotice(invite relaypeer.Invitation) {
	rm.pairNoticeMu.Lock()
	defer rm.pairNoticeMu.Unlock()
	const key = "pair_notice_receipts"
	receipts := map[string]pairNoticeReceipt{}
	if err := rm.tasks.Meta(key, &receipts); err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("relay: cannot read pairing notice receipt", "request", invite.ID)
		return
	}
	receipt := receipts[invite.ID]
	if pairTerminal(receipt.State) && !pairTerminal(invite.State) {
		return
	}
	if receipt.State == "connected" && invite.State == "approved" {
		return
	}
	if receipt.State != invite.State {
		receipt = pairNoticeReceipt{State: invite.State}
	}
	if receipt.Sent || receipt.Attempts >= 5 || time.Now().Before(receipt.Next) {
		return
	}
	receipt.Attempts++
	receipt.Updated = time.Now()
	receipt.Next = time.Now().Add(time.Duration(1<<receipt.Attempts) * 5 * time.Second)
	for id, old := range receipts {
		if time.Since(old.Updated) > 7*24*time.Hour {
			delete(receipts, id)
		}
	}
	receipts[invite.ID] = receipt
	if err := rm.tasks.SetMeta(key, receipts); err != nil {
		slog.Warn("relay: cannot persist pairing notice attempt", "request", invite.ID)
		return
	}
	if rm.deliverPairNotice(invite) {
		receipt.Sent = true
		receipts[invite.ID] = receipt
		if err := rm.tasks.SetMeta(key, receipts); err != nil {
			slog.Warn("relay: cannot persist pairing notice delivery", "request", invite.ID)
		}
	}
}

func (rm *RelayManager) retryPairNotices() {
	rm.peersMu.Lock()
	peers := rm.peers
	rm.peersMu.Unlock()
	if peers == nil {
		return
	}
	for _, invite := range peers.PairNotices() {
		if rm.taskCtx.Err() != nil {
			return
		}
		if invite.State == "approved" && peers.Online(invite.Applicant) {
			invite.State = "connected"
		}
		rm.deliverDurablePairNotice(invite)
	}
}
