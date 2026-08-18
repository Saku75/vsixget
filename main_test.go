package main

import (
	"slices"
	"strings"
	"testing"
)

func TestParseList(t *testing.T) {
	input := `
# a comment
ms-python.python
esbenp.prettier-vscode   # trailing comment

MS-Python.Python
golang.go
`
	got, err := parseList(strings.NewReader(input), "test")
	if err != nil {
		t.Fatalf("parseList: %v", err)
	}
	want := []string{"ms-python.python", "esbenp.prettier-vscode", "golang.go"}
	if !slices.Equal(got, want) {
		t.Errorf("parseList = %v, want %v", got, want)
	}
}

func TestParseListInvalid(t *testing.T) {
	for _, input := range []string{"noseparator", ".leadingdot", "trailingdot.", "has space.ext"} {
		if _, err := parseList(strings.NewReader(input), "test"); err == nil {
			t.Errorf("parseList(%q): expected error, got none", input)
		}
	}
}

func TestPickVersion(t *testing.T) {
	pre := []property{{Key: preReleaseKey, Value: "true"}}
	versions := []extVersion{
		{Version: "2.1.0", Properties: pre},                              // universal pre-release
		{Version: "2.1.0", TargetPlatform: "linux-x64", Properties: pre}, // platform pre-release
		{Version: "2.0.0"}, // universal stable
		{Version: "2.0.0", TargetPlatform: "linux-x64"}, // platform stable
		{Version: "1.9.0"}, // older stable
		{Version: "1.8.0", TargetPlatform: "win32-x64"}, // lagging platform
	}

	tests := []struct {
		platform string
		want     string
		ok       bool
	}{
		{universal, "2.0.0", true},
		{"linux-x64", "2.0.0", true},
		{"win32-x64", "1.8.0", true},
		{"web", "", false},
	}
	for _, tt := range tests {
		v, ok := pickVersion(versions, tt.platform)
		if ok != tt.ok || v.Version != tt.want {
			t.Errorf("pickVersion(%q) = %q, %v; want %q, %v", tt.platform, v.Version, ok, tt.want, tt.ok)
		}
	}
}

func TestPickVersionAllPreRelease(t *testing.T) {
	versions := []extVersion{
		{Version: "0.2.0", Properties: []property{{Key: preReleaseKey, Value: "true"}}},
		{Version: "0.1.0", Properties: []property{{Key: preReleaseKey, Value: "true"}}},
	}
	if _, ok := pickVersion(versions, universal); ok {
		t.Error("pickVersion picked a pre-release version")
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
}
