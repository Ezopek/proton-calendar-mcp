package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
)

// calPort is a Backend port over a fixed account. It records what the use cases
// ask: every Begin, the listings, and the ID of every single read.
type calPort struct {
	account  []backend.Calendar
	begins   []backend.CallSpec
	lists    int
	gets     []string
	closed   int
	beginErr error
	listErr  error
	getErr   map[string]error
	// creates are the Events asked to be created; createErr is what the creation answers.
	creates   []backend.EventCreate
	createErr error
	// updates are the changes asked for; updateErr is what the change answers.
	updates   []backend.EventUpdate
	updateErr error
	// previews are the changes asked to be previewed; lost is what the preview answers,
	// previewErr its failure.
	previews   []backend.EventUpdate
	lost       []backend.RemovedChange
	previewErr error
	// deletes are the deletions asked for; deleteErr is what the deletion answers.
	deletes   []backend.EventDelete
	deleteErr error
}

func (p *calPort) Begin(_ context.Context, spec backend.CallSpec) (backend.Session, error) {
	p.begins = append(p.begins, spec)
	if p.beginErr != nil {
		return nil, p.beginErr
	}
	return &calSession{p: p}, nil
}

type calSession struct{ p *calPort }

func (s *calSession) CheckSession(context.Context) (backend.SessionState, error) {
	return backend.SessionState{Usable: true}, nil
}

func (s *calSession) Calendars(context.Context) ([]backend.Calendar, error) {
	s.p.lists++
	if s.p.listErr != nil {
		return nil, s.p.listErr
	}
	out := make([]backend.Calendar, len(s.p.account))
	for i, c := range s.p.account { // a listing carries no defaults
		c.Defaults = nil
		out[i] = c
	}
	return out, nil
}

func (s *calSession) Calendar(_ context.Context, id string) (backend.Calendar, error) {
	s.p.gets = append(s.p.gets, id)
	if err := s.p.getErr[id]; err != nil {
		return backend.Calendar{}, err
	}
	for _, c := range s.p.account {
		if c.ID == id {
			return c, nil
		}
	}
	return backend.Calendar{}, &backend.Failure{Code: string(domain.CodeBackendError), Message: "no such calendar"}
}

func (s *calSession) Events(context.Context, backend.EventsQuery) (backend.EventsPage, error) {
	return backend.EventsPage{}, nil // the Event listing is evPort's (events_test.go)
}

func (s *calSession) Event(context.Context, backend.EventQuery) (backend.Event, error) {
	return backend.Event{}, nil // the single-Event read is evPort's (events_test.go)
}

func (s *calSession) CreateEvent(_ context.Context, c backend.EventCreate) (backend.EventCreated, error) {
	s.p.creates = append(s.p.creates, c)
	if s.p.createErr != nil {
		return backend.EventCreated{}, s.p.createErr
	}
	return backend.EventCreated{Ref: "ev1.created", CalendarID: c.CalendarID}, nil
}

func (s *calSession) UpdateEvent(_ context.Context, u backend.EventUpdate) (backend.EventUpdated, error) {
	s.p.updates = append(s.p.updates, u)
	if s.p.updateErr != nil {
		return backend.EventUpdated{}, s.p.updateErr
	}
	ref, err := domain.EncodeEventRef(u.ID, u.Key)
	if err != nil {
		panic(err)
	}
	return backend.EventUpdated{Ref: ref, CalendarID: u.CalendarID}, nil
}

func (s *calSession) PreviewUpdate(_ context.Context, u backend.EventUpdate) ([]backend.RemovedChange, error) {
	s.p.previews = append(s.p.previews, u)
	return s.p.lost, s.p.previewErr
}

func (s *calSession) DeleteEvent(_ context.Context, d backend.EventDelete) (backend.EventDeleted, error) {
	s.p.deletes = append(s.p.deletes, d)
	if s.p.deleteErr != nil {
		return backend.EventDeleted{}, s.p.deleteErr
	}
	return backend.EventDeleted{CalendarID: d.CalendarID}, nil
}

func (s *calSession) Close() { s.p.closed++ }

func sp(s string) *string { return &s }

func defaultsOf(minutes int) *backend.CalendarDefaults {
	return &backend.CalendarDefaults{
		DurationMinutes: minutes, ShowsAsBusy: true,
		Reminders:       []backend.Reminder{{Channel: "push", Before: "PT15M"}},
		AllDayReminders: []backend.Reminder{},
	}
}

// fourKinds is a synthetic account with all four kinds, and a second Calendar
// named like the first (a personal and a shared one), in Backend order.
func fourKinds() []backend.Calendar {
	return []backend.Calendar{
		{ID: "id-home", Name: "Home", Colour: "#111111", Kind: "personal", Defaults: defaultsOf(30)},
		{ID: "id-team-p", Name: "Team", Colour: "#222222", Kind: "personal", Description: sp("Our team"), Defaults: defaultsOf(45)},
		{ID: "id-team-s", Name: "Team", Colour: "#333333", Kind: "shared", Owner: sp("owner@example.test"), Access: sp("editor"), Defaults: defaultsOf(60)},
		{ID: "id-feed", Name: "Feed", Colour: "#444444", Kind: "subscribed", Defaults: defaultsOf(15)},
		{ID: "id-hol", Name: "Holidays", Colour: "#555555", Kind: "holidays", Defaults: defaultsOf(0)},
	}
}

func newCalendars(p *calPort) *Calendars { return &Calendars{Deadline: 40 * time.Second, Backend: p} }

func TestResolutionAnExactIDWinsOtherwiseAnExactName(t *testing.T) {
	account := []domain.Calendar{
		{ID: "id-a", Untrusted: domain.CalendarText{Name: "Work"}},
		{ID: "id-b", Untrusted: domain.CalendarText{Name: "id-a"}}, // named like another Calendar's ID
		{ID: "id-c", Untrusted: domain.CalendarText{Name: "Team"}},
		{ID: "id-d", Untrusted: domain.CalendarText{Name: "Team"}},
		{ID: "id-e", Untrusted: domain.CalendarText{Name: "Home"}},
	}
	cases := []struct {
		name string
		ref  string
		want string // the resolved ID, or "" when an error is expected
		code domain.ErrorCode
	}{
		{"an exact ID", "id-e", "id-e", ""},
		{"an exact name", "Home", "id-e", ""},
		{"an ID beats a name that spells it", "id-a", "id-a", ""},
		{"the name that spells another ID is still a name when nothing is that ID", "Work", "id-a", ""},
		{"two names", "Team", "", domain.CodeAmbiguous},
		{"no match", "Nothing", "", domain.CodeNotFound},
		{"a name is case sensitive", "home", "", domain.CodeNotFound},
		{"a name is not trimmed", "Home ", "", domain.CodeNotFound},
		{"an ID-shaped string that is no real ID", "id-zzz", "", domain.CodeNotFound},
		{"an ID is not a prefix match", "id-", "", domain.CodeNotFound},
		{"empty", "", "", domain.CodeValidation},
	}
	for _, c := range cases {
		got, e := resolveCalendar(c.ref, account)
		if c.code == "" {
			if e != nil || got.ID != c.want {
				t.Errorf("%s: %+v %+v", c.name, got, e)
			}
			continue
		}
		if e == nil || e.Code != c.code {
			t.Errorf("%s: want %s, got %+v %+v", c.name, c.code, got, e)
		}
	}
}

func TestResolutionAmbiguousNamesEveryCandidateInBackendOrderAndNeverTheReference(t *testing.T) {
	account := []domain.Calendar{
		{ID: "id-c", Untrusted: domain.CalendarText{Name: "Team"}}, {ID: "id-x", Untrusted: domain.CalendarText{Name: "Other"}},
		{ID: "id-d", Untrusted: domain.CalendarText{Name: "Team"}}, {ID: "id-e", Untrusted: domain.CalendarText{Name: "Team"}},
	}
	_, e := resolveCalendar("Team", account)
	if e == nil || e.Code != domain.CodeAmbiguous || e.Retryable {
		t.Fatalf("%+v", e)
	}
	d, ok := e.Details.(domain.AmbiguousDetails)
	if !ok || len(d.Candidates) != 3 || d.Candidates[0].ID != "id-c" || d.Candidates[1].ID != "id-d" || d.Candidates[2].ID != "id-e" {
		t.Fatalf("details: %+v", e.Details)
	}
	for _, c := range d.Candidates {
		if c.Untrusted.Name != "Team" {
			t.Errorf("candidate: %+v", c)
		}
	}
	if strings.Contains(e.Message, "Team") {
		t.Errorf("the message echoes the caller's value: %q", e.Message)
	}
	_, e = resolveCalendar("Missing Calendar", account)
	if e == nil || e.Code != domain.CodeNotFound || strings.Contains(e.Message, "Missing") || e.Details != nil {
		t.Errorf("%+v", e)
	}
}

func TestCalendarsListReportsAllFourKindsWithDefaultsOneReadEach(t *testing.T) {
	p := &calPort{account: fourKinds()}
	res, e := newCalendars(p).List(context.Background(), CalendarsListInput{})
	if e != nil {
		t.Fatalf("%+v", e)
	}
	if len(res.Calendars) != 5 {
		t.Fatalf("calendars: %+v", res.Calendars)
	}
	kinds := map[domain.CalendarKind]bool{}
	for i, c := range res.Calendars {
		kinds[c.Kind] = true
		if c.ID != p.account[i].ID || c.Untrusted.Name != p.account[i].Name || string(c.Colour) != p.account[i].Colour {
			t.Errorf("calendar %d: %+v", i, c)
		}
		if c.Defaults == nil {
			t.Errorf("calendar %d has no defaults", i)
		}
	}
	if len(kinds) != 4 {
		t.Errorf("kinds: %v", kinds)
	}
	team := res.Calendars[2]
	if team.Owner == nil || *team.Owner != "owner@example.test" || team.Access == nil || *team.Access != domain.AccessEditor {
		t.Errorf("owner and access: %+v", team)
	}
	if res.Calendars[0].Owner != nil || res.Calendars[0].Access != nil || res.Calendars[0].Untrusted.Description != nil {
		t.Errorf("absent members must be nil: %+v", res.Calendars[0])
	}
	if d := res.Calendars[1].Untrusted.Description; d == nil || *d != "Our team" {
		t.Errorf("description: %v", d)
	}
	if d := res.Calendars[1].Defaults; d.DurationMinutes != 45 || !d.ShowsAsBusy || len(d.Reminders) != 1 ||
		d.Reminders[0] != (domain.Reminder{Channel: domain.ReminderPush, Before: "PT15M"}) || d.AllDayReminders == nil || len(d.AllDayReminders) != 0 {
		t.Errorf("defaults: %+v", d)
	}
	// One call: one listing, then one read per Calendar, by ID, within a budget that holds them.
	if len(p.begins) != 1 || p.begins[0].Tool != CalendarsListTool || p.begins[0].Deadline != 40*time.Second ||
		p.begins[0].Budget != 1+MaxCalendars {
		t.Errorf("begin: %+v", p.begins)
	}
	if p.lists != 1 || !slices.Equal(p.gets, []string{"id-home", "id-team-p", "id-team-s", "id-feed", "id-hol"}) || p.closed != 1 {
		t.Errorf("lists %d gets %v closed %d", p.lists, p.gets, p.closed)
	}
}

func TestCalendarsListOfAnEmptyAccountIsAnEmptyListNotNull(t *testing.T) {
	p := &calPort{}
	res, e := newCalendars(p).List(context.Background(), CalendarsListInput{})
	if e != nil {
		t.Fatalf("%+v", e)
	}
	b, _ := json.Marshal(res)
	if string(b) != `{"calendars":[]}` {
		t.Fatalf("%s", b)
	}
	if p.lists != 1 || len(p.gets) != 0 || p.closed != 1 {
		t.Errorf("lists %d gets %v closed %d", p.lists, p.gets, p.closed)
	}
}

func TestCalendarsListFailsWholeWhenOneReadFailsAndNamesTheCode(t *testing.T) {
	p := &calPort{account: fourKinds(), getErr: map[string]error{
		"id-team-s": &backend.Failure{Code: string(domain.CodeTimeout), Message: "slow", Retryable: true},
	}}
	res, e := newCalendars(p).List(context.Background(), CalendarsListInput{})
	if e == nil || e.Code != domain.CodeTimeout || !e.Retryable || len(res.Calendars) != 0 {
		t.Fatalf("%+v %+v", res, e)
	}
	if p.closed != 1 {
		t.Error("the session was not closed")
	}
	// an error that is not a port failure is the Server's fault and its text does not pass on
	p = &calPort{account: fourKinds(), listErr: errors.New("secret detail sk-0123456789abcdef")}
	_, e = newCalendars(p).List(context.Background(), CalendarsListInput{})
	if e == nil || e.Code != domain.CodeBackendError || strings.Contains(e.Message, "secret") {
		t.Fatalf("%+v", e)
	}
	p = &calPort{beginErr: &backend.Failure{Code: string(domain.CodeTimeout), Message: "lock", Details: domain.TimeoutDetails{Reason: domain.TimeoutLockWait}}}
	if _, e = newCalendars(p).List(context.Background(), CalendarsListInput{}); e == nil || e.Code != domain.CodeTimeout {
		t.Fatalf("%+v", e)
	}
}

func TestCalendarGetResolvesANameToItsIDAndReadsOnlyByID(t *testing.T) {
	p := &calPort{account: fourKinds()}
	res, e := newCalendars(p).Get(context.Background(), CalendarGetInput{Calendar: "Feed"})
	if e != nil {
		t.Fatalf("%+v", e)
	}
	c := res.Calendar
	if c.ID != "id-feed" || c.Kind != domain.CalendarSubscribed || c.Untrusted.Name != "Feed" || c.Defaults == nil || c.Defaults.DurationMinutes != 15 {
		t.Fatalf("%+v", c)
	}
	if len(p.begins) != 1 || p.begins[0] != (backend.CallSpec{Tool: CalendarGetTool, Budget: 2, Deadline: 40 * time.Second}) {
		t.Errorf("begin: %+v", p.begins)
	}
	if p.lists != 1 || !slices.Equal(p.gets, []string{"id-feed"}) || p.closed != 1 {
		t.Errorf("lists %d gets %v closed %d", p.lists, p.gets, p.closed)
	}
	// by ID: the same read
	p = &calPort{account: fourKinds()}
	if res, e = newCalendars(p).Get(context.Background(), CalendarGetInput{Calendar: "id-hol"}); e != nil || res.Calendar.Kind != domain.CalendarHolidays {
		t.Fatalf("%+v %+v", res, e)
	}
	if !slices.Equal(p.gets, []string{"id-hol"}) {
		t.Errorf("gets %v", p.gets)
	}
}

func TestCalendarGetNeverGivesTheBackendAnythingButARealID(t *testing.T) {
	account := fourKinds()
	ids := map[string]bool{}
	for _, c := range account {
		ids[c.ID] = true
	}
	for _, ref := range []string{"Home", "id-home", "Team", "Feed", "Holidays", "id-team-s", "nothing", "id-nothing", "--calendar=x", "", " ", "Home\n"} {
		p := &calPort{account: account}
		_, _ = newCalendars(p).Get(context.Background(), CalendarGetInput{Calendar: ref})
		for _, id := range p.gets {
			if !ids[id] {
				t.Errorf("reference %q reached the Backend as %q, which is no Calendar ID", ref, id)
			}
		}
	}
}

func TestCalendarGetRefusesWithNoReadWhenNothingOrSeveralMatch(t *testing.T) {
	p := &calPort{account: fourKinds()}
	_, e := newCalendars(p).Get(context.Background(), CalendarGetInput{Calendar: "Team"})
	if e == nil || e.Code != domain.CodeAmbiguous {
		t.Fatalf("%+v", e)
	}
	if d := e.Details.(domain.AmbiguousDetails); len(d.Candidates) != 2 || d.Candidates[0].ID != "id-team-p" || d.Candidates[1].ID != "id-team-s" {
		t.Errorf("%+v", d)
	}
	_, e = newCalendars(p).Get(context.Background(), CalendarGetInput{Calendar: "Nope"})
	if e == nil || e.Code != domain.CodeNotFound {
		t.Fatalf("%+v", e)
	}
	if len(p.gets) != 0 || p.lists != 2 || p.closed != 2 {
		t.Errorf("gets %v lists %d closed %d", p.gets, p.lists, p.closed)
	}
}

func TestCalendarGetWithNoReferenceAndNoDefaultIsRefusedBeforeAnyBackendCall(t *testing.T) {
	p := &calPort{account: fourKinds()}
	_, e := newCalendars(p).Get(context.Background(), CalendarGetInput{})
	d, _ := e.Details.(domain.ValidationDetails)
	if e == nil || e.Code != domain.CodeValidation || d.Field != "calendar" || d.Reason != domain.ReasonRequired {
		t.Fatalf("%+v", e)
	}
	if len(p.begins) != 0 {
		t.Errorf("the Backend was begun: %+v", p.begins)
	}
}

func TestResolveCalendarIsOneFunctionALaterToolCanCall(t *testing.T) {
	p := &calPort{account: fourKinds()}
	sess, _ := p.Begin(context.Background(), backend.CallSpec{Tool: "later", Budget: 1, Deadline: time.Second})
	c, e := ResolveCalendar(context.Background(), sess, "Home")
	if e != nil || c.ID != "id-home" || p.lists != 1 || len(p.gets) != 0 {
		t.Fatalf("%+v %+v lists %d gets %v", c, e, p.lists, p.gets)
	}
	if _, e = ResolveCalendar(context.Background(), sess, "Team"); e == nil || e.Code != domain.CodeAmbiguous {
		t.Fatalf("%+v", e)
	}
	p.listErr = &backend.Failure{Code: string(domain.CodeAuthRequired), Message: "sign in", Details: domain.AuthDetails{Profile: "main", Command: "x login"}}
	if _, e = ResolveCalendar(context.Background(), sess, "Home"); e == nil || e.Code != domain.CodeAuthRequired {
		t.Fatalf("%+v", e)
	}
}

func TestCalendarsListOfMoreCalendarsThanTheBudgetHoldsIsRefusedNotShortened(t *testing.T) {
	p := &calPort{}
	for i := 0; i <= MaxCalendars; i++ {
		p.account = append(p.account, backend.Calendar{ID: "id-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Name: "n", Colour: "#000000", Kind: "personal", Defaults: defaultsOf(30)})
	}
	res, e := newCalendars(p).List(context.Background(), CalendarsListInput{})
	d, _ := e.Details.(domain.ValidationDetails)
	if e == nil || e.Code != domain.CodeValidation || d.Reason != domain.ReasonBudget || len(res.Calendars) != 0 {
		t.Fatalf("%+v %+v", res, e)
	}
	if len(p.gets) != 0 || p.closed != 1 {
		t.Errorf("gets %d closed %d", len(p.gets), p.closed)
	}
	// exactly the maximum is read in full
	p.account = p.account[:MaxCalendars]
	p.gets = nil
	if res, e = newCalendars(p).List(context.Background(), CalendarsListInput{}); e != nil || len(res.Calendars) != MaxCalendars || len(p.gets) != MaxCalendars {
		t.Fatalf("%d %+v", len(res.Calendars), e)
	}
}

func TestCalendarGetUsesTheConfiguredDefaultAndAnExplicitCalendarOverridesIt(t *testing.T) {
	p := &calPort{account: fourKinds()}
	c := newCalendars(p)
	c.DefaultCalendar = "Home"
	res, e := c.Get(context.Background(), CalendarGetInput{})
	if e != nil || res.Calendar.ID != "id-home" {
		t.Fatalf("the default: %+v %+v", res, e)
	}
	res, e = c.Get(context.Background(), CalendarGetInput{Calendar: "Feed"})
	if e != nil || res.Calendar.ID != "id-feed" {
		t.Fatalf("the alternate: %+v %+v", res, e)
	}
	if !slices.Equal(p.gets, []string{"id-home", "id-feed"}) {
		t.Errorf("reads %v", p.gets)
	}
	// the default may be an ID as well as a name
	c.DefaultCalendar = "id-hol"
	if res, e = c.Get(context.Background(), CalendarGetInput{}); e != nil || res.Calendar.ID != "id-hol" {
		t.Fatalf("%+v %+v", res, e)
	}
}

func TestCalendarGetFailsHonestlyOnAnUnknownOrAmbiguousDefaultAndNeverRepeatsIt(t *testing.T) {
	for _, tc := range []struct {
		name, def string
		code      domain.ErrorCode
		message   string
	}{
		{"unknown", "Secret Plans", domain.CodeNotFound, "default_calendar names no Calendar"},
		{"ambiguous", "Team", domain.CodeAmbiguous, "several Calendars have the name given as default_calendar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &calPort{account: fourKinds()}
			c := newCalendars(p)
			c.DefaultCalendar = tc.def
			_, e := c.Get(context.Background(), CalendarGetInput{})
			if e == nil || e.Code != tc.code || !strings.Contains(e.Message, tc.message) || strings.Contains(e.Message, tc.def) {
				t.Fatalf("%+v", e)
			}
			if len(p.gets) != 0 {
				t.Errorf("reads %v", p.gets)
			}
			// an explicit Calendar that resolves is not affected by a bad default
			if res, e := c.Get(context.Background(), CalendarGetInput{Calendar: "Home"}); e != nil || res.Calendar.ID != "id-home" {
				t.Fatalf("%+v %+v", res, e)
			}
		})
	}
}

func TestAnExplicitUnknownCalendarIsNotReplacedByTheDefault(t *testing.T) {
	p := &calPort{account: fourKinds()}
	c := newCalendars(p)
	c.DefaultCalendar = "Home"
	_, e := c.Get(context.Background(), CalendarGetInput{Calendar: "Nope"})
	if e == nil || e.Code != domain.CodeNotFound || strings.Contains(e.Message, "default_calendar") {
		t.Fatalf("%+v", e)
	}
}
