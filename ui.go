package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

type taskStatus int

const (
	statusPending taskStatus = iota
	statusQuerying
	statusDownloading
	statusDone
	statusFailed
)

// task carries one extension's live progress; the ui reads it under mu while
// the worker goroutine updates it.
type task struct {
	mu sync.Mutex

	id       string // config ID, replaced by the marketplace's canonical casing
	status   taskStatus
	detail   string // what is being downloaded right now, e.g. "linux-x64 1.2.3"
	note     string // temporary remark shown in place of progress, e.g. a pending retry
	done     int64  // bytes received of the current file
	total    int64  // size of the current file, -1 when unknown
	fresh    int    // files newly downloaded; in check mode, files that would be
	upToDate int    // files already present
	bytes    int64  // bytes downloaded in total
	version  string // resolved version
	prev     string // version mirrored before this run, when the run replaces it
	heldBack string // newer version passed over because the configured engine cannot install it
	err      error

	ok       bool            // finished without error
	blocked  bool            // refused as removed for cause; its mirrored files get purged
	warnings []string        // remarks to print once the run is over
	keep     map[string]bool // lowercased filenames that must survive pruning
	requires []string        // extension IDs the resolved version depends on
	bundles  []string        // extension IDs it includes as an extension pack
}

func newTask(id string) *task {
	return &task{id: id, keep: make(map[string]bool)}
}

func (t *task) setQuerying() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status = statusQuerying
	t.detail = "querying marketplace"
}

func (t *task) setCanonical(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.id = id
	t.note = ""
}

func (t *task) setResolved(version, prev, heldBack string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.version, t.prev, t.heldBack = version, prev, heldBack
}

func (t *task) setDependencies(requires, bundles []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.requires, t.bundles = requires, bundles
}

func (t *task) startFile(platform, version string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.status = statusDownloading
	t.detail = platform + " " + version
	t.note = ""
	t.done, t.total = 0, -1
}

func (t *task) progress(done, total int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.done, t.total = done, total
	t.note = ""
}

// setRetry notes that attempt failed and another one follows.
func (t *task) setRetry(attempt int, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.note = fmt.Sprintf("%v — retrying (%d/%d)", err, attempt+1, maxAttempts)
}

func (t *task) fileDone(size int64, fresh bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if fresh {
		t.fresh++
		t.bytes += size
	} else {
		t.upToDate++
	}
}

func (t *task) addKeep(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.keep[strings.ToLower(name)] = true
}

func (t *task) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.note = ""
	if err != nil {
		t.status = statusFailed
		t.err = err
		return
	}
	t.status = statusDone
	t.ok = true
}

// block fails the task because the extension was removed for cause, and marks
// its mirrored files for purging.
func (t *task) block(rm removal) {
	t.mu.Lock()
	t.blocked = true
	t.mu.Unlock()
	t.finish(fmt.Errorf("%s — not mirrored", rm))
}

func (t *task) warn(msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.warnings = append(t.warnings, msg)
}

func (t *task) finished() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status == statusDone || t.status == statusFailed
}

// render builds the task's single display line (without trailing newline).
// In check mode nothing is downloaded, so fresh counts pending files.
func (t *task) render(frame rune, idWidth int, check bool) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := fmt.Sprintf("%-*s", idWidth, t.id)
	switch t.status {
	case statusQuerying:
		detail := t.detail
		if t.note != "" {
			detail = t.note
		}
		return fmt.Sprintf(" %s %s %s", color("36", string(frame)), id, dim(detail))
	case statusDownloading:
		var p string
		switch {
		case t.note != "":
			p = dim(t.note)
		case t.total > 0:
			pct := int(float64(t.done) / float64(t.total) * 100)
			p = fmt.Sprintf("%s %3d%% %s / %s", bar(t.done, t.total, 22), pct, formatBytes(t.done), formatBytes(t.total))
		default:
			p = formatBytes(t.done)
		}
		return fmt.Sprintf(" %s %s %s %s", color("36", string(frame)), id, t.detail, p)
	case statusDone:
		version := t.version
		if t.prev != "" {
			version = t.prev + " → " + t.version
		}
		symbol, summary := color("32", "✔"), version+" up to date"
		switch {
		case t.fresh > 0 && check:
			symbol = color("33", "↓")
			summary = fmt.Sprintf("%s would download %d file(s)", version, t.fresh)
		case t.fresh > 0:
			summary = fmt.Sprintf("%s downloaded %d file(s) (%s)", version, t.fresh, formatBytes(t.bytes))
		}
		if t.fresh > 0 && t.upToDate > 0 {
			summary += fmt.Sprintf(", %d up to date", t.upToDate)
		}
		if t.heldBack != "" {
			summary += dim(fmt.Sprintf(" (%s needs a newer VS Code)", t.heldBack))
		}
		return fmt.Sprintf(" %s %s %s", symbol, id, summary)
	case statusFailed:
		return fmt.Sprintf(" %s %s %s", color("31", "✘"), id, t.err)
	default:
		return fmt.Sprintf(" %s %s %s", dim("·"), id, dim("waiting"))
	}
}

// ui renders tasks docker-compose style on a terminal, redrawing all lines in
// place, and falls back to plain line-by-line logging otherwise.
type ui struct {
	tasks []*task
	plain bool
	check bool // check mode: report what a run would do
	out   *os.File
	mu    sync.Mutex
	drawn bool
	stop  chan struct{}
	done  chan struct{}
}

var colorEnabled = false

func color(code, s string) string {
	if !colorEnabled {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func dim(s string) string { return color("2", s) }

var spinnerFrames = []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")

// uiCapable reports whether stdout is a terminal that can take the live view.
func uiCapable() bool {
	return term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("TERM") != "dumb" && enableVT(os.Stdout)
}

func newUI(tasks []*task, plain, check bool) *ui {
	colorEnabled = !plain && os.Getenv("NO_COLOR") == ""
	return &ui{
		tasks: tasks,
		plain: plain,
		check: check,
		out:   os.Stdout,
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

func (u *ui) start() {
	if u.plain {
		close(u.done)
		return
	}
	fmt.Fprint(u.out, "\x1b[?25l") // hide cursor
	go func() {
		defer close(u.done)
		tick := time.NewTicker(120 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-u.stop:
				u.redraw()
				fmt.Fprint(u.out, "\x1b[?25h") // show cursor
				return
			case <-tick.C:
				u.redraw()
			}
		}
	}()
}

// finish renders the final frame and releases the terminal.
func (u *ui) finish() {
	if !u.plain {
		close(u.stop)
	}
	<-u.done
}

// logf prints a progress line in plain mode; the live view carries the same
// information in its rows, so it is a no-op there.
func (u *ui) logf(format string, args ...any) {
	if !u.plain {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	fmt.Fprintf(u.out, format+"\n", args...)
}

func (u *ui) redraw() {
	u.mu.Lock()
	defer u.mu.Unlock()
	width := 120
	if w, _, err := term.GetSize(int(u.out.Fd())); err == nil && w > 20 {
		width = w
	}
	idWidth := 0
	finished := 0
	for _, t := range u.tasks {
		t.mu.Lock()
		n := len([]rune(t.id))
		t.mu.Unlock()
		idWidth = max(idWidth, n)
		if t.finished() {
			finished++
		}
	}
	frame := spinnerFrames[int(time.Now().UnixMilli()/120)%len(spinnerFrames)]

	var b strings.Builder
	if u.drawn {
		fmt.Fprintf(&b, "\x1b[%dA", len(u.tasks)+1) // back up over header + rows
	}
	verb := "Fetching"
	if u.check {
		verb = "Checking"
	}
	header := fmt.Sprintf("[+] %s %d extension(s) %d/%d", verb, len(u.tasks), finished, len(u.tasks))
	b.WriteString("\x1b[2K" + fitLine(header, width) + "\n")
	for _, t := range u.tasks {
		b.WriteString("\x1b[2K" + fitLine(t.render(frame, idWidth, u.check), width) + "\n")
	}
	fmt.Fprint(u.out, b.String())
	u.drawn = true
}

var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// fitLine keeps a line from wrapping, which would break in-place redrawing.
// A line that fits is returned as is; an overlong one is truncated without
// its color codes, so no escape sequence is cut in half.
func fitLine(line string, width int) string {
	plain := ansiPattern.ReplaceAllString(line, "")
	runes := []rune(plain)
	if len(runes) < width {
		return line
	}
	return string(runes[:width-2]) + "…"
}

func bar(done, total int64, width int) string {
	filled := int(min(done, total) * int64(width) / total)
	return color("36", strings.Repeat("━", filled)) + dim(strings.Repeat("╌", width-filled))
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
