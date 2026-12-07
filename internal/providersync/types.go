// Package providersync defines secret-free matching contracts shared by config
// persistence and the authenticated instance transport.
package providersync

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

type Query struct {
	Salt      string
	Digest    string
	URL       string
	NewURL    string
	ChangeKey bool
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

func (q Query) Validate() error {
	salt, err := hex.DecodeString(q.Salt)
	digest, digestErr := hex.DecodeString(q.Digest)
	if err != nil || len(salt) != 24 || digestErr != nil || len(digest) != sha256.Size || q.URL == "" || len(q.URL) > 1000 {
		return errors.New("invalid provider sync query")
	}
	return nil
}

func (q Query) Matches(url, key string) bool {
	return key != "" && url == q.URL && hmac.Equal([]byte(q.Digest), []byte(Digest(q.Salt, url, key)))
}
