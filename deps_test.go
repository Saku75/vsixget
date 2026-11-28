package main

import (
	"slices"
	"testing"
)

func TestSplitIDs(t *testing.T) {
	if got := splitIDs(""); got != nil {
		t.Errorf("splitIDs of empty = %v, want none", got)
	}
	got := splitIDs("ms-python.debugpy, ms-python.vscode-pylance,,")
	if want := []string{"ms-python.debugpy", "ms-python.vscode-pylance"}; !slices.Equal(got, want) {
		t.Errorf("splitIDs = %v, want %v", got, want)
	}
}

func TestMissingDependencies(t *testing.T) {
	cfg := testConfig("ms-python.python", "MS-Python.Debugpy", "pack.all", "broken.ext")

	python := newTask("ms-python.python")
	python.ok = true
	python.requires = []string{"ms-python.debugpy", "ms-python.vscode-pylance", "vscode.git"}

	pack := newTask("pack.all")
	pack.ok = true
	pack.bundles = []string{"ms-python.python", "not.listed"}

	// A failed extension's dependencies are unknown and not reported.
	broken := newTask("broken.ext")
	broken.requires = []string{"never.reported"}

	got := missingDependencies(cfg, []*task{python, pack, broken})
	want := []string{
		"ms-python.python depends on ms-python.vscode-pylance, which is not in the config",
		"pack.all is an extension pack including not.listed, which is not in the config",
	}
	if !slices.Equal(got, want) {
		t.Errorf("missingDependencies =\n  %q\nwant\n  %q", got, want)
	}
}
