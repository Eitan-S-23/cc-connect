package core

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const urlUpdateCurrent = "v1.5.1-beta.15+provider-menu.1"
const urlUpdateTag = "fork-v1.5.1-beta.16+upgrade-url.1"

type urlUpdateFixture struct {
	u                         *releaseUpdater
	server                    *httptest.Server
	release                   ReleaseInfo
	previous                  *ReleaseInfo
	archiveName               string
	binary, archive, manifest []byte
	corruptAt                 int
	corrupt                   atomic.Bool
	requests, lists, mirrors  atomic.Int32
	checksums, official       atomic.Int32
}

func newURLUpdateFixture(t *testing.T, goos, arch string, configure func(*urlUpdateFixture)) *urlUpdateFixture {
	t.Helper()
	name, binaryName := releaseAssetNames(urlUpdateTag, goos, arch)
	f := &urlUpdateFixture{release: forkTestRelease(urlUpdateTag, 21), archiveName: name}
	f.binary = updateTestExecutable(goos, arch)
	f.archive = updateTestArchive(t, binaryName, f.binary, goos == "windows")
	f.manifest = []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(f.archive), name))
	f.release.Assets = []ReleaseAsset{{Name: name, Size: int64(len(f.archive))}, {Name: "checksums.txt", Size: int64(len(f.manifest))}}
	if configure != nil {
		configure(f)
	}
	f.corruptAt = len(f.archive) - 1
	if goos == "windows" {
		z, err := zip.NewReader(bytes.NewReader(f.archive), int64(len(f.archive)))
		if err != nil {
			t.Fatal(err)
		}
		offset, err := z.File[0].DataOffset()
		if err != nil {
			t.Fatal(err)
		}
		// Preserve the ZIP directory so this fixture reaches SHA-256
		// verification instead of failing while identifying the release.
		f.corruptAt = int(offset)
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		base := "/owner/cc-connect/releases/download/" + urlUpdateTag + "/"
		switch r.URL.Path {
		case "/repos/owner/cc-connect/releases":
			f.lists.Add(1)
			_, _ = w.Write([]byte("[]")) // The new release is absent from the index.
		case "/repos/owner/cc-connect/releases/tags/" + urlUpdateTag:
			_ = json.NewEncoder(w).Encode(f.release)
		case base + "checksums.txt":
			f.checksums.Add(1)
			_, _ = w.Write(f.manifest)
		case base + name:
			f.official.Add(1)
			_, _ = w.Write(f.archive)
		case "/mirror/opaque", "/mirror/" + name:
			f.mirrors.Add(1)
			if token := r.URL.Query().Get("token"); token != "" && token != "it's+signed" {
				http.Error(w, "signed link was changed", http.StatusForbidden)
				return
			}
			payload := append([]byte(nil), f.archive...)
			if f.corrupt.Load() {
				payload[f.corruptAt] ^= 1
			}
			_, _ = w.Write(payload)
		case "/redirect":
			http.Redirect(w, r, "/mirror/opaque?ticket=fixture", http.StatusFound)
		case "/bad-redirect":
			http.Redirect(w, r, "https://user:secret@example.com/package?ticket=secret", http.StatusFound)
		default:
			if f.previous != nil && r.URL.Path == "/repos/owner/cc-connect/releases/tags/"+f.previous.TagName {
				_ = json.NewEncoder(w).Encode(f.previous)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	f.u = &releaseUpdater{repository: "owner/cc-connect", apiBase: f.server.URL + "/repos/", downloadBase: f.server.URL + "/", client: f.server.Client()}
	return f
}

func urlUpdatePage() string {
	return "https://github.com/owner/cc-connect/releases/tag/fork-v1.5.1-beta.16%2Bupgrade-url.1"
}

func TestURLUpdateInstallsUnlistedReleaseFromPageAndMirrors(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			for _, source := range []string{"release", "named-mirror", "opaque-mirror", "redirect"} {
				t.Run(goos+"/"+arch+"/"+source, func(t *testing.T) {
					f := newURLUpdateFixture(t, goos, arch, nil)
					address := urlUpdatePage()
					switch source {
					case "named-mirror":
						address = f.server.URL + "/mirror/" + f.archiveName
					case "opaque-mirror":
						address = f.server.URL + "/mirror/opaque?ticket=fixture"
					case "redirect":
						address = f.server.URL + "/redirect"
					}
					binary, tag, err := f.u.prepareURLUpdate(urlUpdateCurrent, address, goos, arch)
					if err != nil || tag != urlUpdateTag || !bytes.Equal(binary, f.binary) {
						t.Fatalf("linked release did not verify: tag=%s err=%v", tag, err)
					}
					if f.lists.Load() != 0 || f.checksums.Load() != 1 {
						t.Fatal("URL update used the index or skipped authoritative checksum verification")
					}
					if source == "release" && (f.official.Load() != 1 || f.mirrors.Load() != 0) {
						t.Fatal("release page did not select the platform archive")
					}
					if source != "release" && (f.official.Load() != 0 || f.mirrors.Load() != 1) {
						t.Fatal("mirror was ignored or downloaded more than once")
					}
					if source != "release" {
						f.corrupt.Store(true)
						if binary, _, err := f.u.prepareURLUpdate(urlUpdateCurrent, address, goos, arch); err == nil || binary != nil || !strings.Contains(err.Error(), "SHA-256") {
							t.Fatalf("corrupt %s archive did not fail checksum verification: %v", goos, err)
						}
					}
				})
			}
		}
	}
}

func TestURLUpdateRejectsUnpublishedAndMismatchedDownloads(t *testing.T) {
	for _, mode := range []string{"draft", "unpublished", "wrong-tag", "missing-checksum", "oversize", "corrupt", "wrong-architecture", "wrong-member", "extra-member", "html"} {
		t.Run(mode, func(t *testing.T) {
			f := newURLUpdateFixture(t, "linux", "amd64", func(f *urlUpdateFixture) {
				switch mode {
				case "draft":
					f.release.Draft = true
				case "unpublished":
					f.release.PublishedAt = ReleaseInfo{}.PublishedAt
				case "wrong-tag":
					f.release.TagName = "fork-v1.5.1-beta.99"
				case "missing-checksum":
					f.release.Assets = f.release.Assets[:1]
				case "oversize":
					f.release.Assets[0].Size = maxUpdateArchive + 1
				case "corrupt":
					f.corrupt.Store(true)
				case "wrong-architecture", "wrong-member":
					_, member := releaseAssetNames(urlUpdateTag, "linux", "amd64")
					if mode == "wrong-member" {
						member = strings.ReplaceAll(member, "amd64", "arm64")
					}
					f.archive = updateTestArchive(t, member, updateTestExecutable("linux", "arm64"), false)
					f.manifest = []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(f.archive), f.archiveName))
					f.release.Assets[0].Size = int64(len(f.archive))
					f.release.Assets[1].Size = int64(len(f.manifest))
				case "extra-member":
					f.archive = append(f.archive, f.archive...)
					f.manifest = []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(f.archive), f.archiveName))
					f.release.Assets[0].Size = int64(len(f.archive))
				case "html":
					f.archive = []byte("<html>download page</html>")
				}
			})
			binary, _, err := f.u.prepareURLUpdate(urlUpdateCurrent, f.server.URL+"/mirror/opaque", "linux", "amd64")
			if err == nil || binary != nil {
				t.Fatalf("%s produced installable bytes: %v", mode, err)
			}
			if f.lists.Load() != 0 || f.official.Load() != 0 {
				t.Fatal("failed mirror silently fell back to another download")
			}
		})
	}
}

func TestURLUpdateRequiresNewerPublishedVersion(t *testing.T) {
	for _, tc := range []struct {
		name, current string
		previousDay   int
		allowed       bool
	}{
		{"newer", urlUpdateCurrent, 0, true},
		{"same", strings.TrimPrefix(urlUpdateTag, "fork-"), 0, false},
		{"older", "v1.5.1-beta.20", 0, false},
		{"unknown-current", "local-build", 0, false},
		{"later-metadata", "v1.5.1-beta.16+previous.1", 20, true},
		{"earlier-metadata", "v1.5.1-beta.16+previous.1", 22, false},
		{"missing-history", "v1.5.1-beta.16+previous.1", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newURLUpdateFixture(t, "linux", "amd64", func(f *urlUpdateFixture) {
				if tc.previousDay > 0 {
					old := forkTestRelease("fork-"+tc.current, tc.previousDay)
					f.previous = &old
				}
			})
			_, _, err := f.u.prepareURLUpdate(tc.current, urlUpdatePage(), "linux", "amd64")
			if (err == nil) != tc.allowed {
				t.Fatalf("allowed=%v err=%v", tc.allowed, err)
			}
			if f.lists.Load() != 0 || (!tc.allowed && (f.official.Load() != 0 || f.checksums.Load() != 0)) {
				t.Fatal("version selection consulted the list or downloaded an inapplicable release")
			}
		})
	}
}

func TestUpgradeURLChatFormattingAndInvalidInputs(t *testing.T) {
	for _, raw := range []string{urlUpdatePage(), "[Release download](" + urlUpdatePage() + ")", "<" + urlUpdatePage() + ">", "<" + urlUpdatePage() + "|Release download>"} {
		address, err := parseUpgradeURL(raw)
		if err != nil || address.String() != urlUpdatePage() {
			t.Fatalf("chat link not recognized: %v", err)
		}
	}
	for _, address := range []string{"", "file:///tmp/package.tar.gz", "https://user:secret@example.com/pkg", "https://example.com/one https://example.com/two", "https://github.com/other/repo/releases/tag/fork-v1.5.1-beta.16", "https://github.com/owner/cc-connect/releases/tag/not-a-version"} {
		f := newURLUpdateFixture(t, "linux", "amd64", nil)
		if _, _, err := f.u.prepareURLUpdate(urlUpdateCurrent, address, "linux", "amd64"); err == nil {
			t.Fatal("invalid link accepted")
		}
		if f.requests.Load() != 0 {
			t.Fatal("invalid link reached the network")
		}
	}
}

func TestURLUpdateRedirectErrorsDoNotExposeCredentials(t *testing.T) {
	f := newURLUpdateFixture(t, "linux", "amd64", nil)
	_, _, err := f.u.prepareURLUpdate(urlUpdateCurrent, f.server.URL+"/bad-redirect?ticket=private", "linux", "amd64")
	if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private") {
		t.Fatalf("unsafe redirect or leaked URL: %v", err)
	}
}

func TestURLUpdateUsesExistingInstallGuards(t *testing.T) {
	updateMu.Lock()
	_, err := selfUpdateFromURL(urlUpdateCurrent, "https://example.com/archive")
	updateMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatal("URL update bypassed process lock", err)
	}
	updateMu.Lock()
	previous := updateInstalled
	updateInstalled = true
	updateMu.Unlock()
	t.Cleanup(func() { updateMu.Lock(); updateInstalled = previous; updateMu.Unlock() })
	if _, err := selfUpdateFromURL(urlUpdateCurrent, "https://example.com/archive"); err == nil || !strings.Contains(err.Error(), "restart") {
		t.Fatal("URL update bypassed restart guard", err)
	}
}
