package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// engineVersion is a concrete VS Code release: major, minor, patch.
type engineVersion [3]int

func (v engineVersion) String() string {
	return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2])
}

var engineVersionPattern = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

func parseEngineVersion(s string) (engineVersion, error) {
	m := engineVersionPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return engineVersion{}, fmt.Errorf("invalid VS Code version %q (expected major.minor.patch, e.g. 1.95.2)", s)
	}
	var v engineVersion
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, nil
}

// UnmarshalText lets a config decode "1.95.2" straight into an engineVersion.
func (v *engineVersion) UnmarshalText(text []byte) error {
	parsed, err := parseEngineVersion(string(text))
	if err != nil {
		return err
	}
	*v = parsed
	return nil
}

// engineRangePattern is the engines.vscode grammar VS Code accepts: an
// optional ^ or >= prefix and three components, each a number or "x".
var engineRangePattern = regexp.MustCompile(`^(\^|>=)?(\d+|x)\.(\d+|x)\.(\d+|x)(-.*)?$`)

// engineCompatible reports whether a VS Code release satisfies an extension
// version's engines.vscode constraint. It mirrors VS Code's own validator
// (extensionValidator.ts), so vsixget resolves the version that release of
// VS Code would install. Two deliberate simplifications: a missing constraint
// counts as compatible (VS Code would download the manifest to find out), and
// date suffixes such as "-20240101", which only gate Insiders builds, are
// ignored.
func engineCompatible(constraint string, v engineVersion) bool {
	constraint = strings.TrimSpace(constraint)
	if constraint == "" || constraint == "*" {
		return true
	}
	m := engineRangePattern.FindStringSubmatch(constraint)
	if m == nil {
		return false
	}
	caret, minimum := m[1] == "^", m[1] == ">="
	var base [3]int
	var exact [3]bool // the component must match exactly
	for i := range base {
		if c := m[i+2]; c != "x" {
			base[i], _ = strconv.Atoi(c)
			exact[i] = true
		}
	}
	if caret {
		if base[0] == 0 {
			exact[2] = false
		} else {
			exact[1], exact[2] = false, false
		}
	}

	// VS Code rejects constraints that do not pin a breaking-change boundary:
	// major.minor before 1.0.0, major after.
	if base[0] == 0 {
		if !exact[0] || !exact[1] {
			return false
		}
	} else if !exact[0] {
		return false
	}

	if minimum {
		for i := range base {
			if v[i] != base[i] {
				return v[i] > base[i]
			}
		}
		return true
	}

	// Anything written for 0.x is taken to work with 1.x, except exact pins.
	if v[0] == 1 && base[0] == 0 && !(exact[0] && exact[1] && exact[2]) {
		base = [3]int{1, 0, 0}
		exact = [3]bool{true, false, false}
	}
	for i := range base {
		if v[i] < base[i] {
			return false
		}
		if v[i] > base[i] {
			return !exact[i]
		}
	}
	return true
}
