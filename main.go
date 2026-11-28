// Command vsixget downloads VSIX packages from the Visual Studio Code
// Marketplace for a configured list of extensions.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// version is stamped at build time via -ldflags "-X main.version=...".
var version = "dev"

// Exit codes. 2 is left to usage errors, as the flag package reports them.
const (
	exitOK       = 0
	exitFailed   = 1 // an extension failed, or the run was interrupted
	exitOutdated = 3 // -check only: the output directory is not up to date
)

func usage() {
	fmt.Fprintf(flag.CommandLine.Output(), `vsixget %s - download VSIX packages from the Visual Studio Code Marketplace.

Usage:
  vsixget [flags] [config-file]

The config file (default "vsixget.json") is JSON validated against the
published JSON Schema (vsixget.schema.json). It lists extensions either as
"publisher.extension" strings or as objects pinning a version — "latest"
(newest stable, the default), "prerelease" (newest including pre-releases),
or an exact version such as "1.43.2" — and target platforms.

For each extension, the resolved version is downloaded for every requested
target platform it is published for at that version; files already present
are kept. Unless pruning is disabled, files of listed extensions that no
longer match the config (old versions, dropped platforms) are then removed.

Optional config settings resolve versions for a specific VS Code release
("engine") and control the reporting of required extensions that the config
does not list ("dependencies"). Extensions that Microsoft removed from the
marketplace for cause, such as malware, are refused and their mirrored files
deleted unless "removed" says otherwise.

With -check nothing is written: vsixget reports what a run would download
and prune, and exits with status 3 if the output directory is out of date.

Flags:
`, version)
	flag.PrintDefaults()
}

// options are the settings of one run that do not come from the config file.
type options struct {
	outDir string
	jobs   int
	plain  bool
	prune  bool
	check  bool
}

func main() {
	var o options
	flag.StringVar(&o.outDir, "o", ".", "directory to download .vsix files into")
	platformsFlag := flag.String("platforms", "", "comma-separated target platforms, overriding the config default\n(\"universal\" is the platform-independent build; unknown names are rejected)")
	flag.IntVar(&o.jobs, "j", 4, "number of extensions to fetch in parallel (1-16)")
	flag.BoolVar(&o.plain, "plain", false, "plain line-by-line output instead of the live progress view")
	pruneFlag := flag.Bool("prune", true, "remove outdated files of listed extensions after fetching\n(overrides the config \"prune\" setting when given)")
	flag.BoolVar(&o.check, "check", false, "report what a run would download and prune without writing anything;\nexits with status 3 if the output directory is out of date")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Usage = usage
	flag.Parse()

	if *showVersion {
		fmt.Println("vsixget " + version)
		return
	}

	configPath := "vsixget.json"
	switch flag.NArg() {
	case 0:
	case 1:
		configPath = flag.Arg(0)
	default:
		usage()
		os.Exit(2)
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		fatal(err)
	}

	// CLI overrides apply only when the flag was actually given.
	o.prune = cfg.pruneEnabled()
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "platforms":
			platforms, err := parsePlatforms(*platformsFlag)
			if err != nil {
				fatal(err)
			}
			cfg.Platforms = platforms
		case "prune":
			o.prune = *pruneFlag
		}
	})
	if o.jobs < 1 || o.jobs > 16 {
		fatal(errors.New("-j must be between 1 and 16"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, cfg, o)
	stop()
	os.Exit(code)
}

// runEnv is what every task of one run shares.
type runEnv struct {
	query, dl *http.Client
	root      *os.Root // output directory; nil only for a check when it does not exist yet
	ui        *ui
	platforms []string       // config default, for extensions that set none
	engine    *engineVersion // VS Code release to resolve versions for; nil for none
	removed   removedList    // extensions removed from the marketplace; nil when not consulted
	block     bool           // refuse extensions removed for cause, rather than only warn
	check     bool
	existing  []string // .vsix files present when the run started
}

func (env *runEnv) exists(name string) bool {
	if env.root == nil {
		return false
	}
	_, err := env.root.Stat(name)
	return err == nil
}

// run executes one fetch (or check) of the whole config and returns the
// process exit code.
func run(ctx context.Context, cfg *config, o options) int {
	var root *os.Root
	var err error
	if o.check {
		// A check must not create anything; a missing directory simply means
		// every file is still to be downloaded.
		root, err = os.OpenRoot(o.outDir)
		if errors.Is(err, fs.ErrNotExist) {
			root, err = nil, nil
		}
	} else if err = os.MkdirAll(o.outDir, 0o755); err == nil {
		// All file operations go through an os.Root, so nothing — not even
		// hostile marketplace metadata — can touch paths outside the output dir.
		root, err = os.OpenRoot(o.outDir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return exitFailed
	}
	if root != nil {
		defer root.Close()
		if !o.check {
			sweepPartFiles(root)
		}
	}

	tasks := make([]*task, len(cfg.Extensions))
	for i, e := range cfg.Extensions {
		tasks[i] = newTask(e.ID)
	}
	u := newUI(tasks, o.plain || !uiCapable(), o.check)
	env := &runEnv{
		query:     newHTTPClient(2 * time.Minute),
		dl:        newHTTPClient(15 * time.Minute),
		root:      root,
		ui:        u,
		platforms: cfg.Platforms,
		engine:    cfg.Engine,
		block:     cfg.Removed != removedWarn,
		check:     o.check,
		existing:  listVSIX(root),
	}
	var removedErr error
	if cfg.Removed != removedIgnore {
		env.removed, removedErr = fetchRemovedList(ctx, env.query)
	}
	u.start()

	sem := make(chan struct{}, o.jobs)
	var wg sync.WaitGroup
	for i, e := range cfg.Extensions {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			env.processTask(ctx, e, tasks[i])
		})
	}
	wg.Wait()
	u.finish()

	var pruned []string
	if o.prune && root != nil && ctx.Err() == nil {
		if pruned, err = pruneOutput(root, tasks, o.check); err != nil {
			fmt.Fprintln(os.Stderr, "error: pruning:", err)
		}
		verb := "pruned"
		if o.check {
			verb = "would prune"
		}
		for _, name := range pruned {
			fmt.Printf("%s %s\n", verb, name)
		}
	}

	// Files of extensions blocked as removed for cause go regardless of the
	// prune setting: keeping them is exactly what blocking is there to prevent.
	var purged []string
	if root != nil && ctx.Err() == nil {
		purged = purgeBlocked(root, tasks, o.check)
		verb := "purged"
		if o.check {
			verb = "would purge"
		}
		for _, name := range purged {
			fmt.Printf("%s %s\n", verb, name)
		}
	}

	var fresh, upToDate, failed int
	for _, t := range tasks {
		fresh += t.fresh
		upToDate += t.upToDate
		if !t.ok {
			failed++
			fmt.Fprintf(os.Stderr, "error: %s: %v\n", t.id, t.err)
		}
	}
	checkSkipped := removedErr != nil && ctx.Err() == nil
	if checkSkipped {
		label := "error"
		if cfg.Removed == removedWarn {
			label = "warning"
		}
		fmt.Fprintf(os.Stderr, "%s: check for removed extensions skipped: %v (set \"removed\": \"ignore\" to run without it)\n", label, removedErr)
	}
	for _, t := range tasks {
		for _, w := range t.warnings {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
	}
	for _, stray := range strayRemoved(root, cfg, env.removed) {
		fmt.Fprintln(os.Stderr, "warning:", stray)
	}
	var missing []string
	if cfg.Dependencies != dependenciesIgnore {
		missing = missingDependencies(cfg, tasks)
		label := "warning"
		if cfg.Dependencies == dependenciesError {
			label = "error"
		}
		for _, m := range missing {
			fmt.Fprintf(os.Stderr, "%s: %s\n", label, m)
		}
	}
	format := "\n%d extension(s): %d file(s) downloaded, %d up to date, %d failed, %d pruned"
	purgedFormat := ", %d purged"
	if o.check {
		format = "\n%d extension(s): %d file(s) to download, %d up to date, %d failed, %d to prune"
		purgedFormat = ", %d to purge"
	}
	summary := fmt.Sprintf(format, len(tasks), fresh, upToDate, failed, len(pruned))
	if len(purged) > 0 {
		summary += fmt.Sprintf(purgedFormat, len(purged))
	}
	fmt.Println(summary)
	switch {
	case failed > 0 || ctx.Err() != nil:
		return exitFailed
	case cfg.Dependencies == dependenciesError && len(missing) > 0:
		return exitFailed
	case checkSkipped && cfg.Removed != removedWarn:
		return exitFailed
	case o.check && (fresh > 0 || len(pruned) > 0):
		return exitOutdated
	}
	return exitOK
}

// processTask fetches one extension: resolve its version, then download every
// requested platform build published at that version. Platforms without a
// build at that version — including ones the extension stopped publishing —
// are skipped; it is an error only when nothing matches at all. In check mode
// missing files are counted instead of downloaded.
func (env *runEnv) processTask(ctx context.Context, spec extensionSpec, t *task) {
	onRetry := func(attempt int, err error) {
		t.setRetry(attempt, err)
		env.ui.logf("%s: %v — retrying (%d/%d)", spec.ID, err, attempt+1, maxAttempts)
	}

	rm, listed := env.removed.lookup(spec.ID)
	if listed && rm.flagged() && !spec.AllowRemoved {
		if env.block {
			t.block(rm)
			return
		}
		t.warn(fmt.Sprintf("%s is listed as %s", spec.ID, rm))
	}

	t.setQuerying()
	ext, err := queryExtension(ctx, env.query, spec.ID, onRetry)
	if err != nil {
		if listed && errors.Is(err, errNotFound) {
			err = fmt.Errorf("%w; it was removed on %s (%s)", err, rm.date, rm.reason)
		}
		t.finish(err)
		return
	}
	canonical := ext.Publisher.PublisherName + "." + ext.ExtensionName
	// The response is untrusted input; its fields end up in filesystem paths.
	if !validID(canonical) {
		t.finish(fmt.Errorf("marketplace returned a suspicious extension identity %q", canonical))
		return
	}
	t.setCanonical(canonical)

	anchor, heldBack, err := anchorVersion(ext.Versions, spec.Version, env.engine)
	if err != nil {
		t.finish(err)
		return
	}
	prev := previousVersion(env.existing, canonical, anchor)
	t.setResolved(anchor, prev, heldBack)
	if heldBack != "" {
		env.ui.logf("%-44s held at %s: %s needs a newer VS Code than %s", canonical, anchor, heldBack, env.engine)
	}
	was := ""
	if prev != "" {
		was = ", was " + prev
	}

	platforms := spec.Platforms
	if len(platforms) == 0 {
		platforms = env.platforms
	}
	matched := 0
	for _, p := range platforms {
		if err := ctx.Err(); err != nil {
			t.finish(err)
			return
		}
		v, ok := pick(ext.Versions, p, anchor)
		if !ok {
			continue
		}
		if matched == 0 {
			t.setDependencies(splitIDs(v.property(dependenciesKey)), splitIDs(v.property(extensionPackKey)))
		}
		matched++
		name := fileName(canonical, v.Version, p)
		if strings.ContainsAny(name, `/\`) {
			t.finish(fmt.Errorf("refusing suspicious file name %q built from marketplace metadata", name))
			return
		}
		t.addKeep(name)
		if env.exists(name) {
			t.fileDone(0, false)
			env.ui.logf("%-44s %-10s %s (up to date)", canonical, p, v.Version)
			continue
		}
		if env.check {
			t.fileDone(0, true)
			env.ui.logf("%-44s %-10s %s (would download%s)", canonical, p, v.Version, was)
			continue
		}
		t.startFile(p, v.Version)
		n, err := download(ctx, env.dl, downloadURLs(v), env.root, name, t.progress, onRetry)
		if err != nil {
			t.finish(fmt.Errorf("%s %s: %w", p, v.Version, err))
			return
		}
		t.fileDone(n, true)
		env.ui.logf("%-44s %-10s %s (%s%s)", canonical, p, v.Version, formatBytes(n), was)
	}
	if matched == 0 {
		t.finish(fmt.Errorf("version %s is not published for any of: %s", anchor, strings.Join(platforms, ", ")))
		return
	}
	t.finish(nil)
}

// sweepPartFiles removes temp files stranded by interrupted or killed earlier
// runs; once an extension moves on to a newer version, no download would ever
// reference the stale name again.
func sweepPartFiles(root *os.Root) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".vsix.part") {
			root.Remove(e.Name())
		}
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
