// Package providersync defines secret-free matching contracts shared by config
// persistence and the authenticated instance transport.
package providersync

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

const (
	Merge   = "merge"
	Replace = "replace"
	Create  = "create"
	Edit    = "edit"
)

type Query struct {
	Salt      string
	Digest    string
	URL       string
	NewURL    string
	ChangeKey bool
	Mode      string `json:",omitempty"`
	AgentType string `json:",omitempty"`
	Count     int    `json:",omitempty"`
}

type Match struct {
	Project  string
	Names    []string
	Revision string
	Problem  string
}

func Digest(salt, url, key string) string {
	h := hmac.New(sha256.New, []byte(key))
	b, _ := json.Marshal([]string{"cc-connect-provider-sync-v1", salt, url})
	_, _ = h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func (q Query) IsBundle() bool { return q.Mode == Merge || q.Mode == Replace || q.Mode == Create }

func (q Query) Validate() error {
	salt, err := hex.DecodeString(q.Salt)
	digest, digestErr := hex.DecodeString(q.Digest)
	if err != nil || len(salt) != 24 || digestErr != nil || len(digest) != sha256.Size {
		return errors.New("invalid provider sync digest")
	}
	if q.Mode == Edit {
		if q.AgentType == "" || q.Count != 1 || q.URL == "" || len(q.URL) > 1000 {
			return errors.New("invalid selected provider edit")
		}
		return nil
	}
	if q.Mode != "" {
		if (q.Mode != Merge && q.Mode != Replace && q.Mode != Create) || q.Count < 1 || q.Mode == Create && q.Count != 1 ||
			strings.TrimSpace(q.AgentType) == "" || len(q.AgentType) > 128 || q.URL != "" || q.NewURL != "" || q.ChangeKey {
			return errors.New("invalid provider distribution")
		}
		return nil
	}
	if q.URL == "" || len(q.URL) > 1000 || q.AgentType != "" || q.Count != 0 {
		return errors.New("invalid provider sync query")
	}
	return nil
}

func (q Query) Matches(url, key string) bool {
	return key != "" && url == q.URL && hmac.Equal([]byte(q.Digest), []byte(Digest(q.Salt, url, key)))
}
