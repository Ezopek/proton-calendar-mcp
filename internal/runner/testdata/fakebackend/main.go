// Command fakebackend is a stand-in for the Backend used by tests on every
// platform (it is built from Go, so it is a real .exe on Windows too). It only
// understands the argument "version". What it does is chosen by a file named
// <its own path>.mode next to it: the first line is the mode, the second an
// optional parameter. It never touches the network and never reads credentials.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func versionBlock(token string) string {
	return "Version:   " + token + "\nGo:        go1.27.0\nPlatform:  test/fake\nRevision:  000000000000\n"
}

// lingerUntilStopped is the grandchild: it keeps the inherited output pipes (and
// its own executable image) open until the test creates <exe>.stop, or for at
// most ten seconds, and then records that it is done in <exe>.grandchild.exited.
// A test must not remove the executable's directory before that file exists:
// Windows cannot delete the image of a running process.
func lingerUntilStopped(exe string) {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(exe + ".stop"); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = os.WriteFile(exe+".grandchild.exited", []byte("done\n"), 0o644)
}

func main() {
	if len(os.Args) != 2 || os.Args[1] != "version" {
		fmt.Printf("unexpected arguments %q\n", os.Args[1:])
		os.Exit(64)
	}
	exe, _ := os.Executable()
	if os.Getenv("FAKE_GRANDCHILD") == "1" {
		lingerUntilStopped(exe)
		return
	}
	raw, err := os.ReadFile(exe + ".mode")
	if err != nil {
		fmt.Fprintln(os.Stderr, "no mode file:", err)
		os.Exit(65)
	}
	lines := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)
	mode, param := lines[0], ""
	if len(lines) == 2 {
		param = strings.TrimSpace(lines[1])
	}
	switch mode {
	case "version":
		fmt.Print(versionBlock(param))
	case "exit":
		n, _ := strconv.Atoi(param)
		fmt.Fprintln(os.Stderr, "fake failure with a secret-looking token sk-0123456789")
		os.Exit(n)
	case "noversion":
		fmt.Print("hello\nGo: go1.27.0\n")
	case "dupversion":
		fmt.Print(versionBlock("5.1.0-ezop.1") + "Version:   5.1.0-ezop.2\n")
	case "huge":
		chunk := strings.Repeat("x", 1023) + "\n"
		for i := 0; i < 1024; i++ {
			fmt.Print(chunk)
		}
		fmt.Print(versionBlock(param))
	case "hang":
		time.Sleep(30 * time.Second)
	case "grandchild":
		// A child that keeps the inherited output pipes open after we exit.
		cmd := exec.Command(exe, "version")
		cmd.Env = append(os.Environ(), "FAKE_GRANDCHILD=1")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err == nil {
			// Tell the test who the grandchild is, so that the test can end it.
			_ = os.WriteFile(exe+".grandchild.pid", []byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
		}
		fmt.Print(versionBlock(param))
	case "dump":
		fmt.Print(versionBlock(param))
		for i, a := range os.Args[1:] {
			fmt.Printf("ARG[%d]=%s\n", i, a)
		}
		cwd, _ := os.Getwd()
		fmt.Printf("CWD=%s\n", cwd)
		env := os.Environ()
		sort.Strings(env)
		for _, e := range env {
			fmt.Printf("ENV=%s\n", e)
		}
		home := os.Getenv("HOME")
		if home == "" {
			home = os.Getenv("USERPROFILE")
		}
		proof := filepath.Join(home, "proof.txt")
		if err := os.WriteFile(proof, []byte("written by the fake backend\n"), 0o600); err != nil {
			fmt.Printf("WRITE_ERROR=%v\n", err)
		} else {
			fmt.Printf("WROTE=%s\n", proof)
		}
		b, err := io.ReadAll(os.Stdin)
		fmt.Printf("STDIN_BYTES=%d STDIN_ERR=%v\n", len(b), err)
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", mode)
		os.Exit(66)
	}
}
