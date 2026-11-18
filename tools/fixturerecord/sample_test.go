package fixturerecord

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sampleDir is a committed fixture set recorded from the synthetic input of this
// package's tests. It keeps the lint honest in default CI (it has a fixture set
// to look at before the first real recording exists) and shows the format.
// FIXTURERECORD_UPDATE=1 rewrites it.
var sampleDir = filepath.Join("testdata", "sample", FixturesDir)

func sampleRecorder(t *testing.T) *Recorder {
	t.Helper()
	r := NewRecorder()
	for _, c := range []struct {
		argv           []string
		stdout, stderr string
		exit           int
	}{
		{[]string{"calendar", "events", "list", "--profile=main", "--config=/tmp/volatile/config.yaml", "--output=json"}, synthStdout, "", 0},
		{[]string{"calendar", "events", "get", synthID2, "--output=json"}, `{"id":"` + synthID2 + `","name":"` + synthName + `"}`, "", 0},
		{[]string{"calendar", "events", "get", "missing", "--output=json"}, "", synthStderr, 1},
	} {
		if err := r.Record(c.argv, []byte(c.stdout), []byte(c.stderr), c.exit); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestCommittedSampleIsWhatTheRecorderWrites(t *testing.T) {
	if os.Getenv("FIXTURERECORD_UPDATE") == "1" {
		if err := sampleRecorder(t).Write(sampleDir); err != nil {
			t.Fatal(err)
		}
	}
	fresh := writeSet(t, sampleRecorder(t))
	have, want := readNames(t, sampleDir), readNames(t, fresh)
	if len(have) != len(want) {
		t.Fatalf("the sample has %v, the recorder writes %v (FIXTURERECORD_UPDATE=1 rewrites it)", have, want)
	}
	for _, n := range want {
		a, _ := os.ReadFile(filepath.Join(sampleDir, n))
		b, _ := os.ReadFile(filepath.Join(fresh, n))
		// A Windows checkout may have changed the line ends.
		if strings.ReplaceAll(string(a), "\r\n", "\n") != string(b) {
			t.Errorf("%s is not what the recorder writes (FIXTURERECORD_UPDATE=1 rewrites it)", n)
		}
	}
	fs, err := LintSet(sampleDir)
	if err != nil || len(fs) != 0 {
		t.Errorf("the sample fails its own lint: %v %v", fs, err)
	}
}
