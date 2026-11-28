package main

import (
	"errors"
	"strings"
	"testing"
)

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		n    int64
		want string
	}{
		{512, "512 B"},
		{2048, "2.0 KB"},
		{3 << 20, "3.0 MB"},
	}
	for _, tt := range tests {
		if got := formatBytes(tt.n); got != tt.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tt.n, got, tt.want)
		}
	}
}

func TestBar(t *testing.T) {
	colorEnabled = false
	got := bar(50, 100, 10)
	if want := strings.Repeat("━", 5) + strings.Repeat("╌", 5); got != want {
		t.Errorf("bar(50,100,10) = %q, want %q", got, want)
	}
	if got := bar(200, 100, 10); got != strings.Repeat("━", 10) {
		t.Errorf("bar clamps overshoot: got %q", got)
	}
}

func TestFitLine(t *testing.T) {
	if got := fitLine("short", 80); got != "short" {
		t.Errorf("fitLine(short) = %q", got)
	}
	long := "\x1b[32m✔\x1b[0m " + strings.Repeat("a", 100)
	got := fitLine(long, 20)
	if strings.Contains(got, "\x1b") {
		t.Errorf("truncated line still contains escape codes: %q", got)
	}
	if n := len([]rune(got)); n > 20 {
		t.Errorf("truncated line is %d runes, want <= 20", n)
	}
	if !strings.HasSuffix(got, "…") {
		t.Errorf("truncated line missing ellipsis: %q", got)
	}
}

func TestTaskRenderStates(t *testing.T) {
	colorEnabled = false
	tk := newTask("pub.ext")
	expect := func(what string, check bool, parts ...string) {
		t.Helper()
		got := tk.render('⠋', 10, check)
		for _, p := range parts {
			if !strings.Contains(got, p) {
				t.Errorf("%s render = %q, want it to contain %q", what, got, p)
			}
		}
	}

	expect("pending", false, "waiting")
	tk.setQuerying()
	expect("querying", false, "querying")
	tk.setRetry(1, errors.New("marketplace query failed: 503 Service Unavailable"))
	expect("query retry", false, "503", "retrying (2/3)")

	tk.setCanonical("Pub.Ext")
	tk.setResolved("1.2.3", "1.0.0", "")
	tk.startFile("linux-x64", "1.2.3")
	tk.progress(50, 100)
	expect("downloading", false, "linux-x64 1.2.3", "50%")
	tk.setRetry(2, errors.New("download failed: 502 Bad Gateway"))
	expect("download retry", false, "linux-x64 1.2.3", "502", "retrying (3/3)")
	tk.progress(10, 100)
	expect("progress clears the retry note", false, "10%")

	tk.fileDone(100, true)
	tk.finish(nil)
	expect("done", false, "✔", "1.0.0 → 1.2.3", "downloaded 1 file(s)")
	expect("check", true, "↓", "1.0.0 → 1.2.3", "would download 1 file(s)")
}

func TestTaskRenderUpToDateAndFailed(t *testing.T) {
	colorEnabled = false
	tk := newTask("pub.ext")
	tk.setResolved("1.2.3", "", "")
	tk.fileDone(0, false)
	tk.finish(nil)
	for _, check := range []bool{false, true} {
		if got := tk.render('⠋', 10, check); !strings.Contains(got, "✔") || !strings.Contains(got, "1.2.3 up to date") {
			t.Errorf("up-to-date render (check=%v) = %q", check, got)
		}
	}

	held := newTask("pub.ext")
	held.setResolved("1.2.3", "", "2.0.0")
	held.fileDone(0, false)
	held.finish(nil)
	if got := held.render('⠋', 10, false); !strings.Contains(got, "1.2.3 up to date") || !strings.Contains(got, "2.0.0 needs a newer VS Code") {
		t.Errorf("held-back render = %q", got)
	}

	failed := newTask("pub.ext")
	failed.finish(errors.New("not found on the marketplace"))
	if got := failed.render('⠋', 10, false); !strings.Contains(got, "✘") || !strings.Contains(got, "not found") {
		t.Errorf("failed render = %q", got)
	}
}
