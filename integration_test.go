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
)

// fakeMarketplace serves an extensionquery endpoint and VSIX assets shaped
// like the real gallery API. The extension "Test-Pub.test-ext" publishes a
// universal 2.1.0 pre-release, a universal 2.0.0 stable, and a linux-x64
// 2.0.0 stable whose CDN asset is broken so the fallback URL must be used.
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
		if !strings.EqualFold(id, "test-pub.test-ext") {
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

	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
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
