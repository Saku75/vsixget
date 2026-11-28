package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestDownloadNoURLs(t *testing.T) {
	root := openRoot(t, t.TempDir())
	if _, err := download(context.Background(), http.DefaultClient, nil, root, "x.vsix", nil); err == nil {
		t.Error("download with no URLs: expected error, got nil (phantom success)")
	}
	if _, err := root.Stat("x.vsix"); err == nil {
		t.Error("download with no URLs created the destination file")
	}
}

func TestFetchRejectsNonHTTPS(t *testing.T) {
	root := openRoot(t, t.TempDir())
	for _, u := range []string{"http://example.com/pkg", "ftp://example.com/pkg", "file:///etc/passwd"} {
		_, err := fetchTo(context.Background(), http.DefaultClient, u, root, "x.part", nil)
		if err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
			t.Errorf("fetchTo(%q): err = %v, want non-HTTPS refusal", u, err)
		}
	}
}

// TestFetchRejectsRedirectDowngrade pins that the HTTPS-only rule holds on
// every hop: an https asset URL redirecting to plain http must be refused,
// not silently followed.
func TestFetchRejectsRedirectDowngrade(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "plaintext-bytes")
	}))
	t.Cleanup(plain.Close)

	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	t.Cleanup(tls.Close)

	c := newHTTPClient(time.Minute)
	c.Transport = tls.Client().Transport // trust the test server's certificate

	root := openRoot(t, t.TempDir())
	if _, err := fetchTo(context.Background(), c, tls.URL+"/asset", root, "x.part", nil); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Errorf("fetch via https->http redirect: err = %v, want non-HTTPS refusal", err)
	}
	if _, err := root.Stat("x.part"); err == nil {
		t.Error("downgraded redirect still wrote the destination file")
	}
}

func TestDownloadReportsProgress(t *testing.T) {
	body := strings.Repeat("x", 4096)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)

	root := openRoot(t, t.TempDir())
	var lastDone, lastTotal int64
	n, err := download(context.Background(), srv.Client(), []string{srv.URL + "/a"}, root, "a.vsix",
		func(done, total int64) { lastDone, lastTotal = done, total })
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if n != int64(len(body)) || lastDone != n || lastTotal != n {
		t.Errorf("n=%d lastDone=%d lastTotal=%d, want all %d", n, lastDone, lastTotal, len(body))
	}
	if b, err := os.ReadFile(filepath.Join(root.Name(), "a.vsix")); err != nil || len(b) != len(body) {
		t.Errorf("destination file wrong: err=%v len=%d", err, len(b))
	}
	if _, err := root.Stat("a.vsix.part"); err == nil {
		t.Error(".part file left behind after successful download")
	}
}
