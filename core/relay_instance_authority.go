package core

import (
	"errors"
	"slices"
	"sort"

	"github.com/chenhg5/cc-connect/internal/relaypeer"
)

// Project and platform are part of identity: an App-specific user ID is never
// equated with another App's administrator ID.
type RelayInstanceAdmin struct{ Project, Platform, User string }

func (rm *RelayManager) SetInstanceAdmins(admins []RelayInstanceAdmin) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.instanceAdmins = append([]RelayInstanceAdmin(nil), admins...)
}

func (rm *RelayManager) instanceAuthority(owner relaypeer.Owner) bool {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	for _, admin := range append(append([]RelayInstanceAdmin{}, rm.instanceAdmins...), rm.managedInstanceAdmins...) {
		if admin.Project == owner.Project && admin.Platform == owner.Platform && admin.User != "" && admin.User != "*" && admin.User == owner.User {
			e := rm.engines[admin.Project]
			return e != nil && e.platformForName(admin.Platform) != nil && e.isAdmin(admin.User) && !e.relayCommandDisabled("relay", admin.User) && !e.relayCommandDisabled("bind", admin.User)
		}
	}
	return false
}

// Only the protected local management socket may bootstrap instance authority.
// A project administrator cannot promote themselves through an IM callback.
func (rm *RelayManager) setManagedInstanceAdmin(owner relaypeer.Owner, enabled bool) error {
	if owner.User == "" || owner.User == "*" {
		return errors.New("relay: exact administrator identity required")
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	var next []RelayInstanceAdmin
	for _, admin := range rm.managedInstanceAdmins {
		if admin.Project != owner.Project || admin.Platform != owner.Platform || admin.User != owner.User {
			next = append(next, admin)
		}
	}
	if enabled {
		next = append(next, RelayInstanceAdmin{Project: owner.Project, Platform: owner.Platform, User: owner.User})
	}
	if err := rm.tasks.SetMeta("instance_administrators", next); err != nil {
		return err
	}
	rm.managedInstanceAdmins = next
	return nil
}

func (rm *RelayManager) peerProjectList(owner relaypeer.Owner) []string {
	all := rm.instanceAuthority(owner)
	rm.mu.RLock()
	var projects []string
	for name, e := range rm.engines {
		if all || (e.platformForName(owner.Platform) != nil && e.isAdmin(owner.User) && !e.relayCommandDisabled("bind", owner.User) && !e.relayCommandDisabled("relay", owner.User)) {
			projects = append(projects, name)
		}
	}
	rm.mu.RUnlock()
	var names []string
	for _, project := range projects {
		if alias, err := rm.externalProject(project); err == nil {
			names = append(names, alias)
		}
	}
	sort.Strings(names)
	return names
}

func (rm *RelayManager) authorizePeerScopes(owner relaypeer.Owner, scopes []relaypeer.Scope, source bool) error {
	for _, scope := range scopes {
		if scope.Instance {
			if !rm.instanceAuthority(owner) {
				return errors.New("relay: configured instance administrator required for entire-instance authorization")
			}
			continue
		}
		project := scope.Target
		if source {
			project = scope.Source
		}
		if err := rm.authorizeLocalProject(owner.Platform, owner.User, rm.localProject(project)); err != nil {
			return err
		}
		if !source && scope.Preset != "" && !scope.Deny {
			local := rm.localProject(project)
			rm.mu.RLock()
			engine := rm.engines[local]
			rm.mu.RUnlock()
			if engine == nil || !slices.Contains(relayExecutionPresets(engine.agent), scope.Preset) {
				return errors.New("relay: receiver cannot enforce requested execution preset")
			}
		}
	}
	return nil
}
