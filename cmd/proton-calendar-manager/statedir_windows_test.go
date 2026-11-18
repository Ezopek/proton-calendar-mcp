//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/config"
)

// These tests run only on Windows and use the real resolver, real directories and
// real directory junctions (mklink /J needs no elevated privilege). They are the
// native evidence for the state-directory rule; the same rule's tests in
// statedir_test.go use a fake file system and prove nothing about the Windows API.
//
// A junction that cannot be created is a failure, not a skip: a runner that
// cannot make one cannot show that the rule holds.

// junction makes link a directory junction to target, with the supported
// command that every Windows has.
func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %s %s: %v\n%s", link, target, err, out)
	}
	t.Cleanup(func() { _ = os.Remove(link) }) // removes the junction, never its target
}

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func realOf(t *testing.T, p string) string {
	t.Helper()
	r, err := resolveExisting(p)
	if err != nil {
		t.Fatalf("resolveExisting(%s): %v", p, err)
	}
	return r
}

func sameWindowsPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func isEmptyDir(t *testing.T, p string) bool {
	t.Helper()
	entries, err := os.ReadDir(p)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries) == 0
}

func TestTheRealResolverFollowsAJunctionAndKeepsTheMissingTail(t *testing.T) {
	base := t.TempDir()
	plain := mkdir(t, filepath.Join(base, "plain"))
	target := mkdir(t, filepath.Join(base, "target"))
	link := filepath.Join(base, "link")
	junction(t, link, target)

	// Go's own resolver leaves the junction where it is; recorded so the CI log shows the reason for the fix.
	if viaGo, err := filepath.EvalSymlinks(link); err == nil {
		t.Logf("filepath.EvalSymlinks(junction) = %q (the junction's own name: %v)", viaGo, sameWindowsPath(viaGo, filepath.Join(realOf(t, base), "link")))
	}

	wantTarget := realOf(t, target)
	if got := realOf(t, link); !sameWindowsPath(got, wantTarget) {
		t.Fatalf("an existing junction resolved to %q, want its target %q", got, wantTarget)
	}
	if got := realOf(t, link); sameWindowsPath(got, filepath.Join(realOf(t, base), "link")) {
		t.Fatalf("the junction was not followed: %q", got)
	}
	if got, want := realOf(t, filepath.Join(link, "a", "b")), filepath.Join(wantTarget, "a", "b"); !sameWindowsPath(got, want) {
		t.Fatalf("a missing tail under a junction resolved to %q, want %q", got, want)
	}
	// control: an ordinary directory resolves to itself, long names and all, with its missing tail
	wantPlain := filepath.Join(realOf(t, base), "plain")
	if got := realOf(t, plain); !sameWindowsPath(got, wantPlain) {
		t.Fatalf("an ordinary directory resolved to %q, want %q", got, wantPlain)
	}
	if got := realOf(t, filepath.Join(plain, "x", "y")); !sameWindowsPath(got, filepath.Join(wantPlain, "x", "y")) {
		t.Fatalf("an ordinary directory with a missing tail resolved to %q", got)
	}
	// a junction whose target is gone cannot be judged
	gone := filepath.Join(base, "gone")
	goneLink := filepath.Join(base, "gonelink")
	mkdir(t, gone)
	junction(t, goneLink, gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveExisting(filepath.Join(goneLink, "x")); err == nil {
		t.Fatalf("a dangling junction resolved to %q", got)
	}
}

func TestAStateDirectoryReachedThroughAJunctionIsJudgedWhereItLeads(t *testing.T) {
	base := t.TempDir()
	profile := mkdir(t, filepath.Join(base, "profile"))
	outside := mkdir(t, filepath.Join(base, "outside")) // not under the profile
	inner := mkdir(t, filepath.Join(profile, "real"))
	toOutside := filepath.Join(profile, "to-outside")
	toInner := filepath.Join(profile, "to-inner")
	junction(t, toOutside, outside)
	junction(t, toInner, inner)
	env := stateEnv{platform: config.Platform{GOOS: "windows", UserHomeDir: func() (string, error) { return profile, nil }}}

	t.Run("an ordinary directory in the profile (control)", func(t *testing.T) {
		state := filepath.Join(profile, "state")
		got, err := prepareStateDir(state, env)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(state); err != nil || !sameWindowsPath(got, filepath.Join(realOf(t, profile), "state")) {
			t.Fatalf("%q %v", got, err)
		}
	})
	t.Run("an existing junction out of the profile used as the state directory", func(t *testing.T) {
		if _, err := prepareStateDir(toOutside, env); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Fatalf("accepted: %v", err)
		}
		if !isEmptyDir(t, outside) {
			t.Fatal("something was created outside the profile")
		}
	})
	t.Run("a missing tail under a junction out of the profile", func(t *testing.T) {
		if _, err := prepareStateDir(filepath.Join(toOutside, "new-state", "deeper"), env); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Fatalf("accepted: %v", err)
		}
		if !isEmptyDir(t, outside) {
			t.Fatal("something was created outside the profile")
		}
	})
	t.Run("a junction that stays inside the profile (control)", func(t *testing.T) {
		state := filepath.Join(toInner, "s")
		got, err := prepareStateDir(state, env)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(inner, "s")); err != nil || !sameWindowsPath(got, filepath.Join(realOf(t, inner), "s")) {
			t.Fatalf("%q %v", got, err)
		}
	})
	t.Run("the profile itself reached through a junction", func(t *testing.T) {
		viaLink := filepath.Join(base, "profile-link")
		junction(t, viaLink, profile)
		linked := stateEnv{platform: config.Platform{GOOS: "windows", UserHomeDir: func() (string, error) { return viaLink, nil }}}
		if _, err := prepareStateDir(filepath.Join(viaLink, "state2"), linked); err != nil {
			t.Fatalf("a state directory in a profile that is itself a junction (control): %v", err)
		}
		if _, err := prepareStateDir(filepath.Join(viaLink, "to-outside", "x"), linked); err == nil {
			t.Fatal("a junction out of a profile that is itself a junction was accepted")
		}
		if !isEmptyDir(t, outside) {
			t.Fatal("something was created outside the profile")
		}
	})
}

// The reviewer's own example, end to end through serve: a junction in the profile
// to the shared Public directory. Nothing may be created in Public, and the fake
// Backend must not be started.
func TestServeRefusesAJunctionToPublicBeforeAnything(t *testing.T) {
	public := os.Getenv("PUBLIC")
	if public == "" {
		public = `C:\Users\Public`
	}
	if st, err := os.Stat(public); err != nil || !st.IsDir() {
		t.Fatalf("this host has no shared Public directory at %q: %v", public, err)
	}
	f := newFixture(t, fixtureOpts{})
	profile := mkdir(t, filepath.Join(t.TempDir(), "profile"))
	link := filepath.Join(profile, "state-link")
	junction(t, link, public)
	leaked := filepath.Join(public, "pcm-test-"+strconv.Itoa(os.Getpid()))
	t.Cleanup(func() { _ = os.RemoveAll(leaked) }) // only matters if the rule failed

	d := depsFor(t, f)
	d.platform.UserHomeDir = func() (string, error) { return profile, nil }
	for name, state := range map[string]string{
		"existing junction as state_dir": link,
		"missing tail under a junction":  filepath.Join(link, filepath.Base(leaked)),
	} {
		writeConfig(t, f, "profile = \"main\"\ndefault_zone = \"UTC\"\nstate_dir = '"+state+"'\nbackend_path = '"+f.backend+"'\n")
		var stderr strings.Builder
		s, code := newServing([]string{"--config", f.config}, &stderr, d)
		if s != nil || code != exitFailure || !strings.Contains(stderr.String(), "outside") {
			t.Fatalf("%s: exit %d, stderr %q", name, code, stderr.String())
		}
		if _, err := os.Stat(leaked); err == nil {
			t.Fatalf("%s: a directory was created in Public", name)
		}
	}
	if len(f.starts()) != 0 {
		t.Fatalf("the Backend was started: %v", f.starts())
	}
	// control: the same configuration with a state directory in the profile serves
	writeConfig(t, f, "profile = \"main\"\ndefault_zone = \"UTC\"\nstate_dir = '"+filepath.Join(profile, "state")+"'\nbackend_path = '"+f.backend+"'\n")
	if s, code := newServing([]string{"--config", f.config}, &strings.Builder{}, d); s == nil {
		t.Fatalf("control: exit %d", code)
	}
}
