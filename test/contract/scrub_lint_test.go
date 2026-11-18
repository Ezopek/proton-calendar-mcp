package contract

import (
	"testing"

	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

// The scrub lint runs offline in default CI over every
// committed fixture set: the recorded Backend output under testdata/backend, the
// synthetic sample that keeps the lint exercised before the first recording and
// the synthetic sets of testdata/synthetic (kinds, an empty account
// and a dash-leading ID that the dev account does not have; Events
// of two Calendars, a long listing and an Event that lacks a member).
// A finding names the file, the line and the kind of the unscrubbed value, never
// the value.
func TestCommittedFixturesAreScrubbed(t *testing.T) {
	for _, root := range []string{"../../testdata/backend", "../../tools/fixturerecord/testdata", "../../testdata/synthetic"} {
		findings, sets, err := fixturerecord.LintTree(root)
		if err != nil {
			t.Fatalf("%s: %v", root, err)
		}
		t.Logf("%s: %d fixture set(s) checked", root, sets)
		for _, f := range findings {
			t.Errorf("%s", f)
		}
	}
	if _, sets, _ := fixturerecord.LintTree("../../tools/fixturerecord/testdata"); sets == 0 {
		t.Fatal("the lint found no fixture set in the synthetic sample: it is not looking at anything")
	}
	if _, sets, _ := fixturerecord.LintTree("../../testdata/synthetic"); sets != 7 {
		t.Fatalf("the lint found %d synthetic set(s), want 7", sets)
	}
}
