package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

func (rm *RelayManager) uploadInputs(ctx context.Context, b remoteBinding, req RelayRequest) ([]relaytask.File, error) {
	if len(req.InputPaths) > relayfiles.MaxFiles {
		return nil, errors.New("relay: too many input files")
	}
	owner := relayfiles.Owner{Node: rm.tasks.Node, Source: b.SourceProject, Target: b.Project}
	var files []relaytask.File
	for _, path := range req.InputPaths {
		snapshot, err := rm.files.Snapshot(owner, path)
		if err != nil {
			return nil, err
		}
		wire := relayWireRequest{Source: b.SourceProject, Target: b.Project, File: snapshot.File, BindingID: b.BindingID}
		var id string
		if err = rm.peers.Call(ctx, b.Node, "file_begin", wire, &id); err != nil {
			return nil, err
		}
		wire.ID = id
		defer func(id string) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = rm.peers.Call(ctx, b.Node, "file_abort", relayWireRequest{Source: b.SourceProject, Target: b.Project, ID: id, BindingID: b.BindingID}, nil)
		}(id)
		for offset := int64(0); offset < snapshot.Size; {
			chunk, err := rm.files.Read(owner, snapshot.ID, offset)
			if err != nil {
				return nil, err
			}
			wire.Offset, wire.Data = offset, chunk
			if err = rm.peers.Call(ctx, b.Node, "file_chunk", wire, nil); err != nil {
				return nil, err
			}
			offset += int64(len(chunk))
		}
		wire.Data = nil
		var sealed relaytask.File
		if err = rm.peers.Call(ctx, b.Node, "file_seal", wire, &sealed); err != nil {
			return nil, err
		}
		if sealed.SHA256 != snapshot.SHA256 || sealed.Size != snapshot.Size {
			return nil, errors.New("relay: uploaded snapshot mismatch")
		}
		files = append(files, sealed)
	}
	return files, nil
}

func (rm *RelayManager) handlePeerFiles(c *relaypeer.Connection, op string, req relayWireRequest) (any, error) {
	owner := relayfiles.Owner{Node: c.Node, Source: req.Source, Target: req.Target}
	switch op {
	case "file_begin":
		return rm.files.Begin(owner, req.File)
	case "file_abort":
		rm.files.Abort(owner, req.ID)
		return nil, nil
	case "file_chunk":
		return nil, rm.files.Write(owner, req.ID, req.Offset, req.Data)
	case "file_seal":
		meta, err := rm.files.Seal(owner, req.ID)
		if err != nil {
			return nil, err
		}
		name := rm.localProject(req.Target)
		rm.mu.RLock()
		e, inbox := rm.engines[name], rm.live.Inboxes[name]
		rm.mu.RUnlock()
		if e == nil {
			return nil, errors.New("relay: target unavailable")
		}
		p := e.platformForName(inbox.Platform)
		rc, ok := p.(ReplyContextReconstructor)
		if !ok {
			return nil, errors.New("relay: target context unavailable")
		}
		rctx, err := rc.ReconstructReplyCtx(inbox.SessionKey)
		if err != nil {
			return nil, err
		}
		agent, _, _, workdir, err := e.commandContextWithWorkspace(p, &Message{Platform: inbox.Platform, SessionKey: inbox.SessionKey, UserID: inbox.UserID, ReplyCtx: rctx})
		if err != nil {
			return nil, err
		}
		if forced := e.sendWorkDirForSession(inbox.SessionKey); forced != "" {
			workdir = forced
		}
		if workdir == "" {
			if wd, ok := agent.(interface{ GetWorkDir() string }); ok {
				workdir = wd.GetWorkDir()
			}
		}
		if workdir == "" {
			workdir = e.baseWorkDir
		}
		if err = rm.files.PrepareInput(owner, req.ID, workdir); err != nil {
			return nil, err
		}
		return meta.File, nil
	case "file_read":
		task, err := rm.tasks.Get(req.Task.ID)
		if err != nil {
			return nil, err
		}
		if task.SourceNode != c.Node || task.SourceProject != req.Source || task.TargetProject != req.Target || !task.Terminal() {
			return nil, errors.New("relay: artifact not available for this task")
		}
		found := false
		for _, f := range task.Artifacts {
			if f.ID == req.ID {
				found = true
			}
		}
		if !found {
			return nil, errors.New("relay: artifact not exported")
		}
		return rm.files.Read(owner, req.ID, req.Offset)
	case "share_list", "share_stat", "share_open", "share_read":
		owner.Scope = "share:" + req.Share
		rm.peersMu.Lock()
		root := ""
		for _, share := range rm.remote.Shares {
			if share.Node == c.Node && share.Source == req.Source && share.Project == req.Target && share.Name == req.Share {
				root = share.Path
			}
		}
		rm.peersMu.Unlock()
		if root == "" {
			return nil, errors.New("relay: share not authorized")
		}
		if op == "share_list" {
			return relayfiles.List(root, req.Path)
		}
		if op == "share_stat" {
			f, err := relayfiles.OpenStrict(root, req.Path, false)
			if err != nil {
				return nil, err
			}
			defer func() { _ = f.Close() }()
			info, err := f.Stat()
			if err != nil {
				return nil, err
			}
			return relayfiles.Entry{Name: relayfiles.SafeName(req.Path), Size: info.Size(), Modified: info.ModTime()}, nil
		}
		if op == "share_open" {
			snapshot, err := rm.files.SnapshotRoot(owner, root, req.Path)
			return snapshot.File, err
		}
		return rm.files.Read(owner, req.ID, req.Offset)
	}
	return nil, errors.New("relay: unknown operation")
}

// Export validates an explicit ID against the current local turn. Snapshot
// work happens outside its mutex; the final registration races atomically with
// terminal sealing and is rejected if that turn completed while copying.
func (rm *RelayManager) ExportArtifact(project, session, id, path string) (relaytask.File, error) {
	if err := rm.ensurePeers(); err != nil {
		return relaytask.File{}, err
	}
	rm.tasksMu.Lock()
	turn := rm.turns[id]
	rm.tasksMu.Unlock()
	if turn == nil {
		return relaytask.File{}, relaytask.ErrSealed
	}
	task, err := rm.tasks.Get(id)
	if err != nil {
		return relaytask.File{}, err
	}
	localTarget := task.TargetRoute.Project
	if localTarget == "" {
		localTarget = task.TargetProject
	}
	sessionMatches := task.TargetRoute.Session == session
	if task.Preset != "" && task.Preset != RelayFullAccess {
		sessionMatches = session == "relay-execution:"+task.ID
	}
	if localTarget != project || !sessionMatches || !turn.active() {
		return relaytask.File{}, errors.New("relay: artifact export requires the current task and target session")
	}
	owner := relayfiles.Owner{Node: task.SourceNode, Source: task.SourceProject, Target: task.TargetProject}
	var snapshot relayfiles.Snapshot
	if task.Preset != "" {
		turn.mu.Lock()
		workspace := turn.workspace
		turn.mu.Unlock()
		if workspace == "" {
			return relaytask.File{}, errors.New("relay: task workspace unavailable")
		}
		relative := path
		if filepath.IsAbs(path) {
			relative, err = filepath.Rel(workspace, path)
			if err != nil {
				return relaytask.File{}, err
			}
		}
		clean := filepath.ToSlash(filepath.Clean(relative))
		if clean == ".cc-connect" || strings.HasPrefix(clean, ".cc-connect/") {
			return relaytask.File{}, errors.New("relay: internal task state cannot be exported")
		}
		snapshot, err = rm.files.SnapshotRoot(owner, workspace, relative)
	} else {
		snapshot, err = rm.files.Snapshot(owner, path)
	}
	if err != nil {
		return relaytask.File{}, err
	}
	turn.mu.Lock()
	defer turn.mu.Unlock()
	if turn.closed || turn.stopping || turn.session != nil && !turn.session.ownsTurn(turn.lockGen) {
		return relaytask.File{}, relaytask.ErrSealed
	}
	_, err = rm.files.Pin(snapshot.Owner, id, []relaytask.File{snapshot.File})
	if err != nil {
		return relaytask.File{}, err
	}
	err = rm.tasks.Update(id, func(t *relaytask.Task) error {
		if t.Terminal() || t.State == "stop_requested" {
			return relaytask.ErrSealed
		}
		if len(t.Artifacts) >= relayfiles.MaxFiles {
			return errors.New("relay: artifact limit reached")
		}
		t.Artifacts = append(t.Artifacts, snapshot.File)
		return nil
	})
	return snapshot.File, err
}

func (rm *RelayManager) cacheArtifacts(ctx context.Context, t relaytask.Task) (map[string]string, error) {
	if len(t.Artifacts) == 0 {
		return nil, nil
	}
	if err := rm.ensurePeers(); err != nil {
		return nil, err
	}
	ctx, cancel := rm.taskContext(ctx, 5*time.Minute)
	defer cancel()
	rm.peersMu.Lock()
	lock := rm.submitLocks["artifact:"+t.ID]
	if lock == nil {
		lock = &sync.Mutex{}
		rm.submitLocks["artifact:"+t.ID] = lock
	}
	rm.peersMu.Unlock()
	if !lock.TryLock() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-rm.taskStop:
				return nil, errors.New("relay: manager closing")
			case <-tick.C:
			}
			if lock.TryLock() {
				break
			}
		}
	}
	defer lock.Unlock()
	owner := relayfiles.Owner{Node: t.SourceNode, Source: t.SourceProject, Target: t.TargetProject}
	paths := map[string]string{}
	for _, artifact := range t.Artifacts {
		if t.TargetNode == rm.tasks.Node {
			path, err := rm.files.LocalPath(owner, artifact.ID)
			if err != nil {
				return nil, err
			}
			paths[artifact.ID] = path
			continue
		}
		var cached string
		if err := rm.tasks.Meta("artifact:"+t.ID+":"+artifact.ID, &cached); err == nil {
			if path, err := rm.files.LocalPath(owner, cached); err == nil {
				paths[artifact.ID] = path
				continue
			}
		}
		id, err := rm.files.Begin(owner, artifact)
		if err != nil {
			return nil, err
		}
		defer rm.files.Abort(owner, id)
		for offset := int64(0); offset < artifact.Size; {
			req := relayWireRequest{Source: t.SourceProject, Target: t.TargetProject, Task: t.Request, ID: artifact.ID, Offset: offset}
			var chunk []byte
			if err = rm.peers.Call(ctx, t.TargetNode, "file_read", req, &chunk); err != nil {
				return nil, err
			}
			if len(chunk) == 0 {
				return nil, errors.New("relay: truncated artifact")
			}
			if err = rm.files.Write(owner, id, offset, chunk); err != nil {
				return nil, err
			}
			offset += int64(len(chunk))
		}
		sealed, err := rm.files.Seal(owner, id)
		if err != nil {
			return nil, err
		}
		if _, err = rm.files.Pin(owner, t.ID, []relaytask.File{sealed.File}); err != nil {
			return nil, err
		}
		if err = rm.tasks.SetMeta("artifact:"+t.ID+":"+artifact.ID, id); err != nil {
			return nil, err
		}
		path, err := rm.files.LocalPath(owner, id)
		if err != nil {
			return nil, err
		}
		paths[artifact.ID] = path
	}
	return paths, nil
}

func (rm *RelayManager) ArtifactPaths(ctx context.Context, from, session, id string) (map[string]string, error) {
	task, err := rm.ownedTask(from, session, id)
	if err != nil {
		return nil, err
	}
	if !task.Terminal() {
		return nil, errors.New("relay: artifact manifest is not sealed")
	}
	return rm.cacheArtifacts(ctx, *task)
}

func (rm *RelayManager) addShare(share relaySharedRoot) error {
	if !relaypeer.ValidAlias(share.Name) || !filepath.IsAbs(share.Path) {
		return errors.New("relay: valid share name and absolute root required")
	}
	f, err := relayfiles.OpenStrict(share.Path, ".", true)
	if err != nil {
		return err
	}
	_ = f.Close()
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	for i, v := range next.Shares {
		if v.Node == share.Node && v.Source == share.Source && v.Project == share.Project && v.Name == share.Name {
			next.Shares[i] = share
			return rm.saveRemoteLocked(next)
		}
	}
	if len(next.Shares) >= 128 {
		return errors.New("relay: share limit reached")
	}
	next.Shares = append(next.Shares, share)
	return rm.saveRemoteLocked(next)
}

func (rm *RelayManager) deliverArtifactAttachments(ctx context.Context, t relaytask.Task, p Platform, rctx any) error {
	if len(t.Artifacts) == 0 {
		return nil
	}
	paths, err := rm.cacheArtifacts(ctx, t)
	if err != nil {
		return err
	}
	sender, ok := p.(FileSender)
	if !ok {
		return errors.New("relay: platform does not support file attachments; retrieve by task ID")
	}
	for _, artifact := range t.Artifacts {
		if t.DeliveredArtifacts[artifact.ID] {
			continue
		}
		b, err := os.ReadFile(paths[artifact.ID])
		if err != nil {
			return err
		}
		if err = sender.SendFile(ctx, rctx, FileAttachment{FileName: artifact.Name, Data: b}); err != nil {
			return fmt.Errorf("relay: attachment delivery failed: %w", err)
		}
		if err = rm.tasks.Update(t.ID, func(task *relaytask.Task) error {
			if task.DeliveredArtifacts == nil {
				task.DeliveredArtifacts = map[string]bool{}
			}
			task.DeliveredArtifacts[artifact.ID] = true
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (rm *RelayManager) fileGC() {
	rm.peersMu.Lock()
	files := rm.files
	rm.peersMu.Unlock()
	if files != nil {
		if err := files.GC(time.Now()); err != nil {
			slog.Warn("relay: file cleanup failed", "error", err)
		}
	}
}
