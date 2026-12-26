package protoncli

import (
	"context"
	"encoding/json/v2"
	"strings"

	port "github.com/Ezopek/proton-calendar-mcp/internal/backend"
	"github.com/Ezopek/proton-calendar-mcp/internal/domain"
	"github.com/Ezopek/proton-calendar-mcp/internal/runner"
)

// The change of an Event: one execution invocation of `calendar events update` that
// is never repeated. Its first argument is the target, `<calendar>/<event>`, and an
// Occurrence after an `@` as `calendar events get` reads it. Without an `@` the
// whole Series (or the one Event) is changed, and with --onwards the Occurrence and
// every later one. The Backend prints the confirmation of `calendar events create`
// with the action `updated` and the target as it was given.
var eventUpdateCommand = []string{"calendar", "events", "update"}

var updateWords = writeWords{
	nothing:  "nothing was changed",
	notFound: "the Backend found no such Event; nothing was changed",
	invalid:  "the Backend refused the change as invalid; nothing was changed",
}

// UpdateEvent runs the one write. Its failures are those of CreateEvent: a definite
// one says nothing was changed, and everything else, an exit status 0 whose output is
// not exactly the confirmation of the change asked for included, is an unknown outcome.
func (s *session) UpdateEvent(ctx context.Context, u port.EventUpdate) (port.EventUpdated, error) {
	target, tail, err := updateArgs(u)
	if err != nil {
		return port.EventUpdated{}, err
	}
	res, err := s.execute(ctx, eventUpdateCommand, target, u.Zone, tail...)
	if err != nil {
		return port.EventUpdated{}, s.writeFailure(res, err, updateWords)
	}
	return decodeUpdated(res.Stdout, target, u)
}

// PreviewUpdate runs the change as a dry run, which writes nothing, and reads the changes
// to single Occurrences it would drop (`removed_exceptions`). Its failures are those of a
// read; an answer that is not the dry run of one Event, or whose list is not in the known
// shape, is a contract failure. A missing list is an empty one.
func (s *session) PreviewUpdate(ctx context.Context, u port.EventUpdate) ([]port.RemovedChange, error) {
	target, tail, err := updateArgs(u)
	if err != nil {
		return nil, err
	}
	res, err := s.run(ctx, runner.KindPreviewDryRun, eventUpdateCommand, target, u.Zone, tail...)
	if err != nil {
		return nil, s.readFailure(res, err)
	}
	return decodePreview(res.Stdout)
}

type wirePreview struct {
	wireWrite
	Removed *[]struct {
		Occurrence *string `json:"occurrence"`
		Change     *string `json:"change"`
	} `json:"removed_exceptions"`
}

const previewShape = "the Backend's dry run of the change did not match the expected shape"

func decodePreview(out []byte, opts ...json.Options) ([]port.RemovedChange, error) {
	var w wirePreview
	if err := json.Unmarshal(out, &w, opts...); err != nil || w.Action == nil || *w.Action != "updated" ||
		w.DryRun == nil || !*w.DryRun || w.Count == nil || *w.Count != 1 || w.IDs == nil || len(*w.IDs) != 1 ||
		w.Kind == nil || *w.Kind != "event" {
		return nil, contractError(previewShape)
	}
	var list []port.RemovedChange
	if w.Removed != nil {
		for _, r := range *w.Removed {
			if r.Occurrence == nil || *r.Occurrence == "" || r.Change == nil ||
				*r.Change != port.ChangeEdited && *r.Change != port.ChangeCancelled {
				return nil, contractError(previewShape)
			}
			list = append(list, port.RemovedChange{Occurrence: *r.Occurrence, Change: *r.Change})
		}
	}
	return list, nil
}

// updateArgs are the target and the flags of the change, in a fixed order (a recorded
// fixture is found by its exact argv). Only what the change names is sent: the
// Backend leaves everything else alone, and a flag it was not given is how it stays so.
func updateArgs(u port.EventUpdate) (target string, tail []string, err error) {
	bad := func(why string) (string, []string, error) {
		return "", nil, &port.Failure{Code: string(domain.CodeBackendError), Message: why + "; nothing was changed"}
	}
	if u.CalendarID == "" || u.ID == "" || u.Zone == "" || u.Following && u.Key == "" {
		return bad("the change is incomplete")
	}
	target = u.CalendarID + "/" + u.ID
	if u.Key != "" {
		occurrence, ok := occurrenceArg(u.Key)
		if !ok {
			return bad("the Occurrence is not one the Backend takes")
		}
		target += "@" + occurrence
	}
	if u.Title != nil {
		tail = append(tail, "--title="+*u.Title)
	}
	if u.Start != "" {
		tail = append(tail, "--start="+u.Start)
	}
	if u.End != "" {
		tail = append(tail, "--end="+u.End)
	}
	if u.AllDay != nil {
		if *u.AllDay {
			tail = append(tail, "--all-day=true")
		} else {
			tail = append(tail, "--all-day=false")
		}
	}
	if u.Description != nil {
		tail = append(tail, "--description="+*u.Description)
	}
	if u.Location != nil {
		tail = append(tail, "--location="+*u.Location)
	}
	if u.RRule != nil {
		tail = append(tail, "--rrule="+*u.RRule)
	}
	if u.Reminders != nil {
		if len(*u.Reminders) == 0 {
			tail = append(tail, "--no-remind=true")
		}
		for _, r := range *u.Reminders {
			text, ok := reminderText(r)
			if !ok {
				return bad("a reminder is not in a form the Backend takes")
			}
			tail = append(tail, "--remind="+text)
		}
	}
	if u.Following {
		tail = append(tail, "--onwards=true")
	}
	if len(tail) == 0 {
		return bad("the change names nothing to change")
	}
	return target, tail, nil
}

// decodeUpdated reads the confirmation strictly. The change has been made when the
// Backend exits 0, so an output that is not exactly the confirmation of one Event, the
// one asked for, is not a contract failure but an unknown outcome.
func decodeUpdated(out []byte, target string, u port.EventUpdate, opts ...json.Options) (port.EventUpdated, error) {
	var w wireWrite
	if err := json.Unmarshal(out, &w, opts...); err != nil || w.Action == nil || *w.Action != "updated" ||
		w.DryRun == nil || *w.DryRun || w.Count == nil || *w.Count != 1 || w.IDs == nil || len(*w.IDs) != 1 ||
		w.Kind == nil || *w.Kind != "event" {
		return port.EventUpdated{}, unknownOutcome("the Backend's answer to the change was not the confirmation of one Event")
	}
	// With --onwards (v5.9.0 and later) the Backend names the Series it split off, an
	// Event of the same Calendar without an Occurrence, instead of the target.
	if got := (*w.IDs)[0]; got != target && !(u.Following && newSeriesOf(got, u.CalendarID)) {
		return port.EventUpdated{}, unknownOutcome("the Backend's answer to the change named another Event than the one asked for")
	}
	ref, err := domain.EncodeEventRef(u.ID, u.Key)
	if err != nil {
		return port.EventUpdated{}, unknownOutcome("the Backend's answer to the change held an Event ID the Server cannot use")
	}
	return port.EventUpdated{Ref: ref, CalendarID: u.CalendarID}, nil
}

// newSeriesOf reports whether id is `<calendar>/<event>` of the given Calendar: an
// Event ID that names no Occurrence.
func newSeriesOf(id, calendarID string) bool {
	event, ok := strings.CutPrefix(id, calendarID+"/")
	return ok && event != "" && !strings.ContainsAny(event, "/@")
}
