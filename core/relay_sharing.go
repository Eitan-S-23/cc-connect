package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/internal/relayfiles"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type relaySharingReader struct{ Project, Generation string }
type relaySharingIntent struct {
	ID, Source, Scope, Generation string
	Providers                     []string
	Readers                       []relaySharingReader
	Expires                       time.Time
}
type relaySharingRequest struct {
	Canonical  string
	Revision   int
	ReviewedBy relaypeer.Owner
	Intent     relaySharingIntent
	Origin     string
	States     map[string]string
	Paths      map[string]string
	Snapshots  map[string]string
	Notice     map[string]pairNoticeReceipt
	Reviews    map[string]relaySharingReview
}
type relaySharingReview struct {
	Revision         int
	Projects         []string
	Paths, Snapshots map[string]string
	Before           map[string]string
}
type relaySharingDraft struct {
	LocalDirectory, RemoteDirectory                       string
	Edit                                                  *relaySharedRoot
	Choices                                               map[string]string
	Candidate                                             string
	Revoke                                                bool
	ID, Node, Generation, State, Mode, Scope, RemoteState string
	Owner                                                 relaypeer.Owner
	Revision                                              int
	LocalOffered, RemoteOffered, Local, Remote            []string
	ReaderGenerations                                     map[string]string
	Roots                                                 map[string]string
	RootGenerations                                       map[string]string
	Intent                                                *relaySharingIntent
	Created                                               time.Time
	Applied                                               bool
	RemoteStates                                          map[string]string
	Before                                                map[string]string
}

func (rm *RelayManager) sharingAuthority(owner relaypeer.Owner, project, scope string) error {
	if err := rm.authorizeManagementRoute(owner); err != nil {
		return err
	}
	if rm.instanceAuthority(owner) {
		return nil
	}
	if scope == "instance" {
		return errors.New("relay: instance sharing requires an instance administrator")
	}
	return rm.authorizeLocalProject(owner.Platform, owner.User, rm.localProject(project))
}

func (rm *RelayManager) sharingProjectRoot(project string) (string, string, error) {
	name := rm.localProject(project)
	rm.mu.RLock()
	e := rm.engines[name]
	inbox, ok := rm.live.Inboxes[name]
	generation := rm.live.InboxGenerations[name]
	rm.mu.RUnlock()
	if e == nil || !ok || generation == "" || !e.isAdmin(inbox.UserID) {
		return "", "", errors.New("relay: file provider must confirm its receiving chat in /relay first")
	}
	agent, sessions := e.sessionContextForKey(inbox.SessionKey)
	if sessions == nil {
		return "", "", errors.New("relay: file provider workspace is unavailable")
	}
	root := e.commandWorkDir(agent, &Message{SessionKey: inbox.SessionKey, Platform: inbox.Platform, UserID: inbox.UserID})
	if !filepath.IsAbs(root) {
		return "", "", errors.New("relay: project current directory is not absolute")
	}
	f, err := relayfiles.OpenStrict(root, ".", true)
	if err != nil {
		return "", "", err
	}
	_ = f.Close()
	return filepath.Clean(root), generation, nil
}

func (rm *RelayManager) newSharingDraft(ctx context.Context, owner relaypeer.Owner, node string, scope ...string) (relaySharingDraft, error) {
	requestedScope := "project"
	if len(scope) > 0 {
		requestedScope = scope[0]
	}
	if len(scope) > 1 || !slices.Contains([]string{"project", "instance"}, requestedScope) {
		return relaySharingDraft{}, errors.New("relay: invalid sharing scope")
	}
	if err := rm.sharingAuthority(owner, owner.Project, requestedScope); err != nil {
		return relaySharingDraft{}, err
	}
	peer, ok := rm.peers.Peer(node)
	if !ok || peer.Paused {
		return relaySharingDraft{}, errors.New("relay: select an available paired instance")
	}
	var capability struct{ Version int }
	if err := rm.peers.Call(ctx, node, "sharing_capabilities", struct{}{}, &capability); err != nil {
		return relaySharingDraft{}, errors.New("relay: cannot verify peer file-sharing support; check its connection and upgrade the peer before retrying")
	}
	if capability.Version != 1 {
		return relaySharingDraft{}, errors.New("relay: peer does not support this file-sharing workflow; upgrade the peer")
	}
	local, err := rm.projectCatalog(ctx, owner, rm.tasks.Node)
	if err != nil {
		return relaySharingDraft{}, err
	}
	remote, err := rm.projectCatalog(ctx, owner, node)
	if err != nil {
		return relaySharingDraft{}, err
	}
	d := relaySharingDraft{ID: relaytask.NewID(), Owner: owner, Node: node, Generation: peer.Generation, Revision: 1, State: "draft", Mode: "forward", Scope: requestedScope, ReaderGenerations: map[string]string{}, Created: time.Now()}
	for _, p := range local {
		if rm.sharingAuthority(owner, p.Project, "project") == nil {
			d.LocalOffered = append(d.LocalOffered, p.Project)
		}
	}
	for _, p := range remote {
		d.RemoteOffered = append(d.RemoteOffered, p.Project)
		d.ReaderGenerations[p.Project] = p.InboxGeneration
	}
	if len(d.LocalOffered) > 100 || len(d.RemoteOffered) > 100 {
		return d, errors.New("relay: sharing selector limit is 100 projects per instance")
	}
	sort.Strings(d.LocalOffered)
	sort.Strings(d.RemoteOffered)
	if own, err := rm.externalProject(owner.Project); err == nil && slices.Contains(d.LocalOffered, own) {
		d.LocalDirectory = own
	}
	err = rm.updateManagement(func(s *relayManagementState) error {
		for id, old := range s.Sharing {
			if time.Since(old.Created) > 24*time.Hour && old.State == "draft" {
				delete(s.Sharing, id)
			}
		}
		if len(s.Sharing) >= 128 {
			return errors.New("relay: sharing history limit reached")
		}
		s.Sharing[d.ID] = d
		return nil
	})
	return d, err
}

func selectedSharingProjects(text string, offered []string) ([]string, error) {
	var selected []string
	for _, name := range strings.Split(text, ",") {
		if name == "" {
			continue
		}
		if !slices.Contains(offered, name) || slices.Contains(selected, name) {
			return nil, errors.New("relay: sharing project was not offered")
		}
		selected = append(selected, name)
	}
	if len(selected) == 0 || len(selected) > 32 {
		return nil, errors.New("relay: select between 1 and 32 sharing projects")
	}
	sort.Strings(selected)
	return selected, nil
}

func (rm *RelayManager) previewSharing(owner relaypeer.Owner, sub *CardFormSubmission) (relaySharingDraft, error) {
	if sub == nil {
		return relaySharingDraft{}, errors.New("relay: sharing form required")
	}
	parts := strings.Split(sub.ID, ":")
	if len(parts) != 2 {
		return relaySharingDraft{}, errors.New("relay: invalid sharing form")
	}
	revision, err := strconv.Atoi(parts[1])
	if err != nil {
		return relaySharingDraft{}, err
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return relaySharingDraft{}, err
	}
	d, ok := state.Sharing[parts[0]]
	if !ok || d.Owner != owner || d.State != "draft" || d.Revision != revision || time.Since(d.Created) > 30*time.Minute {
		return d, errors.New("relay: sharing form expired")
	}
	d.Mode, d.Scope = sub.Values["direction"], sub.Values["scope"]
	if !slices.Contains([]string{"forward", "reverse", "both"}, d.Mode) || !slices.Contains([]string{"project", "instance"}, d.Scope) {
		return d, errors.New("relay: invalid sharing direction or scope")
	}
	if err := rm.sharingAuthority(owner, owner.Project, d.Scope); err != nil {
		return d, err
	}
	d.Local, d.Remote = nil, nil
	if d.Scope == "project" || d.Mode != "forward" {
		d.Local, err = selectedSharingProjects(sub.Values["local"], d.LocalOffered)
		if err != nil {
			return d, err
		}
	}
	if d.Scope == "project" || d.Mode != "reverse" {
		d.Remote, err = selectedSharingProjects(sub.Values["remote"], d.RemoteOffered)
		if err != nil {
			return d, err
		}
	}
	if d.Scope == "instance" {
		d.LocalDirectory, d.RemoteDirectory = sub.Values["local_directory"], sub.Values["remote_directory"]
		// Accept saved pre-split forms only when their directory source is unambiguous.
		if d.LocalDirectory == "" && !strings.Contains(sub.Values["local"], ",") {
			d.LocalDirectory = sub.Values["local"]
		}
		if d.RemoteDirectory == "" && !strings.Contains(sub.Values["remote"], ",") {
			d.RemoteDirectory = sub.Values["remote"]
		}
		if (d.Mode != "reverse" && !slices.Contains(d.LocalOffered, d.LocalDirectory)) || (d.Mode != "forward" && !slices.Contains(d.RemoteOffered, d.RemoteDirectory)) {
			return d, errors.New("relay: select each providing instance's directory project separately from its readers")
		}
	}
	if d.sharingPairCount() > 64 {
		return d, errors.New("relay: sharing batch expands beyond 64 directed project pairs")
	}
	d.Roots, d.RootGenerations = map[string]string{}, map[string]string{}
	localIdentities := append([]string(nil), d.Local...)
	if d.Scope == "instance" && d.Mode != "reverse" && !slices.Contains(localIdentities, d.LocalDirectory) {
		localIdentities = append(localIdentities, d.LocalDirectory)
	}
	for _, name := range localIdentities {
		if err := rm.sharingAuthority(owner, name, d.Scope); err != nil {
			return d, err
		}
		root, generation, err := rm.sharingProjectRoot(name)
		if err != nil {
			return d, err
		}
		d.Roots[name], d.RootGenerations[name] = root, generation
	}
	remoteIdentities := append([]string(nil), d.Remote...)
	if d.Scope == "instance" && d.Mode != "forward" && !slices.Contains(remoteIdentities, d.RemoteDirectory) {
		remoteIdentities = append(remoteIdentities, d.RemoteDirectory)
	}
	for _, name := range remoteIdentities {
		if d.ReaderGenerations[name] == "" {
			return d, errors.New("relay: selected peer project must confirm its receiving chat and support sharing identities; refresh after upgrading if needed")
		}
	}
	var readers []relaySharingReader
	for _, name := range d.Remote {
		readers = append(readers, relaySharingReader{name, d.ReaderGenerations[name]})
	}
	d.Before = rm.sharingRootSnapshots(d.Node, d.Scope, d.localProviders(), readers)
	d.State, d.Revision = "preview", d.Revision+1
	err = rm.updateManagement(func(s *relayManagementState) error {
		old := s.Sharing[d.ID]
		if old.State != "draft" || old.Revision != revision {
			return errors.New("relay: stale sharing preview")
		}
		s.Sharing[d.ID] = d
		return nil
	})
	return d, err
}

func sharingName(scope, project string) string {
	return scope + "-" + bindingValueSnapshot(project)[:12]
}

func (d relaySharingDraft) localProviders() []string {
	if d.Mode == "reverse" {
		return nil
	}
	if d.Scope == "instance" {
		return []string{d.LocalDirectory}
	}
	return d.Local
}

func (d relaySharingDraft) remoteProviders() []string {
	if d.Mode == "forward" {
		return nil
	}
	if d.Scope == "instance" {
		return []string{d.RemoteDirectory}
	}
	return d.Remote
}

func (d relaySharingDraft) sharingPairCount() int {
	return len(d.localProviders())*len(d.Remote) + len(d.remoteProviders())*len(d.Local)
}

func (rm *RelayManager) sharingRootSnapshots(node, scope string, providers []string, readers []relaySharingReader) map[string]string {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	result := map[string]string{}
	for _, provider := range providers {
		for _, reader := range readers {
			for _, root := range rm.remote.Shares {
				if root.Node == node && root.Project == provider && root.Source == reader.Project && root.Name == sharingName(scope, provider) {
					result[provider+"\x00"+reader.Project] = bindingValueSnapshot(root)
				}
			}
		}
	}
	return result
}

func (rm *RelayManager) installSharingRoots(owner relaypeer.Owner, node, generation, scope string, providers []string, readers []relaySharingReader, roots, rootGenerations, before map[string]string, operation string) error {
	peer, ok := rm.peers.Peer(node)
	if !ok || peer.Paused || peer.Generation != generation {
		return errors.New("relay: sharing connection changed")
	}
	var requested []relaySharedRoot
	for _, provider := range providers {
		if err := rm.sharingAuthority(owner, provider, scope); err != nil {
			return err
		}
		if rm.inboxGeneration(rm.localProject(provider)) != rootGenerations[provider] {
			return errors.New("relay: provider identity changed")
		}
		f, err := relayfiles.OpenStrict(roots[provider], ".", true)
		if err != nil {
			return err
		}
		_ = f.Close()
		for _, reader := range readers {
			root := relaySharedRoot{Node: node, Source: reader.Project, Project: provider, Name: sharingName(scope, provider), Path: roots[provider], Scope: scope, ReaderGeneration: reader.Generation, ProviderGeneration: rootGenerations[provider]}
			requested = append(requested, root)
		}
	}
	if err := rm.installSharingRootsCAS(requested, before, operation); err != nil {
		return err
	}
	for _, root := range requested {
		grant := relaypeer.Scope{Source: root.Source, Target: root.Project, BindingID: "share-" + root.Name, Operations: []string{"read"}}
		peer, _ := rm.peers.Peer(node)
		if !slices.ContainsFunc(peer.Grants, func(old relaypeer.Scope) bool { return peerScopeID(old) == peerScopeID(grant) }) {
			if err := rm.peers.EditGrants(node, []relaypeer.Scope{grant}, false, func([]relaypeer.Scope) error { return rm.sharingAuthority(owner, root.Project, scope) }); err != nil {
				return errors.New("relay: directory entries saved but read grants are incomplete; retry the original confirmation before changing directories")
			}
		}
	}
	return nil
}

func (rm *RelayManager) installSharingRootsCAS(requested []relaySharedRoot, before map[string]string, operation string) error {
	rm.peersMu.Lock()
	defer rm.peersMu.Unlock()
	next := rm.copyRemoteLocked()
	for _, root := range requested {
		index := slices.IndexFunc(next.Shares, func(old relaySharedRoot) bool {
			return old.Node == root.Node && old.Source == root.Source && old.Project == root.Project && old.Name == root.Name
		})
		if index >= 0 {
			old := next.Shares[index]
			if old.ChangeID == operation {
				continue
			}
			if bindingValueSnapshot(old) != before[root.Project+"\x00"+root.Source] {
				return errors.New("relay: shared directory changed after preview; reopen the sharing form")
			}
			if !old.Revoked && old.Path == root.Path && old.Scope == root.Scope && old.ReaderGeneration == root.ReaderGeneration && old.ProviderGeneration == root.ProviderGeneration {
				continue
			}
			root.Revision, root.ChangeID = relaytask.NewID(), operation
			next.Shares[index] = root
		} else {
			if before[root.Project+"\x00"+root.Source] != "" {
				return errors.New("relay: shared directory was removed after preview")
			}
			if len(next.Shares) >= 128 {
				return errors.New("relay: share limit reached")
			}
			root.Revision, root.ChangeID = relaytask.NewID(), operation
			next.Shares = append(next.Shares, root)
		}
	}
	return rm.saveRemoteLocked(next)
}

func (rm *RelayManager) confirmSharing(ctx context.Context, owner relaypeer.Owner, id string) (relaySharingDraft, error) {
	rm.sharingMu.Lock()
	defer rm.sharingMu.Unlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return relaySharingDraft{}, err
	}
	d, ok := state.Sharing[id]
	if !ok || d.Owner != owner || d.Intent == nil && time.Since(d.Created) > 30*time.Minute || d.Intent != nil && time.Now().After(d.Intent.Expires) {
		return d, errors.New("relay: sharing request expired")
	}
	if d.State == "draft" {
		return d, errors.New("relay: preview sharing before confirming")
	}
	if d.Edit != nil {
		return rm.confirmShareDirectory(owner, d)
	}
	if !d.Applied && d.Mode != "reverse" {
		for _, provider := range d.localProviders() {
			root, generation, err := rm.sharingProjectRoot(provider)
			if err != nil || root != d.Roots[provider] || generation != d.RootGenerations[provider] {
				return d, errors.New("relay: project directory or identity changed after preview")
			}
		}
		var readers []relaySharingReader
		for _, project := range d.Remote {
			readers = append(readers, relaySharingReader{project, d.ReaderGenerations[project]})
		}
		if err := rm.installSharingRoots(owner, d.Node, d.Generation, d.Scope, d.localProviders(), readers, d.Roots, d.RootGenerations, d.Before, d.ID); err != nil {
			return d, err
		}
		d.Applied = true
	}
	if d.Mode == "forward" {
		d.State = "complete"
	} else {
		if d.Intent == nil {
			source, err := rm.externalProject(owner.Project)
			if err != nil {
				return d, err
			}
			intent := relaySharingIntent{ID: d.ID, Source: source, Scope: d.Scope, Generation: d.Generation, Providers: d.remoteProviders(), Expires: time.Now().Add(24 * time.Hour)}
			for _, project := range d.Local {
				intent.Readers = append(intent.Readers, relaySharingReader{project, d.RootGenerations[project]})
			}
			d.Intent = &intent
		}
		d.State = "pending"
	}
	if err := rm.updateManagement(func(s *relayManagementState) error { s.Sharing[id] = d; return nil }); err != nil {
		return d, err
	}
	if d.Intent != nil {
		var status map[string]string
		if err := rm.peers.Call(ctx, d.Node, "sharing_request", *d.Intent, &status); err != nil {
			d.RemoteState = "unknown"
		} else {
			d.RemoteState = sharingAggregate(status)
			d.RemoteStates = status
		}
		if err := rm.updateManagement(func(s *relayManagementState) error { s.Sharing[id] = d; return nil }); err != nil {
			return d, err
		}
	}
	return d, nil
}

func sharingAggregate(states map[string]string) string {
	approved, rejected := 0, 0
	for _, state := range states {
		if state == "approved" {
			approved++
		}
		if state == "rejected" {
			rejected++
		}
	}
	if approved == len(states) && approved > 0 {
		return "approved"
	}
	if rejected == len(states) && rejected > 0 {
		return "rejected"
	}
	if approved+rejected == len(states) && len(states) > 0 {
		return "partial"
	}
	return "pending"
}

func (rm *RelayManager) handleSharingControl(c *relaypeer.Connection, operation string, data json.RawMessage) (any, error) {
	peer, ok := rm.peers.Peer(c.Node)
	if !ok || peer.Paused || !rm.peers.Current(c) {
		return nil, errors.New("relay: sharing connection unavailable")
	}
	if operation == "sharing_capabilities" {
		return struct{ Version int }{1}, nil
	}
	if operation != "sharing_request" && operation != "sharing_status" {
		return nil, errors.New("relay: unknown sharing operation")
	}
	var intent relaySharingIntent
	if json.Unmarshal(data, &intent) != nil || !validProviderSyncID(intent.ID) || intent.Generation != peer.Generation {
		return nil, errors.New("relay: invalid sharing request")
	}
	state, err := rm.managementSnapshot()
	if err != nil {
		return nil, err
	}
	if existing, ok := state.ShareRequests[intent.ID]; ok {
		if existing.Origin != c.Node || existing.Intent.Generation != peer.Generation {
			return nil, errors.New("relay: sharing request owner changed")
		}
		if operation == "sharing_request" && bindingValueSnapshot(existing.Intent) != bindingValueSnapshot(intent) {
			return nil, errors.New("relay: sharing request content changed")
		}
		if existing.Canonical != "" {
			return state.ShareRequests[existing.Canonical].States, nil
		}
		return existing.States, nil
	}
	if operation != "sharing_request" {
		return nil, errors.New("relay: sharing request unavailable")
	}
	if !slices.Contains([]string{"project", "instance"}, intent.Scope) || len(intent.Providers) == 0 || len(intent.Readers) == 0 || len(intent.Providers) > 32 || len(intent.Readers) > 32 || len(intent.Providers)*len(intent.Readers) > 64 || (intent.Scope == "instance" && len(intent.Providers) != 1) || time.Now().After(intent.Expires) || time.Until(intent.Expires) > 25*time.Hour {
		return nil, errors.New("relay: invalid sharing scope")
	}
	for _, provider := range intent.Providers {
		if !relaypeer.ValidAlias(provider) {
			return nil, errors.New("relay: invalid provider project")
		}
		if rm.peers.Guard(c, intent.Source, provider, "request", func() error { return nil }) != nil && rm.peers.Guard(c, intent.Source, provider, "submit", func() error { return nil }) != nil {
			return nil, errors.New("relay: sharing request is not authorized for this provider")
		}
	}
	for _, reader := range intent.Readers {
		if !relaypeer.ValidAlias(reader.Project) || reader.Generation == "" || len(reader.Generation) > 128 {
			return nil, errors.New("relay: invalid reader identity")
		}
	}
	request := relaySharingRequest{Intent: intent, Origin: c.Node, States: map[string]string{}, Paths: map[string]string{}, Snapshots: map[string]string{}, Notice: map[string]pairNoticeReceipt{}}
	for _, project := range intent.Providers {
		request.States[project] = "pending"
		if rm.sharingAlreadyGranted(c, intent.Scope, project, intent.Readers) {
			request.States[project] = "approved"
		}
	}
	err = rm.updateManagement(func(s *relayManagementState) error {
		if len(s.ShareRequests) >= 128 {
			return errors.New("relay: shared directory request limit reached")
		}
		if old, exists := s.ShareRequests[intent.ID]; exists {
			if old.Origin != c.Node || bindingValueSnapshot(old.Intent) != bindingValueSnapshot(intent) {
				return errors.New("relay: sharing request conflict")
			}
			request = old
		} else {
			for oldID, old := range s.ShareRequests {
				if old.Canonical == "" && old.Origin == c.Node && time.Now().Before(old.Intent.Expires) && sharingAggregate(old.States) == "pending" && sharingIntentScope(old.Intent) == sharingIntentScope(intent) {
					request.Canonical = oldID
					request.States = old.States
					break
				}
			}
			s.ShareRequests[intent.ID] = request
		}
		return nil
	})
	return request.States, err
}

func (rm *RelayManager) sharingAlreadyGranted(c *relaypeer.Connection, scope, provider string, readers []relaySharingReader) bool {
	path, generation, err := rm.sharingProjectRoot(provider)
	if err != nil {
		return false
	}
	rm.peersMu.Lock()
	roots := append([]relaySharedRoot(nil), rm.remote.Shares...)
	rm.peersMu.Unlock()
	for _, reader := range readers {
		if !slices.ContainsFunc(roots, func(root relaySharedRoot) bool {
			return !root.Revoked && root.Node == c.Node && root.Project == provider && root.Source == reader.Project && root.Name == sharingName(scope, provider) && root.Scope == scope && root.Path == path && root.ProviderGeneration == generation && root.ReaderGeneration == reader.Generation
		}) {
			return false
		}
		if rm.peers.Guard(c, reader.Project, provider, "read", func() error { return nil }) != nil {
			return false
		}
	}
	return len(readers) > 0
}

func sharingIntentScope(intent relaySharingIntent) string {
	intent.ID = ""
	intent.Expires = time.Time{}
	return bindingValueSnapshot(intent)
}

func (rm *RelayManager) reviewSharingRequest(owner relaypeer.Owner, id string, revision int, approve bool) error {
	return rm.reviewSelectedSharingRequest(owner, id, revision, approve, nil)
}

func (rm *RelayManager) reviewSelectedSharingRequest(owner relaypeer.Owner, id string, revision int, approve bool, selected []string) error {
	rm.sharingMu.Lock()
	defer rm.sharingMu.Unlock()
	state, err := rm.managementSnapshot()
	if err != nil {
		return err
	}
	r, ok := state.ShareRequests[id]
	if !ok || time.Now().After(r.Intent.Expires) {
		return errors.New("relay: sharing request expired")
	}
	if r.Canonical != "" {
		return errors.New("relay: review the original linked sharing request")
	}
	review, reviewed := r.Reviews[bindingValueSnapshot(owner)]
	if !reviewed || review.Revision != revision {
		return errors.New("relay: sharing approval preview changed; reopen it")
	}
	if selected != nil {
		var err error
		selected, err = selectedSharingProjects(strings.Join(selected, ","), review.Projects)
		if err != nil {
			return err
		}
		review.Projects = selected
	}
	var providers []string
	for _, project := range review.Projects {
		if r.States[project] == "pending" && rm.sharingAuthority(owner, project, r.Intent.Scope) == nil {
			providers = append(providers, project)
		}
	}
	if len(providers) == 0 {
		wanted := "rejected"
		if approve {
			wanted = "approved"
		}
		for _, project := range review.Projects {
			if r.States[project] != wanted || rm.sharingAuthority(owner, project, r.Intent.Scope) != nil {
				return errors.New("relay: sharing decision changed; refresh")
			}
		}
		return nil
	}
	roots, generations := map[string]string{}, map[string]string{}
	if approve {
		for _, project := range providers {
			root, generation, err := rm.sharingProjectRoot(project)
			if err != nil {
				return err
			}
			if review.Paths[project] != root || review.Snapshots[project] != generation {
				return errors.New("relay: review the current receiving-side directories before approving")
			}
			roots[project], generations[project] = root, generation
		}
		if err := rm.installSharingRoots(owner, r.Origin, r.Intent.Generation, r.Intent.Scope, providers, r.Intent.Readers, roots, generations, review.Before, id+":"+strconv.Itoa(revision)); err != nil {
			return err
		}
	}
	return rm.updateManagement(func(s *relayManagementState) error {
		current := s.ShareRequests[id]
		for _, project := range providers {
			if current.States[project] == "pending" {
				if approve {
					current.States[project] = "approved"
				} else {
					current.States[project] = "rejected"
				}
			}
		}
		s.ShareRequests[id] = current
		return nil
	})
}
