package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"
)

// Accept the plain URL as well as chat clients' automatic link formatting.
func parseUpgradeURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, ")") {
		if i := strings.Index(raw, "]("); i >= 0 {
			raw = raw[i+2 : len(raw)-1]
		}
	} else if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
		raw = strings.SplitN(raw[1:len(raw)-1], "|", 2)[0]
	}
	if strings.ContainsAny(raw, " \t\r\n") {
		return nil, fmt.Errorf("expected one HTTP(S) release page or archive URL")
	}
	address, err := url.Parse(raw)
	if err != nil || !validUpgradeURL(address) {
		return nil, fmt.Errorf("expected one HTTP(S) release page or archive URL without embedded credentials")
	}
	address.Fragment = ""
	return address, nil
}

func validUpgradeURL(address *url.URL) bool {
	return address != nil && (address.Scheme == "http" || address.Scheme == "https") &&
		address.Hostname() != "" && address.User == nil && address.Opaque == ""
}

func selfUpdateFromURL(current, address string) (string, error) {
	return installURLWithClient(newReleaseUpdater(), current, address)
}

func installURLWithClient(updater *releaseUpdater, current, address string) (string, error) {
	return installSelfUpdateWithClient(updater, func(u *releaseUpdater) ([]byte, string, error) {
		return u.prepareURLUpdate(current, address, runtime.GOOS, runtime.GOARCH)
	})
}

// Resolve a published tag directly; this path never reads the release list.
func (u *releaseUpdater) prepareURLUpdate(current, raw, goos, goarch string) ([]byte, string, error) {
	if !updateRepositoryPattern.MatchString(u.repository) || !semverRe.MatchString(strings.TrimPrefix(strings.TrimSpace(current), "fork-")) {
		return nil, "", fmt.Errorf("invalid update repository or current version")
	}
	address, err := parseUpgradeURL(raw)
	if err != nil {
		return nil, "", err
	}
	tag, err := u.releasePageTag(address)
	if err != nil {
		return nil, "", err
	}
	var archive []byte
	if tag == "" {
		archive, err = u.downloadUpgradeLink(address.String())
		if err != nil {
			return nil, "", err
		}
		tag, err = u.archiveReleaseTag(archive, goos, goarch)
		if err != nil {
			return nil, "", err
		}
	}
	release, err := u.publishedRelease(tag)
	if err != nil {
		return nil, "", err
	}
	if err := u.requireNewerRelease(current, release); err != nil {
		return nil, "", err
	}
	binary, err := u.verifiedReleaseBinary(release, goos, goarch, archive)
	return binary, tag, err
}

func (u *releaseUpdater) releasePageTag(address *url.URL) (string, error) {
	if !strings.EqualFold(address.Hostname(), "github.com") && !strings.EqualFold(address.Hostname(), "www.github.com") {
		return "", nil
	}
	parts := strings.Split(strings.Trim(address.Path, "/"), "/")
	if len(parts) < 4 || parts[2] != "releases" || parts[3] != "tag" {
		return "", nil
	}
	if len(parts) != 5 || !strings.EqualFold(parts[0]+"/"+parts[1], u.repository) || !u.validTag(parts[4]) {
		return "", fmt.Errorf("release page must identify a published version in %s", u.repository)
	}
	return parts[4], nil
}

func (u *releaseUpdater) requireNewerRelease(current string, release *ReleaseInfo) error {
	comparison := semverCompare(release.TagName, current)
	if normalizeVersion(release.TagName) == normalizeVersion(current) || comparison < 0 {
		return fmt.Errorf("release %s is not newer than %s", release.TagName, current)
	}
	if comparison > 0 {
		return nil
	}
	if u.fork() {
		previous, err := u.publishedRelease("fork-" + normalizeVersion(current))
		if err != nil {
			return fmt.Errorf("cannot establish current fork release: %w", err)
		}
		if release.PublishedAt.After(previous.PublishedAt) {
			return nil
		}
	}
	return fmt.Errorf("release %s is not newer than %s", release.TagName, current)
}

func (u *releaseUpdater) downloadUpgradeLink(address string) ([]byte, error) {
	client := *u.client
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !validUpgradeURL(req.URL) {
			return fmt.Errorf("unsupported update redirect")
		}
		req.Header.Del("Referer")
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		return nil
	}
	copy := *u
	copy.client = &client
	return copy.download(address, maxUpdateArchive, 5*time.Minute)
}

// Read only the archive member name before verification. This supports opaque
// CDN URLs without trusting a filename or a checksum supplied by the mirror.
func (u *releaseUpdater) archiveReleaseTag(archive []byte, goos, goarch string) (string, error) {
	var name string
	if goos == "windows" {
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil || len(reader.File) != 1 || !reader.File[0].Mode().IsRegular() {
			return "", fmt.Errorf("link did not return a CC Connect ZIP archive for Windows")
		}
		name = strings.TrimSuffix(reader.File[0].Name, ".exe")
	} else {
		gz, err := gzip.NewReader(bytes.NewReader(archive))
		if err != nil {
			return "", fmt.Errorf("link did not return a CC Connect tar.gz archive")
		}
		defer closeUpdateReader(gz)
		hdr, err := tar.NewReader(io.LimitReader(gz, 1<<20)).Next()
		if err != nil || hdr.Typeflag != tar.TypeReg {
			return "", fmt.Errorf("link did not return a CC Connect tar.gz archive")
		}
		name = hdr.Name
	}
	prefix, suffix := "cc-connect-", "-"+goos+"-"+goarch
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return "", fmt.Errorf("archive does not target %s/%s", goos, goarch)
	}
	tag := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	if u.fork() {
		tag = "fork-" + tag
	}
	if !u.validTag(tag) {
		return "", fmt.Errorf("archive does not identify a valid release version")
	}
	return tag, nil
}
