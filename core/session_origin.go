package core

// Creation provenance is local diagnostic metadata, not proof that no external
// native thread references this history. Native repair still checks real links.
func (s *Session) recordNativeReboundLocked(next string) {
	if next != "" && next != ContinueSession && s.AgentSessionID != "" && s.AgentSessionID != ContinueSession && next != s.AgentSessionID {
		s.NativeReboundFrom = s.AgentSessionID
	}
}
