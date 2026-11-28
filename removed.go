package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// removedListURL is Microsoft's public record of extensions removed from the
// Marketplace. A variable so tests can point it at a fake server.
var removedListURL = "https://raw.githubusercontent.com/microsoft/vsmarketplace/main/RemovedPackages.md"

// Values of the config "removed" setting.
const (
	removedBlock  = "block"
	removedWarn   = "warn"
	removedIgnore = "ignore"
)

// removal is one entry of the removed-extensions list.
type removal struct {
	id     string // as listed
	date   string // as listed, M/D/YYYY
	reason string // the list's "Type" column, e.g. "Malware"
}

// flagged reports whether the extension was removed for cause. Extensions
// withdrawn at their publisher's own request or as deprecated are no threat to
// anyone holding a copy; every other reason — including ones this code has
// never seen — is taken as a reason not to mirror the extension.
func (r removal) flagged() bool {
	reason := strings.ToLower(r.reason)
	for _, benign := range []string{"owner request", "publisher request", "deprecated"} {
		if strings.Contains(reason, benign) {
			return false
		}
	}
	return true
}

func (r removal) String() string {
	return fmt.Sprintf("removed from the marketplace on %s (%s)", r.date, r.reason)
}

// removedList maps lowercased extension IDs to their removal.
type removedList map[string]removal

func (l removedList) lookup(id string) (removal, bool) {
	r, ok := l[strings.ToLower(id)]
	return r, ok
}

// parseRemovedList reads the Markdown table of the removed-extensions list,
// rows of "| Extension Identifier | Removal Date | Type |". The file is edited
// by hand: spacing varies and the trailing pipe is sometimes missing.
func parseRemovedList(r io.Reader) (removedList, error) {
	list := make(removedList)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 3 {
			continue
		}
		entry := removal{
			id:     strings.TrimSpace(cells[0]),
			date:   strings.TrimSpace(cells[1]),
			reason: strings.TrimSpace(cells[2]),
		}
		if !validID(entry.id) || entry.date == "" || entry.reason == "" {
			continue // header, separator, or a row this parser does not understand
		}
		// An extension can be listed more than once. A removal for cause
		// outweighs a benign one; otherwise the first (newest) entry stands.
		key := strings.ToLower(entry.id)
		if prev, dup := list[key]; dup && (prev.flagged() || !entry.flagged()) {
			continue
		}
		list[key] = entry
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errors.New("the removed-extensions list has no entries; its format may have changed")
	}
	return list, nil
}

// fetchRemovedList downloads and parses the removed-extensions list.
func fetchRemovedList(ctx context.Context, c *http.Client) (removedList, error) {
	return withRetry(ctx, nil, func() (removedList, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, removedListURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "vsixget/"+version)
		resp, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, newStatusError("fetching the removed-extensions list", resp)
		}
		return parseRemovedList(io.LimitReader(resp.Body, 16<<20))
	})
}

// purgeBlocked deletes every file of the extensions this run blocked as
// removed for cause: any version, any platform, temp files included. With
// dryRun it only reports what it would delete.
func purgeBlocked(root *os.Root, tasks []*task, dryRun bool) []string {
	var purged []string
	for _, name := range listFiles(root) {
		for _, t := range tasks {
			if !t.blocked {
				continue
			}
			if _, owned := ownedVersion(name, t.id); !owned {
				continue
			}
			if dryRun || root.Remove(name) == nil {
				purged = append(purged, name)
			}
			break
		}
	}
	return purged
}

// strayRemoved describes .vsix files in the output directory that belong to
// an extension removed for cause but not listed in the config — leftovers of
// an entry that was deleted from the config, say. vsixget never touches files
// it does not manage, so these are only pointed out.
func strayRemoved(root *os.Root, cfg *config, removed removedList) []string {
	var strays []string
	for _, name := range listVSIX(root) {
		managed := false
		for _, e := range cfg.Extensions {
			if _, ok := ownedVersion(name, e.ID); ok {
				managed = true
				break
			}
		}
		if managed {
			continue
		}
		// Prefer the longest matching ID, should one removed ID extend another.
		var match removal
		for _, rm := range removed {
			if _, ok := ownedVersion(name, rm.id); ok && rm.flagged() && len(rm.id) > len(match.id) {
				match = rm
			}
		}
		if match.id != "" {
			strays = append(strays, fmt.Sprintf("%s belongs to %s, %s; the config does not list it, so delete the file yourself",
				name, match.id, match))
		}
	}
	return strays
}
