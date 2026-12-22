package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadRefusesForeignHosts(t *testing.T) {
	c := New("")
	for _, url := range []string{
		"http://github.com/x",
		"https://169.254.169.254/latest/meta-data/",
		"https://evil.example.com/x",
		"https://github.com.evil.com/x",
		"not a url",
	} {
		if _, err := c.download(context.Background(), url); err == nil {
			t.Errorf("download(%q) succeeded", url)
		}
		// downloadTo (the binary) must refuse the same URLs, or only the checksums
		// file is guarded.
		dst := filepath.Join(t.TempDir(), "bin")
		if _, err := c.downloadTo(context.Background(), url, dst); err == nil {
			t.Errorf("downloadTo(%q) succeeded", url)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Errorf("downloadTo(%q) left %s behind (stat err %v)", url, dst, err)
		}
	}
}

// A non-200 asset download (download and downloadTo) mirrors api(): a
// coded statusError with the body snippet, so callers match the status
// numerically, not by string.
func TestDownloadStatusErrorCarriesCodeAndBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "asset gone")
	}))
	defer srv.Close()
	c := New("")
	c.allowLoopback = true
	for _, tc := range []string{"download", "downloadTo"} {
		var err error
		if tc == "download" {
			_, err = c.download(context.Background(), srv.URL+"/x")
		} else {
			_, err = c.downloadTo(context.Background(), srv.URL+"/x", filepath.Join(t.TempDir(), "bin"))
		}
		var se *statusError
		if !errors.As(err, &se) || se.Code != http.StatusNotFound {
			t.Errorf("%s 404 err = %v, want statusError code 404", tc, err)
		}
		if err == nil || !strings.Contains(err.Error(), "asset gone") {
			t.Errorf("%s err = %v, want body snippet", tc, err)
		}
	}
}
