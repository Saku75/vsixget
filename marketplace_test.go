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
		anchor, err := anchorVersion(versions, tt.want)
		if (err == nil) != tt.ok || anchor != tt.anchor {
			t.Errorf("anchorVersion(%q) = %q, %v; want %q, ok=%v", tt.want, anchor, err, tt.anchor, tt.ok)
		}
	}
}

func TestAnchorVersionAllPreRelease(t *testing.T) {
	versions := []extVersion{
		{Version: "0.2.0", Properties: []property{{Key: preReleaseKey, Value: "true"}}},
		{Version: "0.1.0", Properties: []property{{Key: preReleaseKey, Value: "true"}}},
	}
	if _, err := anchorVersion(versions, versionLatest); err == nil {
		t.Error("latest picked a pre-release-only extension without error")
	}
	if anchor, err := anchorVersion(versions, versionPrerelease); err != nil || anchor != "0.2.0" {
		t.Errorf("prerelease = %q, %v; want 0.2.0", anchor, err)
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
