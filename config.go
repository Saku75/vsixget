package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// configSchema is the published JSON Schema (vsixget.schema.json); configs are
// validated against it before being decoded.
//
//go:embed vsixget.schema.json
var configSchema []byte

// Version selectors beyond an exact version string.
const (
	versionLatest     = "latest"
	versionPrerelease = "prerelease"
)

type config struct {
	Schema       string          `json:"$schema,omitempty"`
	Platforms    []string        `json:"platforms,omitempty"`
	Prune        *bool           `json:"prune,omitempty"`
	Engine       *engineVersion  `json:"engine,omitempty"`       // VS Code release the mirror must be installable on
	Dependencies string          `json:"dependencies,omitempty"` // warn (default), ignore, or error
	Removed      string          `json:"removed,omitempty"`      // block (default), warn, or ignore
	Extensions   []extensionSpec `json:"extensions"`
}

func (c *config) pruneEnabled() bool { return c.Prune == nil || *c.Prune }

type extensionSpec struct {
	ID           string   `json:"id"`
	Version      string   `json:"version,omitempty"`
	Platforms    []string `json:"platforms,omitempty"`
	AllowRemoved bool     `json:"allowRemoved,omitempty"` // mirror it even if listed as removed for cause
}

// UnmarshalJSON accepts both entry forms: "publisher.extension" and
// {"id": ..., "version": ..., "platforms": [...]}.
func (e *extensionSpec) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &e.ID)
	}
	type bare extensionSpec // identical layout, no methods: avoids recursion
	return json.Unmarshal(b, (*bare)(e))
}

// loadConfig reads the config file, validates it against the embedded JSON
// Schema, and decodes it with defaults applied.
func loadConfig(path string) (*config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var instance any
	if err := json.Unmarshal(data, &instance); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	schema := new(jsonschema.Schema)
	if err := json.Unmarshal(configSchema, schema); err != nil {
		return nil, fmt.Errorf("internal: embedded schema is invalid: %w", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, fmt.Errorf("internal: embedded schema does not resolve: %w", err)
	}
	if err := resolved.Validate(instance); err != nil {
		return nil, fmt.Errorf("%s does not match the vsixget config schema: %w", path, err)
	}

	var cfg config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("decoding %s: %w", path, err)
	}
	if len(cfg.Platforms) == 0 {
		cfg.Platforms = defaultPlatforms
	}
	if cfg.Dependencies == "" {
		cfg.Dependencies = dependenciesWarn
	}
	if cfg.Removed == "" {
		cfg.Removed = removedBlock
	}
	seen := make(map[string]int)
	for i := range cfg.Extensions {
		e := &cfg.Extensions[i]
		if e.Version == "" {
			e.Version = versionLatest
		}
		key := strings.ToLower(e.ID)
		if first, dup := seen[key]; dup {
			return nil, fmt.Errorf("%s: %q is listed more than once (entries %d and %d)", path, e.ID, first+1, i+1)
		}
		seen[key] = i
	}
	return &cfg, nil
}
