package main

import (
	"io/fs"
	"os"
	"strings"
)

// pruneOutput removes .vsix and .vsix.part files that belong to a successfully
// fetched extension but are not among its current target files: old versions,
// dropped platforms, and stale temp files. Files of extensions that failed
// this run, or that are not in the config at all, are never touched.
func pruneOutput(root *os.Root, tasks []*task) ([]string, error) {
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
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".vsix") && !strings.HasSuffix(lower, ".vsix.part") {
			continue
		}
		for _, t := range tasks {
			if !t.ok || !t.ownsFile(lower) || t.keep[lower] {
				continue
			}
			if err := root.Remove(name); err == nil {
				removed = append(removed, name)
			}
			break
		}
	}
	return removed, nil
}

// ownsFile reports whether a (lowercased) filename belongs to this task's
// extension: "<id>-<version…>" where the version starts with a digit. The
// digit requirement keeps an extension whose ID extends another's
// (pub.ext-tools vs pub.ext) from being claimed by the shorter one.
func (t *task) ownsFile(lower string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	rest, ok := strings.CutPrefix(lower, strings.ToLower(t.id)+"-")
	return ok && rest != "" && rest[0] >= '0' && rest[0] <= '9'
}
