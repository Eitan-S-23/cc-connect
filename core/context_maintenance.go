package core

import "context"

// ContextCleanupPlan is an immutable preview, bound to the native history hash.
// Cleanup must revalidate this revision before replacing any history.
type ContextCleanupPlan struct {
	Revision           string
	DuplicateSnapshots int
	RetryRequests      int
	FailureRecords     int
	ProjectionUpdates  int
	Messages           int
	TextBytesBefore    int
	TextBytesAfter     int
}

type ContextCleanupResult struct {
	ContextCleanupPlan
	BackupPath string
}

// SessionContextCleaner repairs only the selected native thread after its
// runtime closes. Analysis is read-only; cleanup preserves valid messages,
// original identity, record offsets and any native history projection.
type SessionContextCleaner interface {
	AnalyzeSessionContext(context.Context, string) (ContextCleanupPlan, error)
	CleanSessionContext(context.Context, string, string) (ContextCleanupResult, error)
}

// RecoveryContextReceiptProvider confirms native persistence independently of
// model success. An unreadable history is an error, not proof of non-delivery.
type RecoveryContextReceiptProvider interface {
	SessionHasRecoveryContext(context.Context, string, string) (bool, error)
}

// FreshRecoverySession proves that this exact live thread has never sent input.
// A missing transcript alone must never be used as evidence of a fresh thread.
type FreshRecoverySession interface {
	IsFreshRecoverySession(string) bool
}

// ContextMaintenanceStarter resumes exactly this thread without sending work.
// Unlike ordinary chat startup, failure must not create a fresh conversation.
type ContextMaintenanceStarter interface {
	StartContextMaintenance(context.Context, string, string) (AgentSession, error)
}

// ContextWindowErrorClassifier recognizes a confirmed exhausted model context,
// not a transport failure or a temporary rate limit.
type ContextWindowErrorClassifier interface {
	IsContextWindowExceeded(error) bool
}
