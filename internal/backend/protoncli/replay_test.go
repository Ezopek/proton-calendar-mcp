package protoncli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

// The server-tier fake Backend replays a fixture manifest.
// The input here is synthetic: invented identifiers and a reserved test domain,
// nothing from Proton.

const readArgv = "calendar settings calendars list --profile=main --config=/not/the/real/path --output=json --quiet=true --no-input=true --no-log=true --limit=1 --confirm=mutations=deny"

// withManifest records the given runs, writes the set and points the rig's fake at it.
func withManifest(t *testing.T, r *rig, runs ...fixtureRun) *fixturerecord.Set {
	t.Helper()
	rec := fixturerecord.NewRecorder()
	for _, run := range runs {
		if err := rec.Record(strings.Fields(run.argv), []byte(run.stdout), []byte(run.stderr), run.exit); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "fixtures")
	if err := rec.Write(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.exe+".fixtures", []byte(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	set, err := fixturerecord.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

type fixtureRun struct {
	argv, stdout, stderr string
	exit                 int
}

func TestTheFakeReplaysTheManifestThroughTheAdapter(t *testing.T) {
	list := fixtureRun{readArgv, `[{"ID":"c3ludGgtY2FsLWlkLTAwMDEtYWJjZGVm","Name":"Synthetic Calendar","Owner":"carol@mail.synthetic.test"}]`, "", 0}

	r := newRig(t, "")
	withManifest(t, r, list)
	st, err := r.check(t, 30*time.Second)
	if err != nil || !st.Usable {
		t.Fatalf("a recorded list did not replay as a usable session: %+v %v", st, err)
	}
	if argv, _ := r.starts(t); len(argv) != 2 || argv[1][0] != "calendar" {
		t.Fatalf("starts: %v", argv)
	}

	// A recorded failure replays with its exit status and its words.
	r = newRig(t, "")
	list.exit, list.stdout, list.stderr = 2, "", "Error: unauthorized: session expired\n"
	withManifest(t, r, list)
	st, err = r.check(t, 30*time.Second)
	if err != nil || st.Usable || st.Reason != "auth_required" {
		t.Fatalf("a recorded exit 2 did not replay as auth_required: %+v %v", st, err)
	}
}

func TestTheFakeAnswersExactlyWhatWasRecorded(t *testing.T) {
	r := newRig(t, "")
	set := withManifest(t, r,
		fixtureRun{readArgv, `{"id":"c3ludGgtY2FsLWlkLTAwMDEtYWJjZGVm","name":"Synthetic Calendar"}`, "note: synthetic\n", 3})
	want, ok := set.Lookup(strings.Fields(readArgv))
	if !ok {
		t.Fatal("the recorded argv is not in the set")
	}
	if strings.Contains(string(want.Stdout), "Synthetic Calendar") {
		t.Fatalf("the manifest was not scrubbed: %s", want.Stdout)
	}

	run := func(args ...string) (stdout, stderr []byte, code int) {
		var o, e bytes.Buffer
		cmd := exec.Command(r.exe, args...)
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		var x *exec.ExitError
		if errors.As(err, &x) {
			code = x.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return o.Bytes(), e.Bytes(), code
	}
	// Volatile flags do not matter; everything else does.
	stdout, stderr, code := run(strings.Fields(strings.Replace(readArgv, "--profile=main", "--profile other", 1))...)
	if !bytes.Equal(stdout, want.Stdout) || !bytes.Equal(stderr, want.Stderr) || code != 3 {
		t.Errorf("replay differs: %q %q %d, want %q %q 3", stdout, stderr, code, want.Stdout, want.Stderr)
	}
	if _, stderr, code = run(strings.Fields(strings.Replace(readArgv, "--limit=1", "--limit=2", 1))...); code != 67 || !strings.Contains(string(stderr), "nothing recorded") {
		t.Errorf("an unrecorded argv: exit %d %q", code, stderr)
	}
	// version is still the gate's, not the manifest's.
	if out, _, code := run("version"); code != 0 || !strings.Contains(string(out), "Version:") {
		t.Errorf("version: %d %q", code, out)
	}
}
