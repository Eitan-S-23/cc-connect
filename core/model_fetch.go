package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// ModelRefreshError deliberately excludes response bodies, URLs and credentials.
type ModelRefreshError struct {
	Reason string
	Status int
}

func (e *ModelRefreshError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("model catalog HTTP %d", e.Status)
	}
	return "model catalog: " + e.Reason
}

// ModelCatalogKey identifies effective discovery settings without storing secrets.
func ModelCatalogKey(baseURL string, headers map[string]string) string {
	data, _ := json.Marshal([]any{strings.TrimRight(baseURL, "/"), headers})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ModelCatalogCommand describes a read-only native CLI discovery invocation.
type ModelCatalogCommand struct {
	Command   string
	Arguments []string
	WorkDir   string
	Env       []string
}

func (c ModelCatalogCommand) Key() string {
	env := make(map[string]string, len(c.Env))
	for _, entry := range c.Env {
		if name, value, ok := strings.Cut(entry, "="); ok {
			switch strings.ToUpper(name) {
			case "CC_SESSION_KEY", "CC_PROJECT", "CC_DATA_DIR", "PATH":
				// Engine-injected routing metadata is not a catalog identity.
			default:
				env[name] = value
			}
		}
	}
	data, _ := json.Marshal([]any{c.Command, c.Arguments, c.WorkDir, env})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c ModelCatalogCommand) Output(ctx context.Context, arguments ...string) ([]byte, error) {
	out, err := c.OutputWithExit(ctx, arguments...)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// OutputWithExit retains structured stdout on a native CLI rejection.
func (c ModelCatalogCommand) OutputWithExit(ctx context.Context, arguments ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, c.Command, append(append([]string(nil), c.Arguments...), arguments...)...)
	cmd.Dir = c.WorkDir
	cmd.Env = MergeEnv(os.Environ(), c.Env)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, &ModelRefreshError{Reason: "timeout"}
	}
	if err != nil {
		return out, &ModelRefreshError{Reason: "cli"}
	}
	return out, nil
}

// FetchModelCatalog queries a /v1/models-compatible endpoint. Explicit refresh
// never falls back to configured or built-in models on failure.
func FetchModelCatalog(ctx context.Context, baseURL string, headers map[string]string) ([]ModelOption, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, &ModelRefreshError{Reason: "invalid_endpoint"}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/v1") {
		u.Path += "/v1"
	}
	u.Path += "/models"
	u.RawPath, u.Fragment = "", ""
	return fetchModelCatalog(ctx, u, headers)
}

// FetchModelCatalogAt uses a configured models endpoint without modifying its
// path. It is for adapters whose upstream model API is explicitly supplied.
func FetchModelCatalogAt(ctx context.Context, endpoint string, headers map[string]string) ([]ModelOption, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
		return nil, &ModelRefreshError{Reason: "invalid_endpoint"}
	}
	return fetchModelCatalog(ctx, u, headers)
}

func fetchModelCatalog(ctx context.Context, u *url.URL, headers map[string]string) ([]ModelOption, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var models []ModelOption
	seen := make(map[string]bool)
	lastID := ""
	for page := 0; page < 100; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, &ModelRefreshError{Reason: "invalid_endpoint"}
		}
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, &ModelRefreshError{Reason: "timeout"}
			}
			return nil, &ModelRefreshError{Reason: "network"}
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, (4<<20)+1))
		closeErr := resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, &ModelRefreshError{Reason: "http", Status: resp.StatusCode}
		}
		var result struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if readErr != nil || closeErr != nil || len(data) > 4<<20 || json.Unmarshal(data, &result) != nil {
			return nil, &ModelRefreshError{Reason: "invalid_response"}
		}
		for _, model := range result.Data {
			name := strings.TrimSpace(model.ID)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			models = append(models, ModelOption{Name: name, Desc: model.DisplayName})
		}
		if !result.HasMore {
			if len(models) == 0 {
				return nil, &ModelRefreshError{Reason: "empty"}
			}
			sort.Slice(models, func(i, j int) bool { return models[i].Name < models[j].Name })
			return models, nil
		}
		if result.LastID == "" || result.LastID == lastID {
			return nil, &ModelRefreshError{Reason: "invalid_response"}
		}
		lastID = result.LastID
		query := u.Query()
		query.Set("after_id", lastID)
		u.RawQuery = query.Encode()
	}
	return nil, &ModelRefreshError{Reason: "invalid_response"}
}
