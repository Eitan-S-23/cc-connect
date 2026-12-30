package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const quotaManualCooldown = 10 * time.Second

var errQuotaUnsupported = errors.New("provider quota interface is not configured or verified")
var errQuotaUnavailable = errors.New("provider quota query failed")

// Credentials never travel through an agent prompt, card, journal or log.
type QuotaCredentials struct {
	BaseURL string  `json:"-"`
	APIKey  string  `json:"-"`
	API     string  `json:"-"`
	Unit    string  `json:"-"`
	Scale   float64 `json:"-"`
}

func (QuotaCredentials) String() string { return "[redacted quota credentials]" }

type QuotaCredentialsProvider interface {
	ProviderQuotaCredentials(ProviderConfig) (QuotaCredentials, bool)
}

func QuotaCredentialsForProvider(p ProviderConfig, baseURL, key string) (QuotaCredentials, bool) {
	c := QuotaCredentials{BaseURL: baseURL, APIKey: key, API: p.Env["CC_QUOTA_API"], Unit: p.Env["CC_QUOTA_UNIT"]}
	if text := p.Env["CC_QUOTA_SCALE"]; text != "" {
		value, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || c.Unit == "" {
			return QuotaCredentials{}, false
		}
		c.Scale = value
	}
	return c, strings.TrimSpace(baseURL) != "" && strings.TrimSpace(key) != ""
}

// EnvLast resolves the same later-wins environment used by native adapters.
func EnvLast(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		name, value, ok := strings.Cut(env[i], "=")
		if ok && strings.EqualFold(name, key) {
			return value
		}
	}
	return ""
}

type ProviderQuotaSnapshot struct {
	Remaining, Used, Granted, AccountRemaining *float64
	Unlimited                                  bool
	Unit, Scope                                string
	ObservedAt, ExpiresAt                      time.Time
	Stale                                      bool
}

type quotaCacheEntry struct {
	snapshot  *ProviderQuotaSnapshot
	attempted time.Time
	pending   chan struct{}
	err       error
}

type ProviderQuotaService struct {
	mu      sync.Mutex
	entries map[string]*quotaCacheEntry
	client  *http.Client
	now     func() time.Time
}

func NewProviderQuotaService(client *http.Client) *ProviderQuotaService {
	if client == nil {
		client = &http.Client{}
	}
	return &ProviderQuotaService{entries: make(map[string]*quotaCacheEntry), client: client, now: time.Now}
}

var sharedProviderQuotas = NewProviderQuotaService(nil)

var verifiedQuotaInterfaces = map[string]string{
	"www.mirtop.online": "sub2api", "api.xingchiapi.com": "sub2api",
	"ai.chatflowsai.com": "sub2api", "gogo.aiqingxiang.xyz": "sub2api",
	"sub.omniai.cc": "sub2api", "apikey.casa": "sub2api",
	"ai.venlacy.com": "newapi", "api.lwgm.me": "newapi", "windhub.cc": "newapi", "freegg.app": "newapi",
}

func quotaEndpoint(c QuotaCredentials) (*url.URL, string, error) {
	u, err := url.Parse(strings.TrimSpace(c.BaseURL))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, "", errQuotaUnsupported
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || (u.Hostname() != "localhost" && (ip == nil || (!ip.IsLoopback() && !ip.IsPrivate()))) {
			return nil, "", errQuotaUnsupported
		}
	}
	api := strings.ToLower(strings.TrimSpace(c.API))
	if api == "" || api == "auto" {
		api = verifiedQuotaInterfaces[strings.ToLower(u.Hostname())]
	}
	if api != "sub2api" && api != "newapi" {
		return nil, "", errQuotaUnsupported
	}
	base := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	if api == "sub2api" {
		u.Path = base + "/v1/usage"
	} else {
		u.Path = base + "/api/usage/token/"
	}
	u.RawPath = ""
	return u, api, nil
}

func quotaCacheKey(c QuotaCredentials) string {
	address := c.BaseURL
	if endpoint, _, err := quotaEndpoint(c); err == nil {
		address = endpoint.String()
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(address+"\x00"+c.APIKey+"\x00"+c.API+"\x00"+c.Unit+"\x00"+strconv.FormatFloat(c.Scale, 'g', -1, 64))))
}

func copyQuota(snapshot *ProviderQuotaSnapshot, err error) *ProviderQuotaSnapshot {
	if snapshot == nil {
		return nil
	}
	copy := *snapshot
	for _, field := range []**float64{&copy.Remaining, &copy.Used, &copy.Granted, &copy.AccountRemaining} {
		if *field != nil {
			value := **field
			*field = &value
		}
	}
	copy.Stale = err != nil
	return &copy
}

func (s *ProviderQuotaService) Cached(c QuotaCredentials) (*ProviderQuotaSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[quotaCacheKey(c)]
	if entry == nil {
		return nil, nil
	}
	return copyQuota(entry.snapshot, entry.err), entry.err
}

func (s *ProviderQuotaService) Refresh(ctx context.Context, c QuotaCredentials, interval time.Duration) (*ProviderQuotaSnapshot, error) {
	if _, _, err := quotaEndpoint(c); err != nil {
		return nil, err
	}
	if interval < quotaManualCooldown {
		interval = quotaManualCooldown
	}
	key := quotaCacheKey(c)
	s.mu.Lock()
	entry := s.entries[key]
	if entry == nil {
		if len(s.entries) >= 256 {
			var oldest string
			for k, item := range s.entries {
				if item.pending == nil && (oldest == "" || item.attempted.Before(s.entries[oldest].attempted)) {
					oldest = k
				}
			}
			if oldest == "" {
				s.mu.Unlock()
				return nil, errQuotaUnavailable
			}
			delete(s.entries, oldest)
		}
		entry = &quotaCacheEntry{}
		s.entries[key] = entry
	}
	if pending := entry.pending; pending != nil {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, errQuotaUnavailable
		case <-pending:
			return s.Cached(c)
		}
	}
	if !entry.attempted.IsZero() && s.now().Sub(entry.attempted) < interval {
		value, err := copyQuota(entry.snapshot, entry.err), entry.err
		s.mu.Unlock()
		return value, err
	}
	entry.attempted, entry.pending = s.now(), make(chan struct{})
	s.mu.Unlock()
	value, err := s.fetch(ctx, c)
	s.mu.Lock()
	if value != nil && err == nil {
		value.ObservedAt = s.now()
		entry.snapshot = value
	}
	entry.err = err
	close(entry.pending)
	entry.pending = nil
	value = copyQuota(entry.snapshot, err)
	s.mu.Unlock()
	return value, err
}

func (s *ProviderQuotaService) RefreshAsync(ctx context.Context, c QuotaCredentials, interval time.Duration) {
	if _, _, err := quotaEndpoint(c); err != nil {
		return
	}
	s.mu.Lock()
	entry := s.entries[quotaCacheKey(c)]
	needed := entry == nil || entry.pending == nil && s.now().Sub(entry.attempted) >= max(interval, quotaManualCooldown)
	s.mu.Unlock()
	if !needed {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _ = s.Refresh(ctx, c, interval)
	}()
}

func (s *ProviderQuotaService) get(ctx context.Context, address *url.URL, key string) (map[string]any, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, errQuotaUnavailable
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "cc-connect-provider-quota")
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	client := *s.client
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, errQuotaUnavailable
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			slog.Warn("close provider quota response")
		}
	}()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider quota HTTP %d", response.StatusCode)
	}
	bytes, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(bytes) > 1<<20 {
		return nil, errQuotaUnavailable
	}
	decoder := json.NewDecoder(strings.NewReader(string(bytes)))
	decoder.UseNumber()
	var body map[string]any
	if decoder.Decode(&body) != nil || body == nil {
		return nil, errQuotaUnavailable
	}
	if success, ok := body["success"].(bool); ok && !success {
		return nil, errQuotaUnavailable
	}
	if data, ok := body["data"].(map[string]any); ok {
		return data, nil
	}
	return body, nil
}

func quotaNumber(body map[string]any, names ...string) *float64 {
	for _, name := range names {
		var n float64
		switch value := body[name].(type) {
		case json.Number:
			var err error
			n, err = value.Float64()
			if err != nil {
				continue
			}
		case float64:
			n = value
		default:
			continue
		}
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return &n
		}
	}
	return nil
}

func quotaUnit(body map[string]any) string {
	for _, key := range []string{"currency", "unit", "quota_display_type"} {
		unit, _ := body[key].(string)
		switch strings.ToUpper(unit) {
		case "USD", "CNY", "EUR", "GBP", "JPY", "HKD", "CREDITS", "TOKENS":
			return strings.ToUpper(unit)
		}
	}
	return ""
}

func quotaExpiry(value any) time.Time {
	switch value := value.(type) {
	case string:
		stamp, _ := time.Parse(time.RFC3339, value)
		return stamp
	case json.Number:
		seconds, _ := value.Int64()
		if seconds > 0 {
			return time.Unix(seconds, 0)
		}
	}
	return time.Time{}
}

func (s *ProviderQuotaService) fetch(ctx context.Context, c QuotaCredentials) (*ProviderQuotaSnapshot, error) {
	address, api, err := quotaEndpoint(c)
	if err != nil {
		return nil, err
	}
	body, err := s.get(ctx, address, c.APIKey)
	if err != nil {
		return nil, err
	}
	result := &ProviderQuotaSnapshot{Unit: quotaUnit(body), ExpiresAt: quotaExpiry(body["expires_at"])}
	if api == "sub2api" {
		result.Scope = "balance"
		result.Remaining, result.Used = quotaNumber(body, "remaining", "balance"), quotaNumber(body, "used", "total_used")
		if quota, ok := body["quota"].(map[string]any); ok && quotaNumber(quota, "remaining") != nil {
			result.Scope = "key"
			result.Remaining, result.Used, result.Granted = quotaNumber(quota, "remaining"), quotaNumber(quota, "used"), quotaNumber(quota, "limit")
		}
		if strings.EqualFold(address.Hostname(), "www.mirtop.online") && result.Unit == "" {
			result.Unit = "USD"
		}
	} else {
		result.Scope = "key"
		result.Remaining, result.Used, result.Granted = quotaNumber(body, "total_available"), quotaNumber(body, "total_used"), quotaNumber(body, "total_granted")
		result.AccountRemaining = quotaNumber(body, "user_quota")
		result.Unlimited, _ = body["unlimited_quota"].(bool)
		// Only explicit site metadata may convert raw quota units into currency.
		statusURL := *address
		statusURL.Path = strings.TrimSuffix(address.Path, "/usage/token/") + "/status"
		if metadata, err := s.get(ctx, &statusURL, ""); err == nil && c.Scale == 0 {
			if scale := quotaNumber(metadata, "quota_per_unit"); scale != nil && *scale > 0 && quotaUnit(metadata) != "" {
				c.Unit, c.Scale = quotaUnit(metadata), *scale
			}
		}
	}
	if result.Remaining == nil && !result.Unlimited {
		return nil, errQuotaUnavailable
	}
	if c.Unit != "" && len(c.Unit) <= 16 && !strings.ContainsAny(c.Unit, "\r\n<>[]") {
		result.Unit = c.Unit
	}
	if c.Scale > 0 {
		for _, number := range []*float64{result.Remaining, result.Used, result.Granted, result.AccountRemaining} {
			if number != nil {
				*number /= c.Scale
			}
		}
	}
	return result, nil
}

func (e *Engine) quotaService() *ProviderQuotaService {
	if e.providerQuotas != nil {
		return e.providerQuotas
	}
	return sharedProviderQuotas
}

func (e *Engine) SetProviderQuotaService(service *ProviderQuotaService) { e.providerQuotas = service }

func activeQuotaCredentials(agent Agent, session *Session) (QuotaCredentials, string, bool) {
	switcher, ok := agent.(ProviderSwitcher)
	if !ok {
		return QuotaCredentials{}, "", false
	}
	var selected *ProviderConfig
	if _, threaded := agent.(ThreadProviderSwitcher); threaded && session != nil && session.GetActiveProvider() != "" {
		name := session.GetActiveProvider()
		for _, p := range switcher.ListProviders() {
			if p.Name == name {
				copy := p
				selected = &copy
				break
			}
		}
	} else {
		selected = switcher.GetActiveProvider()
	}
	if selected == nil {
		return QuotaCredentials{}, "", false
	}
	if provider, ok := agent.(QuotaCredentialsProvider); ok {
		credentials, valid := provider.ProviderQuotaCredentials(*selected)
		return credentials, selected.Name, valid
	}
	credentials, valid := QuotaCredentialsForProvider(*selected, selected.BaseURL, selected.APIKey)
	return credentials, selected.Name, valid
}
