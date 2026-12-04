package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Large results use the same bounded WSS stream as files, with their own query
// permission. The source acknowledges only after every byte is verified and
// the complete terminal record is durably committed.
func (rm *RelayManager) receiveRemoteComplete(ctx context.Context, result relayWireResult) error {
	if result.TextBytes > 0 {
		original, err := rm.tasks.Get(result.Request.ID)
		if err != nil {
			return err
		}
		if original.Digest != result.Request.Digest() {
			return errors.New("relay: result identity mismatch")
		}
		if original.Terminal() {
			return nil
		}
		if result.TextBytes > 16<<20 {
			return errors.New("relay: result exceeds transfer quota")
		}
		ctx, cancel := rm.taskContext(ctx, 5*time.Minute)
		defer cancel()
		var text strings.Builder
		for int64(text.Len()) < result.TextBytes {
			var b []byte
			err = rm.peers.Call(ctx, original.TargetNode, "result_text", relayWireRequest{Source: original.SourceProject, Target: original.TargetProject, ID: original.ID, Offset: int64(text.Len())}, &b)
			if err != nil {
				return err
			}
			if len(b) == 0 || int64(text.Len()+len(b)) > result.TextBytes {
				return errors.New("relay: invalid result chunk")
			}
			text.Write(b)
		}
		sum := sha256.Sum256([]byte(text.String()))
		if hex.EncodeToString(sum[:]) != result.TextSHA256 {
			return errors.New("relay: result digest mismatch")
		}
		result.Text = text.String()
	}
	return rm.receiveRemoteResult(result)
}
func validateRemoteRequest(req relayWireRequest) error {
	b, err := json.Marshal(req.Task)
	if err != nil || len(b) > 48<<10 {
		return errors.New("relay: task request exceeds 48 KiB")
	}
	id, err := hex.DecodeString(req.Task.ID)
	if err != nil || len(id) != 24 {
		return errors.New("relay: invalid task ID")
	}
	if len(req.Task.Inputs) > 32 {
		return errors.New("relay: too many inputs")
	}
	return nil
}
