package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMarketplace serves an extensionquery endpoint and VSIX assets shaped
// like the real gallery API, over TLS since vsixget refuses plain-http asset
// URLs. Three extensions are published:
//   - Test-Pub.test-ext: universal 2.1.0 pre-release, universal 2.0.0 stable,
//     and a linux-x64 2.0.0 stable whose CDN asset is broken so the fallback
//     URL must be used.
//   - Test-Pub.migrated: went platform-specific — linux-x64/win32-x64 3.0.0
//     stables plus an obsolete universal 1.4.1 stable that must NOT be picked.
//   - Test-Pub.no-urls: a stable version entry carrying no asset URLs.
func fakeMarketplace(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server

	mux.HandleFunc("/_apis/public/gallery/extensionquery", func(w http.ResponseWriter, r *http.Request) {
		var q queryRequest
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Errorf("query request did not decode: %v", err)
		}
		if want := flagIncludeVersions | flagIncludeVersionProperties | flagIncludeAssetURI; q.Flags != want {
			t.Errorf("query flags = %#x, want %#x", q.Flags, want)
		}
		var id string
		for _, c := range q.Filters[0].Criteria {
			if c.FilterType == filterExtensionName {
				id = c.Value
			}
		}
		switch {
		case strings.EqualFold(id, "test-pub.migrated"):
			fmt.Fprintf(w, `{
				"results": [{
					"extensions": [{
						"publisher": {"publisherName": "Test-Pub"},
						"extensionName": "migrated",
						"versions": [
							{
								"version": "3.0.0",
								"targetPlatform": "linux-x64",
								"properties": [],
								"assetUri": "%[1]s/cdn/migrated-linux/3.0.0",
								"fallbackAssetUri": "%[1]s/fallback/migrated/3.0.0"
							},
							{
								"version": "3.0.0",
								"targetPlatform": "win32-x64",
								"properties": [],
								"assetUri": "%[1]s/cdn/migrated-win32/3.0.0",
								"fallbackAssetUri": "%[1]s/fallback/migrated/3.0.0"
							},
							{
								"version": "1.4.1",
								"properties": [],
								"assetUri": "%[1]s/cdn/migrated-old-universal/1.4.1",
								"fallbackAssetUri": "%[1]s/fallback/migrated/1.4.1"
							}
						]
					}]
				}]
			}`, srv.URL)
			return
		case strings.EqualFold(id, "test-pub.no-urls"):
			fmt.Fprint(w, `{
				"results": [{
					"extensions": [{
						"publisher": {"publisherName": "Test-Pub"},
						"extensionName": "no-urls",
						"versions": [{"version": "1.0.0", "properties": []}]
					}]
				}]
			}`)
			return
		case !strings.EqualFold(id, "test-pub.test-ext"):
			fmt.Fprint(w, `{"results":[{"extensions":[]}]}`)
			return
		}
		fmt.Fprintf(w, `{
			"results": [{
				"extensions": [{
					"publisher": {"publisherName": "Test-Pub", "displayName": "Test Publisher"},
					"extensionName": "test-ext",
					"versions": [
						{
							"version": "2.1.0",
							"flags": "validated",
							"lastUpdated": "2026-08-02T00:00:00Z",
							"properties": [{"key": "Microsoft.VisualStudio.Code.PreRelease", "value": "true"}],
							"assetUri": "%[1]s/cdn/uni/2.1.0",
							"fallbackAssetUri": "%[1]s/fallback/2.1.0"
						},
						{
							"version": "2.0.0",
							"flags": "validated",
							"lastUpdated": "2026-08-01T00:00:00Z",
							"properties": [{"key": "Microsoft.VisualStudio.Code.Engine", "value": "^1.75.0"}],
							"assetUri": "%[1]s/cdn/uni/2.0.0",
							"fallbackAssetUri": "%[1]s/fallback/2.0.0"
						},
						{
							"version": "2.0.0",
							"targetPlatform": "linux-x64",
							"flags": "validated",
							"lastUpdated": "2026-08-01T00:00:00Z",
							"properties": [],
							"assetUri": "%[1]s/cdn/broken/2.0.0",
							"fallbackAssetUri": "%[1]s/fallback/2.0.0"
						}
					]
				}]
			}]
		}`, srv.URL)
	})

	mux.HandleFunc("/cdn/uni/2.0.0/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "universal-bytes")
	})
	mux.HandleFunc("/cdn/uni/2.1.0/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "prerelease-bytes")
	})
	mux.HandleFunc("/fallback/2.0.0/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("targetPlatform"); got != "linux-x64" {
			t.Errorf("fallback download targetPlatform = %q, want linux-x64", got)
		}
		fmt.Fprint(w, "linux-fallback-bytes")
	})
	mux.HandleFunc("/cdn/migrated-linux/3.0.0/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "migrated-linux-bytes")
	})
	mux.HandleFunc("/cdn/migrated-win32/3.0.0/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "migrated-win32-bytes")
	})
	mux.HandleFunc("/cdn/migrated-old-universal/1.4.1/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		t.Error("obsolete universal build of a migrated extension was downloaded")
		fmt.Fprint(w, "obsolete-universal-bytes")
	})

	srv = httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// runTask runs processTask against the fake marketplace in plain-output mode
// and returns the finished task for inspection.
func runTask(t *testing.T, srv *httptest.Server, spec extensionSpec, platforms []string, outDir string) *task {
	t.Helper()
	oldURL := queryURL
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	t.Cleanup(func() { queryURL = oldURL })

	if spec.Version == "" {
		spec.Version = versionLatest
	}
	tk := newTask(spec.ID)
	u := newUI([]*task{tk}, true)
	processTask(context.Background(), srv.Client(), srv.Client(), spec, platforms, openRoot(t, outDir), tk, u)
	return tk
}

func TestProcessEndToEnd(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.TEST-ext"}, defaultPlatforms, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	if tk.fresh != 2 || tk.upToDate != 0 || tk.version != "2.0.0" {
		t.Errorf("task = fresh %d, upToDate %d, version %q; want 2, 0, 2.0.0", tk.fresh, tk.upToDate, tk.version)
	}
	// Universal build downloaded from the CDN URL, named with the publisher's
	// canonical casing; linux-x64 via the fallback URL after the CDN 404.
	assertFile(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0.vsix"), "universal-bytes")
	assertFile(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0@linux-x64.vsix"), "linux-fallback-bytes")
	if entries, _ := os.ReadDir(outDir); len(entries) != 2 {
		t.Errorf("output dir has %d entries, want 2 (no .part leftovers)", len(entries))
	}

	// A second run finds everything already present.
	tk = runTask(t, srv, extensionSpec{ID: "test-pub.test-ext"}, defaultPlatforms, outDir)
	if !tk.ok || tk.fresh != 0 || tk.upToDate != 2 {
		t.Errorf("second run = ok %v, fresh %d, upToDate %d; want ok, 0, 2", tk.ok, tk.fresh, tk.upToDate)
	}
}

func TestProcessPrerelease(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.test-ext", Version: versionPrerelease}, []string{universal}, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	if tk.version != "2.1.0" {
		t.Errorf("version = %q, want the 2.1.0 pre-release", tk.version)
	}
	assertFile(t, filepath.Join(outDir, "Test-Pub.test-ext-2.1.0.vsix"), "prerelease-bytes")
}

func TestProcessExactVersion(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.test-ext", Version: "2.0.0"}, []string{"linux-x64"}, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	assertFile(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0@linux-x64.vsix"), "linux-fallback-bytes")

	tk = runTask(t, srv, extensionSpec{ID: "test-pub.test-ext", Version: "9.9.9"}, defaultPlatforms, t.TempDir())
	if tk.ok || tk.err == nil || !strings.Contains(tk.err.Error(), "not published") {
		t.Errorf("pinning an unpublished version: err = %v, want not-published error", tk.err)
	}
}

// TestProcessMigratedExtension covers extensions that switched from universal
// to platform-specific publishing: the obsolete universal stable must be
// treated as no longer published, not downloaded as if current.
func TestProcessMigratedExtension(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.migrated"}, defaultPlatforms, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	if tk.fresh != 2 {
		t.Errorf("fresh = %d, want 2", tk.fresh)
	}
	assertFile(t, filepath.Join(outDir, "Test-Pub.migrated-3.0.0@linux-x64.vsix"), "migrated-linux-bytes")
	assertFile(t, filepath.Join(outDir, "Test-Pub.migrated-3.0.0@win32-x64.vsix"), "migrated-win32-bytes")
	if _, err := os.Stat(filepath.Join(outDir, "Test-Pub.migrated-1.4.1.vsix")); err == nil {
		t.Error("obsolete universal .vsix was written")
	}
}

// TestProcessLatestNotOnRequestedPlatforms covers the no-match path: when the
// resolved version exists for none of the requested platforms, the task must
// fail with a clear error instead of downloading an obsolete build.
func TestProcessLatestNotOnRequestedPlatforms(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.migrated"}, []string{universal}, outDir)
	if tk.ok || tk.err == nil || !strings.Contains(tk.err.Error(), "not published for any of") {
		t.Errorf("err = %v, want not-published error", tk.err)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Errorf("output dir has %d entries, want 0", len(entries))
	}
}

func TestProcessNoDownloadURLs(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.no-urls"}, defaultPlatforms, outDir)
	if tk.ok || tk.err == nil || !strings.Contains(tk.err.Error(), "no download URLs") {
		t.Errorf("err = %v, want no-download-URLs error", tk.err)
	}
}

func TestProcessNotFound(t *testing.T) {
	srv := fakeMarketplace(t)
	tk := runTask(t, srv, extensionSpec{ID: "no-such.extension"}, defaultPlatforms, t.TempDir())
	if tk.ok || tk.err == nil || !strings.Contains(tk.err.Error(), "not found") {
		t.Errorf("err = %v, want not-found error", tk.err)
	}
}

func assertFile(t *testing.T, path, content string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("expected file missing: %v", err)
		return
	}
	if string(b) != content {
		t.Errorf("%s content = %q, want %q", filepath.Base(path), b, content)
	}
}
