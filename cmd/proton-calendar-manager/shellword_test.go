package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The command that `auth_required` tells the Operator to run is pasted into a
// shell, so the configuration path in it has to reach the program as the very
// same path: spaces, apostrophes, `$name`, backslashes, globs and the rest of
// the shell's own syntax must not change it. On Unix that is single-quoting, and
// it is tested by letting real shells parse the words. On Windows the shell is
// PowerShell or cmd.exe and cannot be run here: those forms are checked as text
// only, and that limit is part of what is claimed.

var nastyPaths = []string{
	"/home/me/config.toml",
	"/home/me/my config/config.toml",
	"/home/me/O'Neil/config.toml",
	"/home/me/pcm$story.toml",
	"/home/me/${HOME}/c.toml",
	"/home/me/$(touch pwned)/c.toml",
	"/home/me/`touch pwned`/c.toml",
	`/home/me/back\slash/c.toml`,
	"/home/me/star*/c?.toml",
	"/home/me/~tilde/c.toml",
	"/home/me/bang!/c.toml",
	"/home/me/a;b&c|d<e>f(g)h/c.toml",
	"/home/me/\"double\"/c.toml",
	"/home/me/new\nline/c.toml",
	"/home/me/tab\there/c.toml",
	"/home/me/-leading-dash.toml",
	"/home/me/ünïcode/配置.toml",
	"/home/me/" + hashDirName + "/config.toml",
	"",
}

const hashDirName = "abcd0123456789abcd0123456789abcd01"

func TestShellWordIsParsedBackIntactByRealShells(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells")
	}
	ran := 0
	for _, shell := range []string{"sh", "bash", "dash", "zsh"} {
		path, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		ran++
		for _, p := range nastyPaths {
			work := t.TempDir()
			cmd := exec.Command(path, "-c", "printf '%s\\0' "+shellWord("linux", p))
			cmd.Dir = work // a glob that matched anything would show up here
			must(t, os.WriteFile(filepath.Join(work, "star1"), nil, 0o600))
			out, err := cmd.Output()
			if err != nil {
				t.Errorf("%s %q: %v", shell, p, err)
				continue
			}
			if got := string(bytes.TrimSuffix(out, []byte{0})); got != p || bytes.Count(out, []byte{0}) != 1 {
				t.Errorf("%s: %q came back as %q", shell, p, out)
			}
			if _, err := os.Stat(filepath.Join(work, "pwned")); err == nil {
				t.Errorf("%s: %q ran a command", shell, p)
			}
		}
	}
	if ran == 0 {
		t.Fatal("no POSIX shell found to test with")
	}
}

// A safe path needs no quotes at all, so the usual command stays readable.
func TestSafePathsAreNotQuoted(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		if got := shellWord(goos, "/home/me/.config/proton-calendar-manager/config.toml"); got != "/home/me/.config/proton-calendar-manager/config.toml" {
			t.Errorf("%s: %q", goos, got)
		}
	}
	if got := shellWord("windows", `C:\Users\me\config.toml`); got != `C:\Users\me\config.toml` {
		t.Errorf("%q", got)
	}
	// a backslash is the escape character of a POSIX shell, so a path with one is quoted there
	if got := shellWord("linux", `C:\Users\me\config.toml`); got != `'C:\Users\me\config.toml'` {
		t.Errorf("%q", got)
	}
}

// Windows: text only. Double quotes work in PowerShell and in cmd.exe for any
// path without $, ` or %; those three need PowerShell's single quotes, which cmd.exe does not
// understand. Nothing here was run in either shell.
func TestWindowsWordsAreChosenByWhatTheTwoShellsDoWithThem(t *testing.T) {
	for p, want := range map[string]string{
		`C:\Users\me\My Config\config.toml`: `"C:\Users\me\My Config\config.toml"`,
		`C:\Users\O'Neil\config.toml`:       `"C:\Users\O'Neil\config.toml"`,
		`C:\Users\me\a&b (c)\config.toml`:   `"C:\Users\me\a&b (c)\config.toml"`,
		`C:\Users\me\$home\config.toml`:     `'C:\Users\me\$home\config.toml'`,
		"C:\\Users\\me\\a`b\\config.toml":   "'C:\\Users\\me\\a`b\\config.toml'",
		`C:\Users\me\%APPDATA%\c.toml`:      `'C:\Users\me\%APPDATA%\c.toml'`,
		`C:\Users\O'Neil\$x\c.toml`:         `'C:\Users\O''Neil\$x\c.toml'`,
	} {
		if got := shellWord("windows", p); got != want {
			t.Errorf("%q: got %s, want %s", p, got, want)
		}
	}
}

func TestTheLoginCommandNamesTheProgramAndTheConfigurationOnceQuoted(t *testing.T) {
	if got := loginCommandFor("linux", ""); got != "proton-calendar-manager login" {
		t.Fatalf("%q", got)
	}
	if got := loginCommandFor("linux", "/home/me/O'Neil/c.toml"); got != `proton-calendar-manager login --config '/home/me/O'\''Neil/c.toml'` {
		t.Fatalf("%q", got)
	}
	if got := loginCommandFor("windows", `C:\Users\me\My Config\c.toml`); got != `proton-calendar-manager login --config "C:\Users\me\My Config\c.toml"` {
		t.Fatalf("%q", got)
	}
}

// A relative --config is made absolute for the command: the Operator's terminal
// is not in the directory the client started the Server in.
func TestARelativeConfigurationIsNamedByItsAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	must(t, os.Mkdir(filepath.Join(dir, "conf"), 0o700))
	got := absConfigPath("conf/pcm.toml")
	if !filepath.IsAbs(got) || !strings.HasSuffix(got, filepath.Join("conf", "pcm.toml")) {
		t.Fatalf("%q", got)
	}
	// the same directory, whichever way the platform spells it (a Windows temp
	// directory has a short and a long name)
	want, err := realPath(filepath.Join(dir, "conf"))
	must(t, err)
	if have, err := realPath(filepath.Dir(got)); err != nil || have != want {
		t.Fatalf("%q leads to %q (%v), want %q", got, have, err, want)
	}
	if absConfigPath("") != "" {
		t.Fatal("the default location must stay unnamed")
	}
	if abs := filepath.Join(dir, "x.toml"); absConfigPath(abs) != abs {
		t.Fatal("an absolute path changed")
	}
}
