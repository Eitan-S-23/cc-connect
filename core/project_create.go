package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/internal/projectcreate"
	"github.com/chenhg5/cc-connect/internal/relaypeer"
	"github.com/chenhg5/cc-connect/internal/relaytask"
)

type ProjectCreationCallbacks struct {
	Options func(string) (projectcreate.Options, error)
	Preview func(projectcreate.Plan) (projectcreate.Plan, error)
	Apply   func(string, projectcreate.Spec, projectcreate.Credentials) error
}

type ProjectRegistration struct {
	Code, URL, Base string
	Expires         time.Time
	Interval        time.Duration
	Credentials     *projectcreate.Credentials
}

type ProjectRegistrar interface {
	Begin(context.Context, string) (ProjectRegistration, error)
	Poll(context.Context, ProjectRegistration) (ProjectRegistration, string, error)
}

type projectCreationItem struct {
	Spec     projectcreate.Spec
	State    string
	Platform string
	Secrets  string
	Next     time.Time
}

type projectCreationBatch struct {
	ID, State             string
	Owner                 relaypeer.Owner
	Created               time.Time
	Expires               time.Time
	Items                 []projectCreationItem
	RestartDecision       string
	RestartNotice         pairNoticeReceipt
	RestartPromptEligible bool
}

type projectCreationJournal struct {
	Batches map[string]projectCreationBatch
}

type projectCreationForm struct {
	ID, Agent, Batch string
	Step             string
	Item             int
	Expires          time.Time
}

type ProjectCreator struct {
	noticeMu  sync.Mutex
	rm        *RelayManager
	callbacks ProjectCreationCallbacks
	registrar ProjectRegistrar
	mu        sync.Mutex
	forms     map[relaypeer.Owner]projectCreationForm
	inflight  map[string]bool
	ctx       context.Context
	cancel    context.CancelFunc
	stopped   chan struct{}
	localURL  string
}

func (rm *RelayManager) SetProjectCreation(callbacks ProjectCreationCallbacks, registrar ProjectRegistrar, localURL string) error {
	if err := rm.ensurePeers(); err != nil {
		return err
	}
	if registrar == nil {
		registrar = feishuProjectRegistrar{}
	}
	ctx, cancel := context.WithCancel(rm.taskCtx)
	creator := &ProjectCreator{rm: rm, callbacks: callbacks, registrar: registrar, forms: map[relaypeer.Owner]projectCreationForm{}, inflight: map[string]bool{}, ctx: ctx, cancel: cancel, stopped: make(chan struct{}), localURL: localURL}
	rm.mu.Lock()
	if rm.creation != nil {
		rm.mu.Unlock()
		cancel()
		return errors.New("project creation already configured")
	}
	rm.creation = creator
	rm.mu.Unlock()
	rm.peers.SetProjectCreationHandler(creator)
	go creator.run()
	return nil
}

func (rm *RelayManager) ProjectCreationHandler() http.Handler {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	return rm.creation
}

func (p *ProjectCreator) journal() (projectCreationJournal, error) {
	var journal projectCreationJournal
	err := p.rm.tasks.Meta("project_creation", &journal)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if journal.Batches == nil {
		journal.Batches = map[string]projectCreationBatch{}
	}
	return journal, err
}

func (p *ProjectCreator) save(batch projectCreationBatch) error {
	journal, err := p.journal()
	if err != nil {
		return err
	}
	journal.Batches[batch.ID] = batch
	return p.rm.tasks.SetMeta("project_creation", journal)
}

func (p *ProjectCreator) batch(id string, owner relaypeer.Owner) (projectCreationBatch, error) {
	journal, err := p.journal()
	batch, exists := journal.Batches[id]
	if err != nil || !exists || batch.Owner != owner || !p.rm.instanceAuthority(owner) {
		return batch, errors.New("project creation request unavailable")
	}
	return batch, nil
}

func (p *ProjectCreator) create(owner relaypeer.Owner, plan projectcreate.Plan) (projectCreationBatch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var batch projectCreationBatch
	if !p.rm.instanceAuthority(owner) {
		return batch, errors.New("instance administrator required")
	}
	journal, err := p.journal()
	if err != nil {
		return batch, err
	}
	active := 0
	for _, existing := range journal.Batches {
		if existing.State != "cancelled" && existing.State != "complete" && time.Now().Before(existing.Expires) {
			active++
			if existing.Owner == owner {
				return existing, projectcreate.ErrActiveBatch
			}
		}
		if time.Since(existing.Created) > 30*24*time.Hour && (existing.State == "cancelled" || existing.State == "complete") {
			delete(journal.Batches, existing.ID)
		}
	}
	if active >= 16 || len(journal.Batches) >= 256 {
		return batch, errors.New("project creation batch limit reached")
	}
	for _, spec := range plan.Items {
		if !slices.Contains(ListRegisteredAgents(), spec.Agent) {
			return batch, errors.New("agent not registered in this instance")
		}
	}
	plan, err = p.callbacks.Preview(plan)
	if err != nil {
		return batch, err
	}
	batch = projectCreationBatch{ID: relaytask.NewID(), Owner: owner, State: "preview", Created: time.Now(), Expires: time.Now().Add(12 * time.Hour)}
	for _, item := range plan.Items {
		batch.Items = append(batch.Items, projectCreationItem{Spec: item, State: "queued"})
	}
	journal.Batches[batch.ID] = batch
	return batch, p.rm.tasks.SetMeta("project_creation", journal)
}

func (p *ProjectCreator) confirm(id string, owner relaypeer.Owner, cancel bool) (projectCreationBatch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	batch, err := p.batch(id, owner)
	if err != nil {
		return batch, err
	}
	if cancel {
		if batch.State == "complete" || batch.State == "cancelled" {
			return batch, nil
		}
		batch.State = "cancelled"
		for i := range batch.Items {
			switch batch.Items[i].State {
			case "starting", "waiting", "approved", "save_failed":
				// Finish retrieving/saving an approval already in flight. Never
				// discard the only credentials for an app the user just created.
				batch.State = "cancelling"
			case "queued", "begin_failed", "expired", "denied":
				batch.Items[i].State = "cancelled"
				batch.Items[i].Secrets = ""
			}
		}
		batch.RestartPromptEligible = batch.State == "cancelled"
		return batch, p.save(batch)
	}
	if batch.State != "preview" {
		return batch, nil
	}
	if time.Now().After(batch.Expires) {
		return batch, errors.New("project creation batch expired")
	}
	var plan projectcreate.Plan
	for _, item := range batch.Items {
		plan.Items = append(plan.Items, item.Spec)
	}
	if _, err := p.callbacks.Preview(plan); err != nil {
		return batch, err
	}
	batch.State = "active"
	return batch, p.save(batch)
}

func (p *ProjectCreator) run() {
	defer close(p.stopped)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-p.ctx.Done():
			return
		case <-ticker.C:
			p.tick()
		}
	}
}

func (p *ProjectCreator) tick() {
	journal, err := p.journal()
	if err != nil {
		return
	}
	for _, batch := range journal.Batches {
		if batch.State == "complete" || batch.State == "cancelled" {
			p.deliverRestartPrompt(batch)
			continue
		}
		if batch.State != "active" && batch.State != "cancelling" || p.ctx.Err() != nil {
			continue
		}
		p.advance(batch)
	}
}

func (p *ProjectCreator) advance(batch projectCreationBatch) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inflight[batch.ID] || p.ctx.Err() != nil {
		return
	}
	current, err := p.batch(batch.ID, batch.Owner)
	if err != nil || current.State != "active" && current.State != "cancelling" {
		return
	}
	batch = current
	p.inflight[batch.ID] = true
	defer delete(p.inflight, batch.ID)
	for index := range batch.Items {
		item := &batch.Items[index]
		if item.State == "saved" || item.State == "ready" || item.State == "cancelled" {
			continue
		}
		if time.Now().After(batch.Expires) && item.State != "approved" && item.State != "save_failed" {
			item.State, item.Secrets = "expired", ""
			if batch.State == "cancelling" {
				item.State = "cancelled"
			}
			_ = p.save(batch)
			return
		}
		if time.Now().Before(item.Next) {
			return
		}
		ctx, cancel := context.WithTimeout(p.ctx, 20*time.Second)
		defer cancel()
		var registration ProjectRegistration
		if item.State == "queued" {
			item.State = "starting"
			if p.save(batch) != nil {
				return
			}
			p.mu.Unlock()
			registration, err = p.registrar.Begin(ctx, item.Spec.BotName)
			p.mu.Lock()
			batch, item, err = p.afterRegistration(batch, index, err)
			if item == nil {
				return
			}
			if err != nil {
				item.State = "begin_failed"
				_ = p.save(batch)
				return
			}
			if !validProjectAuthorizationURL(registration.URL) || registration.Code == "" {
				item.State = "begin_failed"
				_ = p.save(batch)
				return
			}
			item.State = "waiting"
		} else {
			if item.State != "waiting" && item.State != "approved" {
				return
			}
			if p.unseal(batch.ID, item.Secrets, &registration) != nil {
				return
			}
			if item.State == "waiting" {
				if time.Now().After(registration.Expires) {
					item.State = "expired"
					if batch.State == "cancelling" {
						item.State, item.Secrets = "cancelled", ""
					}
					_ = p.save(batch)
					return
				}
				p.mu.Unlock()
				updated, state, pollErr := p.registrar.Poll(ctx, registration)
				p.mu.Lock()
				batch, item, err = p.afterRegistration(batch, index, pollErr)
				if item == nil {
					return
				}
				if err != nil {
					item.Next = time.Now().Add(15 * time.Second)
					_ = p.save(batch)
					return
				}
				registration, item.State = updated, state
			}
		}
		if batch.State == "cancelling" && (item.State == "denied" || item.State == "expired") {
			item.State, item.Secrets = "cancelled", ""
			_ = p.save(batch)
			return
		}
		sealed, err := p.seal(batch.ID, registration)
		if err != nil {
			return
		}
		item.Secrets, item.Next = sealed, time.Now().Add(max(5*time.Second, registration.Interval))
		if p.save(batch) != nil {
			return
		}
		if item.State == "approved" && registration.Credentials != nil {
			if !p.rm.instanceAuthority(batch.Owner) || p.ctx.Err() != nil {
				return
			}
			err := p.callbacks.Apply(batch.ID+":"+strconv.Itoa(index), item.Spec, *registration.Credentials)
			if err != nil {
				item.State = "save_failed"
			} else {
				item.State, item.Secrets = "saved", ""
				item.Platform = registration.Credentials.Platform
			}
			_ = p.save(batch)
		}
		return
	}
	batch.State = "complete"
	batch.RestartPromptEligible = true
	for _, item := range batch.Items {
		if item.State == "cancelled" {
			batch.State = "cancelled"
			break
		}
	}
	_ = p.save(batch)
}

// Network calls run without the form lock. Reload the durable state so a
// concurrent cancellation cannot be overwritten by the old request snapshot.
func (p *ProjectCreator) afterRegistration(batch projectCreationBatch, index int, callErr error) (projectCreationBatch, *projectCreationItem, error) {
	journal, err := p.journal()
	current, ok := journal.Batches[batch.ID]
	if err != nil || !ok || index >= len(current.Items) || current.State != "active" && current.State != "cancelling" {
		return current, nil, errors.New("creation state unavailable")
	}
	return current, &current.Items[index], callErr
}

func (p *ProjectCreator) crypt() (cipher.AEAD, error) {
	sum := sha256.Sum256(append(append([]byte(nil), p.rm.tasks.Identity...), []byte("project-creation-secrets-v1")...))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (p *ProjectCreator) seal(id string, value any) (string, error) {
	aead, err := p.crypt()
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, []byte(id))), nil
}

func (p *ProjectCreator) unseal(id, value string, out any) error {
	aead, err := p.crypt()
	if err != nil {
		return err
	}
	b, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil || len(b) < aead.NonceSize() {
		return errors.New("invalid project creation secret")
	}
	plain, err := aead.Open(nil, b[:aead.NonceSize()], b[aead.NonceSize():], []byte(id))
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, out)
}

func (p *ProjectCreator) token(batch projectCreationBatch) string {
	h := hmac.New(sha256.New, p.rm.tasks.Identity)
	b, _ := json.Marshal([]any{"project-batch-page-v1", batch.ID, batch.Owner, batch.Expires})
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func (p *ProjectCreator) pageURL(batch projectCreationBatch) string {
	base := p.rm.peers.Listener().URL
	if base != "" {
		endpoint, err := relaypeer.Endpoint(base)
		if err != nil {
			return ""
		}
		u, err := url.Parse(endpoint)
		if err != nil {
			return ""
		}
		u.Scheme = "https"
		u.RawQuery = "project_batch=1"
		u.Fragment = batch.ID + "." + p.token(batch)
		return u.String()
	}
	if p.localURL != "" {
		return p.localURL + "#" + batch.ID + "." + p.token(batch)
	}
	return ""
}

type feishuProjectRegistrar struct{}

func (feishuProjectRegistrar) Begin(ctx context.Context, name string) (ProjectRegistration, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	init, err := feishuRegistrationCallContext(ctx, client, feishuAccountsBaseURL, "init", nil)
	if err != nil || ctx.Err() != nil {
		return ProjectRegistration{}, errors.New("project registration unavailable")
	}
	if failure, _ := init["error"].(string); failure != "" {
		return ProjectRegistration{}, errors.New("project registration unavailable")
	}
	response, err := feishuRegistrationCallContext(ctx, client, feishuAccountsBaseURL, "begin", map[string]string{"archetype": "PersonalAgent", "auth_method": "client_secret", "request_user_info": "open_id"})
	failure, _ := response["error"].(string)
	if err != nil || ctx.Err() != nil || failure != "" {
		return ProjectRegistration{}, errors.New("project registration unavailable")
	}
	code, _ := response["device_code"].(string)
	link, _ := response["verification_uri_complete"].(string)
	if !validProjectAuthorizationURL(link) || code == "" {
		return ProjectRegistration{}, errors.New("invalid project authorization response")
	}
	u, _ := url.Parse(link)
	query := u.Query()
	query.Set("name", name)
	u.RawQuery = query.Encode()
	interval, _ := response["interval"].(float64)
	expires, _ := response["expire_in"].(float64)
	if expires == 0 {
		expires, _ = response["expires_in"].(float64)
	}
	if expires <= 0 {
		expires = 600
	}
	return ProjectRegistration{Code: code, URL: u.String(), Base: feishuAccountsBaseURL, Expires: time.Now().Add(time.Duration(expires) * time.Second), Interval: time.Duration(max(interval, 5)) * time.Second}, nil
}

func (feishuProjectRegistrar) Poll(ctx context.Context, registration ProjectRegistration) (ProjectRegistration, string, error) {
	if registration.Base != feishuAccountsBaseURL && registration.Base != larkAccountsBaseURL {
		return registration, "waiting", errors.New("invalid registration host")
	}
	response, err := feishuRegistrationCallContext(ctx, &http.Client{Timeout: 15 * time.Second}, registration.Base, "poll", map[string]string{"device_code": registration.Code})
	if err != nil || ctx.Err() != nil {
		return registration, "waiting", errors.New("registration status unavailable")
	}
	user, _ := response["user_info"].(map[string]any)
	brand, _ := user["tenant_brand"].(string)
	if strings.EqualFold(brand, "lark") && registration.Base != larkAccountsBaseURL {
		registration.Base = larkAccountsBaseURL
		return registration, "waiting", nil
	}
	app, _ := response["client_id"].(string)
	secret, _ := response["client_secret"].(string)
	owner, _ := user["open_id"].(string)
	if app != "" && secret != "" && owner != "" {
		platform := "feishu"
		if strings.EqualFold(brand, "lark") {
			platform = "lark"
		}
		registration.Credentials = &projectcreate.Credentials{AppID: app, AppSecret: secret, Owner: owner, Platform: platform}
		return registration, "approved", nil
	}
	errorCode, _ := response["error"].(string)
	switch errorCode {
	case "", "authorization_pending":
		return registration, "waiting", nil
	case "slow_down":
		registration.Interval += 5 * time.Second
		return registration, "waiting", nil
	case "access_denied":
		return registration, "denied", nil
	case "expired_token":
		return registration, "expired", nil
	default:
		return registration, "waiting", fmt.Errorf("registration failed")
	}
}

func validProjectAuthorizationURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && slices.Contains([]string{"open.feishu.cn", "accounts.feishu.cn", "open.larksuite.com", "accounts.larksuite.com"}, u.Hostname())
}
