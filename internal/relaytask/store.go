// Package relaytask implements the durable execution and delivery journal.
// A task's execution state is independent of either platform's availability.
package relaytask

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrMissing    = errors.New("relay: task unknown or expired")
	ErrConflict   = errors.New("relay: task identity or digest conflict")
	ErrGeneration = errors.New("relay: acceptance generation changed")
	ErrReplay     = errors.New("relay: sequence expired or already processed")
	ErrSealed     = errors.New("relay: task is sealed")
)

type Route struct {
	Conversation string `json:"conversation,omitempty"`
	Thread       string `json:"thread,omitempty"`
	MessageID    string `json:"message_id,omitempty"` // Private original user-message anchor.
	Activation   int64  `json:"activation,omitempty"`
	WorkDir      string `json:"work_dir,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	SupervisorID string `json:"supervisor_id,omitempty"`
	Depth        int    `json:"depth,omitempty"`
	ComposeID    string `json:"compose_id,omitempty"`
	QueueWake    bool   `json:"queue_wake,omitempty"` // Agent-enqueued, not a card submission.
	Project      string `json:"project,omitempty"`    // Actual local project; never transmitted.
	Platform     string `json:"platform"`
	Session      string `json:"session"`
	User         string `json:"user"`
}

type File struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Request contains only immutable protocol fields. Private chat routes never
// appear on the wire. Sequence allocation is deliberately shared by projects.
type Request struct {
	ID              string `json:"id"`
	SourceNode      string `json:"source_node"`
	TargetNode      string `json:"target_node"`
	SourceProject   string `json:"source_project"`
	TargetProject   string `json:"target_project"`
	Generation      string `json:"accept_gen"`
	Sequence        int64  `json:"seq"`
	InboxGeneration string `json:"inbox_gen"`
	Message         string `json:"message"`
	Workspace       string `json:"workspace,omitempty"`
	Inputs          []File `json:"inputs,omitempty"`
	Preset          string `json:"execution_preset,omitempty"`
	BindingID       string `json:"binding_id,omitempty"`
	Ceiling         string `json:"delegation_ceiling,omitempty"`
}

func (r Request) Digest() string {
	b, _ := json.Marshal(r)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type ReviewRecord struct {
	ID                string    `json:"id"`
	Decision          string    `json:"decision"`
	Actor             string    `json:"actor"`
	ActorID           string    `json:"actor_id,omitempty"`
	Node              string    `json:"node,omitempty"`
	Project           string    `json:"project,omitempty"`
	Conversation      string    `json:"conversation,omitempty"`
	GrantID           string    `json:"grant_id,omitempty"`
	GrantProject      string    `json:"grant_project,omitempty"`
	GrantConversation string    `json:"grant_conversation,omitempty"`
	GrantMode         string    `json:"grant_mode,omitempty"`
	Tool              string    `json:"tool,omitempty"`
	Time              time.Time `json:"time"`
}

// ToolConsent is private source-side provenance, never a worker-supplied grant.
type ToolConsent struct {
	ID           string `json:"id"`
	Scope        string `json:"scope"`
	Actor        string `json:"actor"`
	Project      string `json:"project"`
	Conversation string `json:"conversation"`
	Mode         string `json:"mode,omitempty"`
}

// Delivery records confirmed parts in order. The immutable plan is small:
// large result bodies and explicit files remain in their original stores.
type Delivery struct {
	Parts    []string `json:"parts,omitempty"`
	Card     bool     `json:"card,omitempty"`
	Rich     bool     `json:"rich,omitempty"`
	File     bool     `json:"file,omitempty"`
	Receipts []string `json:"receipts,omitempty"`
	InFlight bool     `json:"in_flight,omitempty"`
	Unknown  bool     `json:"unknown,omitempty"`
	Notified bool     `json:"notified,omitempty"`
	Revision uint64   `json:"revision,omitempty"`
}

func (d Delivery) clone() Delivery {
	d.Parts = slices.Clone(d.Parts)
	d.Receipts = slices.Clone(d.Receipts)
	return d
}

func (d Delivery) Count() int {
	n := len(d.Parts)
	if d.File {
		n++
	}
	return n
}

type Task struct {
	DeliveryVersion  int      `json:"delivery_version,omitempty"`
	SourceDelivery   Delivery `json:"source_delivery"`
	TargetDelivery   Delivery `json:"target_delivery"`
	ArtifactDelivery Delivery `json:"artifact_delivery"`
	Request
	ToolConsent        *ToolConsent    `json:"tool_consent,omitempty"`
	ExecutionWorkDir   string          `json:"execution_work_dir,omitempty"`
	ExecutionBoundary  string          `json:"execution_boundary,omitempty"`
	Children           []string        `json:"children,omitempty"`
	Digest             string          `json:"digest"`
	State              string          `json:"state"`
	Text               string          `json:"text"`
	Error              string          `json:"error,omitempty"`
	Silent             bool            `json:"silent,omitempty"`
	Attempts           int             `json:"attempts"`
	DispatchStarted    bool            `json:"dispatch_started"`
	SendStarted        bool            `json:"send_started"`
	Artifacts          []File          `json:"artifacts,omitempty"`
	SourceRoute        Route           `json:"source_route"`
	TargetRoute        Route           `json:"target_route"`
	SourceReceived     bool            `json:"source_received"`
	SourceRetryAt      time.Time       `json:"source_retry_at,omitempty"`
	TargetRetryAt      time.Time       `json:"target_retry_at,omitempty"`
	SourceAttempts     int             `json:"source_attempts"`
	TargetAttempts     int             `json:"target_attempts"`
	DeliveryError      string          `json:"delivery_error,omitempty"`
	SourceChat         string          `json:"source_chat"`
	SourceCardID       string          `json:"source_card_id,omitempty"`
	SourceCardPhase    string          `json:"source_card_phase,omitempty"`
	SourceCardRetry    time.Time       `json:"source_card_retry,omitempty"`
	TargetChat         string          `json:"target_chat"`
	AttachmentChat     string          `json:"attachment_chat,omitempty"`
	AttachmentError    string          `json:"attachment_error,omitempty"`
	AttachmentAttempts int             `json:"attachment_attempts"`
	AttachmentRetryAt  time.Time       `json:"attachment_retry_at,omitempty"`
	DeliveredArtifacts map[string]bool `json:"delivered_artifacts,omitempty"`
	ResultAcked        bool            `json:"result_acked"`
	ModelRead          bool            `json:"model_read"`
	Continuation       string          `json:"continuation,omitempty"`
	ResumePending      bool            `json:"resume_pending,omitempty"`
	StopRequested      bool            `json:"stop_requested,omitempty"`
	FollowupsStopped   bool            `json:"followups_stopped,omitempty"`
	Question           string          `json:"question,omitempty"`
	QuestionID         string          `json:"question_id,omitempty"`
	QuestionNotified   string          `json:"question_notified,omitempty"`
	ReviewID           string          `json:"review_id,omitempty"`
	ReviewState        string          `json:"review_state,omitempty"`
	ReviewLog          []string        `json:"review_log,omitempty"`
	ReviewAudit        []ReviewRecord  `json:"review_audit,omitempty"`
	Answer             string          `json:"answer,omitempty"`
	Questions          int             `json:"questions,omitempty"`
	Reassigned         bool            `json:"reassigned,omitempty"`
	ToolReturned       bool            `json:"tool_returned"`
	Created            time.Time       `json:"created"`
	Updated            time.Time       `json:"updated"`
	Expires            time.Time       `json:"expires"`
}

func (t Task) Terminal() bool {
	switch t.State {
	case "completed", "interrupted", "cancelled", "failed_before_exec", "unknown", "rejected", "fenced":
		return true
	}
	return false
}

func NewID() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// Store serializes all short journal transactions, including admission and
// fencing. FULL + WAL is checked, not merely assumed from driver defaults.
type Store struct {
	Directory  string
	mu         sync.Mutex
	db         *sql.DB
	Node       string
	Identity   ed25519.PrivateKey
	Generation string
	fault      error
	// Terminal records are immutable between journal writes. Cache only durable
	// reads so each file/result chunk does not decode the entire result again.
	terminalCache map[string]*Task
	cacheBytes    int
}

func Open(dir string) (*Store, error) {
	dsn := ":memory:"
	if dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		dsn = filepath.Join(dir, "relay_tasks.db")
		f, err := os.OpenFile(dsn, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = f.Chmod(0600); err != nil {
			_ = f.Close()
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, Directory: dir, Generation: NewID()}
	fail := func(err error) (*Store, error) { _ = db.Close(); return nil, err }
	for _, q := range []string{
		"PRAGMA busy_timeout=5000", "PRAGMA journal_mode=WAL", "PRAGMA synchronous=FULL",
		"PRAGMA foreign_keys=ON",
		"CREATE TABLE IF NOT EXISTS relay_meta (key TEXT PRIMARY KEY, value BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS relay_tasks (id TEXT PRIMARY KEY, record BLOB NOT NULL)",
		"CREATE TABLE IF NOT EXISTS relay_hwm (generation TEXT, source TEXT, target TEXT, seq INTEGER NOT NULL, PRIMARY KEY(generation,source,target))",
		"CREATE TABLE IF NOT EXISTS relay_seq (source TEXT, node TEXT, target TEXT, generation TEXT, seq INTEGER NOT NULL, PRIMARY KEY(source,node,target,generation))",
	} {
		if _, err := db.Exec(q); err != nil {
			return fail(err)
		}
	}
	var schema int
	if err = db.QueryRow("PRAGMA user_version").Scan(&schema); err != nil {
		return fail(err)
	}
	if schema > 1 {
		return fail(errors.New("relay: unsupported journal schema"))
	}
	if _, err = db.Exec("PRAGMA user_version=1"); err != nil {
		return fail(err)
	}
	var syncMode int
	var journalMode string
	if err = db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil {
		return fail(err)
	}
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		return fail(err)
	}
	if syncMode != 2 || (dir != "" && journalMode != "wal") {
		return fail(errors.New("relay: unsafe SQLite durability settings"))
	}
	var key []byte
	err = db.QueryRow("SELECT value FROM relay_meta WHERE key='node_key'").Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		_, priv, keyErr := ed25519.GenerateKey(rand.Reader)
		if keyErr != nil {
			return fail(keyErr)
		}
		key = priv
		_, err = db.Exec("INSERT INTO relay_meta VALUES('node_key',?)", key)
	}
	if err != nil {
		return fail(err)
	}
	if len(key) != ed25519.PrivateKeySize {
		return fail(errors.New("relay: invalid node key"))
	}
	s.Identity = ed25519.PrivateKey(key)
	s.Node = base64.RawURLEncoding.EncodeToString(s.Identity.Public().(ed25519.PublicKey))
	// A new process never continues an execution whose side effects are unknown.
	if err = s.recover(); err != nil {
		return fail(err)
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearCache()
	return s.db.Close()
}

// All journal writes run under transaction's mutex. Invalidate before starting
// even if a transaction fails, so no caller can observe stale delivery/expiry
// fields or use an entry removed by Prune. ACLs are checked outside this cache.
func (s *Store) clearCache() {
	s.terminalCache = nil
	s.cacheBytes = 0
}

func (s *Store) transaction(fn func(*sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearCache()
	if s.fault != nil {
		return fmt.Errorf("relay: journal unavailable: %w", s.fault)
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.fault = err
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = fn(tx); err != nil {
		var dbErr interface{ Code() int }
		if errors.As(err, &dbErr) {
			s.fault = err
		}
		return err
	}
	if err = tx.Commit(); err != nil {
		s.fault = err
	}
	return err
}

func get(tx interface{ QueryRow(string, ...any) *sql.Row }, id string) (*Task, error) {
	var b []byte
	if err := tx.QueryRow("SELECT record FROM relay_tasks WHERE id=?", id).Scan(&b); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMissing
		}
		return nil, err
	}
	var t Task
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	if t.Terminal() && time.Now().After(t.Expires) {
		return nil, ErrMissing
	}
	return &t, nil
}

func put(tx *sql.Tx, t *Task) error {
	t.Updated = time.Now().UTC()
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO relay_tasks(id,record) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record", t.ID, b)
	return err
}

func (s *Store) Get(id string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cached := s.terminalCache[id]; cached != nil {
		if time.Now().After(cached.Expires) {
			s.clearCache()
			return nil, ErrMissing
		}
		return copyTask(cached), nil
	}
	task, err := get(s.db, id)
	if err != nil || !task.Terminal() {
		return task, err
	}
	// Bound both payload bytes and entry overhead. Marshaling happens only on
	// cache fill; normal transfer reads reuse strings and copy mutable slices.
	b, err := json.Marshal(task)
	if err != nil {
		return nil, err
	}
	const maxCacheBytes = 32 << 20
	if len(b) <= maxCacheBytes {
		if len(s.terminalCache) >= 64 || s.cacheBytes+len(b) > maxCacheBytes {
			s.clearCache()
		}
		if s.terminalCache == nil {
			s.terminalCache = make(map[string]*Task)
		}
		s.terminalCache[id] = task
		s.cacheBytes += len(b)
		return copyTask(task), nil
	}
	return task, nil
}

func copyTask(task *Task) *Task {
	copy := *task
	copy.SourceDelivery = task.SourceDelivery.clone()
	copy.TargetDelivery = task.TargetDelivery.clone()
	copy.ArtifactDelivery = task.ArtifactDelivery.clone()
	if task.ToolConsent != nil {
		grant := *task.ToolConsent
		copy.ToolConsent = &grant
	}
	copy.Children = slices.Clone(task.Children)
	copy.Inputs = slices.Clone(task.Inputs)
	copy.ReviewLog = slices.Clone(task.ReviewLog)
	copy.ReviewAudit = slices.Clone(task.ReviewAudit)
	copy.Artifacts = slices.Clone(task.Artifacts)
	copy.DeliveredArtifacts = maps.Clone(task.DeliveredArtifacts)
	return &copy
}

func (s *Store) Update(id string, fn func(*Task) error) error {
	return s.transaction(func(tx *sql.Tx) error {
		t, err := get(tx, id)
		if err != nil {
			return err
		}
		if err = fn(t); err != nil {
			return err
		}
		return put(tx, t)
	})
}

// Allocate commits the new request and the incremented sequence together.
// A caller must mark SendStarted before attempting network submission.
func (s *Store) Allocate(req Request, route Route, remoteHWM int64) (*Task, error) {
	var task *Task
	err := s.transaction(func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM relay_tasks").Scan(&count); err != nil {
			return err
		}
		if count >= 10000 {
			return errors.New("relay: retained task quota reached")
		}
		var seq int64
		err := tx.QueryRow("SELECT seq FROM relay_seq WHERE source=? AND node=? AND target=? AND generation=?", s.Node, req.TargetNode, req.TargetProject, req.Generation).Scan(&seq)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if remoteHWM > seq {
			seq = remoteHWM
		}
		if seq == int64(^uint64(0)>>1) {
			return errors.New("relay: sequence exhausted")
		}
		req.SourceNode = s.Node
		req.Sequence = seq + 1
		req.ID = NewID()
		// Register the dependency atomically with allocation. A concurrent
		// parent completion must either see the child or reject its launch.
		if route.SupervisorID != "" {
			parent, err := get(tx, route.SupervisorID)
			if err != nil {
				return err
			}
			if parent.TargetNode != s.Node || parent.State != "running" || parent.StopRequested || parent.TargetRoute.Session != route.Session || parent.TargetRoute.Project != route.Project || time.Now().After(parent.Expires) {
				return ErrSealed
			}
			parent.Children = append(parent.Children, req.ID)
			if err := put(tx, parent); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO relay_seq VALUES(?,?,?,?,?) ON CONFLICT(source,node,target,generation) DO UPDATE SET seq=excluded.seq", s.Node, req.TargetNode, req.TargetProject, req.Generation, req.Sequence); err != nil {
			return err
		}
		now := time.Now().UTC()
		task = &Task{DeliveryVersion: 1, Request: req, Digest: req.Digest(), State: "allocated", SourceRoute: route, SourceChat: "pending", TargetChat: "pending", Created: now, Expires: now.Add(7 * 24 * time.Hour)}
		return put(tx, task)
	})
	return task, err
}

func hwm(tx *sql.Tx, r Request) (int64, error) {
	var v int64
	err := tx.QueryRow("SELECT seq FROM relay_hwm WHERE generation=? AND source=? AND target=?", r.Generation, r.SourceNode, r.TargetProject).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

// Admit and Fence use the same transaction lock. decide must not transfer files,
// hash data or dispatch the agent; it may reserve an idle execution slot.
func (s *Store) Admit(r Request, fence bool, decide func(*Task) error) (*Task, bool, error) {
	var result *Task
	created := false
	err := s.transaction(func(tx *sql.Tx) error {
		t, err := get(tx, r.ID)
		if err == nil {
			if t.Digest != r.Digest() {
				return ErrConflict
			}
			if t.State != "allocated" && t.State != "submitting" {
				result = t
				return nil
			}
		} else if !errors.Is(err, ErrMissing) {
			return err
		}
		if r.Generation != s.Generation {
			return ErrGeneration
		}
		v, err := hwm(tx, r)
		if err != nil {
			return err
		}
		if r.Sequence <= v || r.Sequence <= 0 {
			return ErrReplay
		}
		if t == nil {
			var count int
			if err := tx.QueryRow("SELECT count(*) FROM relay_tasks").Scan(&count); err != nil {
				return err
			}
			if count >= 10000 {
				return errors.New("relay: retained task quota reached")
			}
			now := time.Now().UTC()
			t = &Task{DeliveryVersion: 1, Request: r, Digest: r.Digest(), Created: now, Expires: now.Add(7 * 24 * time.Hour), SourceChat: "pending", TargetChat: "pending"}
		}
		t.State = "accepted"
		if fence {
			t.State = "fenced"
		} else if decide != nil {
			if err = decide(t); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO relay_hwm VALUES(?,?,?,?) ON CONFLICT(generation,source,target) DO UPDATE SET seq=excluded.seq", r.Generation, r.SourceNode, r.TargetProject, r.Sequence); err != nil {
			return err
		}
		if err = put(tx, t); err != nil {
			return err
		}
		result = t
		created = true
		return nil
	})
	return result, created, err
}

func (s *Store) HighWater(r Request) (int64, error) {
	var v int64
	err := s.transaction(func(tx *sql.Tx) error { var err error; v, err = hwm(tx, r); return err })
	return v, err
}

func (s *Store) Dispatch(id string) error {
	return s.Update(id, func(t *Task) error {
		if t.Terminal() || t.State == "stop_requested" || t.State == "waiting_children" {
			return ErrSealed
		}
		t.State = "running"
		t.DispatchStarted = true
		t.Attempts++
		return nil
	})
}

// A stopped turn has no normal worker reply. Do not turn that silence into
// a retry on restart, or overwrite a platform receipt or a real send failure.
func (t *Task) suppressStoppedReply() {
	if t.StopRequested && t.TargetChat == "pending" && (t.State == "interrupted" || t.State == "failed_before_exec" || t.State == "cancelled") {
		t.TargetChat = "suppressed"
	}
}

func (s *Store) Finish(id, state, text, problem string, silent bool) error {
	err := s.Update(id, func(t *Task) error {
		if t.Terminal() || t.State == "waiting_children" {
			return nil
		}
		if t.State == "stop_requested" {
			t.StopRequested = true
		}
		if t.State == "stop_requested" && state == "completed" {
			state = "interrupted"
			problem = "stop requested; execution outcome not confirmed"
		}
		if !t.DispatchStarted && state != "completed" {
			state = "failed_before_exec"
		}
		// Bound journal growth. Large outputs should be exported explicitly; never
		// silently present a shortened result as complete.
		if len(text) > 16<<20 {
			text = text[:16<<20]
			problem = "result exceeded 16 MiB; text truncated; retrieve explicitly exported artifacts"
			state = "interrupted"
		}
		if len(problem) > 4096 {
			problem = problem[:4096]
		}
		t.State = state
		t.Text = text
		t.Error = problem
		t.Silent = silent
		t.suppressStoppedReply()
		if t.State == "completed" && len(t.Children) > 0 {
			t.State = "waiting_children"
		}
		return nil
	})
	// Failure to save a real execution result disables further admissions.
	if err != nil {
		s.mu.Lock()
		s.fault = err
		s.mu.Unlock()
	}
	return err
}

func (s *Store) List() ([]Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query("SELECT record FROM relay_tasks ORDER BY rowid LIMIT 10001")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tasks []Task
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		var t Task
		if err = json.Unmarshal(b, &t); err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

func (s *Store) recover() error {
	tasks, err := s.List()
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.Terminal() && time.Now().After(t.Expires) {
			continue
		}
		// A former synchronous waiter cannot consume a late receipt after restart.
		if t.SourceNode == s.Node && t.SourceRoute.Conversation != "" && t.Continuation == "" && !t.ToolReturned && !t.ModelRead && !t.StopRequested && !t.ResumePending && !t.Reassigned {
			if err := s.Update(t.ID, func(v *Task) error { v.ResumePending = true; return nil }); err != nil {
				return err
			}
		}
		if t.SourceNode == s.Node && t.State == "allocated" && !t.SendStarted {
			if err = s.Finish(t.ID, "failed_before_exec", "", "allocated but never submitted before restart", false); err != nil {
				return err
			}
			continue
		}
		if t.Terminal() || t.State == "waiting_children" {
			if t.DeliveryVersion == 0 || t.SourceChat == "sending" || t.TargetChat == "sending" || t.AttachmentChat == "sending" || t.TargetNode == s.Node && t.TargetChat == "pending" {
				if err := s.Update(t.ID, func(t *Task) error {
					t.suppressStoppedReply()
					// Never replay an interrupted external write or an older batch
					// without part receipts. A crash *between* receipts is resumable.
					recoverDirection := func(status *string, progress *Delivery, pending bool) {
						switch {
						case *status == "sending" && !progress.InFlight && progress.Count() > 0 && len(progress.Receipts) == progress.Count():
							*status = "delivered"
						case *status == "sending" && !progress.InFlight:
							*status = "failed"
						case *status == "sending" || t.DeliveryVersion == 0 && (*status == "failed" || *status == "pending") || pending && *status == "pending":
							*status = "paused"
							progress.Unknown = true
							progress.InFlight = false
							progress.Revision++
						}
					}
					if t.SourceNode == s.Node {
						recoverDirection(&t.SourceChat, &t.SourceDelivery, false)
						recoverDirection(&t.AttachmentChat, &t.ArtifactDelivery, false)
					}
					if t.TargetNode == s.Node {
						recoverDirection(&t.TargetChat, &t.TargetDelivery, true)
					}
					t.DeliveryVersion = 1
					return nil
				}); err != nil {
					return err
				}
			}
		}
		if t.TargetNode != s.Node {
			continue
		}
		if t.Terminal() || t.State == "waiting_children" {
			continue
		}
		state := "failed_before_exec"
		if t.DispatchStarted {
			state = "unknown"
		}
		if err = s.Finish(t.ID, state, "", "daemon restarted; no automatic execution retry", false); err != nil {
			return err
		}
	}
	return nil
}

// Prune never removes current-generation replay watermarks or allocators.
func (s *Store) Prune(now time.Time) error {
	tasks, err := s.List()
	if err != nil {
		return err
	}
	return s.transaction(func(tx *sql.Tx) error {
		for _, t := range tasks {
			if t.Terminal() && now.After(t.Expires) {
				if _, err := tx.Exec("DELETE FROM relay_tasks WHERE id=?", t.ID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) Meta(key string, out any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b []byte
	if err := s.db.QueryRow("SELECT value FROM relay_meta WHERE key=?", key).Scan(&b); err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func (s *Store) SetMeta(key string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.transaction(func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO relay_meta VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, b)
		return err
	})
}
