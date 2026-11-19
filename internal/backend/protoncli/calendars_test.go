package protoncli

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/tools/fixturerecord"
)

// The recorded set and the synthetic sets. The synthetic
// ones are in the Backend's recorded shape, with placeholders on example.test.
const (
	recordedSet = "../../../testdata/backend/v5.5.0/fixtures"
	syntheticIn = "../../../testdata/synthetic/v5.5.0/"
)

const (
	listWords = "calendar settings calendars list"
	getWords  = "calendar settings calendars get"
)

func contractFailure(t *testing.T, err error) {
	t.Helper()
	f := failure(t, err)
	if f.Code != string(domain.CodeBackendContract) || f.Retryable {
		t.Fatalf("want backend_contract, got %+v", f)
	}
	for _, leak := range []string{"kind", "color", "Synthetic", "json", "{", "sk-"} {
		if strings.Contains(f.Message, leak) {
			t.Errorf("the message carries Backend text %q: %q", leak, f.Message)
		}
	}
}

func TestDecodeAListOfAllFourKindsAndAnEmptyAccount(t *testing.T) {
	cals, err := decodeCalendarList([]byte(`{"calendars":[
	  {"id":"p","name":"Home","color":"#8080FF","kind":"personal"},
	  {"id":"s","name":"Team","color":"#FF0000","kind":"shared","description":"The team","owner":"owner@example.test","access":"viewer"},
	  {"id":"u","name":"Feed","color":"#00FF00","kind":"subscribed"},
	  {"id":"h","name":"Holidays","color":"#0000FF","kind":"holidays"}],"count":4,"total":4}`))
	if err != nil || len(cals) != 4 {
		t.Fatalf("%+v %v", cals, err)
	}
	if c := cals[0]; c.ID != "p" || c.Name != "Home" || c.Colour != "#8080FF" || c.Kind != "personal" || c.Description != nil || c.Owner != nil || c.Access != nil || c.Defaults != nil {
		t.Errorf("personal: %+v", c)
	}
	if c := cals[1]; c.Kind != "shared" || c.Description == nil || *c.Description != "The team" || *c.Owner != "owner@example.test" || *c.Access != "viewer" {
		t.Errorf("shared: %+v", c)
	}
	if cals[2].Kind != "subscribed" || cals[3].Kind != "holidays" {
		t.Errorf("kinds: %s %s", cals[2].Kind, cals[3].Kind)
	}
	empty, err := decodeCalendarList([]byte(`{"calendars":[],"count":0,"total":0}`))
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("an empty account is an empty list: %#v %v", empty, err)
	}
	// production tolerates a member this build does not know
	if _, err := decodeCalendarList([]byte(`{"calendars":[{"id":"p","name":"n","color":"c","kind":"personal","novelty":1}],"count":1,"total":1,"extra":true}`)); err != nil {
		t.Errorf("an unknown member must be tolerated: %v", err)
	}
}

func TestDecodeRefusesWhatLacksAnAlwaysPresentMemberOrIsNotInTheClosedSets(t *testing.T) {
	good := `{"id":"p","name":"n","color":"c","kind":"personal"}`
	for name, body := range map[string]string{
		"not JSON":                  `calendars`,
		"an array":                  `[` + good + `]`,
		"no calendars member":       `{"count":0,"total":0}`,
		"null calendars":            `{"calendars":null,"count":0,"total":0}`,
		"no id":                     `{"calendars":[{"name":"n","color":"c","kind":"personal"}],"total":1}`,
		"an empty id":               `{"calendars":[{"id":"","name":"n","color":"c","kind":"personal"}],"total":1}`,
		"no name":                   `{"calendars":[{"id":"p","color":"c","kind":"personal"}],"total":1}`,
		"no color":                  `{"calendars":[{"id":"p","name":"n","kind":"personal"}],"total":1}`,
		"no kind":                   `{"calendars":[{"id":"p","name":"n","color":"c"}],"total":1}`,
		"a renamed member":          `{"calendars":[{"id":"p","Name":"n","color":"c","kind":"personal"}],"total":1}`,
		"an unknown kind":           `{"calendars":[{"id":"p","name":"n","color":"c","kind":"type 3"}],"total":1}`,
		"a kind in other case":      `{"calendars":[{"id":"p","name":"n","color":"c","kind":"Personal"}],"total":1}`,
		"an unknown access":         `{"calendars":[{"id":"p","name":"n","color":"c","kind":"shared","owner":"o","access":"owner"}],"total":1}`,
		"fewer rows than the total": `{"calendars":[` + good + `],"count":1,"total":2}`,
		"rows that were skipped":    `{"calendars":[` + good + `],"count":1,"total":1,"skipped":1}`,
	} {
		if _, err := decodeCalendarList([]byte(body)); err == nil {
			t.Errorf("%s: accepted", name)
		} else {
			contractFailure(t, err)
		}
	}
}

func TestDecodeOneCalendarWithItsDefaultsAndCheckItIsTheOneAskedFor(t *testing.T) {
	body := `{"id":"p","name":"Home","color":"#8080FF","kind":"personal","defaults":{
	  "default_duration_minutes":30,"default_reminders":["15m","15m:email"],"default_all_day_reminders":["15h","1d:email"],"shows_as_busy":true}}`
	c, err := decodeCalendar([]byte(body), "p")
	if err != nil || c.Defaults == nil {
		t.Fatalf("%+v %v", c, err)
	}
	want := port.CalendarDefaults{
		DurationMinutes: 30, ShowsAsBusy: true,
		Reminders:       []port.Reminder{{Channel: "push", Before: "PT15M"}, {Channel: "email", Before: "PT15M"}},
		AllDayReminders: []port.Reminder{{Channel: "push", Before: "PT15H"}, {Channel: "email", Before: "P1D"}},
	}
	if !slices.Equal(c.Defaults.Reminders, want.Reminders) || !slices.Equal(c.Defaults.AllDayReminders, want.AllDayReminders) ||
		c.Defaults.DurationMinutes != 30 || !c.Defaults.ShowsAsBusy {
		t.Errorf("defaults: %+v", c.Defaults)
	}
	if _, err := decodeCalendar([]byte(body), "q"); err == nil {
		t.Error("the answer for another Calendar was accepted")
	} else {
		contractFailure(t, err)
	}
	none := `{"id":"h","name":"H","color":"c","kind":"holidays","defaults":{"default_duration_minutes":0,"default_reminders":[],"default_all_day_reminders":[],"shows_as_busy":false}}`
	if c, err = decodeCalendar([]byte(none), "h"); err != nil || c.Defaults.Reminders == nil || len(c.Defaults.Reminders) != 0 || c.Defaults.ShowsAsBusy {
		t.Fatalf("no reminders is an empty list: %+v %v", c, err)
	}
	for name, d := range map[string]string{
		"no defaults":           ``,
		"null defaults":         `,"defaults":null`,
		"no duration":           `,"defaults":{"default_reminders":[],"default_all_day_reminders":[],"shows_as_busy":true}`,
		"no reminders":          `,"defaults":{"default_duration_minutes":1,"default_all_day_reminders":[],"shows_as_busy":true}`,
		"no all-day reminders":  `,"defaults":{"default_duration_minutes":1,"default_reminders":[],"shows_as_busy":true}`,
		"no busy":               `,"defaults":{"default_duration_minutes":1,"default_reminders":[],"default_all_day_reminders":[]}`,
		"a reminder in no form": `,"defaults":{"default_duration_minutes":1,"default_reminders":["soon"],"default_all_day_reminders":[],"shows_as_busy":true}`,
		"a negative duration":   `,"defaults":{"default_duration_minutes":-1,"default_reminders":[],"default_all_day_reminders":[],"shows_as_busy":true}`,
	} {
		_, err := decodeCalendar([]byte(`{"id":"p","name":"n","color":"c","kind":"personal"`+d+`}`), "p")
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else {
			contractFailure(t, err)
		}
	}
}

func TestTheBackendsReminderSpellingBecomesAChannelAndAnISODuration(t *testing.T) {
	for in, want := range map[string]port.Reminder{
		"15m":          {Channel: "push", Before: "PT15M"},
		"15m:email":    {Channel: "email", Before: "PT15M"},
		"0s":           {Channel: "push", Before: "PT0S"},
		"30s":          {Channel: "push", Before: "PT30S"},
		"2h":           {Channel: "push", Before: "PT2H"},
		"1h30m":        {Channel: "push", Before: "PT1H30M"},
		"25h30m:email": {Channel: "email", Before: "PT25H30M"},
		"3d":           {Channel: "push", Before: "P3D"},
		"1d:email":     {Channel: "email", Before: "P1D"},
	} {
		got, ok := parseReminder(in)
		if !ok || got != want {
			t.Errorf("%q: %+v %v, want %+v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", ":email", "15", "m", "15x", "-15m", "1.5h", "15m:sms", "15m:", "15m:email:email", "1h60m", " 15m", "15m "} {
		if got, ok := parseReminder(in); ok {
			t.Errorf("%q was read as %+v", in, got)
		}
	}
}

// The recorded Backend output decodes under the strict reading too: an
// unknown or renamed member of what the dev account answered fails here.
func TestTheRecordedCalendarOutputDecodesStrictly(t *testing.T) {
	set, err := fixturerecord.Load(recordedSet)
	if err != nil {
		t.Fatal(err)
	}
	var lists, gets int
	strict := json.RejectUnknownMembers(true)
	for _, argv := range set.Entries() {
		if len(argv) < 4 || argv[0] != "calendar" || argv[1] != "settings" || argv[2] != "calendars" {
			continue
		}
		res, ok := set.Lookup(argv)
		if !ok || res.Exit != 0 {
			t.Fatalf("%v: %+v", argv, res)
		}
		switch argv[3] {
		case "list":
			cals, err := decodeCalendarList(res.Stdout, strict)
			if err != nil || len(cals) == 0 {
				t.Fatalf("the recorded list: %v %v", cals, err)
			}
			lists++
		case "get":
			c, err := decodeCalendar(res.Stdout, argv[4], strict)
			if err != nil || c.Defaults == nil {
				t.Fatalf("the recorded get: %+v %v", c, err)
			}
			gets++
		}
	}
	if lists != 1 || gets != 1 {
		t.Fatalf("the recorded set holds %d lists and %d gets of Calendars, want 1 and 1", lists, gets)
	}
}

// withZone gives the rig's Adapter the Profile's default zone, as `serve` does.
func (r *rig) withZone(t *testing.T, zone string) {
	t.Helper()
	r.cfg.Zone = zone
	r.adapter = New(r.cfg)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = r.adapter.Wait(ctx)
	})
}

func (r *rig) useSet(t *testing.T, dir string) {
	t.Helper()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.exe+".fixtures", []byte(abs), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) begin(t *testing.T, budget int) port.Session {
	t.Helper()
	s, err := r.adapter.Begin(context.Background(), port.CallSpec{Tool: "calendars_list", Budget: budget, Deadline: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestTheAdapterReadsTheRecordedCalendarsByTheRecordedArgv(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet) // the fake answers only the argv that was recorded: any other is exit 67
	s := r.begin(t, 2)
	cals, err := s.Calendars(context.Background())
	if err != nil || len(cals) != 2 {
		t.Fatalf("%+v %v", cals, err)
	}
	c := cals[0] // the dev account holds two Calendars; the first is the test Calendar
	if c.Kind != "personal" || c.Colour != "#8080FF" || c.Defaults != nil || c.ID != recCal || c.Name == "" {
		t.Fatalf("%+v", c)
	}
	if o := cals[1]; o.Kind != "personal" || o.Colour != "#EC3E7C" || o.ID == "" || o.ID == c.ID || o.Name == "" {
		t.Fatalf("%+v", o)
	}
	one, err := s.Calendar(context.Background(), c.ID)
	if err != nil || one.ID != c.ID || one.Defaults == nil {
		t.Fatalf("%+v %v", one, err)
	}
	d := one.Defaults
	if d.DurationMinutes != 30 || !d.ShowsAsBusy ||
		!slices.Equal(d.Reminders, []port.Reminder{{Channel: "push", Before: "PT15M"}, {Channel: "email", Before: "PT15M"}}) ||
		!slices.Equal(d.AllDayReminders, []port.Reminder{{Channel: "push", Before: "PT15H"}, {Channel: "email", Before: "PT15H"}}) {
		t.Errorf("defaults: %+v", d)
	}

	common := " --profile=main --config=" + r.cfg.ConfigPath + " --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw"
	argv, _ := r.starts(t)
	if len(argv) != 3 {
		t.Fatalf("starts: %v", argv)
	}
	if got, want := strings.Join(argv[1], " "), listWords+common+" --limit=0 --confirm=mutations=deny"; got != want {
		t.Errorf("list argv\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(argv[2], " "), getWords+" "+c.ID+common+" --confirm=mutations=deny"; got != want {
		t.Errorf("get argv\n got %s\nwant %s", got, want)
	}
}

func TestTheAdapterReadsAnAccountOfEveryKindAndAnEmptyOne(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, syntheticIn+"calendars-four-kinds/fixtures")
	s := r.begin(t, 1+8)
	cals, err := s.Calendars(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, c := range cals {
		kinds[c.Kind]++
		got, err := s.Calendar(context.Background(), c.ID)
		if err != nil || got.ID != c.ID || got.Kind != c.Kind || got.Defaults == nil {
			t.Fatalf("%s: %+v %v", c.Kind, got, err)
		}
	}
	if kinds["personal"] != 2 || kinds["shared"] != 2 || kinds["subscribed"] != 1 || kinds["holidays"] != 1 || len(cals) != 6 {
		t.Fatalf("kinds: %v", kinds)
	}
	var shared int
	for _, c := range cals {
		if c.Kind == "shared" {
			shared++
			if c.Owner == nil || *c.Owner != "carol@example.test" || c.Access == nil {
				t.Errorf("a shared Calendar without its owner or access level: %+v", c)
			}
		} else if c.Owner != nil || c.Access != nil {
			t.Errorf("owner or access on a %s Calendar: %+v", c.Kind, c)
		}
	}

	r = newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, syntheticIn+"calendars-empty/fixtures")
	cals, err = r.begin(t, 1).Calendars(context.Background())
	if err != nil || cals == nil || len(cals) != 0 {
		t.Fatalf("an empty account: %#v %v", cals, err)
	}
}

func TestACalendarWhoseIDStartsWithADashFailsCleanlyAndStartsNothing(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, syntheticIn+"calendars-dash/fixtures")
	s := r.begin(t, 2)
	cals, err := s.Calendars(context.Background())
	if err != nil || len(cals) != 1 || !strings.HasPrefix(cals[0].ID, "-") {
		t.Fatalf("%+v %v", cals, err)
	}
	before, _ := r.starts(t)
	_, err = s.Calendar(context.Background(), cals[0].ID)
	f := failure(t, err)
	if f.Code != string(domain.CodeValidation) || f.Retryable || strings.Contains(f.Message, cals[0].ID) {
		t.Fatalf("%+v", f)
	}
	if after, _ := r.starts(t); len(after) != len(before) {
		t.Fatalf("the Backend was started for a refused argument: %v", after)
	}
}

func TestACalendarReadThatFailsIsMappedAndNeverEchoesTheBackend(t *testing.T) {
	zoned := " --profile=main --config=/x --output=json --quiet=true --no-input=true --no-log=true --zone=Europe/Warsaw"
	list := listWords + zoned + " --limit=0 --confirm=mutations=deny"
	get := getWords + " cal-1" + zoned + " --confirm=mutations=deny"
	cases := []struct {
		name string
		run  fixtureRun
		call func(port.Session) error
		code domain.ErrorCode
	}{
		{"expired", fixtureRun{list, "", "Error: unauthorized: session expired\n", 2}, func(s port.Session) error { _, err := s.Calendars(context.Background()); return err }, domain.CodeAuthRequired},
		{"human verification", fixtureRun{list, "", "Proton wants to confirm you are human, and this run cannot wait while you do.\n", 2}, func(s port.Session) error { _, err := s.Calendars(context.Background()); return err }, domain.CodeHumanVerificationNeeded},
		{"a failed list", fixtureRun{list, "", "error: boom (sk-0123456789abcdef)\n", 1}, func(s port.Session) error { _, err := s.Calendars(context.Background()); return err }, domain.CodeBackendError},
		{"a list that is not JSON", fixtureRun{list, "nothing here\n", "", 0}, func(s port.Session) error { _, err := s.Calendars(context.Background()); return err }, domain.CodeBackendContract},
		{"a failed get", fixtureRun{get, "", "error: boom\n", 3}, func(s port.Session) error { _, err := s.Calendar(context.Background(), "cal-1"); return err }, domain.CodeBackendError},
		{"a get for another Calendar", fixtureRun{get, `{"id":"cal-2","name":"n","color":"c","kind":"personal","defaults":{"default_duration_minutes":1,"default_reminders":[],"default_all_day_reminders":[],"shows_as_busy":true}}`, "", 0},
			func(s port.Session) error { _, err := s.Calendar(context.Background(), "cal-1"); return err }, domain.CodeBackendContract},
	}
	for _, c := range cases {
		r := newRig(t, "")
		r.withZone(t, "Europe/Warsaw")
		withManifest(t, r, c.run)
		err := c.call(r.begin(t, 2))
		f := failure(t, err)
		if f.Code != string(c.code) {
			t.Errorf("%s: %+v", c.name, f)
		}
		if strings.Contains(f.Message, "sk-") || strings.Contains(f.Message, "boom") || strings.Contains(f.Message, "nothing here") {
			t.Errorf("%s: the Backend's words reached the message: %q", c.name, f.Message)
		}
		if c.code == domain.CodeAuthRequired || c.code == domain.CodeHumanVerificationNeeded {
			if d, ok := f.Details.(domain.AuthDetails); !ok || d.Profile != "main" || d.Command != r.cfg.LoginCommand {
				t.Errorf("%s: details %+v", c.name, f.Details)
			}
		}
	}
}

func TestTheCalendarReadsCountAgainstTheBudget(t *testing.T) {
	r := newRig(t, "")
	r.withZone(t, "Europe/Warsaw")
	r.useSet(t, recordedSet)
	s := r.begin(t, 1)
	cals, err := s.Calendars(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Calendar(context.Background(), cals[0].ID)
	if f := failure(t, err); f.Code != string(domain.CodeValidation) {
		t.Fatalf("a read beyond the budget: %+v", f)
	}
	if argv, _ := r.starts(t); len(argv) != 2 {
		t.Fatalf("starts: %v", argv)
	}
}
