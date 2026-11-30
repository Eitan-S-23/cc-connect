package antigravity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func catalogEnv(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && (k == name || runtime.GOOS == "windows" && strings.EqualFold(k, name)) {
			return v
		}
	}
	return ""
}

// Agy models queries the signed-in account, not a custom Gemini API endpoint.
func fetchProviderModels(ctx context.Context, baseURL, key string) ([]core.ModelOption, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, &core.ModelRefreshError{Reason: "invalid_endpoint"}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, "/v1") && !strings.HasSuffix(u.Path, "/v1beta") && !strings.HasSuffix(u.Path, "/v1alpha") {
		u.Path += "/v1beta"
	}
	u.Path += "/models"
	u.RawPath = ""
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var models []core.ModelOption
	seen := make(map[string]bool)
	pages := make(map[string]bool)
	remaining := int64(4 << 20)
	for range 100 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, &core.ModelRefreshError{Reason: "invalid_endpoint"}
		}
		if key != "" {
			req.Header.Set("x-goog-api-key", key)
		}
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, &core.ModelRefreshError{Reason: "timeout"}
			}
			return nil, &core.ModelRefreshError{Reason: "network"}
		}
		if res.StatusCode != http.StatusOK {
			_ = res.Body.Close()
			return nil, &core.ModelRefreshError{Reason: "http", Status: res.StatusCode}
		}
		data, readErr := io.ReadAll(io.LimitReader(res.Body, remaining+1))
		_ = res.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return nil, &core.ModelRefreshError{Reason: "timeout"}
			}
			return nil, &core.ModelRefreshError{Reason: "network"}
		}
		var result struct {
			Models []struct {
				Name        string   `json:"name"`
				DisplayName string   `json:"displayName"`
				Methods     []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			Next string `json:"nextPageToken"`
		}
		remaining -= int64(len(data))
		if remaining < 0 || json.Unmarshal(data, &result) != nil || result.Models == nil {
			return nil, &core.ModelRefreshError{Reason: "invalid_response"}
		}
		for _, entry := range result.Models {
			name := strings.TrimPrefix(strings.TrimSpace(entry.Name), "models/")
			if name == "" || seen[name] || (len(entry.Methods) > 0 && !slices.Contains(entry.Methods, "generateContent")) {
				continue
			}
			seen[name] = true
			models = append(models, core.ModelOption{Name: name, Desc: entry.DisplayName})
		}
		if result.Next == "" {
			if len(models) == 0 {
				return nil, &core.ModelRefreshError{Reason: "empty"}
			}
			return models, nil
		}
		if pages[result.Next] {
			break
		}
		pages[result.Next] = true
		u.RawQuery = url.Values{"pageToken": {result.Next}}.Encode()
	}
	return nil, &core.ModelRefreshError{Reason: "invalid_response"}
}
