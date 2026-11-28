package main

import (
	"fmt"
	"strings"
)

// Values of the config "dependencies" setting.
const (
	dependenciesWarn   = "warn"
	dependenciesIgnore = "ignore"
	dependenciesError  = "error"
)

// splitIDs parses the comma-separated extension ID lists the marketplace uses
// in version properties.
func splitIDs(s string) []string {
	var ids []string
	for _, id := range strings.Split(s, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// missingDependencies describes, for every successfully resolved extension,
// the extensions it depends on or bundles as an extension pack that the config
// does not list: installing from the mirror would stall on those. Extensions
// published by "vscode" ship with VS Code itself and are never reported.
func missingDependencies(cfg *config, tasks []*task) []string {
	listed := make(map[string]bool, len(cfg.Extensions))
	for _, e := range cfg.Extensions {
		listed[strings.ToLower(e.ID)] = true
	}
	var missing []string
	for _, t := range tasks {
		if !t.ok {
			continue
		}
		report := func(ids []string, format string) {
			for _, dep := range ids {
				key := strings.ToLower(dep)
				if listed[key] || strings.HasPrefix(key, "vscode.") {
					continue
				}
				missing = append(missing, fmt.Sprintf(format, t.id, dep))
			}
		}
		report(t.requires, "%s depends on %s, which is not in the config")
		report(t.bundles, "%s is an extension pack including %s, which is not in the config")
	}
	return missing
}
