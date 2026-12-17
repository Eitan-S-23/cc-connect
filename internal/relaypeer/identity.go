// Package relaypeer provides the authenticated, direct WSS transport. It never
// exposes the local management API and has no transitive routing.
package relaypeer

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/chenhg5/cc-connect/internal/relaytask"
	"golang.org/x/text/unicode/norm"
)

const Protocol = "cc-connect-relay/1"
const Path = "/cc-connect/relay/v1"
const InviteLimit = 950
const MaxFrame = 128 << 10

func NormalizeAlias(s string) string { return norm.NFC.String(strings.TrimSpace(s)) }

func ValidAlias(s string) bool {
	if !utf8.ValidString(s) || !norm.NFC.IsNormalString(s) || utf8.RuneCountInString(s) < 1 || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' {
			continue
		}
		if i > 0 && (unicode.IsMark(r) || r == '.' || r == '-') {
			continue
		}
		return false
	}
	return true
}

type Invite struct {
	URL       string   `json:"u"`
	Node      string   `json:"n"`
	ID        string   `json:"i"`
	Secret    string   `json:"s"`
	Expires   int64    `json:"e"`
	Alias     string   `json:"a,omitempty"`
	Watch     bool     `json:"w,omitempty"`
	Projects  []string `json:"-"`
	Instances bool     `json:"-"`
}

func (i Invite) Encode() (string, error) {
	b, err := json.Marshal(i)
	if err != nil {
		return "", err
	}
	encoded := "ccx1." + base64.RawURLEncoding.EncodeToString(b)
	if len(encoded) > InviteLimit {
		return "", errors.New("relay: invitation exceeds field limit")
	}
	return encoded, nil
}
func DecodeInvite(text string) (Invite, error) {
	text = strings.TrimSpace(text)
	var i Invite
	if len(text) > InviteLimit || !strings.HasPrefix(text, "ccx1.") {
		return i, errors.New("relay: invalid invitation")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(text, "ccx1."))
	if err != nil {
		return i, errors.New("relay: invalid invitation")
	}
	if err = json.Unmarshal(b, &i); err != nil {
		return i, errors.New("relay: invalid invitation")
	}
	if _, err = Endpoint(i.URL); err != nil {
		return i, err
	}
	pub, err := base64.RawURLEncoding.DecodeString(i.Node)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return i, errors.New("relay: invalid node identity")
	}
	if len(i.ID) != 48 || len(i.Secret) != 48 {
		return i, stateError("invitation_malformed")
	}
	if time.Now().Unix() >= i.Expires {
		return i, stateError("invitation_expired")
	}
	return i, nil
}
func Endpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "wss") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("relay: an HTTPS/WSS address without credentials, query or fragment is required")
	}
	if u.Path != "" && u.Path != "/" && u.Path != Path {
		return "", errors.New("relay: URL must address the dedicated relay origin")
	}
	u.Scheme = "wss"
	u.Path = Path
	return u.String(), nil
}

func CloudStudioURL(env func(string) string, port int) (string, error) {
	if port < 1 || port > 65535 {
		return "", errors.New("relay: invalid port")
	}
	key, region, host := env("X_IDE_SPACE_KEY"), env("X_IDE_SPACE_REGION"), env("X_IDE_SPACE_HOST")
	label := regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	if !label.MatchString(key + "--" + strconv.Itoa(port)) {
		return "", errors.New("relay: Cloud Studio environment incomplete; enter its public port URL")
	}
	// Current workspaces expose the complete application domain without a region.
	// Older workspaces use a separate region and host. Both are candidates only;
	// constructing a URL does not publish the port or prove WSS reachability.
	if domain := env("IDE_APP_ACCESS_URL_DOMAIN"); domain != "" {
		host = domain
	} else {
		if !label.MatchString(region) {
			return "", errors.New("relay: Cloud Studio environment incomplete; enter its public port URL")
		}
		if !strings.Contains(host, ".") {
			return "", errors.New("relay: invalid Cloud Studio host")
		}
		host = region + "." + host
	}
	for _, part := range strings.Split(host, ".") {
		if !label.MatchString(part) {
			return "", errors.New("relay: invalid Cloud Studio host")
		}
	}
	if !strings.Contains(host, ".") {
		return "", errors.New("relay: invalid Cloud Studio host")
	}
	if len(key)+len(strconv.Itoa(port))+len(host)+3 > 253 || !label.MatchString(key) {
		return "", errors.New("relay: invalid Cloud Studio host")
	}
	return fmt.Sprintf("https://%s--%d.%s", key, port, host), nil
}

func PublicURL(host string, port int) (string, error) {
	if port < 1 || port > 65535 {
		return "", errors.New("relay: invalid public port")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
			return "", errors.New("relay: public address required")
		}
	} else if !strings.Contains(host, ".") {
		return "", errors.New("relay: fully qualified domain required")
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(port)), nil
}

type Scope struct {
	// Local approval for one binding and the exact set of overlapping limits.
	ReviewedLimits string   `json:"reviewed_limits,omitempty"`
	BindingID      string   `json:"binding_id,omitempty"`
	Preset         string   `json:"execution_preset,omitempty"`
	Source         string   `json:"source"`
	Target         string   `json:"target"`
	Operations     []string `json:"operations"`
	Instance       bool     `json:"instance,omitempty"`
	Future         bool     `json:"future,omitempty"`
	Sources        []string `json:"sources,omitempty"`
	Targets        []string `json:"targets,omitempty"`
	Bidirectional  bool     `json:"bidirectional,omitempty"`
	Deny           bool     `json:"deny,omitempty"`
}

func ValidateScopes(scopes []Scope) error {
	if len(scopes) == 0 || len(scopes) > 32 {
		return errors.New("relay: select 1-32 project permissions")
	}
	seen := map[string]bool{}
	for _, s := range scopes {
		if s.ReviewedLimits != "" {
			return errors.New("relay: local approval cannot be imported")
		}
		if s.Preset != "" && s.Preset != "readonly" && s.Preset != "workspace" && s.Preset != "full" {
			return errors.New("relay: invalid execution preset")
		}
		validProjects := ValidAlias(s.Source) && ValidAlias(s.Target)
		if s.Instance {
			validProjects = s.Source == "*" && s.Target == "*" && (s.Future || len(s.Sources) > 0 && len(s.Targets) > 0)
		}
		if !s.Instance && (s.Future || len(s.Sources) > 0 || len(s.Targets) > 0) {
			validProjects = false
		}
		if len(s.Sources) > 256 || len(s.Targets) > 256 {
			validProjects = false
		}
		for _, p := range append(append([]string{}, s.Sources...), s.Targets...) {
			if !ValidAlias(p) {
				validProjects = false
			}
		}
		if !validProjects || len(s.Operations) == 0 || len(s.Operations) > 7 {
			return errors.New("relay: invalid project/operation request")
		}
		for _, op := range s.Operations {
			if op == "provider_sync" || s.BindingID == "provider-sync" {
				if op != "provider_sync" || !s.Instance || !s.Future || s.BindingID != "provider-sync" || s.Preset != "" || len(s.Operations) != 1 {
					return errors.New("relay: provider sync requires an explicit instance permission")
				}
			}
			if op == "provider_push" || s.BindingID == "provider-push" {
				if op != "provider_push" || !s.Instance || !s.Future || s.BindingID != "provider-push" || s.Preset != "" || len(s.Operations) != 1 {
					return errors.New("relay: provider distribution requires an explicit instance permission")
				}
			}
			switch op {
			case "submit", "query", "stop", "input", "artifact", "read", "request", "provider_sync", "provider_push":
			default:
				return errors.New("relay: invalid operation")
			}
			k := s.Source + "\n" + s.Target + "\n" + op
			if seen[k] {
				return errors.New("relay: repeated permission")
			}
			seen[k] = true
		}
	}
	return nil
}

func transcript(values ...any) []byte {
	b, _ := json.Marshal(values)
	return b
}
func sign(key ed25519.PrivateKey, data []byte) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, data))
}
func verify(node, sig string, data []byte) bool {
	pub, e := base64.RawURLEncoding.DecodeString(node)
	s, e2 := base64.RawURLEncoding.DecodeString(sig)
	return e == nil && e2 == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, data, s)
}
func proof(secret, purpose string, values ...any) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(transcript(Protocol, purpose, values))
	return hex.EncodeToString(h.Sum(nil))
}
func shortCode(data []byte) string {
	h := sha256.Sum256(data)
	return strings.ToUpper(hex.EncodeToString(h[:6]))
}
func randomID() string { return relaytask.NewID() }
