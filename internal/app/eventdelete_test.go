package app

import (
	"context"
	"errors"
	"testing"

	"github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

func del(t *testing.T, e *Events, in EventDeleteInput) EventDeleteResult {
	t.Helper()
	res, err := e.Delete(context.Background(), in)
	if err != nil {
		t.Fatalf("%+v: %+v", in, *err)
	}
	return res
}

func TestDeleteNamesTheEventByIDAndReadsItFirst(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	e.DefaultCalendar = "Home"
	res := del(t, e, EventDeleteInput{Ref: R("one")})
	if res.CalendarID != "id-home" || res.Deleted != "event" {
		t.Errorf("result: %+v", res)
	}
	if len(p.deletes) != 1 || p.deletes[0] != (backend.EventDelete{CalendarID: "id-home", ID: "one"}) {
		t.Fatalf("deletes: %+v", p.deletes)
	}
	last := p.begins[len(p.begins)-1]
	if last.Tool != EventDeleteTool || last.Budget != EventDeleteBudget || p.lists != 1 || len(p.gets) != 1 || p.closed != 1 {
		t.Errorf("%+v lists %d gets %d closed %d", last, p.lists, len(p.gets), p.closed)
	}
}

func TestDeleteScopeFollowsTheReferenceAndWhetherTheEventRepeats(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"), occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2))
	master := rowAt("ser", at("2026-11-05T09:00"))
	master.RRule, master.UID = strp("FREQ=WEEKLY"), strp("UID1@x")
	p.rows = append(p.rows, master)
	e.DefaultCalendar = "Home"
	occRef := seriesRef(t, "ser", domain.TimedKey(at("2026-11-12T09:00")))
	in := func(ref, scope string) EventDeleteInput { return EventDeleteInput{Ref: ref, Scope: scope} }
	for _, c := range []struct {
		name       string
		ref, scope string
		field      string
		reason     domain.ValidationReason
	}{
		{"series reference, no scope", R("ser"), "", "scope", domain.ReasonRequired},
		{"occurrence reference, no scope", occRef, "", "scope", domain.ReasonRequired},
		{"occurrence of a series reference", R("ser"), ScopeOccurrence, "scope", domain.ReasonInvalidInput},
		{"following of a series reference", R("ser"), ScopeFollowing, "scope", domain.ReasonInvalidInput},
		{"unknown scope", occRef, "everything", "scope", domain.ReasonInvalidInput},
		{"one-off, occurrence", R("one"), ScopeOccurrence, "scope", domain.ReasonInvalidInput},
		{"one-off, following", R("one"), ScopeFollowing, "scope", domain.ReasonInvalidInput},
	} {
		_, err := e.Delete(context.Background(), in(c.ref, c.scope))
		wantValidation(t, c.name, err, c.field, c.reason)
	}
	if len(p.deletes) != 0 {
		t.Fatalf("a refused call deleted: %+v", p.deletes)
	}
	// one-off Events: no scope, or series
	del(t, e, in(R("one"), ""))
	if res := del(t, e, in(R("one"), ScopeSeries)); res.Deleted != "event" {
		t.Errorf("one-off with scope series: %+v", res)
	}
	// occurrence: exactly the Occurrence the reference names
	if res := del(t, e, in(occRef, ScopeOccurrence)); res.Deleted != ScopeOccurrence {
		t.Errorf("occurrence: %+v", res)
	}
	if d := p.deletes[2]; d != (backend.EventDelete{CalendarID: "id-home", ID: "ser", Key: domain.TimedKey(at("2026-11-12T09:00"))}) {
		t.Errorf("occurrence: %+v", d)
	}
	// following: it and every later one
	del(t, e, in(occRef, ScopeFollowing))
	if d := p.deletes[3]; d != (backend.EventDelete{CalendarID: "id-home", ID: "ser", Key: domain.TimedKey(at("2026-11-12T09:00")), Following: true}) {
		t.Errorf("following: %+v", d)
	}
	// the Series, from its own reference and from the reference of one Occurrence: both name the Series
	del(t, e, in(R("ser"), ScopeSeries))
	del(t, e, in(occRef, ScopeSeries))
	for _, d := range p.deletes[4:] {
		if d != (backend.EventDelete{CalendarID: "id-home", ID: "ser"}) {
			t.Errorf("series: %+v", d)
		}
	}
}

func TestDeleteOfAnEventThatIsNotThereIsNotFoundAndDeletesNothing(t *testing.T) {
	occ := occurrence(t, "ser", "UID1@x", "2026-11-12T09:00", 2)
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"), occ)
	e.DefaultCalendar = "Home"
	// an Event the Calendar does not hold
	_, err := e.Delete(context.Background(), EventDeleteInput{Ref: R("nobody")})
	if err == nil || err.Code != domain.CodeNotFound {
		t.Errorf("unknown: %+v", err)
	}
	// an Occurrence cancelled since the reference was issued: the Backend would answer a second
	// deletion of it as a success, so the listing is what tells that it is gone
	p.cancelled = map[string]bool{occ.Ref: true}
	_, err = e.Delete(context.Background(), EventDeleteInput{Ref: occ.Ref, Scope: ScopeOccurrence})
	if err == nil || err.Code != domain.CodeNotFound {
		t.Errorf("cancelled: %+v", err)
	}
	if len(p.deletes) != 0 {
		t.Errorf("deleted: %+v", p.deletes)
	}
}

func TestDeleteCalendarSelectionFollowsTheOneRuleAndNothingIsDeletedOnAMiss(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	in := EventDeleteInput{Ref: R("one")}
	_, err := e.Delete(context.Background(), in)
	wantValidation(t, "neither", err, "calendar", domain.ReasonRequired)
	if len(p.begins) != 0 {
		t.Error("a call with no Calendar began a Backend call")
	}
	in.Calendar = "Nowhere"
	if _, err = e.Delete(context.Background(), in); err == nil || err.Code != domain.CodeNotFound {
		t.Errorf("unknown: %+v", err)
	}
	in.Calendar = "Team"
	if _, err = e.Delete(context.Background(), in); err == nil || err.Code != domain.CodeAmbiguous {
		t.Errorf("ambiguous: %+v", err)
	}
	if len(p.deletes) != 0 || len(p.gets) != 0 {
		t.Errorf("a Calendar that did not resolve still reached the Event: %+v %v", p.deletes, p.gets)
	}
	in.Calendar = "Home"
	del(t, e, in)
	// an Event of another Calendar is not found in this one
	in.Calendar = "Feed"
	if _, err = e.Delete(context.Background(), in); err == nil || err.Code != domain.CodeValidation && err.Code != domain.CodeNotFound {
		t.Errorf("another Calendar: %+v", err)
	}
	if len(p.deletes) != 1 {
		t.Errorf("deletes: %+v", p.deletes)
	}
}

func TestDeleteTakesNoCalendarThatTakesNoWrites(t *testing.T) {
	e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
	for _, cal := range []string{"Feed", "Holidays"} {
		_, err := e.Delete(context.Background(), EventDeleteInput{Ref: R("one"), Calendar: cal})
		wantValidation(t, cal, err, "calendar", domain.ReasonInvalidInput)
	}
	if len(p.deletes) != 0 {
		t.Errorf("deleted: %+v", p.deletes)
	}
}

func TestDeleteCarriesTheBackendsRefusalAndNeverRepeats(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		code domain.ErrorCode
	}{
		"not found":       {&backend.Failure{Code: string(domain.CodeNotFound), Message: "nothing was deleted"}, domain.CodeNotFound},
		"outcome unknown": {&backend.Failure{Code: string(domain.CodeOutcomeUnknown), Message: "unknown"}, domain.CodeOutcomeUnknown},
		"plain error":     {errors.New("boom"), ""},
	} {
		e, p := updater(oneOff("one", "2026-11-12T10:00", "Europe/Warsaw"))
		e.DefaultCalendar = "Home"
		p.deleteErr = c.err
		_, err := e.Delete(context.Background(), EventDeleteInput{Ref: R("one")})
		if err == nil || c.code != "" && err.Code != c.code {
			t.Errorf("%s: %+v", name, err)
		}
		if len(p.deletes) != 1 {
			t.Errorf("%s: the deletion was made %d times", name, len(p.deletes))
		}
	}
}
