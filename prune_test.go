package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPruneOutput(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"Pub.Ext-1.0.0.vsix",           // old version → pruned
		"Pub.Ext-2.0.0.vsix",           // current target → kept
		"Pub.Ext-1.0.0@linux-x64.vsix", // dropped platform → pruned
		"Pub.Ext-1.5.0.vsix.part",      // stale temp of managed ext → pruned
		"Pub.Ext-tools-1.0.0.vsix",     // different extension (ID extends Pub.Ext) → kept
		"Fail.Ext-1.0.0.vsix",          // extension that failed this run → kept
		"other.thing-1.0.0.vsix",       // unmanaged → kept
		"notes.txt",                    // not a vsix → kept
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	okTask := newTask("Pub.Ext")
	okTask.ok = true
	okTask.addKeep("Pub.Ext-2.0.0.vsix")
	failedTask := newTask("Fail.Ext")
	failedTask.ok = false

	root := openRoot(t, dir)
	removed, err := pruneOutput(root, []*task{okTask, failedTask})
	if err != nil {
		t.Fatalf("pruneOutput: %v", err)
	}
	slices.Sort(removed)
	want := []string{"Pub.Ext-1.0.0.vsix", "Pub.Ext-1.0.0@linux-x64.vsix", "Pub.Ext-1.5.0.vsix.part"}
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
	for _, f := range []string{"pub.ext-1.0.0.vsix", "PUB.EXT-2.0.0.VSIX"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tk := newTask("Pub.Ext")
	tk.ok = true
	tk.addKeep("PUB.EXT-2.0.0.VSIX")

	removed, err := pruneOutput(openRoot(t, dir), []*task{tk})
	if err != nil {
		t.Fatalf("pruneOutput: %v", err)
	}
	if !slices.Equal(removed, []string{"pub.ext-1.0.0.vsix"}) {
		t.Errorf("removed = %v, want the differently-cased old version only", removed)
	}
}

func TestOwnsFile(t *testing.T) {
	tk := newTask("Pub.Ext")
	tests := []struct {
		name string
		want bool
	}{
		{"pub.ext-1.0.0.vsix", true},
		{"pub.ext-1.0.0@linux-x64.vsix", true},
		{"pub.ext-tools-1.0.0.vsix", false}, // belongs to pub.ext-tools
		{"pub.extra-1.0.0.vsix", false},
		{"pub.ext.vsix", false},
	}
	for _, tt := range tests {
		if got := tk.ownsFile(tt.name); got != tt.want {
			t.Errorf("ownsFile(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}
