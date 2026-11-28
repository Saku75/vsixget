package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// tlsServer starts a TLS test server and returns it with a client that trusts
// it and carries vsixget's redirect policy.
func tlsServer(t *testing.T, h http.Handler) (*httptest.Server, *http.Client) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	c := newHTTPClient(time.Minute)
	c.Transport = srv.Client().Transport
	return srv, c
}

func TestDownloadNoURLs(t *testing.T) {
	root := openRoot(t, t.TempDir())
	if _, err := download(context.Background(), http.DefaultClient, nil, root, "x.vsix", nil, nil); err == nil {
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
// not silently followed — and not retried either.
func TestFetchRejectsRedirectDowngrade(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(vsixBytes(t, "plaintext"))
	}))
	t.Cleanup(plain.Close)

	var hits atomic.Int32
	srv, c := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))

	root := openRoot(t, t.TempDir())
	_, err := download(context.Background(), c, []string{srv.URL + "/asset"}, root, "x.vsix", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Errorf("download via https->http redirect: err = %v, want non-HTTPS refusal", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("refused redirect was requested %d times, want 1 (a refusal is final)", n)
	}
	if entries, _ := os.ReadDir(root.Name()); len(entries) != 0 {
		t.Errorf("downgraded redirect left %d file(s) behind", len(entries))
	}
}

func TestDownloadReportsProgress(t *testing.T) {
	body := vsixBytes(t, "progress")
	srv, c := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write(body)
	}))

	root := openRoot(t, t.TempDir())
	var lastDone, lastTotal int64
	n, err := download(context.Background(), c, []string{srv.URL + "/a"}, root, "a.vsix",
		func(done, total int64) { lastDone, lastTotal = done, total }, nil)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if n != int64(len(body)) || lastDone != n || lastTotal != n {
		t.Errorf("n=%d lastDone=%d lastTotal=%d, want all %d", n, lastDone, lastTotal, len(body))
	}
	assertVSIX(t, filepath.Join(root.Name(), "a.vsix"), "progress")
	if _, err := root.Stat("a.vsix.part"); err == nil {
		t.Error(".part file left behind after successful download")
	}
}

func TestDownloadRetriesTransientStatus(t *testing.T) {
	var hits atomic.Int32
	srv, c := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		w.Write(vsixBytes(t, "third-time-lucky"))
	}))

	root := openRoot(t, t.TempDir())
	var retries []int
	_, err := download(context.Background(), c, []string{srv.URL + "/a"}, root, "a.vsix", nil,
		func(attempt int, err error) { retries = append(retries, attempt) })
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if hits.Load() != 3 || len(retries) != 2 {
		t.Errorf("hits=%d retries=%v, want 3 requests and 2 retry notices", hits.Load(), retries)
	}
	assertVSIX(t, filepath.Join(root.Name(), "a.vsix"), "third-time-lucky")
}

func TestDownloadGivesUpAfterMaxAttempts(t *testing.T) {
	var hits atomic.Int32
	srv, c := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "down", http.StatusBadGateway)
	}))

	root := openRoot(t, t.TempDir())
	_, err := download(context.Background(), c, []string{srv.URL + "/a"}, root, "a.vsix", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("err = %v, want the 502 after exhausting retries", err)
	}
	if n := hits.Load(); n != maxAttempts {
		t.Errorf("made %d requests, want %d", n, maxAttempts)
	}
	if entries, _ := os.ReadDir(root.Name()); len(entries) != 0 {
		t.Errorf("failed download left %d file(s) behind", len(entries))
	}
}

// A 404 is permanent for that URL: no retry, straight on to the fallback.
func TestDownloadMissingAssetFallsBackWithoutRetry(t *testing.T) {
	var cdnHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/cdn", func(w http.ResponseWriter, r *http.Request) {
		cdnHits.Add(1)
		http.NotFound(w, r)
	})
	mux.HandleFunc("/fallback", func(w http.ResponseWriter, r *http.Request) {
		w.Write(vsixBytes(t, "from-fallback"))
	})
	srv, c := tlsServer(t, mux)

	root := openRoot(t, t.TempDir())
	if _, err := download(context.Background(), c, []string{srv.URL + "/cdn", srv.URL + "/fallback"}, root, "a.vsix", nil, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if n := cdnHits.Load(); n != 1 {
		t.Errorf("404 URL was requested %d times, want 1", n)
	}
	assertVSIX(t, filepath.Join(root.Name(), "a.vsix"), "from-fallback")
}

// An error page served with status 200 must never be saved as a .vsix: it is
// retried, and the fallback URL is used when it keeps happening.
func TestDownloadRejectsErrorPageWithStatus200(t *testing.T) {
	var cdnHits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/cdn", func(w http.ResponseWriter, r *http.Request) {
		cdnHits.Add(1)
		fmt.Fprint(w, "<html><body>Access denied by proxy</body></html>")
	})
	mux.HandleFunc("/fallback", func(w http.ResponseWriter, r *http.Request) {
		w.Write(vsixBytes(t, "from-fallback"))
	})
	srv, c := tlsServer(t, mux)

	root := openRoot(t, t.TempDir())
	if _, err := download(context.Background(), c, []string{srv.URL + "/cdn", srv.URL + "/fallback"}, root, "a.vsix", nil, nil); err != nil {
		t.Fatalf("download: %v", err)
	}
	if n := cdnHits.Load(); n != maxAttempts {
		t.Errorf("corrupt URL was requested %d times, want %d", n, maxAttempts)
	}
	assertVSIX(t, filepath.Join(root.Name(), "a.vsix"), "from-fallback")

	// With no working fallback the download fails and nothing is left behind.
	root = openRoot(t, t.TempDir())
	_, err := download(context.Background(), c, []string{srv.URL + "/cdn"}, root, "b.vsix", nil, nil)
	if !errors.Is(err, errCorrupt) {
		t.Errorf("err = %v, want errCorrupt", err)
	}
	if entries, _ := os.ReadDir(root.Name()); len(entries) != 0 {
		t.Errorf("rejected download left %d file(s) behind", len(entries))
	}
}

func TestVerifyVSIX(t *testing.T) {
	dir := t.TempDir()
	root := openRoot(t, dir)
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	valid := vsixBytes(t, "ok")
	write("valid.part", valid)
	write("truncated.part", valid[:len(valid)/2])
	write("html.part", []byte("<html>blocked</html>"))
	write("empty.part", nil)

	if err := verifyVSIX(root, "valid.part"); err != nil {
		t.Errorf("valid package rejected: %v", err)
	}
	for _, name := range []string{"truncated.part", "html.part", "empty.part"} {
		if err := verifyVSIX(root, name); !errors.Is(err, errCorrupt) {
			t.Errorf("%s: err = %v, want errCorrupt", name, err)
		}
	}
}

func TestTransient(t *testing.T) {
	ctx := context.Background()
	status := func(code int) error { return &statusError{op: "download", code: code, status: http.StatusText(code)} }
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"503", status(503), true},
		{"429", status(429), true},
		{"408", status(408), true},
		{"404", status(404), false},
		{"403", status(403), false},
		{"corrupt body", fmt.Errorf("%w (not a zip)", errCorrupt), true},
		{"truncated body", io.ErrUnexpectedEOF, true},
		{"connection reset", &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}, true},
		{"refusal", refusal("refusing redirect"), false},
		{"unknown host", &net.DNSError{Err: "no such host", IsNotFound: true}, false},
		{"flaky DNS", &net.DNSError{Err: "server misbehaving", IsTemporary: true}, true},
		{"bad certificate", &tls.CertificateVerificationError{Err: errors.New("unknown authority")}, false},
		{"not found on marketplace", errors.New("not found on the marketplace"), false},
	}
	for _, tt := range tests {
		if got := transient(ctx, tt.err); got != tt.want {
			t.Errorf("transient(%s) = %v, want %v", tt.name, got, tt.want)
		}
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if transient(cancelled, status(503)) {
		t.Error("nothing is worth retrying after cancellation")
	}
}

func TestRetryAfter(t *testing.T) {
	h := http.Header{}
	if d := retryAfter(h); d != 0 {
		t.Errorf("no header: %v, want 0", d)
	}
	h.Set("Retry-After", "7")
	if d := retryAfter(h); d != 7*time.Second {
		t.Errorf("seconds form: %v, want 7s", d)
	}
	h.Set("Retry-After", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
	if d := retryAfter(h); d < 59*time.Minute || d > time.Hour {
		t.Errorf("date form: %v, want about 1h", d)
	}
}

func TestQueryRetriesTransientStatus(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		fmt.Fprint(w, `{"results":[{"extensions":[{"publisher":{"publisherName":"Pub"},"extensionName":"ext","versions":[{"version":"1.0.0"}]}]}]}`)
	}))
	t.Cleanup(srv.Close)
	useFake(t, srv)
	queryURL = srv.URL

	retries := 0
	ext, err := queryExtension(context.Background(), newHTTPClient(time.Minute), "pub.ext", func(int, error) { retries++ })
	if err != nil {
		t.Fatalf("queryExtension: %v", err)
	}
	if ext.ExtensionName != "ext" || hits.Load() != 2 || retries != 1 {
		t.Errorf("ext=%q hits=%d retries=%d, want ext, 2, 1", ext.ExtensionName, hits.Load(), retries)
	}
}
