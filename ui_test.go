package main

import (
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
	if got := tk.render('⠋', 10); !strings.Contains(got, "waiting") {
		t.Errorf("pending render = %q", got)
	}
	tk.setQuerying()
	if got := tk.render('⠋', 10); !strings.Contains(got, "querying") {
		t.Errorf("querying render = %q", got)
	}
	tk.startFile("linux-x64", "1.2.3")
	tk.progress(50, 100)
	if got := tk.render('⠋', 10); !strings.Contains(got, "linux-x64 1.2.3") || !strings.Contains(got, "50%") {
		t.Errorf("downloading render = %q", got)
	}
	tk.fileDone(100, true)
	tk.finish("1.2.3", nil)
	if got := tk.render('⠋', 10); !strings.Contains(got, "✔") || !strings.Contains(got, "1.2.3") {
		t.Errorf("done render = %q", got)
	}
}
