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

Flags:
`, version)
	flag.PrintDefaults()
}

func main() {
	outDir := flag.String("o", ".", "directory to download .vsix files into")
	platformsFlag := flag.String("platforms", "", "comma-separated target platforms, overriding the config default\n(\"universal\" is the platform-independent build; unknown names are rejected)")
	jobs := flag.Int("j", 4, "number of extensions to fetch in parallel (1-16)")
	plain := flag.Bool("plain", false, "plain line-by-line output instead of the live progress view")
	pruneFlag := flag.Bool("prune", true, "remove outdated files of listed extensions after fetching\n(overrides the config \"prune\" setting when given)")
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
	prune := cfg.pruneEnabled()
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "platforms":
			platforms, err := parsePlatforms(*platformsFlag)
			if err != nil {
				fatal(err)
			}
			cfg.Platforms = platforms
		case "prune":
			prune = *pruneFlag
		}
	})
	if *jobs < 1 || *jobs > 16 {
		fatal(errors.New("-j must be between 1 and 16"))
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatal(err)
	}
	// All file operations go through an os.Root, so nothing — not even
	// hostile marketplace metadata — can touch paths outside the output dir.
	root, err := os.OpenRoot(*outDir)
	if err != nil {
		fatal(err)
	}
	defer root.Close()
	sweepPartFiles(root)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tasks := make([]*task, len(cfg.Extensions))
	for i, e := range cfg.Extensions {
		tasks[i] = newTask(e.ID)
	}
	u := newUI(tasks, *plain || !uiCapable())
	u.start()

	queryClient := newHTTPClient(2 * time.Minute)
	dlClient := newHTTPClient(15 * time.Minute)

	sem := make(chan struct{}, *jobs)
	var wg sync.WaitGroup
	for i, e := range cfg.Extensions {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			processTask(ctx, queryClient, dlClient, e, cfg.Platforms, root, tasks[i], u)
		})
	}
	wg.Wait()
	u.finish()

	var removed []string
	if prune && ctx.Err() == nil {
		if removed, err = pruneOutput(root, tasks); err != nil {
			fmt.Fprintln(os.Stderr, "error: pruning:", err)
		}
		for _, name := range removed {
			fmt.Printf("pruned %s\n", name)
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
	fmt.Printf("\n%d extension(s): %d file(s) downloaded, %d up to date, %d failed, %d pruned\n",
		len(tasks), fresh, upToDate, failed, len(removed))
	if failed > 0 || ctx.Err() != nil {
		os.Exit(1)
	}
}

// processTask fetches one extension: resolve its version, then download every
// requested platform build published at that version. Platforms without a
// build at that version — including ones the extension stopped publishing —
// are skipped; it is an error only when nothing matches at all.
func processTask(ctx context.Context, qc, dl *http.Client, spec extensionSpec, fallbackPlatforms []string, root *os.Root, t *task, u *ui) {
	t.setQuerying()
	ext, err := queryExtension(ctx, qc, spec.ID)
	if err != nil {
		t.finish("", err)
		return
	}
	canonical := ext.Publisher.PublisherName + "." + ext.ExtensionName
	// The response is untrusted input; its fields end up in filesystem paths.
	if !validID(canonical) {
		t.finish("", fmt.Errorf("marketplace returned a suspicious extension identity %q", canonical))
		return
	}
	t.setCanonical(canonical)

	anchor, err := anchorVersion(ext.Versions, spec.Version)
	if err != nil {
		t.finish("", err)
		return
	}
	platforms := spec.Platforms
	if len(platforms) == 0 {
		platforms = fallbackPlatforms
	}

	matched := 0
	for _, p := range platforms {
		if err := ctx.Err(); err != nil {
			t.finish(anchor, err)
			return
		}
		v, ok := pick(ext.Versions, p, anchor)
		if !ok {
			continue
		}
		matched++
		name := fileName(canonical, v.Version, p)
		if strings.ContainsAny(name, `/\`) {
			t.finish(anchor, fmt.Errorf("refusing suspicious file name %q built from marketplace metadata", name))
			return
		}
		t.addKeep(name)
		if st, err := root.Stat(name); err == nil {
			t.fileDone(st.Size(), false)
			u.logf("%-44s %-10s %s (up to date)", canonical, p, v.Version)
			continue
		}
		t.startFile(p, v.Version)
		n, err := download(ctx, dl, downloadURLs(v), root, name, t.progress)
		if err != nil {
			t.finish(anchor, fmt.Errorf("%s %s: %w", p, v.Version, err))
			return
		}
		t.fileDone(n, true)
		u.logf("%-44s %-10s %s (%s)", canonical, p, v.Version, formatBytes(n))
	}
	if matched == 0 {
		t.finish(anchor, fmt.Errorf("version %s is not published for any of: %s", anchor, strings.Join(platforms, ", ")))
		return
	}
	t.finish(anchor, nil)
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
