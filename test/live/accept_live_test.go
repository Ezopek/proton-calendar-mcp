//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Ezopek/proton-calendar-mcp/internal/app"
	"github.com/Ezopek/proton-calendar-mcp/internal/config"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// TestAcceptWrites is the live acceptance of the write Tools. It starts the shipped
// Server (built from this tree into a temporary directory) as a real MCP server over
// stdio, in read-write mode, on the dev Profile, and drives it as a client would:
// create, readback, edit, reschedule and delete; reminders as advance offsets; an
// all-day Event; a yearly recurring Event with an occurrence-scoped change and
// deletion that leave the Series intact; a weekly Series update that would drop an
// edited Occurrence, refused without drop_occurrence_changes and made with it; and references taken from events_list and
// used in event_get, event_update and event_delete. A second Server in read-only
// mode, on the same Profile, shows that only the five read Tools are served and that
// they work.
//
// It touches only Events it created itself (titles start with the run's token, see
// Guard), in the one Calendar named MCP Test, and deletes them in a cleanup that runs
// whether the steps passed or not. Its log holds step names and outcomes only: no
// reference, no ID and no account data.
//
// It needs the build tag live, PROTON_CALENDAR_MCP_LIVE=1,
// PROTON_CALENDAR_MCP_LIVE_WRITE=1, PROTON_CALENDAR_MCP_LIVE_CONFIG (the
// absolute path of a read-write configuration of the dev Profile) and
// PROTON_CALENDAR_MCP_LIVE_CONFIG_RO (the same with mode read-only). Both set
// backend_path and state_dir.
func TestAcceptWrites(t *testing.T) {
	if os.Getenv("PROTON_CALENDAR_MCP_LIVE") != "1" || os.Getenv("PROTON_CALENDAR_MCP_LIVE_WRITE") != "1" {
		t.Skip("the live acceptance is opt-in: set PROTON_CALENDAR_MCP_LIVE=1, PROTON_CALENDAR_MCP_LIVE_WRITE=1, PROTON_CALENDAR_MCP_LIVE_CONFIG=<read-write configuration of the dev Profile> and PROTON_CALENDAR_MCP_LIVE_CONFIG_RO=<the same, read-only>")
	}
	rwPath, roPath := os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG"), os.Getenv("PROTON_CALENDAR_MCP_LIVE_CONFIG_RO")
	if !filepath.IsAbs(rwPath) || !filepath.IsAbs(roPath) {
		t.Fatal("PROTON_CALENDAR_MCP_LIVE_CONFIG and PROTON_CALENDAR_MCP_LIVE_CONFIG_RO must be absolute paths; nothing was run")
	}
	rwCfg, err := config.Load(config.Options{Path: rwPath})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	roCfg, err := config.Load(config.Options{Path: roPath})
	if err != nil {
		t.Fatalf("%v; nothing was run", err)
	}
	if err := RefuseAcceptance(AcceptSettings{Profile: rwCfg.Profile, Mode: rwCfg.Mode, Debug: rwCfg.Debug, BackendPath: rwCfg.BackendPath}); err != nil {
		t.Fatalf("refusing to start; nothing was run:\n%v", err)
	}
	if err := SameAccount(rwCfg, roCfg); err != nil {
		t.Fatalf("refusing to start; nothing was run: %v", err)
	}
	loc, err := time.LoadLocation(rwCfg.DefaultZone)
	if err != nil {
		t.Fatal("default_zone is not a known zone; nothing was run")
	}

	// The binary is not in t.TempDir(): on Windows an executable cannot be deleted while a
	// process still runs from it or a scanner holds it, and the testing package would fail
	// the whole test on that. The harness removes it itself, retrying, and only logs a failure.
	binDir, err := os.MkdirTemp("", "proton-calendar-mcp-accept")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; ; i++ {
			err := os.RemoveAll(binDir)
			if err == nil {
				return
			}
			if i == 20 {
				t.Logf("could not remove %s: %v", binDir, err)
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
	})
	bin := filepath.Join(binDir, "proton-calendar-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-mod=readonly", "-o", bin, "../../cmd/proton-calendar-mcp")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("cannot build the Server: %v\n%s", err, out)
	}
	rev, _ := exec.Command("git", "rev-parse", "HEAD").Output()
	dirty, _ := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output()
	t.Logf("revision tested: %s (tracked files modified: %t)", strings.TrimSpace(string(rev)), len(strings.TrimSpace(string(dirty))) > 0)

	r := &acceptRun{t: t, bin: bin, loc: loc, calls: map[string]int{}}
	r.rw = r.connect(rwPath)
	rw := r.rw
	t.Cleanup(func() { _ = rw.Close() })
	r.checkRWServer()
	r.calID = r.testCalendar()

	before := r.snapshot()
	var refs []string
	for _, e := range before {
		refs = append(refs, e.Ref)
	}
	token := NewToken(time.Now().UTC().Format("060102150405"), fmt.Sprintf("%08x", time.Now().UnixNano()&0xffffffff))
	r.guard, err = NewGuard(token, refs)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("pre-existing Events in the swept windows: %d (they are not touched)", len(before))
	t.Cleanup(func() { r.cleanup(t, rwPath, before) })

	t.Run("read-only mode", func(t *testing.T) { r.t = t; r.readOnly(roPath) })
	t.Run("create, edit, reschedule, delete", func(t *testing.T) { r.t = t; r.basic() })
	t.Run("all-day event", func(t *testing.T) { r.t = t; r.allDay() })
	t.Run("yearly event, occurrence scope", func(t *testing.T) { r.t = t; r.yearly() })
	t.Run("series update that drops an occurrence change", func(t *testing.T) { r.t = t; r.dropped() })
	r.t = t
	var names []string
	for n, c := range r.calls {
		names = append(names, fmt.Sprintf("%s=%d", n, c))
	}
	sort.Strings(names)
	t.Logf("Tool calls through the read-write Server: %s", strings.Join(names, " "))
}

// The sweep covers every date any scenario uses: October 1 to December 15 of 2027 and,
// for the yearly Event, of each later year it repeats in. Each window is under the 93
// days a listing takes.
var sweepWindows = [][2]string{
	{"2027-10-01", "2027-12-15"}, {"2028-10-01", "2028-12-15"}, {"2029-10-01", "2029-12-15"}, {"2030-10-01", "2030-12-15"},
}

type acceptRun struct {
	t     *testing.T
	bin   string
	loc   *time.Location
	rw    *sdk.ClientSession
	calID string
	guard *Guard
	calls map[string]int
	n     int
}

// envelope is the output of every Tool.
type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string          `json:"code"`
		Details json.RawMessage `json:"details"`
	} `json:"error"`
}

// describe is the error as the evidence shows it: the code and the field and reason
// of its details, never a message or a value.
func (e envelope) describe() string {
	if e.Error == nil {
		return "no error"
	}
	var d struct{ Field, Reason string }
	_ = json.Unmarshal(e.Error.Details, &d)
	return strings.TrimSpace(fmt.Sprintf("%s %s %s", e.Error.Code, d.Field, d.Reason))
}

func (r *acceptRun) connect(config string) *sdk.ClientSession {
	r.t.Helper()
	cmd := exec.Command(r.bin, "serve", "--config", config)
	cmd.Stderr = io.Discard
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "acceptance-client", Version: "0"}, nil).Connect(ctx, &sdk.CommandTransport{Command: cmd}, nil)
	if err != nil {
		r.t.Fatalf("cannot start the Server: %v", err)
	}
	return cs
}

// callOn calls a Tool and returns its envelope. An error is a protocol error, which is
// what a Tool that is not served gives.
func (r *acceptRun) callOn(cs *sdk.ClientSession, tool string, args map[string]any) (envelope, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := cs.CallTool(ctx, &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return envelope{}, err
	}
	var env envelope
	raw, err := json.Marshal(res.StructuredContent)
	if err == nil {
		err = json.Unmarshal(raw, &env)
	}
	if err != nil || (!env.OK && env.Error == nil) {
		return envelope{}, fmt.Errorf("%s answered something that is not an envelope", tool)
	}
	return env, nil
}

// must calls a Tool on the read-write Server and decodes its result; any failure ends the test.
func (r *acceptRun) must(tool string, args map[string]any, out any) {
	r.t.Helper()
	r.calls[tool]++
	env, err := r.callOn(r.rw, tool, args)
	if err != nil {
		r.t.Fatalf("%s: %v", tool, err)
	}
	if !env.OK {
		r.t.Fatalf("%s failed: %s", tool, env.describe())
	}
	if out != nil {
		if err := json.Unmarshal(env.Result, out); err != nil {
			r.t.Fatalf("%s: the result cannot be read: %v", tool, err)
		}
	}
}

// refused calls a Tool that must fail with the given error code.
func (r *acceptRun) refused(tool string, args map[string]any, code string) {
	r.t.Helper()
	r.calls[tool]++
	env, err := r.callOn(r.rw, tool, args)
	if err != nil {
		r.t.Fatalf("%s: %v", tool, err)
	}
	if env.OK || env.Error.Code != code {
		r.t.Fatalf("%s: wanted the error %s, got ok=%t %s", tool, code, env.OK, env.describe())
	}
}

func (r *acceptRun) step(format string, a ...any) {
	r.t.Helper()
	r.n++
	r.t.Logf("STEP %02d %s", r.n, fmt.Sprintf(format, a...))
}

func (r *acceptRun) with(args map[string]any) map[string]any {
	args["calendar"] = r.calID
	return args
}

// checkRWServer: the read-write Server reports its mode and Profile, has a usable
// session, and serves the five read Tools and the three write Tools.
func (r *acceptRun) checkRWServer() {
	r.t.Helper()
	var h struct {
		Mode, Profile string
		Session       struct{ Usable bool }
	}
	r.must("health", map[string]any{}, &h)
	if h.Mode != "read-write" || h.Profile != DevProfile || !h.Session.Usable {
		r.t.Fatalf("health: mode %q, profile %q, session usable %t", h.Mode, h.Profile, h.Session.Usable)
	}
	got := r.toolNames(r.rw)
	want := []string{"calendar_get", "calendars_list", "event_create", "event_delete", "event_get", "event_update", "events_list", "health"}
	if !slices.Equal(got, want) {
		r.t.Fatalf("tools in read-write mode: %v", got)
	}
	r.step("read-write Server: health reports mode read-write, profile %s, a usable session; tools/list = %s", DevProfile, strings.Join(got, ", "))
}

func (r *acceptRun) toolNames(cs *sdk.ClientSession) []string {
	r.t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		r.t.Fatalf("tools/list: %v", err)
	}
	var names []string
	for _, tl := range res.Tools {
		readOnly := tl.Annotations != nil && tl.Annotations.ReadOnlyHint
		if readOnly != slices.Contains([]string{"calendar_get", "calendars_list", "event_get", "events_list", "health"}, tl.Name) {
			r.t.Fatalf("tool %s: readOnlyHint is %t", tl.Name, readOnly)
		}
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	return names
}

func (r *acceptRun) testCalendar() string {
	r.t.Helper()
	var l app.CalendarsListResult
	r.must("calendars_list", map[string]any{}, &l)
	id, err := PickTestCalendar(l.Calendars)
	if err != nil {
		r.t.Fatal(err)
	}
	r.step("the Calendar %q is exactly one of the account's %d; every call below names its ID", TestCalendarName, len(l.Calendars))
	return id
}

// listOn lists the Events of the test Calendar in a window, following the cursor.
func (r *acceptRun) listOn(cs *sdk.ClientSession, from, to string) []domain.Event {
	r.t.Helper()
	var rows []domain.Event
	cursor := ""
	for page := 0; page < 50; page++ {
		args := r.with(map[string]any{"from": from, "to": to})
		if cursor != "" {
			args["cursor"] = cursor
		}
		r.calls["events_list"]++
		env, err := r.callOn(cs, "events_list", args)
		if err != nil || !env.OK {
			r.t.Fatalf("events_list %s..%s failed: %v %s", from, to, err, env.describe())
		}
		var l app.EventsListResult
		if err := json.Unmarshal(env.Result, &l); err != nil {
			r.t.Fatalf("events_list: the result cannot be read: %v", err)
		}
		rows = append(rows, l.Events...)
		if l.NextCursor == nil {
			return rows
		}
		cursor = *l.NextCursor
	}
	r.t.Fatal("events_list did not end")
	return nil
}

func (r *acceptRun) list(from, to string) []domain.Event { return r.listOn(r.rw, from, to) }

// snapshot is every Event of the test Calendar in the swept windows.
func (r *acceptRun) snapshot() []domain.Event {
	r.t.Helper()
	var all []domain.Event
	for _, w := range sweepWindows {
		all = append(all, r.list(w[0], w[1])...)
	}
	return all
}

func titled(rows []domain.Event, title string) []domain.Event {
	var out []domain.Event
	for _, e := range rows {
		if e.Untrusted.Title == title {
			out = append(out, e)
		}
	}
	return out
}

// one returns the single row with the title in the window, from events_list.
func (r *acceptRun) one(from, to, title string) domain.Event {
	r.t.Helper()
	rows := titled(r.list(from, to), title)
	if len(rows) != 1 {
		r.t.Fatalf("events_list %s..%s: %d rows titled %q, wanted 1", from, to, len(rows), title)
	}
	return rows[0]
}

func (r *acceptRun) none(from, to, title string) {
	r.t.Helper()
	if rows := titled(r.list(from, to), title); len(rows) != 0 {
		r.t.Fatalf("events_list %s..%s: %d rows titled %q, wanted none", from, to, len(rows), title)
	}
}

func (r *acceptRun) get(ref string) domain.Event {
	r.t.Helper()
	var g app.EventResult
	r.must("event_get", r.with(map[string]any{"ref": ref}), &g)
	return g.Event
}

func (r *acceptRun) gone(ref string) {
	r.t.Helper()
	r.refused("event_get", r.with(map[string]any{"ref": ref}), "not_found")
}

func (r *acceptRun) at(s string) time.Time {
	r.t.Helper()
	t, err := time.ParseInLocation("2006-01-02T15:04", s, r.loc)
	if err != nil {
		r.t.Fatal(err)
	}
	return t
}

// expect is what an Event must read back as.
type expect struct {
	title, desc, loc string
	start, end       time.Time // a timed Event
	first, last      string    // an all-day Event: its dates
	allDay           bool
	reminders        []domain.Reminder
	rrule            string // a prefix of the rule, "" for an Event that does not repeat
}

func sortedReminders(in []domain.Reminder) []domain.Reminder {
	out := slices.Clone(in)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Before+string(out[i].Channel) < out[j].Before+string(out[j].Channel)
	})
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// check compares an Event, as event_get or events_list gives it, with what it must be.
func (r *acceptRun) check(what string, ev domain.Event, w expect) {
	r.t.Helper()
	var bad []string
	diff := func(field string, ok bool) {
		if !ok {
			bad = append(bad, field)
		}
	}
	diff("title", ev.Untrusted.Title == w.title)
	diff("description", deref(ev.Untrusted.Description) == w.desc)
	diff("location", deref(ev.Untrusted.Location) == w.loc)
	diff("all_day", ev.AllDay == w.allDay)
	if w.allDay {
		diff("start", ev.Start == w.first)
		diff("end", ev.End == w.last)
	} else {
		s, e1 := time.Parse(time.RFC3339, ev.Start)
		e, e2 := time.Parse(time.RFC3339, ev.End)
		diff("start", e1 == nil && s.Equal(w.start))
		diff("end", e2 == nil && e.Equal(w.end))
	}
	diff("reminders", reflect.DeepEqual(sortedReminders(ev.Reminders), sortedReminders(w.reminders)))
	diff("rrule", (w.rrule == "") == (ev.RRule == nil) && (ev.RRule == nil || strings.HasPrefix(*ev.RRule, w.rrule)))
	diff("status", ev.Status == domain.EventConfirmed)
	if len(bad) > 0 {
		r.t.Fatalf("%s: differs in %s", what, strings.Join(bad, ", "))
	}
}

func push(before string) domain.Reminder {
	return domain.Reminder{Channel: domain.ReminderPush, Before: before}
}
func email(before string) domain.Reminder {
	return domain.Reminder{Channel: domain.ReminderEmail, Before: before}
}

func remindersArg(rs ...domain.Reminder) []map[string]any {
	out := []map[string]any{}
	for _, x := range rs {
		out = append(out, map[string]any{"channel": string(x.Channel), "before": x.Before})
	}
	return out
}

func (r *acceptRun) create(args map[string]any) string {
	r.t.Helper()
	var c app.EventCreateResult
	r.must("event_create", r.with(args), &c)
	if c.CalendarID != r.calID {
		r.t.Fatal("event_create: the Event is in another Calendar than asked")
	}
	return c.Ref
}

func (r *acceptRun) update(ref string, args map[string]any) string {
	r.t.Helper()
	args["ref"] = ref
	var u app.EventUpdateResult
	r.must("event_update", r.with(args), &u)
	return u.Ref
}

func (r *acceptRun) deleteRef(ref string, args map[string]any) app.EventDeleteResult {
	r.t.Helper()
	args["ref"] = ref
	var d app.EventDeleteResult
	r.must("event_delete", r.with(args), &d)
	return d
}

// readOnly: with a synthetic Event in the Calendar, a Server in read-only mode on the
// same Profile serves exactly the five read Tools and they work; a write Tool is not
// there. The Event is deleted again through the read-write Server.
func (r *acceptRun) readOnly(roPath string) {
	title := r.guard.Title("read-only")
	r.create(map[string]any{"title": title, "start": "2027-11-03T10:00", "end": "2027-11-03T11:00"})
	row := r.one("2027-11-03", "2027-11-03", title)

	ro := r.connect(roPath)
	defer func() { _ = ro.Close() }()
	got := r.toolNames(ro)
	if want := []string{"calendar_get", "calendars_list", "event_get", "events_list", "health"}; !slices.Equal(got, want) {
		r.t.Fatalf("tools in read-only mode: %v", got)
	}
	r.step("read-only Server: tools/list = %s, each with readOnlyHint", strings.Join(got, ", "))
	for _, tool := range []string{"event_create", "event_update", "event_delete"} {
		env, err := r.callOn(ro, tool, map[string]any{"ref": row.Ref})
		if err == nil && env.OK {
			r.t.Fatalf("read-only mode: %s succeeded", tool)
		}
	}
	if len(titled(r.list("2027-11-03", "2027-11-03"), title)) != 1 {
		r.t.Fatal("read-only mode: the Calendar changed after the refused writes")
	}
	r.step("read-only Server: event_create, event_update and event_delete are not served; the Event is unchanged")

	var h struct {
		Mode, Profile string
		Session       struct{ Usable bool }
	}
	env, err := r.callOn(ro, "health", map[string]any{})
	if err != nil || !env.OK || json.Unmarshal(env.Result, &h) != nil || h.Mode != "read-only" || h.Profile != DevProfile || !h.Session.Usable {
		r.t.Fatalf("read-only health: %v %s mode %q", err, env.describe(), h.Mode)
	}
	env, err = r.callOn(ro, "calendars_list", map[string]any{})
	var cl app.CalendarsListResult
	if err != nil || !env.OK || json.Unmarshal(env.Result, &cl) != nil {
		r.t.Fatalf("read-only calendars_list: %v %s", err, env.describe())
	}
	if id, err := PickTestCalendar(cl.Calendars); err != nil || id != r.calID {
		r.t.Fatal("read-only calendars_list: the test Calendar is not there")
	}
	env, err = r.callOn(ro, "calendar_get", map[string]any{"calendar": r.calID})
	var cg app.CalendarResult
	if err != nil || !env.OK || json.Unmarshal(env.Result, &cg) != nil || cg.Calendar.Untrusted.Name != TestCalendarName {
		r.t.Fatalf("read-only calendar_get: %v %s", err, env.describe())
	}
	rows := titled(r.listOn(ro, "2027-11-03", "2027-11-03"), title)
	if len(rows) != 1 {
		r.t.Fatalf("read-only events_list: %d rows for the Event", len(rows))
	}
	env, err = r.callOn(ro, "event_get", r.with(map[string]any{"ref": rows[0].Ref}))
	var eg app.EventResult
	if err != nil || !env.OK || json.Unmarshal(env.Result, &eg) != nil || eg.Event.Untrusted.Title != title {
		r.t.Fatalf("read-only event_get: %v %s", err, env.describe())
	}
	r.step("read-only Server: health, calendars_list, calendar_get, events_list and event_get all work on the same Profile")

	r.deleteRef(row.Ref, map[string]any{})
	r.gone(row.Ref)
	r.none("2027-11-03", "2027-11-03", title)
	r.step("the Event is deleted through the read-write Server and no longer reads back")
}

// basic: create -> readback -> edit -> reschedule -> delete of a timed Event with
// reminders as advance offsets, with references from events_list used from the first
// readback on.
func (r *acceptRun) basic() {
	title, title2 := r.guard.Title("basic"), r.guard.Title("basic-edited")
	want := expect{title: title, desc: "acceptance run description", loc: "acceptance room",
		start: r.at("2027-10-12T10:00"), end: r.at("2027-10-12T11:00"), reminders: []domain.Reminder{push("PT15M"), email("P1D")}}
	made := r.create(map[string]any{"title": title, "start": "2027-10-12T10:00", "end": "2027-10-12T11:00",
		"description": want.desc, "location": want.loc, "reminders": remindersArg(want.reminders...)})
	r.check("readback by the reference event_create returned", r.get(made), want)
	row := r.one("2027-10-12", "2027-10-12", title)
	r.check("events_list row", row, want)
	if !reflect.DeepEqual(r.get(row.Ref), row) {
		r.t.Fatal("event_get by the reference of the events_list row is not that row")
	}
	r.step("created a timed Event with a description, a location and reminders PT15M (push) and P1D (email); event_get and events_list read it back; the row's reference gives the same Event in event_get")

	want.title, want.desc, want.loc, want.reminders = title2, "edited description", "edited room", []domain.Reminder{push("PT30M"), push("PT1H30M")}
	r.update(row.Ref, map[string]any{"title": title2, "description": want.desc, "location": want.loc, "reminders": remindersArg(want.reminders...)})
	row = r.one("2027-10-12", "2027-10-12", title2)
	r.check("events_list after the edit", row, want)
	r.check("event_get after the edit", r.get(row.Ref), want)
	r.none("2027-10-12", "2027-10-12", title)
	r.step("edited title, description, location and reminders through the events_list reference; time unchanged; event_get and events_list agree")

	want.start, want.end = r.at("2027-10-13T14:00"), r.at("2027-10-13T14:45")
	r.update(row.Ref, map[string]any{"start": "2027-10-13T14:00", "duration": "45m"})
	row = r.one("2027-10-13", "2027-10-13", title2)
	r.check("events_list after the reschedule", row, want)
	r.check("event_get after the reschedule", r.get(row.Ref), want)
	r.none("2027-10-12", "2027-10-12", title2)
	r.step("rescheduled to the next day with a new length; the old day no longer lists it; everything else stayed")

	d := r.deleteRef(row.Ref, map[string]any{})
	if d.Deleted != "event" {
		r.t.Fatalf("event_delete: deleted %q", d.Deleted)
	}
	r.gone(row.Ref)
	r.none("2027-10-13", "2027-10-13", title2)
	r.step("deleted through the events_list reference; event_get answers not_found and events_list no longer lists it")
}

// allDay: an all-day Event over two days, with offsets before 00:00 of the first day,
// edited and moved, then deleted.
func (r *acceptRun) allDay() {
	title, title2 := r.guard.Title("allday"), r.guard.Title("allday-edited")
	want := expect{title: title, allDay: true, first: "2027-10-20", last: "2027-10-21", reminders: []domain.Reminder{push("PT15H"), email("P1D")}}
	made := r.create(map[string]any{"title": title, "all_day": true, "start": "2027-10-20", "end": "2027-10-21", "reminders": remindersArg(want.reminders...)})
	r.check("readback by the reference event_create returned", r.get(made), want)
	row := r.one("2027-10-20", "2027-10-21", title)
	r.check("events_list row", row, want)
	r.step("created an all-day Event over two days with reminders PT15H and P1D before 00:00 of the first day; read back as an all-day Event with the same dates and offsets")

	want.title, want.first, want.last, want.reminders = title2, "2027-10-26", "2027-10-27", []domain.Reminder{push("P2D")}
	r.update(row.Ref, map[string]any{"title": title2, "start": "2027-10-26", "end": "2027-10-27", "reminders": remindersArg(want.reminders...)})
	row = r.one("2027-10-26", "2027-10-27", title2)
	r.check("events_list after the edit and move", row, want)
	r.check("event_get after the edit and move", r.get(row.Ref), want)
	r.none("2027-10-20", "2027-10-21", title2)
	r.step("edited the title and the reminder, moved to other dates: read back as an all-day Event on the new dates, the old dates empty")

	r.deleteRef(row.Ref, map[string]any{})
	r.gone(row.Ref)
	r.none("2027-10-26", "2027-10-27", title2)
	r.step("deleted; not_found on event_get and absent from events_list")
}

// yearly: a yearly Event, a change of one Occurrence and the deletion of another, each
// leaving the Series intact; then the whole Series is deleted from the reference of an Occurrence.
func (r *acceptRun) yearly() {
	title, title2 := r.guard.Title("yearly"), r.guard.Title("yearly-moved")
	rem := []domain.Reminder{push("PT10M")}
	base := func(year string) expect {
		return expect{title: title, desc: "yearly description", start: r.at(year + "-10-14T09:00"), end: r.at(year + "-10-14T10:00"), reminders: rem, rrule: "FREQ=YEARLY"}
	}
	window := func(year string) (string, string) { return year + "-10-10", year + "-10-20" }
	series := r.create(map[string]any{"title": title, "start": "2027-10-14T09:00", "end": "2027-10-14T10:00", "description": "yearly description",
		"rrule": "FREQ=YEARLY", "reminders": remindersArg(rem...)})
	r.check("the Series by the reference event_create returned", r.get(series), base("2027"))
	occ := map[string]domain.Event{}
	for _, y := range []string{"2027", "2028", "2029", "2030"} {
		from, to := window(y)
		occ[y] = r.one(from, to, title)
		r.check("the Occurrence of "+y+" in events_list", occ[y], base(y))
		if !reflect.DeepEqual(r.get(occ[y].Ref), occ[y]) {
			r.t.Fatalf("event_get by the reference of the %s Occurrence is not its row", y)
		}
	}
	r.step("created a yearly Event; the Series reads back with its rule; events_list shows one Occurrence in each of 2027-2030 and event_get by each row's reference gives that row")

	r.refused("event_update", r.with(map[string]any{"ref": occ["2029"].Ref, "title": title2}), "validation")
	r.refused("event_delete", r.with(map[string]any{"ref": occ["2029"].Ref}), "validation")
	for _, y := range []string{"2027", "2028", "2029", "2030"} {
		from, to := window(y)
		r.check("the Occurrence of "+y+" after the refusals", r.one(from, to, title), base(y))
	}
	r.step("event_update and event_delete of a repeating Event without a scope answer validation and change nothing")

	// the 2029 Occurrence: its title and its time
	moved := base("2029")
	moved.title, moved.start, moved.end = title2, r.at("2029-10-15T11:00"), r.at("2029-10-15T12:00")
	r.update(occ["2029"].Ref, map[string]any{"scope": "occurrence", "title": title2, "start": "2029-10-15T11:00"})
	from, to := window("2029")
	r.none(from, to, title)
	r.check("the changed Occurrence", r.one(from, to, title2), moved)
	for _, y := range []string{"2027", "2028", "2030"} {
		from, to := window(y)
		r.check("the Occurrence of "+y+" after the change of 2029", r.one(from, to, title), base(y))
	}
	r.check("the Series after the change of one Occurrence", r.get(series), base("2027"))
	r.step("occurrence scope: changed only the 2029 Occurrence (title, and one day later at 11:00); 2027, 2028 and 2030 and the Series read back as before, with the rule")

	// the 2030 Occurrence goes
	d := r.deleteRef(occ["2030"].Ref, map[string]any{"scope": "occurrence"})
	if d.Deleted != "occurrence" {
		r.t.Fatalf("event_delete: deleted %q", d.Deleted)
	}
	r.gone(occ["2030"].Ref)
	from, to = window("2030")
	r.none(from, to, title)
	for _, y := range []string{"2027", "2028"} {
		from, to := window(y)
		r.check("the Occurrence of "+y+" after the deletion of 2030", r.one(from, to, title), base(y))
	}
	from, to = window("2029")
	r.check("the changed Occurrence after the deletion of 2030", r.one(from, to, title2), moved)
	r.check("the Series after the deletion of one Occurrence", r.get(series), base("2027"))
	r.step("occurrence scope: deleted only the 2030 Occurrence (event_get answers not_found, events_list lacks it); 2027, 2028, the changed 2029 and the Series are intact")

	// the whole Series, named by the reference of one of its Occurrences
	if d := r.deleteRef(occ["2027"].Ref, map[string]any{"scope": "series"}); d.Deleted != "series" {
		r.t.Fatalf("event_delete: deleted %q", d.Deleted)
	}
	r.gone(series)
	r.gone(occ["2028"].Ref)
	for _, w := range sweepWindows {
		r.none(w[0], w[1], title)
		r.none(w[0], w[1], title2)
	}
	r.step("series scope, from the reference of one Occurrence: the whole Series is deleted; event_get answers not_found for the Series and an Occurrence, and no window lists any of its Occurrences")
}

// dropped: a weekly Series with one Occurrence edited. A change of the Series' time is
// refused without drop_occurrence_changes, with the edit still there, and made with it,
// which takes the edit away. The Series is then deleted.
func (r *acceptRun) dropped() {
	title, edited := r.guard.Title("dropped"), r.guard.Title("dropped-edited")
	days := []string{"2027-11-03", "2027-11-10", "2027-11-17", "2027-11-24"}
	window := func() (string, string) { return "2027-11-01", "2027-11-30" }
	starts := func(hour string) []time.Time {
		var out []time.Time
		for _, d := range days {
			out = append(out, r.at(d+"T"+hour))
		}
		return out
	}
	// reads the window: the starts of the Occurrences with the title, and how many have the edited title
	read := func(what string) ([]time.Time, int) {
		from, to := window()
		rows := r.list(from, to)
		var got []time.Time
		for _, e := range titled(rows, title) {
			t, err := time.Parse(time.RFC3339, e.Start)
			if err != nil {
				r.t.Fatalf("%s: a start that is not RFC 3339", what)
			}
			got = append(got, t)
		}
		return got, len(titled(rows, edited))
	}
	same := func(got, want []time.Time) bool {
		return len(got) == len(want) && func() bool {
			for i := range got {
				if !got[i].Equal(want[i]) {
					return false
				}
			}
			return true
		}()
	}
	series := r.create(map[string]any{"title": title, "start": days[0] + "T09:00", "end": days[0] + "T10:00", "rrule": "FREQ=WEEKLY;COUNT=4"})
	from, to := window()
	var secondRef string
	for _, e := range titled(r.list(from, to), title) {
		if t, err := time.Parse(time.RFC3339, e.Start); err == nil && t.Equal(r.at(days[1]+"T09:00")) {
			secondRef = e.Ref
		}
	}
	if secondRef == "" {
		r.t.Fatal("the second Occurrence is not listed")
	}
	r.update(secondRef, map[string]any{"scope": "occurrence", "title": edited})
	if got, n := read("before"); !same(got, append(starts("09:00")[:1], starts("09:00")[2:]...)) || n != 1 {
		r.t.Fatalf("before the update: %d Occurrences with the title, %d edited", len(got), n)
	}
	r.step("created a weekly Series of four and edited the title of its second Occurrence")

	r.calls["event_update"]++
	env, err := r.callOn(r.rw, "event_update", r.with(map[string]any{"ref": series, "scope": "series", "start": days[0] + "T10:00"}))
	if err != nil {
		r.t.Fatal(err)
	}
	var d struct{ Field, Reason string }
	if env.OK || env.Error.Code != "validation" || json.Unmarshal(env.Error.Details, &d) != nil || d.Field != "drop_occurrence_changes" || d.Reason != "required" {
		r.t.Fatalf("event_update of the Series without the flag: ok=%t %s", env.OK, env.describe())
	}
	if got, n := read("refused"); !same(got, append(starts("09:00")[:1], starts("09:00")[2:]...)) || n != 1 {
		r.t.Fatalf("after the refusal: %d Occurrences with the title, %d edited", len(got), n)
	}
	r.step("a change of the Series' time without drop_occurrence_changes is refused (validation, field drop_occurrence_changes) and the edited Occurrence is still there")

	r.update(series, map[string]any{"scope": "series", "start": days[0] + "T10:00", "drop_occurrence_changes": true})
	if got, n := read("performed"); !same(got, starts("10:00")) || n != 0 {
		r.t.Fatalf("after the update with the flag: %d Occurrences with the title, %d edited", len(got), n)
	}
	r.step("with drop_occurrence_changes true the change is made: all four Occurrences are at the new time and the edit is gone")

	if d := r.deleteRef(series, map[string]any{"scope": "series"}); d.Deleted != "series" {
		r.t.Fatalf("event_delete: deleted %q", d.Deleted)
	}
	r.none(from, to, title)
	r.none(from, to, edited)
	r.step("deleted the Series; no Occurrence is left")
}

// cleanup deletes whatever this run left in the swept windows, and only that: an Event
// whose title is this run's and which was not in the account before it. It then checks
// that the windows hold what they held before. It uses a Server of its own, so a Server
// that failed does not stop it.
func (r *acceptRun) cleanup(t *testing.T, rwPath string, before []domain.Event) {
	t.Helper()
	r.t = t
	cs := r.connect(rwPath)
	defer func() { _ = cs.Close() }()
	r.rw = cs
	done := map[string]bool{}
	for _, w := range sweepWindows {
		for _, e := range r.list(w[0], w[1]) {
			if !r.guard.Owns(e.Untrusted.Title) {
				continue
			}
			id, _ := domain.DecodeEventRef("ref", e.Ref)
			if done[id.ID] {
				continue
			}
			if err := r.guard.MayDelete(e.Ref, e.Untrusted.Title); err != nil {
				t.Errorf("cleanup: %v", err)
				continue
			}
			args := r.with(map[string]any{"ref": e.Ref})
			if e.RRule != nil {
				args["scope"] = "series"
			}
			env, err := r.callOn(cs, "event_delete", args)
			if err != nil || !env.OK {
				t.Errorf("cleanup: an Event of this run could not be deleted (%v %s): delete the Events whose title starts with %q from the %s Calendar by hand", err, env.describe(), AcceptPrefix, TestCalendarName)
				continue
			}
			done[id.ID] = true
		}
	}
	after := r.snapshot()
	for _, e := range after {
		if r.guard.Owns(e.Untrusted.Title) {
			t.Errorf("cleanup: an Event of this run is still there")
		}
	}
	key := func(es []domain.Event) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Ref+"|"+e.Untrusted.Title+"|"+e.Start+"|"+e.End)
		}
		sort.Strings(out)
		return out
	}
	if !slices.Equal(key(before), key(after)) {
		t.Errorf("cleanup: the Events in the swept windows are not what they were before the run (%d before, %d after)", len(before), len(after))
		return
	}
	t.Logf("cleanup: %d Events of this run were still there and were deleted; the swept windows hold exactly the %d Events they held before the run", len(done), len(before))
}
