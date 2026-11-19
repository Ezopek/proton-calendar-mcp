package protoncli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strconv"
	"strings"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
	"github.com/Ezopek/proton-calendar-manager/internal/runner"
)

// The creation of an Event: one execution invocation of `calendar events create`
// that is never repeated. The Backend prints
// {"action":"created","count":1,"dry_run":false,"ids":["<calendar>/<event>"],"kind":"event","name":...}
// and an Event's references are built from that ID alone.
var eventCreateCommand = []string{"calendar", "events", "create"}

// CreateEvent runs the one write. A failure either says that nothing was created
// (the refusals before a process starts, and the exit statuses the Backend raises
// before it sends anything) or is outcome_unknown, with the advice that goes with
// it. Every other way for it to end is unknown: a deadline, a killed process, too
// much output, an exit status the Server does not know, and an exit status 0 whose
// output is not exactly the confirmation of one Event in the Calendar asked for.
func (s *session) CreateEvent(ctx context.Context, c port.EventCreate) (port.EventCreated, error) {
	tail, err := createArgs(c)
	if err != nil {
		return port.EventCreated{}, err
	}
	res, err := s.execute(ctx, eventCreateCommand, "", c.Zone, tail...)
	if err != nil {
		return port.EventCreated{}, s.writeFailure(res, err, createWords)
	}
	return decodeCreated(res.Stdout, c.CalendarID)
}

// createArgs are the flags of the creation, in a fixed order (a recorded fixture
// is found by its exact argv). Nothing here comes from the caller unchecked: the
// application validated every value, and each travels as the value of its own flag.
func createArgs(c port.EventCreate) ([]string, error) {
	if c.CalendarID == "" || c.Zone == "" || c.Title == "" || c.Start == "" || c.End == "" {
		return nil, &port.Failure{Code: string(domain.CodeBackendError), Message: "the Event to create is incomplete; nothing was created"}
	}
	tail := []string{"--calendar=" + c.CalendarID, "--title=" + c.Title, "--start=" + c.Start, "--end=" + c.End}
	if c.AllDay {
		tail = append(tail, "--all-day=true")
	}
	if c.Description != "" {
		tail = append(tail, "--description="+c.Description)
	}
	if c.Location != "" {
		tail = append(tail, "--location="+c.Location)
	}
	if c.RRule != "" {
		tail = append(tail, "--rrule="+c.RRule)
	}
	for _, r := range c.Reminders {
		text, ok := reminderText(r)
		if !ok {
			return nil, &port.Failure{Code: string(domain.CodeBackendError), Message: "a reminder is not in a form the Backend takes; nothing was created"}
		}
		tail = append(tail, "--remind="+text)
	}
	return tail, nil
}

// reminderText is the Backend's spelling of a reminder, the inverse of
// parseReminder for the forms domain.ParseReminderBefore accepts: `<n>d`, `<n>h`,
// `<n>m` or `<h>h<m>m`, with `:email` for the e-mail channel. Anything else is
// refused, never rewritten.
func reminderText(r port.Reminder) (string, bool) {
	d, h, m, ok := domain.ParseReminderBefore(r.Before)
	if !ok {
		return "", false
	}
	var text string
	switch {
	case d > 0:
		text = strconv.Itoa(d) + "d"
	case h > 0 && m > 0:
		text = strconv.Itoa(h) + "h" + strconv.Itoa(m) + "m"
	case h > 0:
		text = strconv.Itoa(h) + "h"
	default:
		text = strconv.Itoa(m) + "m"
	}
	switch r.Channel {
	case string(domain.ReminderPush):
	case string(domain.ReminderEmail):
		text += ":email"
	default:
		return "", false
	}
	return text, true
}

// wireWrite is what a write prints on success (internal/service, the mutation
// result): the action, how many things it touched, whether it was a dry run, their
// IDs as `<calendar>/<thing>`, the kind and the name.
type wireWrite struct {
	Action *string   `json:"action"`
	Count  *int      `json:"count"`
	DryRun *bool     `json:"dry_run"`
	IDs    *[]string `json:"ids"`
	Kind   *string   `json:"kind"`
}

// decodeCreated reads the confirmation strictly. The write has been done when the
// Backend exits 0, so an output that is not exactly the confirmation of one Event
// in the Calendar asked for is not a contract failure but an unknown outcome.
func decodeCreated(out []byte, calendarID string, opts ...json.Options) (port.EventCreated, error) {
	var w wireWrite
	if err := json.Unmarshal(out, &w, opts...); err != nil || w.Action == nil || *w.Action != "created" ||
		w.DryRun == nil || *w.DryRun || w.Count == nil || *w.Count != 1 || w.IDs == nil || len(*w.IDs) != 1 ||
		w.Kind == nil || *w.Kind != "event" {
		return port.EventCreated{}, unknownOutcome("the Backend's answer to the creation was not the confirmation of one Event")
	}
	id, ok := strings.CutPrefix((*w.IDs)[0], calendarID+"/")
	if !ok {
		return port.EventCreated{}, unknownOutcome("the Backend's answer to the creation named an Event of another Calendar")
	}
	ref, err := domain.EncodeEventRef(id, "")
	if err != nil {
		return port.EventCreated{}, unknownOutcome("the Backend's answer to the creation held an Event ID the Server cannot use")
	}
	return port.EventCreated{Ref: ref, CalendarID: calendarID}, nil
}

// unknownOutcome is the one place that builds an outcome_unknown failure of the
// adapter: it is not retryable, and it carries the advice every such answer has.
func unknownOutcome(why string) *port.Failure {
	return &port.Failure{Code: string(domain.CodeOutcomeUnknown), Message: why + ": " + domain.OutcomeUnknownAdvice}
}

// writeWords are the words of a write's definite failures: what each Tool says when
// the Backend never sent anything.
type writeWords struct{ nothing, notFound, invalid string }

var createWords = writeWords{
	nothing:  "nothing was created",
	notFound: "the Backend found no such Calendar; nothing was created",
	invalid:  "the Backend refused the Event as invalid; nothing was created",
}

// writeFailure is the port's answer to a failed write. The runner's refusals
// already say what they are (read-only mode, a lock wait, a deadline before the
// start, a deadline after it); a failure before a process started says nothing
// was created; the Backend's exit statuses 1 (the command line or the Event was
// refused), 2 (authentication) and 3 (no such Calendar) are raised before anything
// is sent. Everything else, including a status 5 that may come after the request
// was sent, is an unknown outcome.
func (s *session) writeFailure(res runner.Result, err error, w writeWords) error {
	var r *runner.Refusal
	if errors.As(err, &r) {
		return failureOf(err)
	}
	var f *runner.Failure
	if errors.As(err, &f) {
		switch {
		case f.Kind == runner.FailInvalid:
			return &port.Failure{Code: string(domain.CodeBackendError), Message: "the Backend could not be run; " + w.nothing}
		case f.Kind == runner.FailExit && f.ExitCode == exitAuth:
			return s.a.authFailure(res.Stderr)
		case f.Kind == runner.FailExit && f.ExitCode == exitNotFound:
			return &port.Failure{Code: string(domain.CodeNotFound), Message: w.notFound}
		case f.Kind == runner.FailExit && f.ExitCode == exitUserError:
			return &port.Failure{
				Code: string(domain.CodeValidation), Message: w.invalid,
				Details: domain.ValidationDetails{Reason: domain.ReasonInvalidInput},
			}
		}
	}
	return unknownOutcome("the Backend's run did not end with an answer the Server can rely on")
}
