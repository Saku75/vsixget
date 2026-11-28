package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRemovedList is what the fake serves as the removed-extensions list:
// Test-Pub.migrated was removed as malware, gone.owner was withdrawn by its
// owner (and is not on the fake marketplace), and Unmanaged.Evil is a removed
// extension that no test config lists.
const fakeRemovedList = `| Extension Identifier | Removal Date | Type |
|---|---|---|
| Test-Pub.migrated | 11/25/2026 | Malware |
| gone.owner | 5/11/2026 | Owner Request |
| Unmanaged.Evil | 11/24/2026 | Impersonation |
`

// removedListHits counts requests for the fake's removed-extensions list.
var removedListHits atomic.Int32

// fakeMarketplace serves an extensionquery endpoint and VSIX assets shaped
// like the real gallery API, over TLS since vsixget refuses plain-http asset
// URLs. Four extensions are published:
//   - Test-Pub.test-ext: universal 2.1.0 pre-release, universal 2.0.0 stable,
//     and a linux-x64 2.0.0 stable whose CDN asset is broken so the fallback
//     URL must be used.
//   - Test-Pub.migrated: went platform-specific — linux-x64/win32-x64 3.0.0
//     stables plus an obsolete universal 1.4.1 stable that must NOT be picked.
//   - Test-Pub.no-urls: a stable version entry carrying no asset URLs.
//   - Test-Pub.engine: 3.0.0 needing VS Code ^1.100.0, and 2.5.0 needing
//     ^1.90.0 that depends on Test-Pub.test-ext, vscode.git, and Other.missing.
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
		case strings.EqualFold(id, "test-pub.engine"):
			fmt.Fprintf(w, `{
				"results": [{
					"extensions": [{
						"publisher": {"publisherName": "Test-Pub"},
						"extensionName": "engine",
						"versions": [
							{
								"version": "3.0.0",
								"properties": [{"key": "Microsoft.VisualStudio.Code.Engine", "value": "^1.100.0"}],
								"assetUri": "%[1]s/cdn/engine/3.0.0"
							},
							{
								"version": "2.5.0",
								"properties": [
									{"key": "Microsoft.VisualStudio.Code.Engine", "value": "^1.90.0"},
									{"key": "Microsoft.VisualStudio.Code.ExtensionDependencies", "value": "Test-Pub.test-ext,vscode.git,Other.missing"},
									{"key": "Microsoft.VisualStudio.Code.ExtensionPack", "value": ""}
								],
								"assetUri": "%[1]s/cdn/engine/2.5.0"
							}
						]
					}]
				}]
			}`, srv.URL)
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

	mux.HandleFunc("/removed.md", func(w http.ResponseWriter, r *http.Request) {
		removedListHits.Add(1)
		fmt.Fprint(w, fakeRemovedList)
	})

	serve := func(path, marker string) {
		mux.HandleFunc(path+"/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
			w.Write(vsixBytes(t, marker))
		})
	}
	serve("/cdn/uni/2.0.0", "universal")
	serve("/cdn/uni/2.1.0", "prerelease")
	serve("/cdn/migrated-linux/3.0.0", "migrated-linux")
	serve("/cdn/migrated-win32/3.0.0", "migrated-win32")
	serve("/cdn/engine/3.0.0", "engine-3.0")
	serve("/cdn/engine/2.5.0", "engine-2.5")
	mux.HandleFunc("/fallback/2.0.0/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("targetPlatform"); got != "linux-x64" {
			t.Errorf("fallback download targetPlatform = %q, want linux-x64", got)
		}
		w.Write(vsixBytes(t, "linux-fallback"))
	})
	mux.HandleFunc("/cdn/migrated-old-universal/1.4.1/"+vsixAssetType, func(w http.ResponseWriter, r *http.Request) {
		t.Error("obsolete universal build of a migrated extension was downloaded")
		w.Write(vsixBytes(t, "obsolete-universal"))
	})

	srv = httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// runTask runs one extension through processTask against the fake
// marketplace, in plain-output mode, and returns the finished task.
func runTask(t *testing.T, srv *httptest.Server, spec extensionSpec, platforms []string, outDir string) *task {
	t.Helper()
	return runTaskFor(t, srv, spec, platforms, outDir, nil)
}

// runTaskFor is runTask resolving versions for a given VS Code release.
func runTaskFor(t *testing.T, srv *httptest.Server, spec extensionSpec, platforms []string, outDir string, engine *engineVersion) *task {
	t.Helper()
	useFake(t, srv)
	if spec.Version == "" {
		spec.Version = versionLatest
	}
	tk := newTask(spec.ID)
	root := openRoot(t, outDir)
	env := &runEnv{
		query:     newHTTPClient(time.Minute),
		dl:        newHTTPClient(time.Minute),
		root:      root,
		ui:        newUI([]*task{tk}, true, false),
		platforms: platforms,
		engine:    engine,
		existing:  listVSIX(root),
	}
	env.processTask(context.Background(), spec, tk)
	return tk
}

// testConfig lists the given extensions at their latest version. It does not
// consult the removed-extensions list; tests of that check opt in.
func testConfig(ids ...string) *config {
	cfg := &config{Platforms: defaultPlatforms, Removed: removedIgnore}
	for _, id := range ids {
		cfg.Extensions = append(cfg.Extensions, extensionSpec{ID: id, Version: versionLatest})
	}
	return cfg
}

func TestProcessEndToEnd(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.TEST-ext"}, defaultPlatforms, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	if tk.fresh != 2 || tk.upToDate != 0 || tk.version != "2.0.0" || tk.prev != "" {
		t.Errorf("task = fresh %d, upToDate %d, version %q, prev %q; want 2, 0, 2.0.0, none", tk.fresh, tk.upToDate, tk.version, tk.prev)
	}
	// Universal build downloaded from the CDN URL, named with the publisher's
	// canonical casing; linux-x64 via the fallback URL after the CDN 404.
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0.vsix"), "universal")
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0@linux-x64.vsix"), "linux-fallback")
	if entries, _ := os.ReadDir(outDir); len(entries) != 2 {
		t.Errorf("output dir has %d entries, want 2 (no .part leftovers)", len(entries))
	}

	// A second run finds everything already present.
	tk = runTask(t, srv, extensionSpec{ID: "test-pub.test-ext"}, defaultPlatforms, outDir)
	if !tk.ok || tk.fresh != 0 || tk.upToDate != 2 {
		t.Errorf("second run = ok %v, fresh %d, upToDate %d; want ok, 0, 2", tk.ok, tk.fresh, tk.upToDate)
	}
}

func TestProcessReportsUpgrade(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()
	writeFiles(t, outDir, "Test-Pub.test-ext-1.9.0.vsix", "Test-Pub.test-ext-1.10.0@linux-x64.vsix")

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.test-ext"}, defaultPlatforms, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	if tk.prev != "1.10.0" || tk.version != "2.0.0" {
		t.Errorf("upgrade = %q → %q, want 1.10.0 → 2.0.0", tk.prev, tk.version)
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
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.1.0.vsix"), "prerelease")
}

func TestProcessExactVersion(t *testing.T) {
	srv := fakeMarketplace(t)
	outDir := t.TempDir()

	tk := runTask(t, srv, extensionSpec{ID: "test-pub.test-ext", Version: "2.0.0"}, []string{"linux-x64"}, outDir)
	if !tk.ok {
		t.Fatalf("task failed: %v", tk.err)
	}
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0@linux-x64.vsix"), "linux-fallback")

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
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.migrated-3.0.0@linux-x64.vsix"), "migrated-linux")
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.migrated-3.0.0@win32-x64.vsix"), "migrated-win32")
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

func TestProcessEnginePinning(t *testing.T) {
	srv := fakeMarketplace(t)
	spec := extensionSpec{ID: "test-pub.engine"}
	platforms := []string{universal}

	// Without an engine the newest version wins.
	tk := runTask(t, srv, spec, platforms, t.TempDir())
	if !tk.ok || tk.version != "3.0.0" || tk.heldBack != "" {
		t.Errorf("no engine: ok %v, version %q, held back %q; want 3.0.0, nothing held back (%v)", tk.ok, tk.version, tk.heldBack, tk.err)
	}

	// For VS Code 1.95.2 the newest installable version is 2.5.0.
	engine := engineVersion{1, 95, 2}
	outDir := t.TempDir()
	tk = runTaskFor(t, srv, spec, platforms, outDir, &engine)
	if !tk.ok || tk.version != "2.5.0" || tk.heldBack != "3.0.0" {
		t.Fatalf("engine 1.95.2: ok %v, version %q, held back %q; want 2.5.0 held back from 3.0.0 (%v)", tk.ok, tk.version, tk.heldBack, tk.err)
	}
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.engine-2.5.0.vsix"), "engine-2.5")
	if want := []string{"Test-Pub.test-ext", "vscode.git", "Other.missing"}; !slices.Equal(tk.requires, want) {
		t.Errorf("requires = %v, want %v", tk.requires, want)
	}

	// An exact pin the engine cannot install is refused, not mirrored.
	pinned := extensionSpec{ID: "test-pub.engine", Version: "3.0.0"}
	outDir = t.TempDir()
	tk = runTaskFor(t, srv, pinned, platforms, outDir, &engine)
	if tk.ok || tk.err == nil || !strings.Contains(tk.err.Error(), "requires VS Code ^1.100.0") {
		t.Errorf("uninstallable pin: err = %v, want an engine error", tk.err)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 0 {
		t.Errorf("uninstallable pin still wrote %d file(s)", len(entries))
	}
}

func TestRunDependencyModes(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	ctx := context.Background()
	engine := engineVersion{1, 95, 2}
	opts := func() options { return options{outDir: t.TempDir(), jobs: 1, plain: true, prune: true} }

	// 2.5.0 depends on two extensions that are not listed (vscode.git is
	// built in and does not count).
	cfg := testConfig("test-pub.engine")
	cfg.Engine = &engine
	for mode, want := range map[string]int{
		"":                 exitOK, // unset behaves like warn
		dependenciesWarn:   exitOK,
		dependenciesIgnore: exitOK,
		dependenciesError:  exitFailed,
	} {
		cfg.Dependencies = mode
		if code := run(ctx, cfg, opts()); code != want {
			t.Errorf("dependencies %q with unlisted dependencies: exit %d, want %d", mode, code, want)
		}
	}

	// 3.0.0 has no dependencies, so even "error" passes.
	cfg = testConfig("test-pub.engine")
	cfg.Dependencies = dependenciesError
	if code := run(ctx, cfg, opts()); code != exitOK {
		t.Errorf("dependencies error without dependencies: exit %d, want %d", code, exitOK)
	}
}

// TestRunBlocksRemovedExtension is the removal check end to end: an extension
// removed for cause is not fetched, its mirrored files are purged, and the run
// fails — while everything else in the mirror is left exactly as it should be.
func TestRunBlocksRemovedExtension(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	ctx := context.Background()
	outDir := t.TempDir()
	writeFiles(t, outDir,
		"Test-Pub.migrated-2.0.0@linux-x64.vsix", // mirrored before the removal
		"test-pub.migrated-2.0.0@win32-x64.vsix",
		"gone.owner-1.0.0.vsix",     // withdrawn by its owner: harmless, must survive
		"Unmanaged.Evil-1.0.0.vsix", // removed for cause, but not this config's to delete
	)
	cfg := testConfig("test-pub.test-ext", "test-pub.migrated", "gone.owner")
	cfg.Removed = removedBlock
	opts := options{outDir: outDir, jobs: 2, plain: true, prune: true}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(outDir, name))
		return err == nil
	}

	// A check reports the purge without performing it.
	check := opts
	check.check = true
	if code := run(ctx, cfg, check); code != exitFailed {
		t.Errorf("check with a removed extension: exit %d, want %d", code, exitFailed)
	}
	if !exists("Test-Pub.migrated-2.0.0@linux-x64.vsix") {
		t.Fatal("check purged a file")
	}

	if code := run(ctx, cfg, opts); code != exitFailed {
		t.Errorf("run with a removed extension: exit %d, want %d", code, exitFailed)
	}
	for _, gone := range []string{
		"Test-Pub.migrated-2.0.0@linux-x64.vsix",
		"test-pub.migrated-2.0.0@win32-x64.vsix",
		"Test-Pub.migrated-3.0.0@linux-x64.vsix", // must not have been fetched either
		"Test-Pub.migrated-3.0.0@win32-x64.vsix",
	} {
		if exists(gone) {
			t.Errorf("%s is in the mirror although the extension was removed for cause", gone)
		}
	}
	for _, kept := range []string{"gone.owner-1.0.0.vsix", "Unmanaged.Evil-1.0.0.vsix"} {
		if !exists(kept) {
			t.Errorf("%s was deleted; only files of blocked, listed extensions may be purged", kept)
		}
	}
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0.vsix"), "universal")
}

func TestRunRemovedModes(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	ctx := context.Background()
	mirrored := func(outDir string) bool {
		_, err := os.Stat(filepath.Join(outDir, "Test-Pub.migrated-3.0.0@linux-x64.vsix"))
		return err == nil
	}
	fetch := func(cfg *config) (int, string) {
		outDir := t.TempDir()
		return run(ctx, cfg, options{outDir: outDir, jobs: 1, plain: true, prune: true}), outDir
	}

	// "warn" reports the removal but still mirrors.
	cfg := testConfig("test-pub.migrated")
	cfg.Removed = removedWarn
	if code, outDir := fetch(cfg); code != exitOK || !mirrored(outDir) {
		t.Errorf("warn: exit %d, mirrored %v; want %d, true", code, mirrored(outDir), exitOK)
	}

	// An explicitly allowed extension is mirrored even while blocking.
	cfg = testConfig("test-pub.migrated")
	cfg.Removed = removedBlock
	cfg.Extensions[0].AllowRemoved = true
	if code, outDir := fetch(cfg); code != exitOK || !mirrored(outDir) {
		t.Errorf("allowRemoved: exit %d, mirrored %v; want %d, true", code, mirrored(outDir), exitOK)
	}

	// "ignore" does not even fetch the list.
	removedListHits.Store(0)
	cfg = testConfig("test-pub.migrated")
	cfg.Removed = removedIgnore
	if code, outDir := fetch(cfg); code != exitOK || !mirrored(outDir) || removedListHits.Load() != 0 {
		t.Errorf("ignore: exit %d, mirrored %v, list requests %d; want %d, true, 0", code, mirrored(outDir), removedListHits.Load(), exitOK)
	}
}

// When the list cannot be fetched, mirroring still proceeds — but a blocking
// config must not report success for a check that did not happen.
func TestRunRemovedListUnavailable(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	removedListURL = srv.URL + "/no-such-list.md"
	ctx := context.Background()

	for mode, want := range map[string]int{removedBlock: exitFailed, removedWarn: exitOK} {
		outDir := t.TempDir()
		cfg := testConfig("test-pub.test-ext")
		cfg.Removed = mode
		if code := run(ctx, cfg, options{outDir: outDir, jobs: 1, plain: true, prune: true}); code != want {
			t.Errorf("removed %q with the list unavailable: exit %d, want %d", mode, code, want)
		}
		assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0.vsix"), "universal")
	}
}

// An extension withdrawn by its owner is not blocked, but when it is gone from
// the marketplace the failure says why.
func TestProcessNotFoundNamesItsRemoval(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	ctx := context.Background()
	list, err := fetchRemovedList(ctx, newHTTPClient(time.Minute))
	if err != nil {
		t.Fatalf("fetchRemovedList: %v", err)
	}

	tk := newTask("gone.owner")
	env := &runEnv{
		query:     newHTTPClient(time.Minute),
		dl:        newHTTPClient(time.Minute),
		root:      openRoot(t, t.TempDir()),
		ui:        newUI([]*task{tk}, true, false),
		platforms: defaultPlatforms,
		removed:   list,
		block:     true,
	}
	env.processTask(ctx, extensionSpec{ID: "gone.owner", Version: versionLatest}, tk)
	if tk.ok || tk.blocked || tk.err == nil {
		t.Fatalf("task: ok %v, blocked %v, err %v; want a plain failure", tk.ok, tk.blocked, tk.err)
	}
	for _, part := range []string{"not found", "5/11/2026", "Owner Request"} {
		if !strings.Contains(tk.err.Error(), part) {
			t.Errorf("err = %q, want it to mention %q", tk.err, part)
		}
	}
}

// TestRunCheckMode walks a mirror through its life: a check never writes and
// signals an out-of-date directory with its own exit code; a real run brings
// the directory in line, including pruning.
func TestRunCheckMode(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	ctx := context.Background()
	outDir := filepath.Join(t.TempDir(), "mirror") // does not exist yet
	cfg := testConfig("test-pub.test-ext", "test-pub.migrated")
	opts := options{outDir: outDir, jobs: 2, plain: true, prune: true}
	check := opts
	check.check = true

	if code := run(ctx, cfg, check); code != exitOutdated {
		t.Errorf("check of an empty mirror: exit %d, want %d", code, exitOutdated)
	}
	if _, err := os.Stat(outDir); err == nil {
		t.Fatal("check created the output directory")
	}

	if code := run(ctx, cfg, opts); code != exitOK {
		t.Fatalf("fetch: exit %d, want %d", code, exitOK)
	}
	if entries, _ := os.ReadDir(outDir); len(entries) != 4 {
		t.Errorf("mirror has %d files after fetching, want 4", len(entries))
	}
	if code := run(ctx, cfg, check); code != exitOK {
		t.Errorf("check of an up-to-date mirror: exit %d, want %d", code, exitOK)
	}

	// An outdated file of a listed extension makes the mirror out of date;
	// the check reports it without deleting, the next run prunes it.
	writeFiles(t, outDir, "Test-Pub.test-ext-1.0.0.vsix")
	if code := run(ctx, cfg, check); code != exitOutdated {
		t.Errorf("check with a stale file: exit %d, want %d", code, exitOutdated)
	}
	if _, err := os.Stat(filepath.Join(outDir, "Test-Pub.test-ext-1.0.0.vsix")); err != nil {
		t.Error("check pruned a file")
	}
	if code := run(ctx, cfg, opts); code != exitOK {
		t.Errorf("fetch with a stale file: exit %d, want %d", code, exitOK)
	}
	if _, err := os.Stat(filepath.Join(outDir, "Test-Pub.test-ext-1.0.0.vsix")); err == nil {
		t.Error("stale file survived a pruning run")
	}

	// With pruning disabled the stale file is neither removed nor counted.
	writeFiles(t, outDir, "Test-Pub.test-ext-1.0.0.vsix")
	noPrune := check
	noPrune.prune = false
	if code := run(ctx, cfg, noPrune); code != exitOK {
		t.Errorf("check with pruning disabled: exit %d, want %d", code, exitOK)
	}
}

func TestRunReportsFailure(t *testing.T) {
	srv := fakeMarketplace(t)
	useFake(t, srv)
	outDir := t.TempDir()
	cfg := testConfig("test-pub.test-ext", "no-such.extension")

	for _, check := range []bool{false, true} {
		code := run(context.Background(), cfg, options{outDir: outDir, jobs: 2, plain: true, prune: true, check: check})
		if code != exitFailed {
			t.Errorf("run with a missing extension (check=%v): exit %d, want %d", check, code, exitFailed)
		}
	}
	// The healthy extension was still fetched.
	assertVSIX(t, filepath.Join(outDir, "Test-Pub.test-ext-2.0.0.vsix"), "universal")
}
