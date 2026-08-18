package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// TestProcessMigratedExtension covers extensions that switched from universal
// to platform-specific publishing: the obsolete universal stable must be
// treated as no longer published, not downloaded as if current.
func TestProcessMigratedExtension(t *testing.T) {
	srv := fakeMarketplace(t)
	oldURL := queryURL
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	t.Cleanup(func() { queryURL = oldURL })

	outDir := t.TempDir()
	var st stats
	if err := process(srv.Client(), srv.Client(), "test-pub.migrated", defaultPlatforms, outDir, &st); err != nil {
		t.Fatalf("process: %v", err)
	}
	if st.downloaded != 2 {
		t.Errorf("stats = %+v, want 2 downloaded", st)
	}
	assertFile(t, filepath.Join(outDir, "Test-Pub.migrated-3.0.0@linux-x64.vsix"), "migrated-linux-bytes")
	assertFile(t, filepath.Join(outDir, "Test-Pub.migrated-3.0.0@win32-x64.vsix"), "migrated-win32-bytes")
	if _, err := os.Stat(filepath.Join(outDir, "Test-Pub.migrated-1.4.1.vsix")); err == nil {
		t.Error("obsolete universal .vsix was written")
	}
}

// TestProcessNoDownloadURLs covers a version entry without asset URLs: the
// run must fail loudly instead of reporting a phantom success.
func TestProcessNoDownloadURLs(t *testing.T) {
	srv := fakeMarketplace(t)
	oldURL := queryURL
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	t.Cleanup(func() { queryURL = oldURL })

	outDir := t.TempDir()
	var st stats
	err := process(srv.Client(), srv.Client(), "test-pub.no-urls", defaultPlatforms, outDir, &st)
	if err == nil || !strings.Contains(err.Error(), "no download URLs") {
		t.Errorf("process: err = %v, want no-download-URLs error", err)
	}
	if st.downloaded != 0 {
		t.Errorf("stats = %+v, want 0 downloaded", st)
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 0 {
		t.Errorf("output dir has %d entries, want 0", len(entries))
	}
}

func TestProcessEndToEnd(t *testing.T) {
	srv := fakeMarketplace(t)
	oldURL := queryURL
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	t.Cleanup(func() { queryURL = oldURL })

	outDir := t.TempDir()
	var st stats
	err := process(srv.Client(), srv.Client(), "test-pub.TEST-ext", defaultPlatforms, outDir, &st)
	if err != nil {
		t.Fatalf("process: %v", err)
	}
	if st.downloaded != 2 || st.present != 0 {
		t.Errorf("stats = %+v, want 2 downloaded, 0 present", st)
	}

	// Universal build downloaded from the CDN URL, named with the
	// publisher's canonical casing.
	assertFile(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0.vsix"), "universal-bytes")
	// linux-x64 build downloaded via the fallback URL after the CDN 404.
	assertFile(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0@linux-x64.vsix"), "linux-fallback-bytes")

	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("output dir has %d entries, want 2 (no .part leftovers)", len(entries))
	}

	// A second run finds everything already present.
	st = stats{}
	if err := process(srv.Client(), srv.Client(), "test-pub.test-ext", defaultPlatforms, outDir, &st); err != nil {
		t.Fatalf("second process: %v", err)
	}
	if st.downloaded != 0 || st.present != 2 {
		t.Errorf("second run stats = %+v, want 0 downloaded, 2 present", st)
	}
}

func TestProcessNotFound(t *testing.T) {
	srv := fakeMarketplace(t)
	oldURL := queryURL
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	t.Cleanup(func() { queryURL = oldURL })

	var st stats
	err := process(srv.Client(), srv.Client(), "no-such.extension", defaultPlatforms, t.TempDir(), &st)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("process of unknown extension: err = %v, want not-found error", err)
	}
}

// TestProcessLatestNotOnRequestedPlatforms covers the matched==0 path: when
// the latest stable version exists for none of the requested platforms, the
// run must fail with a clear error instead of downloading an obsolete build.
func TestProcessLatestNotOnRequestedPlatforms(t *testing.T) {
	srv := fakeMarketplace(t)
	oldURL := queryURL
	queryURL = srv.URL + "/_apis/public/gallery/extensionquery"
	t.Cleanup(func() { queryURL = oldURL })

	outDir := t.TempDir()
	var st stats
	err := process(srv.Client(), srv.Client(), "test-pub.migrated", []string{universal}, outDir, &st)
	if err == nil || !strings.Contains(err.Error(), "not published for any of") {
		t.Errorf("process: err = %v, want not-published error", err)
	}
	if st.downloaded != 0 {
		t.Errorf("stats = %+v, want 0 downloaded", st)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Errorf("output dir has %d entries, want 0", len(entries))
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

	dest := filepath.Join(t.TempDir(), "x.part")
	if _, err := fetch(c, tls.URL+"/asset", dest); err == nil || !strings.Contains(err.Error(), "non-HTTPS") {
		t.Errorf("fetch via https->http redirect: err = %v, want non-HTTPS refusal", err)
	}
	if _, err := os.Stat(dest); err == nil {
		t.Error("downgraded redirect still wrote the destination file")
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
