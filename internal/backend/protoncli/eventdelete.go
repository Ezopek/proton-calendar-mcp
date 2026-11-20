package protoncli

import (
	"context"
	"encoding/json/v2"

	port "github.com/Ezopek/proton-calendar-manager/internal/backend"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// The deletion of an Event: one execution invocation of `calendar events delete` that
// is never repeated. Its one argument is the target, `<calendar>/<event>`, and an
// Occurrence after an `@` as `calendar events get` reads it; the Backend would also
// take a title, which the Server never passes. Without an `@` the whole Series (or the
// one Event) goes, and with --onwards the Occurrence and every later one. The Backend
// prints the confirmation of `calendar events create` with the action `deleted` and the
// target as it was given. It exits 3 for an Event it does not hold, and an Occurrence
// that is not one of the Series' rule; it answers 0 again for an Occurrence it
// has already cancelled, so the Server reads the Occurrence before it deletes.
var eventDeleteCommand = []string{"calendar", "events", "delete"}

var deleteWords = writeWords{
	nothing:  "nothing was deleted",
	notFound: "the Backend found no such Event, or it was deleted already; nothing was deleted",
	invalid:  "the Backend refused the deletion as invalid; nothing was deleted",
}

// DeleteEvent runs the one write. Its failures are those of CreateEvent: a definite
// one says nothing was deleted, and everything else, an exit status 0 whose output is
// not exactly the confirmation of the deletion asked for included, is an unknown outcome.
func (s *session) DeleteEvent(ctx context.Context, d port.EventDelete) (port.EventDeleted, error) {
	target, tail, err := deleteArgs(d)
	if err != nil {
		return port.EventDeleted{}, err
	}
	res, err := s.execute(ctx, eventDeleteCommand, target, s.a.zone, tail...)
	if err != nil {
		return port.EventDeleted{}, s.writeFailure(res, err, deleteWords)
	}
	return decodeDeleted(res.Stdout, target, d)
}

// deleteArgs are the target and the flags of the deletion. The target is always an ID
// pair built from what the Server issued, never text from the caller.
func deleteArgs(d port.EventDelete) (target string, tail []string, err error) {
	bad := func(why string) (string, []string, error) {
		return "", nil, &port.Failure{Code: string(domain.CodeBackendError), Message: why + "; nothing was deleted"}
	}
	if d.CalendarID == "" || d.ID == "" || d.Following && d.Key == "" {
		return bad("the deletion is incomplete")
	}
	target = d.CalendarID + "/" + d.ID
	if d.Key != "" {
		occurrence, ok := occurrenceArg(d.Key)
		if !ok {
			return bad("the Occurrence is not one the Backend takes")
		}
		target += "@" + occurrence
	}
	if d.Following {
		tail = append(tail, "--onwards=true")
	}
	return target, tail, nil
}

// decodeDeleted reads the confirmation strictly. The deletion has been made when the
// Backend exits 0, so an output that is not exactly the confirmation of one Event, the
// one asked for, is not a contract failure but an unknown outcome. A Series prints more
// (how many Occurrences it held); that is not needed and not read.
func decodeDeleted(out []byte, target string, d port.EventDelete, opts ...json.Options) (port.EventDeleted, error) {
	var w wireWrite
	if err := json.Unmarshal(out, &w, opts...); err != nil || w.Action == nil || *w.Action != "deleted" ||
		w.DryRun == nil || *w.DryRun || w.Count == nil || *w.Count != 1 || w.IDs == nil || len(*w.IDs) != 1 ||
		w.Kind == nil || *w.Kind != "event" {
		return port.EventDeleted{}, unknownOutcome("the Backend's answer to the deletion was not the confirmation of one Event")
	}
	if (*w.IDs)[0] != target {
		return port.EventDeleted{}, unknownOutcome("the Backend's answer to the deletion named another Event than the one asked for")
	}
	return port.EventDeleted{CalendarID: d.CalendarID}, nil
}
