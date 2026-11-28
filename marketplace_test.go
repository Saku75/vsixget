package main

import (
	"slices"
	"strings"
	"testing"
)

func testVersions() []extVersion {
	pre := []property{{Key: preReleaseKey, Value: "true"}}
	return []extVersion{
		{Version: "2.1.0", Properties: pre},                              // universal pre-release
		{Version: "2.1.0", TargetPlatform: "linux-x64", Properties: pre}, // platform pre-release
		{Version: "2.0.0"}, // universal stable
		{Version: "2.0.0", TargetPlatform: "linux-x64"}, // platform stable
		{Version: "1.9.0"}, // older stable
		{Version: "1.8.0", TargetPlatform: "win32-x64"}, // dropped platform: last build predates latest stable
	}
}

func TestAnchorVersion(t *testing.T) {
	versions := testVersions()
	tests := []struct {
		want   string
		anchor string
		ok     bool
	}{
		{versionLatest, "2.0.0", true},
		{"", "2.0.0", true},
		{versionPrerelease, "2.1.0", true},
		{"1.9.0", "1.9.0", true},
		{"9.9.9", "", false},
	}
	for _, tt := range tests {
		anchor, heldBack, err := anchorVersion(versions, tt.want, nil)
		if (err == nil) != tt.ok || anchor != tt.anchor || heldBack != "" {
			t.Errorf("anchorVersion(%q) = %q, held back %q, %v; want %q, ok=%v", tt.want, anchor, heldBack, err, tt.anchor, tt.ok)
		}
	}
}

func TestAnchorVersionAllPreRelease(t *testing.T) {
	versions := []extVersion{
		{Version: "0.2.0", Properties: []property{{Key: preReleaseKey, Value: "true"}}},
		{Version: "0.1.0", Properties: []property{{Key: preReleaseKey, Value: "true"}}},
	}
	if _, _, err := anchorVersion(versions, versionLatest, nil); err == nil {
		t.Error("latest picked a pre-release-only extension without error")
	}
	if anchor, _, err := anchorVersion(versions, versionPrerelease, nil); err != nil || anchor != "0.2.0" {
		t.Errorf("prerelease = %q, %v; want 0.2.0", anchor, err)
	}
}

func TestAnchorVersionWithEngine(t *testing.T) {
	engine := func(constraint string) []property {
		return []property{{Key: engineKey, Value: constraint}}
	}
	versions := []extVersion{
		{Version: "3.1.0", Properties: append(engine("^1.100.0"), property{Key: preReleaseKey, Value: "true"})},
		{Version: "3.0.0", Properties: engine("^1.100.0")},
		{Version: "2.5.0", Properties: engine("^1.90.0")},
		{Version: "2.0.0", Properties: engine("^1.60.0")},
		{Version: "1.0.0"}, // predates engine metadata: installable anywhere
	}
	tests := []struct {
		engine   engineVersion
		want     string
		anchor   string
		heldBack string
		errPart  string
	}{
		{engineVersion{1, 95, 2}, versionLatest, "2.5.0", "3.0.0", ""},
		{engineVersion{1, 95, 2}, versionPrerelease, "2.5.0", "3.1.0", ""},
		{engineVersion{1, 100, 0}, versionLatest, "3.0.0", "", ""},
		{engineVersion{1, 100, 0}, versionPrerelease, "3.1.0", "", ""},
		{engineVersion{1, 50, 0}, versionLatest, "1.0.0", "3.0.0", ""},
		{engineVersion{1, 95, 2}, "2.0.0", "2.0.0", "", ""},
		{engineVersion{1, 95, 2}, "3.0.0", "", "", "requires VS Code ^1.100.0"},
	}
	for _, tt := range tests {
		anchor, heldBack, err := anchorVersion(versions, tt.want, &tt.engine)
		if tt.errPart != "" {
			if err == nil || !strings.Contains(err.Error(), tt.errPart) {
				t.Errorf("anchorVersion(%q, engine %s): err = %v, want it to mention %q", tt.want, tt.engine, err, tt.errPart)
			}
			continue
		}
		if err != nil || anchor != tt.anchor || heldBack != tt.heldBack {
			t.Errorf("anchorVersion(%q, engine %s) = %q, held back %q, %v; want %q, held back %q",
				tt.want, tt.engine, anchor, heldBack, err, tt.anchor, tt.heldBack)
		}
	}

	// Nothing installable at all is an error naming the engine.
	old := engineVersion{1, 50, 0}
	if _, _, err := anchorVersion(versions[:4], versionLatest, &old); err == nil || !strings.Contains(err.Error(), "no version is installable on VS Code 1.50.0") {
		t.Errorf("err = %v, want a not-installable error", err)
	}
}

func TestPick(t *testing.T) {
	versions := testVersions()
	tests := []struct {
		platform, version string
		ok                bool
	}{
		{universal, "2.0.0", true},
		{"linux-x64", "2.0.0", true},
		// win32-x64's newest build predates the latest stable release, so the
		// platform counts as no longer published rather than yielding 1.8.0.
		{"win32-x64", "2.0.0", false},
		{"web", "2.0.0", false},
		// Pre-release entries are selectable once the anchor allows them.
		{"linux-x64", "2.1.0", true},
	}
	for _, tt := range tests {
		v, ok := pick(versions, tt.platform, tt.version)
		if ok != tt.ok || (ok && v.Version != tt.version) {
			t.Errorf("pick(%q, %q) = %q, %v; want ok=%v", tt.platform, tt.version, v.Version, ok, tt.ok)
		}
	}
}

func TestPlatformUniversalAliases(t *testing.T) {
	for _, v := range []extVersion{{}, {TargetPlatform: "universal"}} {
		if v.platform() != universal {
			t.Errorf("platform() of %+v = %q, want universal", v, v.platform())
		}
	}
}

func TestFileName(t *testing.T) {
	if got, want := fileName("golang.go", "0.48.0", universal), "golang.go-0.48.0.vsix"; got != want {
		t.Errorf("fileName universal = %q, want %q", got, want)
	}
	if got, want := fileName("ms-vscode.cpptools", "1.26.3", "linux-x64"), "ms-vscode.cpptools-1.26.3@linux-x64.vsix"; got != want {
		t.Errorf("fileName platform = %q, want %q", got, want)
	}
}

func TestDownloadURLs(t *testing.T) {
	v := extVersion{
		TargetPlatform:   "linux-x64",
		AssetURI:         "https://cdn.example/ext/1.0.0/123",
		FallbackAssetURI: "https://marketplace.example/ext/1.0.0/assetbyname",
	}
	got := downloadURLs(v)
	want := []string{
		"https://cdn.example/ext/1.0.0/123/" + vsixAssetType,
		"https://marketplace.example/ext/1.0.0/assetbyname/" + vsixAssetType + "?targetPlatform=linux-x64",
	}
	if !slices.Equal(got, want) {
		t.Errorf("downloadURLs = %v, want %v", got, want)
	}

	v.TargetPlatform = ""
	got = downloadURLs(v)
	if strings.Contains(got[1], "targetPlatform") {
		t.Errorf("universal fallback URL should not carry targetPlatform: %q", got[1])
	}
}

func TestParsePlatforms(t *testing.T) {
	got, err := parsePlatforms(" universal, web ,linux-x64,universal,")
	if err != nil {
		t.Fatalf("parsePlatforms: %v", err)
	}
	want := []string{"universal", "web", "linux-x64"}
	if !slices.Equal(got, want) {
		t.Errorf("parsePlatforms = %v, want %v", got, want)
	}

	if _, err := parsePlatforms(" , "); err == nil {
		t.Error("parsePlatforms of empty input: expected error, got none")
	}
	if _, err := parsePlatforms("universal,linux-x86"); err == nil {
		t.Error("parsePlatforms of unknown platform: expected error, got none")
	}
}
