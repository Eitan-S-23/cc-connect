package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/chenhg5/cc-connect/internal/credentialguard"
)

// Only opaque scopes, directory identifiers and grants are persisted. A
// changed provider or directory mapping cannot inherit an old grant.
type protectionAccessState struct {
	Project  *protectionPolicy           `json:"project,omitempty"`
	Sessions map[string]protectionPolicy `json:"sessions,omitempty"`
}

type protectionPolicy struct {
	Files       bool             `json:"files"`
	Images      bool             `json:"images"`
	Media       bool             `json:"media"`
	Cron        bool             `json:"cron,omitempty"`
	HideEnv     bool             `json:"hide_env,omitempty"`
	Directories []directoryGrant `json:"directories,omitempty"`
	Provider    string           `json:"provider,omitempty"`
	GrantID     string           `json:"grant_id,omitempty"`
}

type directoryGrant struct {
	ID    string `json:"id"`
	Write bool   `json:"write,omitempty"`
}

type protectionCatalog struct {
	Directories   []credentialguard.Directory
	Hide, Private []string
}

func defaultProtectionPolicy() protectionPolicy {
	return protectionPolicy{Files: true, Images: true, Media: true}
}

func directoryID(d credentialguard.Directory) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(d.Name+"\x00"+d.Path)))
}

func (e *Engine) protectionCatalogSnapshot() *protectionCatalog {
	if c := e.protectionResources.Load(); c != nil {
		return c
	}
	return &protectionCatalog{}
}

func (e *Engine) SetProtectionResources(dirs []credentialguard.Directory, hide, private []string) {
	c := &protectionCatalog{slices.Clone(dirs), slices.Clone(hide), slices.Clone(private)}
	_ = e.updateProtection("", func() error {
		old := e.protectionResources.Swap(c)
		if reflect.DeepEqual(old, c) || !e.protectionRequired() {
			return errNoProtectionChange
		}
		return nil
	})
}

var errNoProtectionChange = errors.New("protection unchanged")

func (ps *ProjectStateStore) policy(key string) (protectionPolicy, bool) {
	if ps == nil {
		return defaultProtectionPolicy(), false
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	p := ps.state.ProtectionAccess
	if override, ok := p.Sessions[key]; ok {
		return override, true
	}
	if p.Project != nil {
		return *p.Project, false
	}
	return defaultProtectionPolicy(), false
}

func (ps *ProjectStateStore) saveAccess(key, scope string, v protectionPolicy, revision uint64) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.loadFailed || !ps.state.CredentialProtection || ps.storePath == "" || ps.state.ProtectionRevision != revision || key == "" {
		return errProtectionState
	}
	old := ps.state.ProtectionAccess
	next := protectionAccessState{Project: old.Project, Sessions: maps.Clone(old.Sessions)}
	v.GrantID = ""
	if v.Cron {
		// An unrelated change to attachments must not orphan existing jobs.
		previous := old.Sessions[key]
		if scope == "project" && old.Project != nil {
			previous = *old.Project
		}
		if previous.Cron && previous.Provider == v.Provider && previous.GrantID != "" {
			v.GrantID = previous.GrantID
		} else {
			v.GrantID = rand.Text()
		}
	}
	switch scope {
	case "session":
		if next.Sessions == nil {
			next.Sessions = make(map[string]protectionPolicy)
		}
		next.Sessions[key] = v
	case "project":
		next.Project = &v
		delete(next.Sessions, key)
	case "inherit":
		delete(next.Sessions, key)
	default:
		return errProtectionState
	}
	ps.state.ProtectionAccess = next
	ps.state.ProtectionRevision++
	if err := ps.saveLocked(); err != nil {
		ps.state.ProtectionRevision = revision
		ps.state.ProtectionAccess = old
		return err
	}
	return nil
}

// Never silently restore mounts or scheduled prompts after protection has
// been explicitly switched off. Keep delivery preferences and extra masks.
func (a protectionAccessState) revokeElevated() protectionAccessState {
	revoke := func(p protectionPolicy) protectionPolicy {
		p.Cron, p.GrantID, p.Directories = false, "", nil
		return p
	}
	if a.Project != nil {
		p := revoke(*a.Project)
		a.Project = &p
	}
	a.Sessions = maps.Clone(a.Sessions)
	for k, v := range a.Sessions {
		a.Sessions[k] = revoke(v)
	}
	return a
}

// Resolve the exact previously approved mappings. Removed, renamed or
// downgraded entries require another explicit grant.
func (p protectionPolicy) resolve(provider string, c *protectionCatalog) (protectionPolicy, credentialguard.Access, bool) {
	a := credentialguard.Access{PrivateRoots: c.Private, Hide: c.Hide}
	if p.HideEnv {
		a.Hide = append(slices.Clone(c.Hide), ".env")
	}
	suspended := false
	if p.Provider == "" || p.Provider != provider {
		suspended = p.Cron || len(p.Directories) > 0
		p.Directories = nil
		p.Cron = false
	}
	var grants []directoryGrant
	for _, g := range p.Directories {
		idx := slices.IndexFunc(c.Directories, func(d credentialguard.Directory) bool { return directoryID(d) == g.ID })
		if idx < 0 || g.Write && !c.Directories[idx].Writable {
			suspended = true
			continue
		}
		d := c.Directories[idx]
		d.Writable = g.Write
		a.Directories = append(a.Directories, d)
		grants = append(grants, g)
	}
	p.Directories = grants
	return p, a, suspended
}

func (r *ProtectionRequest) formBinding(c *protectionCatalog) string {
	raw, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(append(raw, []byte(r.Scope)...)))
}

func (e *Engine) saveProtectionAccess(r *ProtectionRequest, scope string, v protectionPolicy, revision uint64) error {
	key := r.accessKey
	if scope == "project" {
		key = ""
	}
	return e.updateProtection(key, func() error {
		if e.protectionCatalogSnapshot() != r.catalog && !reflect.DeepEqual(e.protectionCatalogSnapshot(), r.catalog) {
			return errProtectionState
		}
		return e.projectState.saveAccess(r.accessKey, scope, v, revision)
	})
}
