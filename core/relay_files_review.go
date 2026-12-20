package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relayShareFile struct {
	relaytask.File
	Expires time.Time `json:"expires"`
}

func shareFile(meta relayfiles.Snapshot) relayShareFile {
	return relayShareFile{File: meta.File, Expires: meta.Expires}
}

func shareFileOwner(node string, share relaySharedRoot) relayfiles.Owner {
	sum := sha256.Sum256([]byte(filepath.Clean(share.Path) + "\n" + share.Revision))
	return relayfiles.Owner{Node: node, Source: share.Source, Target: share.Project, Scope: "share:" + share.Name + ":" + hex.EncodeToString(sum[:])}
}

func (rm *RelayManager) handlePeerShare(ctx context.Context, c *relaypeer.Connection, op string, req relayWireRequest) (any, error) {
	rm.peersMu.Lock()
	var authorized []relaySharedRoot
	for _, share := range rm.remote.Shares {
		if !share.Revoked && share.Node == c.Node && share.Source == req.Source && share.Project == req.Target && (share.ReaderGeneration == "" || share.ReaderGeneration == req.SourceGeneration) {
			authorized = append(authorized, share)
		}
	}
	rm.peersMu.Unlock()
	authorized = slices.DeleteFunc(authorized, func(share relaySharedRoot) bool {
		return share.ProviderGeneration != "" && share.ProviderGeneration != rm.inboxGeneration(rm.localProject(share.Project))
	})
	if op == "share_capabilities" {
		return struct {
			Version    int      `json:"version"`
			Operations []string `json:"operations"`
			ChunkBytes int      `json:"chunk_bytes"`
			TTLSeconds int      `json:"ttl_seconds"`
		}{1, []string{"discover", "list", "stat", "open", "info", "read", "lines", "grep", "search", "manifest", "manifest_get"}, relayfiles.ChunkSize, 1800}, nil
	}
	if op == "share_discover" {
		names := []string{}
		for _, share := range authorized {
			names = append(names, share.Name)
		}
		sort.Strings(names)
		return names, nil
	}
	var share relaySharedRoot
	for _, candidate := range authorized {
		if candidate.Name == req.Share {
			share = candidate
			break
		}
	}
	if share.Path == "" {
		return nil, fmt.Errorf("relay: share %q is not authorized for %s -> %s; ask the file owner's administrator to approve it in /relay file sharing; list your allowed shares with relay share discover", req.Share, req.Source, req.Target)
	}
	owner := shareFileOwner(c.Node, share)
	switch op {
	case "share_search":
		if req.StartLine == 0 {
			req.StartLine = 1
		}
		return rm.files.SearchDirectory(ctx, owner, share.Path, req.Path, req.ID, req.Query, req.FileIndex, req.StartLine)
	case "share_list":
		return relayfiles.List(share.Path, req.Path)
	case "share_stat":
		f, err := relayfiles.OpenStrict(share.Path, req.Path, false)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		return relayfiles.Entry{Name: relayfiles.SafeName(req.Path), Size: info.Size(), Modified: info.ModTime()}, nil
	case "share_open":
		meta, err := rm.files.SnapshotRoot(owner, share.Path, req.Path)
		return shareFile(meta), err
	case "share_info":
		meta, err := rm.files.Info(owner, req.ID)
		return shareFile(meta), err
	case "share_read":
		if req.Length != nil {
			return rm.files.ReadRange(owner, req.ID, req.Offset, *req.Length)
		}
		return rm.files.Read(owner, req.ID, req.Offset)
	case "share_lines", "share_grep":
		if op == "share_grep" && req.Query == "" {
			return nil, errors.New("relay: share_grep requires a nonempty query")
		}
		if req.ID == "" {
			meta, err := rm.files.SnapshotRoot(owner, share.Path, req.Path)
			if err != nil {
				return nil, err
			}
			req.ID = meta.ID
		}
		if req.StartLine == 0 {
			req.StartLine = 1
		}
		return rm.files.Text(ctx, owner, req.ID, req.StartLine, req.EndLine, req.Query)
	case "share_manifest":
		return rm.files.SnapshotManifest(ctx, owner, share.Path, req.Paths)
	case "share_manifest_get":
		return rm.files.Manifest(owner, req.ID)
	}
	return nil, errors.New("relay: unknown share operation; use relay share --help")
}

// BoundTargets exposes only routes held by this exact source chat. An instance
// management role is not needed and does not widen the list.
func (rm *RelayManager) BoundTargets(project, session string) ([]string, error) {
	if project == "" || session == "" {
		return nil, errors.New("relay: project and session_key are required")
	}
	if err := rm.ensurePeers(); err != nil {
		return nil, err
	}
	rm.mu.RLock()
	local := map[string]relayLiveLink{}
	for name, link := range rm.live.Links[relaySourceKey(project, session)] {
		local[name] = link
	}
	rm.mu.RUnlock()
	names := []string{}
	for name, link := range local {
		if !link.Disabled && rm.sourceAuthorized(project, link.Source) == nil {
			names = append(names, name)
		}
	}
	rm.peersMu.Lock()
	var remote []remoteBinding
	for _, binding := range rm.remote.Bindings[relaySourceKey(project, session)] {
		remote = append(remote, binding)
	}
	rm.peersMu.Unlock()
	for _, binding := range remote {
		if !binding.Disabled && rm.sourceAuthorized(project, binding.Source) == nil {
			if peer, ok := rm.peers.Peer(binding.Node); ok {
				names = append(names, binding.Project+"@"+peer.Alias)
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

func (rm *RelayManager) fileTargetError(project, session, target string) error {
	names, _ := rm.BoundTargets(project, session)
	if slices.Contains(names, target) && !strings.Contains(target, "@") {
		return fmt.Errorf("relay: target %q is bound locally; shared-file APIs require a remote project@instance target", target)
	}
	if len(names) == 0 {
		return fmt.Errorf("relay: target %q is not bound in this chat; use /relay project bindings to request a binding", target)
	}
	return fmt.Errorf("relay: target %q is not bound in this chat; available targets: %s; use the exact project@instance name", target, strings.Join(names, ", "))
}

func relaySharedReadError(err error, project, target string) error {
	if err == nil {
		return nil
	}
	switch err.Error() {
	case "relay: project operation not authorized", "relay: project operation explicitly denied":
		return fmt.Errorf("%w: shared-file read from %s to %s; ask the administrator of %s to review read permission and approve the directory in /relay -> File sharing; project catalog access does not grant file access", err, project, target, target)
	default:
		return err
	}
}
