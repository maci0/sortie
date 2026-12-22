package github

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTokenEnvTrim(t *testing.T) {
	t.Setenv("GH_TOKEN", "   ")
	t.Setenv("GITHUB_TOKEN", "  padded-token  ")
	got, err := TokenCtx(context.Background())
	if err != nil || got != "padded-token" {
		t.Errorf("TokenCtx(context.Background()) = %q, %v; want trimmed GITHUB_TOKEN", got, err)
	}
	t.Setenv("GH_TOKEN", "  gh-token ")
	t.Setenv("GITHUB_TOKEN", "fallback")
	if got, _ := TokenCtx(context.Background()); got != "gh-token" {
		t.Errorf("TokenCtx(context.Background()) = %q, want trimmed GH_TOKEN", got)
	}
}

func TestChecksumFor(t *testing.T) {
	t.Parallel()
	sum := "46a243659c28249f42702ecad4af136a388d5c8f7a77a7eaaa77f98495d5ba61"
	text := []byte("deadbeef  short\n" + sum + "  gauntlet_1.0.0_linux_amd64\n" +
		"46A243659C28249F42702ECAD4AF136A388D5C8F7A77A7EAAA77F98495D5BA61 *bin.exe\n")
	for name, want := range map[string]string{
		"gauntlet_1.0.0_linux_amd64": sum,
		"bin.exe":                    sum, // binary-mode marker and upper case
		"short":                      "",  // not a SHA-256
		"missing":                    "",
	} {
		got, err := checksumFor(text, name)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("ChecksumFor(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	// a 64-char non-hex digest must not be accepted as a checksum
	bad := strings.Repeat("z", 64) + "  evil\n"
	if _, err := checksumFor([]byte(bad), "evil"); err == nil {
		t.Error("ChecksumFor accepted a non-hex 64-char digest")
	}
	// a wrong-name line with a valid digest does not count for another name
	if _, err := checksumFor(text, "gauntlet_1.0.0_linux_amd64 "); err == nil {
		t.Error("ChecksumFor matched a name with a trailing space")
	}
}

func TestAssetNames(t *testing.T) {
	t.Parallel()
	if got := Gauntlet.Binary("v1.52.1"); got != "gauntlet_1.52.1_linux_amd64" {
		t.Errorf("gauntlet asset %q", got)
	}
	if got := Gauntlet.Binary("1.52.1"); got != "gauntlet_1.52.1_linux_amd64" {
		t.Errorf("gauntlet asset without v prefix %q", got)
	}
	if got := Gauntlet.Checksums("v1.52.1"); got != "checksums.txt" {
		t.Errorf("gauntlet checksums %q", got)
	}
	if got := Microagent.Binary("v0.34.1"); got != "microagent-v0.34.1-x86_64-linux-musl" {
		t.Errorf("microagent binary %q", got)
	}
	if got := Microagent.Checksums("v0.34.1"); got != "microagent-v0.34.1-x86_64-linux-musl.sha256" {
		t.Errorf("microagent checksums %q", got)
	}
	wantSelf := "sortie_1.2.3_" + runtime.GOOS + "_" + runtime.GOARCH
	if got := Self.Binary("v1.2.3"); got != wantSelf {
		t.Errorf("self asset %q, want %q", got, wantSelf)
	}
	if got := Self.Checksums("v1.2.3"); got != "checksums.txt" {
		t.Errorf("self checksums %q", got)
	}
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestTransient(t *testing.T) {
	for code, want := range map[int]bool{200: false, 400: false, 401: false, 403: false, 404: false, 429: true, 500: true, 502: true, 503: true} {
		if got := transient(code); got != want {
			t.Errorf("transient(%d) = %v, want %v", code, got, want)
		}
	}
}

func TestTokenEnvPrecedence(t *testing.T) {
	t.Setenv("GH_TOKEN", "gh-token")
	t.Setenv("GITHUB_TOKEN", "other")
	if got, err := TokenCtx(context.Background()); err != nil || got != "gh-token" {
		t.Errorf("Token with both set = %q, %v; want gh-token", got, err)
	}
	t.Setenv("GH_TOKEN", "")
	if got, err := TokenCtx(context.Background()); err != nil || got != "other" {
		t.Errorf("Token with only GITHUB_TOKEN = %q, %v; want other", got, err)
	}
}

// TestDownloadFetchesAndValidatesURL exercises Client.download against a local
// server: a body, a 404 status error, and a refused untrusted host.
func TestDownloadFetchesAndValidatesURL(t *testing.T) {
	content := []byte("binary-bytes")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/releases/ok" {
			_, _ = w.Write(content)
			return
		}
		if r.URL.Path == "/releases/notfound" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := tlsTestClient(srv, "tok")
	b, err := c.download(context.Background(), "https://github.com/releases/ok")
	if err != nil || string(b) != string(content) {
		t.Errorf("download ok = %q, %v", b, err)
	}
	if _, err := c.download(context.Background(), "https://github.com/releases/notfound"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("download 404 err = %v, want 404", err)
	}
	// production allowlist still refuses this host when trustedHosts is unset
	if _, err := New("tok").download(context.Background(), srv.URL+"/ok"); err == nil || !strings.Contains(err.Error(), "untrusted") {
		t.Errorf("download from untrusted host err = %v, want refusal", err)
	}
}

// rewriteTransport dials the local TLS test server (NewTLSServer, cert trusted
// via srv.Client().Transport) for every host but leaves the URL untouched, so
// production URL validation (urlAllowed: https on a trusted host) sees the
// real github.com URLs the API returns.
type rewriteTransport struct {
	base string
	next http.RoundTripper
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r2 := req.Clone(req.Context())
	// Every github host (apiBase, asset URLs) is rewritten to the test server; paths carry over.
	r2.URL.Scheme = "https"
	r2.URL.Host = strings.TrimPrefix(rt.base, "https://")
	next := rt.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(r2)
}

// tlsTestClient returns a client wired to srv (a TLS test server).
func tlsTestClient(srv *httptest.Server, token string) *Client {
	c := New(token)
	c.http = &http.Client{Transport: rewriteTransport{base: srv.URL, next: srv.Client().Transport}}
	return c
}

func TestFetchLatestVerifiedAndCached(t *testing.T) {
	binaryContent := []byte("fake-gauntlet-binary")
	sum := sha256Hex(binaryContent)
	tag := "v1.52.1"
	binName := Gauntlet.Binary(tag)
	var binHits int
	srv := releaseServer(t, Gauntlet, tag, binaryContent, sum,
		func(r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer sekret" {
				t.Errorf("api auth header %q", r.Header.Get("Authorization"))
			}
		},
		func(*http.Request) { binHits++ })
	c := tlsTestClient(srv, "sekret")
	cache := t.TempDir()
	path, gotTag, gotSum, err := c.FetchLatest(context.Background(), Gauntlet, cache)
	if err != nil {
		t.Fatalf("FetchLatest = %v", err)
	}
	if gotTag != tag || gotSum != sum {
		t.Errorf("FetchLatest tag/sum = %q/%q, want %q/%q", gotTag, gotSum, tag, sum)
	}
	wantPath := filepath.Join(cache, "releases", "maci0/gauntlet", tag, binName)
	if path != wantPath {
		t.Errorf("path = %q, want %q", path, wantPath)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(binaryContent) {
		t.Errorf("cached binary %q, %v", b, err)
	}
	// second call re-verifies cache and must not re-download the binary
	if _, _, _, err := c.FetchLatest(context.Background(), Gauntlet, cache); err != nil {
		t.Fatalf("second FetchLatest = %v", err)
	}
	if binHits != 1 {
		t.Errorf("binary downloads = %d, want 1 (cache hit)", binHits)
	}
}

func TestFetchLatestRejectsBadChecksum(t *testing.T) {
	tag := "v1.0.0"
	binName := Gauntlet.Binary(tag)
	srv := releaseServer(t, Gauntlet, tag, []byte("evil"), sha256Hex([]byte("good")), nil, nil)
	c := tlsTestClient(srv, "")
	cache := t.TempDir()
	if _, _, _, err := c.FetchLatest(context.Background(), Gauntlet, cache); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("FetchLatest bad sum err = %v, want checksum mismatch", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "releases", "maci0/gauntlet", tag, binName)); err == nil {
		t.Error("FetchLatest cached a binary whose checksum mismatched")
	}
}

func TestFetchLatestMissingAsset(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/maci0/gauntlet/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v9.9.9", "assets": []map[string]string{}})
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	c := tlsTestClient(srv, "")
	if _, _, _, err := c.FetchLatest(context.Background(), Gauntlet, t.TempDir()); err == nil || !strings.Contains(err.Error(), "lacks") {
		t.Errorf("FetchLatest missing asset err = %v, want lacks", err)
	}
}

func TestDeleteDeployKey404IsSuccess(t *testing.T) {
	status := http.StatusNotFound
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || !strings.HasSuffix(r.URL.Path, "/repos/maci0/zos/keys/42") {
			t.Errorf("delete request %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	c := tlsTestClient(srv, "")
	if err := c.DeleteDeployKey(context.Background(), "maci0/zos", 42); err != nil {
		t.Errorf("DeleteDeployKey 404 = %v, want nil", err)
	}
	status = http.StatusForbidden
	if err := c.DeleteDeployKey(context.Background(), "maci0/zos", 42); err == nil {
		t.Error("DeleteDeployKey 403 succeeded")
	}
}

func TestLatestReleaseAndAddDeployKey(t *testing.T) {
	var sawBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/maci0/zos/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"tag_name": "v2.0.0"})
	})
	// AddDeployKey lists keys first (GET, FindDeployKey) to adopt a key a lost POST
	// response already created, then creates (POST): serve both on one path. The list
	// must be an array like the real API's: a map would satisfy the POST's "id" decode
	// but fail the list's []deployKey decode before the POST.
	mux.HandleFunc("/repos/maci0/zos/keys", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			// Empty list: AddDeployKey must create the key.
			if sawBody != nil {
				t.Errorf("list after create")
			}
			_ = json.NewEncoder(w).Encode([]deployKey{})
		case http.MethodPost:
			_ = json.NewDecoder(r.Body).Decode(&sawBody)
			_ = json.NewEncoder(w).Encode(map[string]int64{"id": 99})
		default:
			t.Errorf("method %s", r.Method)
		}
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	c := tlsTestClient(srv, "t")
	rel, err := c.LatestRelease(context.Background(), "maci0/zos")
	if err != nil || rel.Tag != "v2.0.0" {
		t.Errorf("LatestRelease = %q, %v", rel.Tag, err)
	}
	id, err := c.AddDeployKey(context.Background(), "maci0/zos", "sortie x", "ssh-ed25519 AAAA")
	if err != nil || id != 99 {
		t.Errorf("AddDeployKey = %d, %v", id, err)
	}
	if sawBody["title"] != "sortie x" || sawBody["key"] != "ssh-ed25519 AAAA" || sawBody["read_only"] != false {
		t.Errorf("AddDeployKey body = %v", sawBody)
	}
}

func TestChecksumForSpacedName(t *testing.T) {
	sum := "46a243659c28249f42702ecad4af136a388d5c8f7a77a7eaaa77f98495d5ba61"
	text := []byte(sum + "  my file.bin\n" + sum + " *other file.bin\n")
	for name, want := range map[string]string{"my file.bin": sum, "other file.bin": sum, "my": ""} {
		got, err := checksumFor(text, name)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("ChecksumFor(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestDownloadRejectsUntrustedURL(t *testing.T) {
	c := New("")
	for _, u := range []string{
		"http://github.com/x",
		"https://evil.example/x",
		"https://127.0.0.1/x",
		"ftp://github.com/x",
	} {
		if _, err := c.download(context.Background(), u); err == nil {
			t.Errorf("download(%q) succeeded, want refusal", u)
		}
	}
	for _, u := range []string{
		"https://github.com/x",
		"https://objects.githubusercontent.com/x",
		"https://foo.githubusercontent.com/x",
	} {
		if !c.urlAllowed(u) {
			t.Errorf("urlAllowed(%q) = false, want true", u)
		}
	}
}
