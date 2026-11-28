package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPruneOutput(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir,
		"Pub.Ext-1.0.0.vsix",           // old version → pruned
		"Pub.Ext-2.0.0.vsix",           // current target → kept
		"Pub.Ext-1.0.0@linux-x64.vsix", // dropped platform → pruned
		"Pub.Ext-1.5.0.vsix.part",      // stale temp of managed ext → pruned
		"Pub.Ext-tools-1.0.0.vsix",     // different extension (ID extends Pub.Ext) → kept
		"Fail.Ext-1.0.0.vsix",          // extension that failed this run → kept
		"other.thing-1.0.0.vsix",       // unmanaged → kept
		"notes.txt",                    // not a vsix → kept
	)

	okTask := newTask("Pub.Ext")
	okTask.ok = true
	okTask.addKeep("Pub.Ext-2.0.0.vsix")
	failedTask := newTask("Fail.Ext")
	tasks := []*task{okTask, failedTask}
	want := []string{"Pub.Ext-1.0.0.vsix", "Pub.Ext-1.0.0@linux-x64.vsix", "Pub.Ext-1.5.0.vsix.part"}

	// A dry run reports the same files but removes nothing.
	root := openRoot(t, dir)
	planned, err := pruneOutput(root, tasks, true)
	if err != nil {
		t.Fatalf("pruneOutput dry run: %v", err)
	}
	slices.Sort(planned)
	if !slices.Equal(planned, want) {
		t.Errorf("dry run planned %v, want %v", planned, want)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 8 {
		t.Errorf("dry run changed the directory: %d entries, want 8", len(entries))
	}

	removed, err := pruneOutput(root, tasks, false)
	if err != nil {
		t.Fatalf("pruneOutput: %v", err)
	}
	slices.Sort(removed)
	if !slices.Equal(removed, want) {
		t.Errorf("removed = %v, want %v", removed, want)
	}
	for _, f := range []string{"Pub.Ext-2.0.0.vsix", "Pub.Ext-tools-1.0.0.vsix", "Fail.Ext-1.0.0.vsix", "other.thing-1.0.0.vsix", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s should have been kept: %v", f, err)
		}
	}
}

func TestPruneIsCaseInsensitive(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, "pub.ext-1.0.0.vsix", "PUB.EXT-2.0.0.VSIX")
	tk := newTask("Pub.Ext")
	tk.ok = true
	tk.addKeep("PUB.EXT-2.0.0.VSIX")

	removed, err := pruneOutput(openRoot(t, dir), []*task{tk}, false)
	if err != nil {
		t.Fatalf("pruneOutput: %v", err)
	}
	if !slices.Equal(removed, []string{"pub.ext-1.0.0.vsix"}) {
		t.Errorf("removed = %v, want the differently-cased old version only", removed)
	}
}

func TestOwnedVersion(t *testing.T) {
	tests := []struct {
		name    string
		version string
		ok      bool
	}{
		{"Pub.Ext-1.0.0.vsix", "1.0.0", true},
		{"pub.ext-1.0.0@linux-x64.vsix", "1.0.0", true},
		{"PUB.EXT-2.1.0-beta.VSIX", "2.1.0-beta", true},
		{"Pub.Ext-1.5.0.vsix.part", "1.5.0", true},
		{"Pub.Ext-tools-1.0.0.vsix", "", false}, // belongs to Pub.Ext-tools
		{"Pub.Extra-1.0.0.vsix", "", false},
		{"Pub.Ext.vsix", "", false},
		{"Pub.Ext-1.0.0.zip", "", false},
		{"Pub.Ext-", "", false},
	}
	for _, tt := range tests {
		version, ok := ownedVersion(tt.name, "Pub.Ext")
		if ok != tt.ok || version != tt.version {
			t.Errorf("ownedVersion(%q) = %q, %v; want %q, %v", tt.name, version, ok, tt.version, tt.ok)
		}
	}
}

func TestPreviousVersion(t *testing.T) {
	existing := []string{
		"Pub.Ext-1.2.0.vsix",
		"Pub.Ext-1.10.0@linux-x64.vsix", // newest mirrored: 1.10.0 > 1.2.0 numerically
		"Pub.Ext-tools-9.0.0.vsix",      // other extension
		"other.thing-3.0.0.vsix",
	}
	if got := previousVersion(existing, "pub.ext", "2.0.0"); got != "1.10.0" {
		t.Errorf("previousVersion = %q, want 1.10.0", got)
	}
	// Already holding the target version is not an upgrade.
	if got := previousVersion(existing, "pub.ext", "1.2.0"); got != "" {
		t.Errorf("previousVersion with target mirrored = %q, want none", got)
	}
	if got := previousVersion(existing, "new.ext", "1.0.0"); got != "" {
		t.Errorf("previousVersion of a new extension = %q, want none", got)
	}
}

func TestCompareVersions(t *testing.T) {
	ordered := []string{"0.9.9", "1.0.0-beta", "1.0.0", "1.2.0", "1.10.0", "1.10.0.1", "2026.8.0"}
	for i := range ordered {
		for j := range ordered {
			got, want := compareVersions(ordered[i], ordered[j]), 0
			switch {
			case i < j:
				want = -1
			case i > j:
				want = 1
			}
			if got != want {
				t.Errorf("compareVersions(%q, %q) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
}
