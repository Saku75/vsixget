package main

import "testing"

func TestParseEngineVersion(t *testing.T) {
	v, err := parseEngineVersion("1.95.2")
	if err != nil || v != (engineVersion{1, 95, 2}) || v.String() != "1.95.2" {
		t.Errorf("parseEngineVersion(1.95.2) = %v, %v", v, err)
	}
	for _, bad := range []string{"", "1.95", "v1.95.2", "1.95.x", "^1.95.2", "1.95.2-insider"} {
		if _, err := parseEngineVersion(bad); err == nil {
			t.Errorf("parseEngineVersion(%q): expected error", bad)
		}
	}
}

func TestEngineCompatible(t *testing.T) {
	tests := []struct {
		constraint string
		engine     engineVersion
		want       bool
	}{
		// Caret: same major, at least the given minor.patch.
		{"^1.75.0", engineVersion{1, 95, 2}, true},
		{"^1.75.0", engineVersion{1, 75, 0}, true},
		{"^1.75.0", engineVersion{1, 74, 9}, false},
		{"^1.75.0", engineVersion{2, 0, 0}, false},
		{"^1.75.3", engineVersion{1, 75, 2}, false},
		{"^1.75.3", engineVersion{1, 76, 0}, true},
		// Plain version: exact match only.
		{"1.75.0", engineVersion{1, 75, 0}, true},
		{"1.75.0", engineVersion{1, 75, 1}, false},
		{"1.75.0", engineVersion{1, 76, 0}, false},
		// >=: any later release, across majors.
		{">=1.75.0", engineVersion{1, 75, 0}, true},
		{">=1.75.0", engineVersion{2, 0, 0}, true},
		{">=1.75.0", engineVersion{1, 74, 0}, false},
		{">=1.75.3", engineVersion{1, 75, 2}, false},
		// Wildcards.
		{"*", engineVersion{1, 0, 0}, true},
		{"1.x.x", engineVersion{1, 95, 2}, true},
		{"1.75.x", engineVersion{1, 75, 9}, true},
		{"1.75.x", engineVersion{1, 76, 0}, false},
		{"x.x.x", engineVersion{1, 95, 2}, false}, // not specific enough for VS Code
		// Pre-1.0 constraints work with 1.x unless they are exact pins.
		{"^0.10.0", engineVersion{1, 95, 2}, true},
		{"0.10.x", engineVersion{1, 95, 2}, true},
		{"0.10.5", engineVersion{1, 95, 2}, false},
		// Insiders date suffixes are ignored.
		{"^1.96.0-20241201", engineVersion{1, 96, 0}, true},
		{"^1.96.0-20241201", engineVersion{1, 95, 0}, false},
		// A missing constraint does not block; garbage does, as in VS Code.
		{"", engineVersion{1, 95, 2}, true},
		{"  ^1.75.0  ", engineVersion{1, 95, 2}, true},
		{">1.75.0", engineVersion{1, 95, 2}, false},
		{"latest", engineVersion{1, 95, 2}, false},
	}
	for _, tt := range tests {
		if got := engineCompatible(tt.constraint, tt.engine); got != tt.want {
			t.Errorf("engineCompatible(%q, %s) = %v, want %v", tt.constraint, tt.engine, got, tt.want)
		}
	}
}
