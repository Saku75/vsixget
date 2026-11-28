package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	retryBaseDelay = time.Millisecond // keep retry tests fast
	os.Exit(m.Run())
}

// vsixBytes builds a minimal, structurally valid VSIX. The marker makes
// packages distinguishable by content.
func vsixBytes(t testing.TB, marker string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range [][2]string{
		{"extension.vsixmanifest", "<PackageManifest/>"},
		{"extension/marker.txt", marker},
	} {
		w, err := zw.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entry[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// vsixMarker extracts the marker from a file produced by vsixBytes.
func vsixMarker(t testing.TB, path string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("%s is not a readable VSIX: %v", filepath.Base(path), err)
	}
	defer zr.Close()
	b, err := fs.ReadFile(zr, "extension/marker.txt")
	if err != nil {
		t.Fatalf("%s has no marker: %v", filepath.Base(path), err)
	}
	return string(b)
}

// assertVSIX checks that path holds the test package with the given marker.
func assertVSIX(t *testing.T, path, marker string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("expected file missing: %v", err)
		return
	}
	if got := vsixMarker(t, path); got != marker {
		t.Errorf("%s holds package %q, want %q", filepath.Base(path), got, marker)
	}
}

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

// useFake points the marketplace query URL, the removed-extensions list URL,
// and all HTTP clients at a test server for the duration of the test.
func useFake(t *testing.T, srv *httptest.Server) {
	t.Helper()
	oldURL, oldList, oldTransport := queryURL, removedListURL, httpTransport
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	removedListURL = srv.URL + "/removed.md"
	httpTransport = srv.Client().Transport
	t.Cleanup(func() { queryURL, removedListURL, httpTransport = oldURL, oldList, oldTransport })
}

func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
