package core

import (
	"context"
	"errors"
	"sort"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

type relayCatalogProject struct {
	InboxGeneration string
	Project         string
	Presets         []string
	Authorized      bool
	InboxReady      bool
}

func (rm *RelayManager) visiblePeerCatalog(c *relaypeer.Connection, source string) []relayCatalogProject {
	rm.mu.RLock()
	var names []string
	for name := range rm.engines {
		names = append(names, name)
	}
	rm.mu.RUnlock()
	sort.Strings(names)
	var projects []relayCatalogProject
	for _, name := range names {
		alias, err := rm.externalProject(name)
		if err != nil {
			continue
		}
		authorized := rm.peers.Guard(c, source, alias, "submit", func() error { return nil }) == nil
		if !authorized && rm.peers.Guard(c, source, alias, "request", func() error { return nil }) != nil {
			continue
		}
		rm.mu.RLock()
		engine := rm.engines[name]
		inbox, registered := rm.live.Inboxes[name]
		rm.mu.RUnlock()
		if engine == nil {
			continue
		}
		ready := registered && engine.isAdmin(inbox.UserID) && !engine.relayCommandDisabled("bind", inbox.UserID)
		generation := ""
		if ready {
			generation = rm.inboxGeneration(name)
		}
		projects = append(projects, relayCatalogProject{Project: alias, Presets: relayExecutionPresets(engine.agent), Authorized: authorized, InboxReady: ready, InboxGeneration: generation})
	}
	return projects
}

func (rm *RelayManager) projectCatalog(ctx context.Context, owner relaypeer.Owner, node string) ([]relayCatalogProject, error) {
	if node == rm.tasks.Node {
		var projects []relayCatalogProject
		for _, alias := range rm.peerProjectList(owner) {
			project := rm.localProject(alias)
			rm.mu.RLock()
			e := rm.engines[project]
			_, ready := rm.live.Inboxes[project]
			rm.mu.RUnlock()
			if e != nil {
				generation := ""
				if ready {
					generation = rm.inboxGeneration(project)
				}
				projects = append(projects, relayCatalogProject{Project: alias, Presets: relayExecutionPresets(e.agent), InboxReady: ready, InboxGeneration: generation})
			}
		}
		return projects, nil
	}
	peer, ok := rm.peers.Peer(node)
	if !ok || peer.Paused {
		return nil, errors.New("relay: instance unavailable")
	}
	source, err := rm.externalProject(owner.Project)
	if err != nil {
		return nil, err
	}
	var catalog []relayCatalogProject
	if err := rm.peers.Call(ctx, node, "catalog", relayWireRequest{Source: source}, &catalog); err == nil {
		return catalog, nil
	}
	var names []string
	if err := rm.peers.Call(ctx, node, "projects", relayWireRequest{Source: source}, &names); err != nil {
		return nil, err
	}
	for _, name := range names {
		catalog = append(catalog, relayCatalogProject{Project: name, Authorized: true})
	}
	return catalog, nil
}
