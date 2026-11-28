package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vsixget.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{
		"$schema": "https://raw.githubusercontent.com/Saku75/vsixget/main/vsixget.schema.json",
		"platforms": ["universal", "web"],
		"extensions": [
			"editorconfig.editorconfig",
			{ "id": "rust-lang.rust-analyzer", "version": "prerelease", "platforms": ["linux-x64"] },
			{ "id": "golang.go", "version": "0.48.0" }
		]
	}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if !slices.Equal(cfg.Platforms, []string{"universal", "web"}) {
		t.Errorf("platforms = %v", cfg.Platforms)
	}
	if !cfg.pruneEnabled() {
		t.Error("prune should default to enabled")
	}
	want := []extensionSpec{
		{ID: "editorconfig.editorconfig", Version: "latest"},
		{ID: "rust-lang.rust-analyzer", Version: "prerelease", Platforms: []string{"linux-x64"}},
		{ID: "golang.go", Version: "0.48.0"},
	}
	for i, w := range want {
		g := cfg.Extensions[i]
		if g.ID != w.ID || g.Version != w.Version || !slices.Equal(g.Platforms, w.Platforms) {
			t.Errorf("extension %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"extensions": ["a.b"]}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if !slices.Equal(cfg.Platforms, defaultPlatforms) {
		t.Errorf("platforms = %v, want built-in default", cfg.Platforms)
	}
	if cfg.Extensions[0].Version != versionLatest {
		t.Errorf("version = %q, want latest", cfg.Extensions[0].Version)
	}
}

func TestLoadConfigEngineAndDependencies(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"engine": "1.95.2", "dependencies": "error", "extensions": ["a.b"]}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Engine == nil || *cfg.Engine != (engineVersion{1, 95, 2}) {
		t.Errorf("engine = %v, want 1.95.2", cfg.Engine)
	}
	if cfg.Dependencies != dependenciesError {
		t.Errorf("dependencies = %q, want error", cfg.Dependencies)
	}

	cfg, err = loadConfig(writeConfig(t, `{"extensions": ["a.b"]}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Engine != nil || cfg.Dependencies != dependenciesWarn {
		t.Errorf("defaults = engine %v, dependencies %q; want none, warn", cfg.Engine, cfg.Dependencies)
	}
}

func TestLoadConfigRemoved(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"extensions": ["a.b"]}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Removed != removedBlock || cfg.Extensions[0].AllowRemoved {
		t.Errorf("defaults = removed %q, allowRemoved %v; want block, false", cfg.Removed, cfg.Extensions[0].AllowRemoved)
	}

	cfg, err = loadConfig(writeConfig(t, `{"removed": "warn", "extensions": [{"id": "a.b", "allowRemoved": true}]}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Removed != removedWarn || !cfg.Extensions[0].AllowRemoved {
		t.Errorf("removed %q, allowRemoved %v; want warn, true", cfg.Removed, cfg.Extensions[0].AllowRemoved)
	}
}

func TestLoadConfigPruneFalse(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"prune": false, "extensions": ["a.b"]}`))
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.pruneEnabled() {
		t.Error("prune should be disabled")
	}
}

func TestLoadConfigSchemaRejects(t *testing.T) {
	bad := map[string]string{
		"empty extensions":  `{"extensions": []}`,
		"missing dot in id": `{"extensions": ["nodot"]}`,
		"bad version word":  `{"extensions": [{"id": "a.b", "version": "newest"}]}`,
		"unknown platform":  `{"extensions": ["a.b"], "platforms": ["linux-x86"]}`,
		"unknown field":     `{"extensions": ["a.b"], "bogus": 1}`,
		"missing id":        `{"extensions": [{"version": "latest"}]}`,
		"non-bool prune":    `{"extensions": ["a.b"], "prune": "yes"}`,
		"partial engine":    `{"extensions": ["a.b"], "engine": "1.95"}`,
		"engine range":      `{"extensions": ["a.b"], "engine": "^1.95.0"}`,
		"bad dependencies":  `{"extensions": ["a.b"], "dependencies": "fetch"}`,
		"bad removed mode":  `{"extensions": ["a.b"], "removed": "purge"}`,
		"non-bool allow":    `{"extensions": [{"id": "a.b", "allowRemoved": "yes"}]}`,
	}
	for name, content := range bad {
		if _, err := loadConfig(writeConfig(t, content)); err == nil {
			t.Errorf("%s: expected schema validation error, got none", name)
		} else if !strings.Contains(err.Error(), "schema") {
			t.Errorf("%s: err = %v, want schema validation error", name, err)
		}
	}
}

// TestExampleConfig keeps the shipped example valid against the shipped schema.
func TestExampleConfig(t *testing.T) {
	cfg, err := loadConfig("vsixget.example.json")
	if err != nil {
		t.Fatalf("vsixget.example.json does not load: %v", err)
	}
	if len(cfg.Extensions) == 0 {
		t.Error("example config has no extensions")
	}
}

func TestLoadConfigDuplicate(t *testing.T) {
	_, err := loadConfig(writeConfig(t, `{"extensions": ["a.b", "A.B"]}`))
	if err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Errorf("err = %v, want duplicate error", err)
	}
}
