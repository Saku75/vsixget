//go:build !windows

package main

import "os"

// enableVT is a no-op outside Windows: terminals there interpret ANSI escapes
// without being asked.
func enableVT(*os.File) bool { return true }
