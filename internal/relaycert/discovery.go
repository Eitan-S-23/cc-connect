package relaycert

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Candidate struct {
	Address      string `json:"address"`
	Source       string `json:"source"`
	Reachability string `json:"reachability"`
}

func publicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// Discover deliberately never uses an Internet echo-IP service. A CVM metadata
// address is still just a candidate, not proof of firewall/NAT reachability.
func Discover(ctx context.Context, configured string, cvm bool) (Candidate, error) {
	if configured != "" {
		u, err := url.Parse(configured)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" {
			return Candidate{}, errors.New("relay: configured HTTPS address invalid")
		}
		return Candidate{configured, "configured", "unverified"}, nil
	}
	if !cvm {
		return Candidate{}, errors.New("relay: configure an address or explicitly select Tencent CVM metadata discovery")
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("relay: metadata redirect refused") }}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://metadata.tencentyun.com/latest/meta-data/public-ipv4", nil)
	if err != nil {
		return Candidate{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return Candidate{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil || resp.StatusCode != 200 {
		return Candidate{}, errors.New("relay: public metadata unavailable; enter address manually")
	}
	ip := net.ParseIP(strings.TrimSpace(string(b)))
	if ip == nil || !publicIP(ip) {
		return Candidate{}, errors.New("relay: metadata did not return a public IP")
	}
	host := ip.String()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return Candidate{"https://" + host, "tencent-cvm-metadata", "unverified"}, nil
}
