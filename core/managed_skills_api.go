package core

import (
	"encoding/json"
	"net/http"
	"slices"
)

// The restricted local socket accepts a project selector, never a file path.
func (s *APIServer) handleManagedSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Project string
		Refresh bool
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	var names []string
	engines := map[string]*Engine{}
	for name, e := range s.engines {
		if e.managedSkills != nil && (req.Project == "" || name == req.Project) {
			engines[name] = e
			names = append(names, name)
		}
	}
	s.mu.RUnlock()
	if len(names) == 0 {
		http.Error(w, "managed project not found", http.StatusNotFound)
		return
	}
	slices.Sort(names)
	type report struct {
		Project string            `json:"project"`
		Version string            `json:"version"`
		Skills  map[string]string `json:"skills"`
	}
	var reports []report
	seen := map[string]bool{}
	for _, name := range names {
		e := engines[name]
		root := nativeSkillDir(e.agent, "")
		m := e.managedSkills
		m.mu.Lock()
		statuses := m.roots[root]
		m.mu.Unlock()
		if req.Refresh && !seen[root] {
			statuses = m.ensureRoot(e.agent, root, true)
		}
		if statuses == nil {
			statuses = map[string]string{"cc-connect": "unchecked", "cc-connect-relay": "unchecked"}
		}
		seen[root] = true
		if req.Refresh {
			e.skills.Invalidate()
		}
		reports = append(reports, report{name, e.managedSkills.version, statuses})
	}
	apiJSON(w, http.StatusOK, reports)
}
