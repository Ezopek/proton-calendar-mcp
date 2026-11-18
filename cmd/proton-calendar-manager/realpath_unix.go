//go:build !windows

package main

import "path/filepath"

// realPath is where an existing path really leads, through symbolic links.
func realPath(p string) (string, error) { return filepath.EvalSymlinks(p) }
