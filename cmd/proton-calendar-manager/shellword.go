package main

import (
	"path/filepath"
	"strings"
)

// The recovery command is text for the Operator to paste into a shell, so
// the configuration path in it is quoted for that shell, and it is made absolute:
// the Operator's terminal is not in the directory the client started the Server
// in. The Server cannot know which shell the Operator uses.
//
//   - Unix: POSIX single quotes, which every Bourne-family shell (sh, bash, dash,
//     zsh) reads literally; an apostrophe is closed out and escaped ('\'').
//   - Windows: double quotes, which PowerShell and cmd.exe both read, as long as
//     the path has no $, ` or % (PowerShell and cmd.exe expand those inside double
//     quotes). A path that has one is given in PowerShell's single quotes, with
//     apostrophes doubled; cmd.exe cannot run that form. Windows paths cannot
//     contain a double quote.
//
// A path made only of safe characters is not quoted at all, so the usual command
// stays readable. What was tested is in shellword_test.go: the Unix words by real
// shells; the Windows words as text only.

const (
	posixSafe   = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"
	windowsSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@+=:./\\-"
)

func shellWord(goos, s string) string {
	safe := posixSafe
	if goos == "windows" {
		safe = windowsSafe
	}
	if s != "" && strings.Trim(s, safe) == "" {
		return s
	}
	if goos == "windows" {
		if !strings.ContainsAny(s, "$`%") {
			return `"` + s + `"`
		}
		return `'` + strings.ReplaceAll(s, `'`, `''`) + `'`
	}
	return `'` + strings.ReplaceAll(s, `'`, `'\''`) + `'`
}

// loginCommandFor is the exact command that signs the Operator in: the
// program, `login`, and --config when this instance was started with one. The
// program is named as the installer puts it on PATH.
func loginCommandFor(goos, configPath string) string {
	c := serverName + " login"
	if configPath != "" {
		c += " --config " + shellWord(goos, configPath)
	}
	return c
}

// absConfigPath is the configuration path as the Server read it, made absolute
// against its own working directory. An empty path (the default location, which
// every command finds the same way) stays empty.
func absConfigPath(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}
