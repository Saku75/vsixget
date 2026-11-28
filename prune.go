package main

import (
	"cmp"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// ownedVersion reports whether a file name belongs to the extension id —
// "<id>-<version>[@<platform>].vsix" or its .part temp file, compared
// case-insensitively — and returns the version it carries. The version must
// start with a digit, which keeps an extension whose ID extends another's
// (pub.ext-tools vs pub.ext) from being claimed by the shorter one.
func ownedVersion(name, id string) (string, bool) {
	if len(name) <= len(id)+1 || !strings.EqualFold(name[:len(id)], id) || name[len(id)] != '-' {
		return "", false
	}
	rest := name[len(id)+1:]
	lower := strings.ToLower(rest)
	switch {
	case strings.HasSuffix(lower, ".vsix.part"):
		rest = rest[:len(rest)-len(".vsix.part")]
	case strings.HasSuffix(lower, ".vsix"):
		rest = rest[:len(rest)-len(".vsix")]
	default:
		return "", false
	}
	if rest == "" || rest[0] < '0' || rest[0] > '9' {
		return "", false
	}
	version, _, _ := strings.Cut(rest, "@")
	return version, true
}

// listFiles returns the names of the files in the output directory; root may
// be nil (a check against a directory that does not exist yet).
func listFiles(root *os.Root) []string {
	if root == nil {
		return nil
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// listVSIX returns the names of the .vsix files in the output directory.
func listVSIX(root *os.Root) []string {
	var names []string
	for _, name := range listFiles(root) {
		if strings.HasSuffix(strings.ToLower(name), ".vsix") {
			names = append(names, name)
		}
	}
	return names
}

// previousVersion returns the newest version of the extension among the
// already mirrored files, or "" when there is none or the target version is
// among them — so it is non-empty exactly when this run moves the mirror from
// another version to the target.
func previousVersion(existing []string, id, target string) string {
	prev := ""
	for _, name := range existing {
		v, ok := ownedVersion(name, id)
		if !ok {
			continue
		}
		if v == target {
			return ""
		}
		if prev == "" || compareVersions(v, prev) > 0 {
			prev = v
		}
	}
	return prev
}

// compareVersions orders extension version strings: dot-separated components
// compare numerically, and a version without a pre-release suffix sorts after
// the same version with one. It only has to pick the newest of a few mirrored
// versions for display, not implement full semver.
func compareVersions(a, b string) int {
	aMain, aPre, _ := strings.Cut(a, "-")
	bMain, bPre, _ := strings.Cut(b, "-")
	aParts, bParts := strings.Split(aMain, "."), strings.Split(bMain, ".")
	for i := range max(len(aParts), len(bParts)) {
		var x, y int
		if i < len(aParts) {
			x, _ = strconv.Atoi(aParts[i])
		}
		if i < len(bParts) {
			y, _ = strconv.Atoi(bParts[i])
		}
		if c := cmp.Compare(x, y); c != 0 {
			return c
		}
	}
	switch {
	case aPre == bPre:
		return 0
	case aPre == "":
		return 1
	case bPre == "":
		return -1
	}
	return strings.Compare(aPre, bPre)
}

// pruneOutput removes .vsix and .vsix.part files that belong to a successfully
// fetched extension but are not among its current target files: old versions,
// dropped platforms, and stale temp files. Files of extensions that failed
// this run, or that are not in the config at all, are never touched. With
// dryRun it only reports what it would remove.
func pruneOutput(root *os.Root, tasks []*task, dryRun bool) ([]string, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		for _, t := range tasks {
			if !t.ok {
				continue
			}
			if _, owned := ownedVersion(name, t.id); !owned || t.keep[strings.ToLower(name)] {
				continue
			}
			if dryRun || root.Remove(name) == nil {
				removed = append(removed, name)
			}
			break
		}
	}
	return removed, nil
}
