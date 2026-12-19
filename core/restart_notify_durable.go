package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relaytask"
)

var restartDeliveryMu sync.Mutex
var restartDeliveries = map[string]bool{}

// The platform reply and graceful shutdown may both block or be interrupted
// after installation. Keep the same delivery ID across both receipt writes.
func (e *Engine) saveInstalledUpgrade(req *RestartRequest) {
	if e.dataDir == "" || req.TargetVersion == "" || req.SessionKey == "" || req.Platform == "" {
		return
	}
	req.DeliveryID = relaytask.NewID()
	restartDeliveryMu.Lock()
	defer restartDeliveryMu.Unlock()
	if err := SaveRestartNotify(e.dataDir, *req); err != nil {
		slog.Warn("upgrade: cannot persist activation receipt before shutdown", "project", e.name, "error", err)
	}
}

func (e *Engine) restartRequest(p Platform, msg *Message, tag string) RestartRequest {
	req := RestartRequest{Project: e.name, Platform: p.Name(), SessionKey: msg.SessionKey, TargetVersion: tag}
	if e.isAdmin(msg.UserID) {
		req.Platform = e.savedRestartPlatform(msg.SessionKey, req.Platform)
	}
	return req
}

func (e *Engine) savedRestartPlatform(session, fallback string) string {
	// An authenticated gateway may operate on an existing native chat. Use
	// only that exact saved route, never the first active project or chat.
	platform, _, ok := strings.Cut(session, ":")
	if !ok || platform == fallback || e.sessions == nil || len(e.sessions.ListSessions(session)) == 0 {
		return fallback
	}
	actual := e.platformForName(platform)
	if actual == nil {
		return fallback
	}
	if route, ok := actual.(ReplyContextReconstructor); ok {
		if _, err := route.ReconstructReplyCtx(session); err == nil {
			return actual.Name()
		}
	}
	return fallback
}

// PeekRestartNotifyProject returns the project name from a pending, undelivered
// restart_notify file without modifying or consuming it. Used at startup to
// prioritize reconnecting the project that initiated /upgrade or /restart.
func PeekRestartNotifyProject(dataDir string) string {
	file := filepath.Join(dataDir, "run", "restart_notify")
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	var req RestartRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return ""
	}
	if req.NotifyDelivered || req.NotifyAttempts >= 5 {
		return ""
	}
	return strings.TrimSpace(req.Project)
}

// QueueRestartNotification retains the receipt across crashes and chooses one
// exact initiating project. A legacy request requires unique saved-route proof.
func QueueRestartNotification(dataDir string, engines []*Engine, activationErr error) error {
	restartDeliveryMu.Lock()
	defer restartDeliveryMu.Unlock()
	file := filepath.Join(dataDir, "run", "restart_notify")
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var req RestartRequest
	if err = json.Unmarshal(raw, &req); err != nil {
		return fmt.Errorf("restart notification metadata: %w", err)
	}
	if req.NotifyDelivered || restartDeliveries[file] || req.NotifyAttempts >= 5 {
		return nil
	}
	if req.SessionKey == "" || req.Platform == "" {
		return errors.New("restart notification has no verified chat route")
	}
	var target *Engine
	chosenPlatform := req.Platform
	for _, engine := range engines {
		platform := engine.savedRestartPlatform(req.SessionKey, req.Platform)
		matches := req.Project != "" && engine.name == req.Project
		if req.Project == "" {
			matches = engine.sessions != nil && len(engine.sessions.ListSessions(req.SessionKey)) > 0 && engine.platformForName(platform) != nil
		}
		if matches {
			if target != nil {
				return errors.New("restart notification project is ambiguous")
			}
			target = engine
			chosenPlatform = platform
		}
	}
	if target == nil || target.platformForName(chosenPlatform) == nil {
		return errors.New("restart notification initiating project is unavailable")
	}
	req.Platform = chosenPlatform
	if req.DeliveryID == "" {
		req.DeliveryID = relaytask.NewID()
	}
	if req.NotifyCreated.IsZero() {
		req.NotifyCreated = time.Now()
	}
	if req.NotifyAttempts > 0 && time.Since(req.NotifyCreated) > 30*time.Minute {
		return errors.New("restart notification result is unconfirmed; automatic replay window ended")
	}
	if activationErr != nil {
		req.Error = activationErr.Error()
	}
	req.Project = target.name
	if err = SaveRestartNotify(dataDir, req); err != nil {
		return err
	}
	restartDeliveries[file] = true
	go func() {
		defer func() { restartDeliveryMu.Lock(); delete(restartDeliveries, file); restartDeliveryMu.Unlock() }()
		defer func() {
			if recover() != nil {
				slog.Error("restart notification dispatcher panicked; durable receipt retained", "project", target.name)
			}
		}()
		target.deliverPersistedRestart(dataDir, req)
	}()
	return nil
}

func persistRestartDelivery(dataDir string, req RestartRequest) bool {
	restartDeliveryMu.Lock()
	defer restartDeliveryMu.Unlock()
	raw, err := os.ReadFile(filepath.Join(dataDir, "run", "restart_notify"))
	var current RestartRequest
	if err != nil || json.Unmarshal(raw, &current) != nil || current.DeliveryID != req.DeliveryID {
		return false
	}
	if err = SaveRestartNotify(dataDir, req); err != nil {
		slog.Warn("restart notification receipt could not be saved", "error", err)
		return false
	}
	return true
}

func waitRestartDelivery(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(max(0, wait))
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (e *Engine) deliverPersistedRestart(dataDir string, req RestartRequest) {
	for req.NotifyAttempts < 5 && e.ctx.Err() == nil {
		if !waitRestartDelivery(e.ctx, time.Until(req.NotifyNext)) {
			return
		}
		req.NotifyAttempts++
		req.NotifyNext = time.Now().Add(time.Duration(req.NotifyAttempts) * 10 * time.Second)
		if !persistRestartDelivery(dataDir, req) {
			return
		}
		timeout := 2 * time.Minute
		if e.pendingRestartTimeout > 0 && e.pendingRestartTimeout != defaultPendingRestartTimeout {
			timeout = e.pendingRestartTimeout
		}
		deadline := time.Now().Add(timeout)
		for e.lookupReadyPlatform(req.Platform) == nil && time.Now().Before(deadline) {
			if !waitRestartDelivery(e.ctx, 100*time.Millisecond) {
				return
			}
		}
		if e.lookupReadyPlatform(req.Platform) == nil {
			continue
		}
		if err := e.dispatchRestartNotify(&req); err != nil {
			slog.Warn("restart notification delivery remains pending", "project", e.name, "attempt", req.NotifyAttempts)
			continue
		}
		req.NotifyDelivered = true
		persistRestartDelivery(dataDir, req)
		return
	}
}
