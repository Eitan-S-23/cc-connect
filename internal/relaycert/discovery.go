package relaycert

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Candidate struct {
	Address      string `json:"address"`
	Source       string `json:"source"`
	Reachability string `json:"reachability"`
}

// AutoDiscover uses local public interfaces or recognized cloud metadata only.
// It never treats an outbound echo-IP response as proof of inbound routing.
func AutoDiscover(ctx context.Context) (Candidate, error) {
	if configured := strings.TrimSpace(os.Getenv("CC_RELAY_PUBLIC_URL")); configured != "" {
		return Discover(ctx, configured, false)
	}
	addresses, err := net.InterfaceAddrs()
	if err == nil {
		for _, address := range addresses {
			ip, _, parseErr := net.ParseCIDR(address.String())
			if parseErr == nil && ip.To4() != nil && publicIP(ip) {
				return Candidate{Address: "https://" + ip.String() + ":9443", Source: "public-interface", Reachability: "unverified"}, nil
			}
		}
	}
	vendor, _ := os.ReadFile("/sys/class/dmi/id/sys_vendor")
	product, _ := os.ReadFile("/sys/class/dmi/id/product_name")
	identity := strings.ToLower(string(vendor) + " " + string(product))
	if strings.Contains(identity, "tencent") {
		return Discover(ctx, "", true)
	}
	if !strings.Contains(identity, "huawei") && !strings.Contains(identity, "openstack") {
		return Candidate{}, errors.New("relay: public address discovery unavailable; enter the inbound HTTPS address")
	}
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("metadata redirect refused") }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://169.254.169.254/latest/meta-data/public-ipv4", nil)
	if err != nil {
		return Candidate{}, err
	}
	response, err := client.Do(req)
	if err != nil {
		return Candidate{}, errors.New("relay: cloud public address metadata unavailable")
	}
	defer func() { _ = response.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(response.Body, 128))
	ip := net.ParseIP(strings.TrimSpace(string(b)))
	if err != nil || response.StatusCode != 200 || ip == nil || !publicIP(ip) {
		return Candidate{}, errors.New("relay: cloud metadata has no usable public address")
	}
	return Candidate{Address: "https://" + net.JoinHostPort(ip.String(), "9443"), Source: "cloud-metadata", Reachability: "unverified"}, nil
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
