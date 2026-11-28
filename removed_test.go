package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// sampleRemovedList reproduces the quirks of the real, hand-edited list:
// uneven spacing, rows without a trailing pipe, benign and unknown removal
// types, extensions listed twice, and prose around the table.
const sampleRemovedList = `# History of Extensions Removed from VS Marketplace

Scanning is not perfect. | A pipe in prose | must not | matter.

| Extension Identifier | Removal Date | Type |
|---|---|---|
| roberto-menezes.git-dock | 11/27/2026 | Untrustworthy |
|QuantumCodeLabs.dracula-pro-theme | 12/22/2025 | Malware
|TechSolutionsPro.bitcoin-cake-theme|12/22/2025|Malware
| Zamiel.vscode-isaac-afterbirth-plus | 5/11/2026 | Owner Request |
|ms-vscode.vscode-embedded-tools| 1/23/2026 | Publisher requested |
|lone17.lone-vscode-pets | 1/6/2026 | Deprecated |
| PapaVault.papa-vault| 1/30/2026 | Expired domain |
| twice.listed | 6/1/2026 | Owner Request |
| twice.listed | 3/1/2026 | Malware |
| also.twice | 6/1/2026 | Spam |
| also.twice | 3/1/2026 | Untrustworthy |
| Unmanaged.Evil | 11/24/2026 | Impersonation |
| broken row | 1/1/2026 |

Legend:
- Malware - Designed to infiltrate your system for destructive purposes.
`

func TestParseRemovedList(t *testing.T) {
	list, err := parseRemovedList(strings.NewReader(sampleRemovedList))
	if err != nil {
		t.Fatalf("parseRemovedList: %v", err)
	}
	if len(list) != 10 {
		t.Errorf("parsed %d extensions, want 10", len(list))
	}

	tests := []struct {
		id      string
		date    string
		reason  string
		flagged bool
	}{
		{"roberto-menezes.git-dock", "11/27/2026", "Untrustworthy", true},
		{"QUANTUMCODELABS.DRACULA-PRO-THEME", "12/22/2025", "Malware", true}, // no trailing pipe; lookup ignores case
		{"techsolutionspro.bitcoin-cake-theme", "12/22/2025", "Malware", true},
		{"zamiel.vscode-isaac-afterbirth-plus", "5/11/2026", "Owner Request", false},
		{"ms-vscode.vscode-embedded-tools", "1/23/2026", "Publisher requested", false},
		{"lone17.lone-vscode-pets", "1/6/2026", "Deprecated", false},
		{"papavault.papa-vault", "1/30/2026", "Expired domain", true}, // unknown reasons count as for cause
		{"twice.listed", "3/1/2026", "Malware", true},                 // for cause outweighs the newer benign entry
		{"also.twice", "6/1/2026", "Spam", true},                      // otherwise the first entry stands
	}
	for _, tt := range tests {
		rm, ok := list.lookup(tt.id)
		if !ok || rm.date != tt.date || rm.reason != tt.reason || rm.flagged() != tt.flagged {
			t.Errorf("lookup(%q) = %+v (found %v, flagged %v); want %s, %s, flagged %v",
				tt.id, rm, ok, rm.flagged(), tt.date, tt.reason, tt.flagged)
		}
	}
	if _, ok := list.lookup("never.listed"); ok {
		t.Error("lookup found an extension that is not listed")
	}

	rm, _ := list.lookup("roberto-menezes.git-dock")
	if got, want := rm.String(), "removed from the marketplace on 11/27/2026 (Untrustworthy)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

// A list that parses to nothing means the format changed; treating it as "no
// removals" would silently switch the check off.
func TestParseRemovedListRejectsUnrecognizable(t *testing.T) {
	for name, content := range map[string]string{
		"empty":       "",
		"prose only":  "# Moved\n\nThis list now lives elsewhere.\n",
		"other table": "| Name | Count |\n|---|---|\n| a | 1 |\n",
	} {
		if _, err := parseRemovedList(strings.NewReader(content)); err == nil {
			t.Errorf("%s: expected an error, got none", name)
		}
	}
}

func TestFetchRemovedList(t *testing.T) {
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/flaky.md", func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, sampleRemovedList)
	})
	srv, c := tlsServer(t, mux)
	old := removedListURL
	t.Cleanup(func() { removedListURL = old })

	removedListURL = srv.URL + "/flaky.md"
	list, err := fetchRemovedList(context.Background(), c)
	if err != nil {
		t.Fatalf("fetchRemovedList: %v", err)
	}
	if _, ok := list.lookup("unmanaged.evil"); !ok || hits.Load() != 2 {
		t.Errorf("list incomplete or not retried: %d entries, %d requests", len(list), hits.Load())
	}

	removedListURL = srv.URL + "/gone.md"
	if _, err := fetchRemovedList(context.Background(), c); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("missing list: err = %v, want the 404", err)
	}
}

func TestPurgeBlocked(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir,
		"Bad.Ext-1.0.0.vsix",
		"bad.ext-2.0.0@linux-x64.vsix", // differently cased, different platform
		"Bad.Ext-2.0.0.vsix.part",
		"Bad.Ext-tools-1.0.0.vsix", // another extension
		"Good.Ext-1.0.0.vsix",
	)
	bad := newTask("Bad.Ext")
	bad.block(removal{id: "Bad.Ext", date: "11/25/2026", reason: "Malware"})
	good := newTask("Good.Ext")
	good.finish(nil)
	tasks := []*task{bad, good}
	want := []string{"Bad.Ext-1.0.0.vsix", "Bad.Ext-2.0.0.vsix.part", "bad.ext-2.0.0@linux-x64.vsix"}

	root := openRoot(t, dir)
	planned := purgeBlocked(root, tasks, true)
	slices.Sort(planned)
	if !slices.Equal(planned, want) {
		t.Errorf("dry run planned %v, want %v", planned, want)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 5 {
		t.Errorf("dry run changed the directory: %d entries, want 5", len(entries))
	}

	purged := purgeBlocked(root, tasks, false)
	slices.Sort(purged)
	if !slices.Equal(purged, want) {
		t.Errorf("purged %v, want %v", purged, want)
	}
	for _, kept := range []string{"Bad.Ext-tools-1.0.0.vsix", "Good.Ext-1.0.0.vsix"} {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("%s should have been kept: %v", kept, err)
		}
	}
	if bad.ok || bad.err == nil || !strings.Contains(bad.err.Error(), "Malware") {
		t.Errorf("blocked task: ok %v, err %v; want a failure naming the reason", bad.ok, bad.err)
	}
}

func TestStrayRemoved(t *testing.T) {
	list, err := parseRemovedList(strings.NewReader(sampleRemovedList))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFiles(t, dir,
		"Unmanaged.Evil-1.0.0.vsix",                      // removed for cause, not in the config → reported
		"Zamiel.vscode-isaac-afterbirth-plus-1.0.0.vsix", // withdrawn by its owner → fine
		"also.twice-1.0.0.vsix",                          // removed for cause but listed in the config → handled by its task
		"clean.ext-1.0.0.vsix",
		"notes.txt",
	)
	cfg := testConfig("also.twice")

	strays := strayRemoved(openRoot(t, dir), cfg, list)
	if len(strays) != 1 || !strings.Contains(strays[0], "Unmanaged.Evil-1.0.0.vsix") || !strings.Contains(strays[0], "Impersonation") {
		t.Errorf("strays = %q, want only the unmanaged removed extension", strays)
	}
	if got := strayRemoved(openRoot(t, dir), cfg, nil); got != nil {
		t.Errorf("without a list nothing can be reported, got %q", got)
	}
}
