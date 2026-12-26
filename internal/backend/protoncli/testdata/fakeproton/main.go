// Command fakeproton is a stand-in for the Backend in the health and sign-in
// tests, built from Go so it is a real executable on every platform. It
// understands these commands and never touches the network or reads a real
// credential:
//
//	version                          prints the version block
//	calendar settings calendars list the authenticated read behind health
//	calendar events create           the creation of an Event, answered by <exe>.create
//	calendar events update           the change of an Event, answered by <exe>.update
//	calendar events delete           the deletion of an Event, answered by <exe>.delete
//	account login | account logout   the Operator's sign-in and sign-out
//
// What it does is chosen by files next to it, named after its own path:
//
//	<exe>.version   the version to report (default 5.10.1)
//	<exe>.mode      for the read: ok (default) | expired | unsigned | hv | hv-refused |
//	                hv-browser | exit2 | exit:N | notjson | sleep:MS
//	<exe>.signin    for account login/logout: ok (default) | fail:N | pinned-interrupt
//	<exe>.create    for calendar events create: ok (default; one Event in the Calendar of --calendar=) |
//	                dryrun | two | other-calendar | bad-id | notjson | empty | huge | exit:N | sleep:MS
//	<exe>.update    for calendar events update: ok (default; the target as it was given, the split-off Series with --onwards) |
//	                dryrun | two | other-event | new-series | new-series-occurrence | notjson | empty | huge | exit:N | sleep:MS
//	<exe>.preview   for calendar events update --dry-run: ok (default; nothing to drop, no removed_exceptions) |
//	                removed (an edited and a cancelled Occurrence) | empty-list | bad-change | no-occurrence |
//	                not-dry | two | notjson | exit:N
//	<exe>.delete    for calendar events delete: ok (default; the target as it was given) |
//	                dryrun | two | other-event | notjson | empty | huge | exit:N | sleep:MS
//	<exe>.fixtures  the path of a fixture set written by tools/fixturerecord. When it is
//	                there, every command except version is answered from the manifest:
//	                the recorded stdout, stderr and exit status for that argv (the
//	                volatile flags --profile and --config do not count), or exit 67
//	                when nothing was recorded for it. This is the fake Backend of the
//	                server tier.
//
// The wordings of expired, unsigned, hv and hv-refused were taken from an earlier
// build of the Backend, each with exit status 2 as there. They were not
// re-recorded on v5.6.0 (that needs a signed-out session, and the recording only
// reads), so they are a model, not a recording.
//
// pinned-interrupt models what that earlier build does at a password prompt when
// interrupted (internal/cli/root.go, Execute; internal/ui/prompt.go, Secret): the
// prompt reads with the terminal's echo off and does not look at the context, the
// first interrupt only cancels that context (nothing visible happens), and the
// second ends the process at once with status 130, so the prompt's deferred
// restoration of the terminal never runs. The log gets a "first_interrupt" line.
//
// account login behaves like a terminal program: it prints a prompt, reads one
// line from its standard input (a pretend password) and says only how many bytes
// it read. Every start appends one JSON line to <exe>.log with the argv, the
// working directory, the names of its environment variables (and the values of
// HOME and XDG_CONFIG_HOME), and for sign-in the number of bytes read (never the
// bytes), so a test can tell how many times and with what the Backend was started.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/tools/fixturerecord"
)

func read(path, def string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return def
	}
	return strings.TrimSpace(string(b))
}

func record(exe string, fields map[string]any) {
	if f, err := os.OpenFile(exe+".log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		line, _ := json.Marshal(fields)
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	}
}

func main() {
	exe, _ := os.Executable()
	cwd, _ := os.Getwd()
	var names []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		names = append(names, k)
	}
	sort.Strings(names)
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "account" && (args[1] == "login" || args[1] == "logout") {
		signIn(exe, cwd, names, args)
		return
	}
	record(exe, map[string]any{"argv": args, "cwd": cwd, "env_names": names})
	switch {
	case len(args) == 1 && args[0] == "version":
		fmt.Printf("Version:   %s\nGo:        go1.27.0\nPlatform:  test/fake\nRevision:  000000000000\n", read(exe+".version", "5.10.1"))
	case read(exe+".fixtures", "") != "":
		replay(read(exe+".fixtures", ""), args)
	case len(args) >= 3 && strings.Join(args[:3], " ") == "calendar events create":
		create(exe, args)
	case len(args) >= 4 && strings.Join(args[:3], " ") == "calendar events update":
		update(exe, args)
	case len(args) >= 4 && strings.Join(args[:3], " ") == "calendar events delete":
		del(exe, args)
	case len(args) >= 4 && strings.Join(args[:4], " ") == "calendar settings calendars list":
		mode := read(exe+".mode", "ok")
		switch {
		case mode == "ok":
			fmt.Println(`[{"ID":"cal-1","Name":"Main"}]`)
		case mode == "expired": // internal/proton/errors.go, with a token-shaped line that must never be echoed
			fmt.Fprintln(os.Stderr, "Error: unauthorized: session expired (sk-0123456789abcdef)")
			os.Exit(2)
		case mode == "unsigned": // internal/app/app.go
			fmt.Fprintln(os.Stderr, "Profile \"main\" is not signed in.")
			fmt.Fprintln(os.Stderr, "  proton account login --profile main")
			os.Exit(2)
		case mode == "hv": // internal/cli/root.go, hvFinalError
			fmt.Fprintln(os.Stderr, "Proton wants to confirm you are human, and this run cannot wait while you do.")
			fmt.Fprintln(os.Stderr, "  solve https://verify.invalid/captcha?token=SECRET-LOOKING-TOKEN-0123456789")
			fmt.Fprintln(os.Stderr, "  then run the same command again with --verified SECRET-LOOKING-TOKEN-0123456789")
			os.Exit(2)
		case mode == "hv-browser": // internal/cli/root.go, hvFinalError: no page can be built for it
			fmt.Fprintln(os.Stderr, "Proton wants to confirm you are human by captcha, and that cannot be done from a terminal.")
			fmt.Fprintln(os.Stderr, "  sign in to your account in a browser once, then try again")
			os.Exit(2)
		case mode == "hv-refused":
			fmt.Fprintln(os.Stderr, "Proton did not accept the verification.")
			os.Exit(2)
		case mode == "exit2":
			fmt.Fprintln(os.Stderr, "something nobody classified (sk-0123456789abcdef)")
			os.Exit(2)
		case mode == "notjson":
			fmt.Println("this is not json")
		case strings.HasPrefix(mode, "exit:"):
			n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
			fmt.Fprintln(os.Stderr, "error: something failed (sk-0123456789abcdef)")
			os.Exit(n)
		case strings.HasPrefix(mode, "sleep:"):
			ms, _ := strconv.Atoi(strings.TrimPrefix(mode, "sleep:"))
			time.Sleep(time.Duration(ms) * time.Millisecond)
			fmt.Println(`[]`)
		default:
			os.Exit(66)
		}
	default:
		fmt.Printf("unexpected arguments %q\n", args)
		os.Exit(64)
	}
}

// replay answers from a fixture set: what was recorded, byte for byte.
func replay(dir string, args []string) {
	set, err := fixturerecord.Load(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake: the fixture set cannot be read:", err)
		os.Exit(66)
	}
	res, ok := set.Lookup(args)
	if !ok {
		fmt.Fprintf(os.Stderr, "fake: nothing recorded for %q\n", fixturerecord.Normalize(args))
		os.Exit(67)
	}
	_, _ = os.Stdout.Write(res.Stdout)
	_, _ = os.Stderr.Write(res.Stderr)
	os.Exit(res.Exit)
}

// signIn is `account login` and `account logout` as the Operator runs them: a
// prompt on the terminal, one line back, and a word about its length.
func signIn(exe, cwd string, names []string, args []string) {
	isChar := func(f *os.File) bool { fi, err := f.Stat(); return err == nil && fi.Mode()&os.ModeCharDevice != 0 }
	fields := map[string]any{"argv": args, "cwd": cwd, "env_names": names,
		"home": os.Getenv("HOME"), "xdg_config_home": os.Getenv("XDG_CONFIG_HOME"),
		"userprofile": os.Getenv("USERPROFILE"), "appdata": os.Getenv("APPDATA"),
		"stdin_chardev": isChar(os.Stdin), "stdout_chardev": isChar(os.Stdout)}
	mode := read(exe+".signin", "ok")
	if mode == "pinned-interrupt" {
		sig := make(chan os.Signal, 2)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-sig // the first: the context is cancelled, and nothing reads it
			record(exe, map[string]any{"event": "first_interrupt"})
			<-sig // the second: out, with no deferred function run
			os.Exit(130)
		}()
		restore := echoOff()
		defer restore() // as ReadPassword does; os.Exit above skips it
		fmt.Print("Password: ")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		return
	}
	if args[1] == "login" && !strings.HasPrefix(mode, "fail:") {
		fmt.Print("Password: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fields["stdin_bytes"] = len(strings.TrimRight(line, "\r\n"))
		fmt.Printf("\nsigned in (fake), %d bytes read\n", fields["stdin_bytes"])
	} else if args[1] == "logout" {
		fmt.Println("signed out (fake)")
	}
	record(exe, fields)
	if n, ok := strings.CutPrefix(mode, "fail:"); ok {
		code, _ := strconv.Atoi(n)
		fmt.Fprintln(os.Stderr, "Error: the fake sign-in failed")
		os.Exit(code)
	}
}

// create is `calendar events create` as the Backend prints it on success (recorded
// from v5.6.0: action, count, dry_run, ids as <calendar>/<event>, kind, name), or one of the
// ways it can end otherwise. The exit statuses are the Backend's (internal/cli/exit.go).
func create(exe string, args []string) {
	cal, title := "", ""
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--calendar="); ok {
			cal = v
		}
		if v, ok := strings.CutPrefix(a, "--title="); ok {
			title = v
		}
	}
	mode := read(exe+".create", "ok")
	out := func(dry bool, count int, ids ...string) {
		b, _ := json.Marshal(map[string]any{"action": "created", "count": count, "dry_run": dry, "ids": ids, "kind": "event", "name": title})
		fmt.Println(string(b))
	}
	switch {
	case mode == "ok":
		out(false, 1, cal+"/FakeEventId0123456789_-==")
	case mode == "dryrun":
		out(true, 1)
	case mode == "two":
		out(false, 2, cal+"/FakeEventId1==", cal+"/FakeEventId2==")
	case mode == "other-calendar":
		out(false, 1, "some-other-calendar/FakeEventId0123456789_-==")
	case mode == "bad-id":
		out(false, 1, cal+"/not an id")
	case mode == "notjson":
		fmt.Println("created")
	case mode == "empty":
	case mode == "huge":
		fmt.Println(strings.Repeat("x", 100<<10))
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		fmt.Fprintln(os.Stderr, "Error: the fake refused it (sk-0123456789abcdef)")
		os.Exit(n)
	case strings.HasPrefix(mode, "sleep:"):
		ms, _ := strconv.Atoi(strings.TrimPrefix(mode, "sleep:"))
		time.Sleep(time.Duration(ms) * time.Millisecond)
		out(false, 1, cal+"/FakeEventId0123456789_-==")
	default:
		os.Exit(66)
	}
}

// update is `calendar events update` as the Backend prints it on success (recorded from
// v5.6.0: the same confirmation as a creation, with the action updated and the target
// as it was given), or one of the ways it can end otherwise. The target is the first
// argument after the command.
func update(exe string, args []string) {
	target, title := args[3], ""
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--title="); ok {
			title = v
		}
	}
	if slices.Contains(args, "--dry-run") {
		preview(exe, target, title)
		return
	}
	mode := read(exe+".update", "ok")
	out := func(dry bool, count int, ids ...string) {
		b, _ := json.Marshal(map[string]any{"action": "updated", "count": count, "dry_run": dry, "ids": ids, "kind": "event", "name": title})
		fmt.Println(string(b))
	}
	onwards := slices.Contains(args, "--onwards=true")
	cal, _, _ := strings.Cut(target, "/")
	switch {
	case mode == "ok" && onwards, mode == "new-series":
		// v5.9.0 and later: --onwards names the Series it split off, not the target
		out(false, 1, cal+"/FakeNewSeries0123456789_-==")
	case mode == "ok":
		out(false, 1, target)
	case mode == "new-series-occurrence":
		out(false, 1, cal+"/FakeNewSeries0123456789_-==@2026-12-01")
	case mode == "dryrun":
		out(true, 1, target)
	case mode == "two":
		out(false, 2, target, target)
	case mode == "other-event":
		out(false, 1, "some-other-calendar/FakeEventId0123456789_-==")
	case mode == "notjson":
		fmt.Println("updated")
	case mode == "empty":
	case mode == "huge":
		fmt.Println(strings.Repeat("x", 100<<10))
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		fmt.Fprintln(os.Stderr, "Error: the fake refused it (sk-0123456789abcdef)")
		os.Exit(n)
	case strings.HasPrefix(mode, "sleep:"):
		ms, _ := strconv.Atoi(strings.TrimPrefix(mode, "sleep:"))
		time.Sleep(time.Duration(ms) * time.Millisecond)
		out(false, 1, target)
	default:
		os.Exit(66)
	}
}

// preview is `calendar events update --dry-run` (recorded on v5.10.1: the confirmation with
// dry_run true and, when the change would drop changes made to single Occurrences, their
// list as removed_exceptions).
func preview(exe, target, title string) {
	mode := read(exe+".preview", "ok")
	m := map[string]any{"action": "updated", "count": 1, "dry_run": true, "ids": []string{target}, "kind": "event", "name": title, "occurrences": 3}
	removed := []map[string]string{{"occurrence": "2028-01-12T09:00", "change": "edited"}, {"occurrence": "2028-01-19T09:00", "change": "cancelled"}}
	switch {
	case mode == "ok":
	case mode == "removed":
		m["removed_exceptions"] = removed
	case mode == "empty-list":
		m["removed_exceptions"] = []map[string]string{}
	case mode == "bad-change":
		m["removed_exceptions"] = []map[string]string{{"occurrence": "2028-01-12T09:00", "change": "moved"}}
	case mode == "no-occurrence":
		m["removed_exceptions"] = []map[string]string{{"change": "edited"}}
	case mode == "not-dry":
		m["dry_run"] = false
	case mode == "two":
		m["ids"] = []string{target, target}
	case mode == "notjson":
		fmt.Println("updated")
		return
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		fmt.Fprintln(os.Stderr, "Error: the fake refused it (sk-0123456789abcdef)")
		os.Exit(n)
	default:
		os.Exit(66)
	}
	b, _ := json.Marshal(m)
	fmt.Println(string(b))
}

// del is `calendar events delete` as the Backend prints it on success (recorded from
// v5.6.0: the confirmation of a creation, with the action deleted and the target as it
// was given), or one of the ways it can end otherwise. The target is the first argument
// after the command.
func del(exe string, args []string) {
	target := args[3]
	mode := read(exe+".delete", "ok")
	out := func(dry bool, count int, ids ...string) {
		b, _ := json.Marshal(map[string]any{"action": "deleted", "count": count, "dry_run": dry, "ids": ids, "kind": "event", "name": "x"})
		fmt.Println(string(b))
	}
	switch {
	case mode == "ok":
		out(false, 1, target)
	case mode == "dryrun":
		out(true, 1, target)
	case mode == "two":
		out(false, 2, target, target)
	case mode == "other-event":
		out(false, 1, "some-other-calendar/FakeEventId0123456789_-==")
	case mode == "notjson":
		fmt.Println("deleted")
	case mode == "empty":
	case mode == "huge":
		fmt.Println(strings.Repeat("x", 100<<10))
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		fmt.Fprintln(os.Stderr, "Error: the fake refused it (sk-0123456789abcdef)")
		os.Exit(n)
	case strings.HasPrefix(mode, "sleep:"):
		ms, _ := strconv.Atoi(strings.TrimPrefix(mode, "sleep:"))
		time.Sleep(time.Duration(ms) * time.Millisecond)
		out(false, 1, target)
	default:
		os.Exit(66)
	}
}
