// Package backend is the outbound port to the Backend: a call is
// begun with a deadline and an invocation budget, the work happens inside the
// returned Session, and a failure is a *Failure. The port imports nothing from
// the module (the layering rules draw no arrow out of it), so a failure names
// its error code as a string; the application maps it onto the domain error.
//
// The typed commands so far: the authenticated read behind `health`, the
// Calendar reads, the Event listing, the read of one Event and the three writes
// (the creation, the change and the deletion of an Event). A write is one Backend invocation that
// is never repeated; a failure of it either says that nothing happened or
// carries the code outcome_unknown. Later work that writes more adds its
// commands here.
package backend

import (
	"context"
	"time"
)

// CallSpec describes one Tool call: its name, the number of Backend
// invocations it may make and the deadline from which every wait is drawn.
type CallSpec struct {
	Tool     string
	Budget   int
	Deadline time.Duration
}

// Port begins calls. Begin takes the Profile lock or fails with a *Failure
// whose code is timeout (details.reason lock_wait).
type Port interface {
	Begin(ctx context.Context, spec CallSpec) (Session, error)
}

// Session is the scope of one call's Backend work. Close ends the call; it
// never waits for a Backend process that outlived its answer.
type Session interface {
	// CheckSession is one authenticated read. A session that is missing or
	// expired is an answer (Usable false, with a Reason), not an error.
	CheckSession(ctx context.Context) (SessionState, error)
	// Calendars lists every Calendar of the account, without their defaults. An
	// empty account is an empty list. It is one Backend invocation.
	Calendars(ctx context.Context) ([]Calendar, error)
	// Calendar reads one Calendar, with its defaults, by its ID. The ID must be
	// one a listing returned: the Backend would also take a name. It is one
	// Backend invocation.
	Calendar(ctx context.Context, id string) (Calendar, error)
	// Events reads one page of the Event listing. It is one Backend invocation.
	Events(ctx context.Context, q EventsQuery) (EventsPage, error)
	// Event reads one Event, or one Occurrence of a Series, from the Calendar
	// named in the query. An Event the Calendar does not hold is a *Failure with
	// the code not_found. It is one Backend invocation.
	Event(ctx context.Context, q EventQuery) (Event, error)
	// CreateEvent creates one Event. It is one Backend invocation and is never
	// repeated. Its failure either says nothing was created or is outcome_unknown.
	CreateEvent(ctx context.Context, c EventCreate) (EventCreated, error)
	// UpdateEvent changes one Event, one Occurrence or a Series and the Occurrences
	// after one. It is one Backend invocation and is never repeated. Its failure
	// either says nothing was changed or is outcome_unknown.
	UpdateEvent(ctx context.Context, u EventUpdate) (EventUpdated, error)
	// PreviewUpdate asks the Backend what UpdateEvent would do and changes nothing: it
	// returns the changes to single Occurrences the update would drop, none for an
	// empty list. It is one Backend invocation. An answer of a shape the Server does
	// not know is a *Failure with the code backend_contract.
	PreviewUpdate(ctx context.Context, u EventUpdate) ([]RemovedChange, error)
	// DeleteEvent deletes one Event, one Occurrence, a Series, or an Occurrence and every
	// later one. It is one Backend invocation and is never repeated. Its failure either
	// says nothing was deleted or is outcome_unknown.
	DeleteEvent(ctx context.Context, d EventDelete) (EventDeleted, error)
	Close()
}

// SessionState is the Backend session of the Profile.
type SessionState struct {
	Usable bool
	Reason string // why it is not usable: auth_required or human_verification_required
	// Failure is, when the session is not usable, the error a Tool that needs a
	// session answers with: it names the Profile and the exact terminal command.
	Failure *Failure
}

// Failure is a failed Port operation. Code is an error code; Message is
// safe to show (the adapter never puts Backend output in it); Details is the
// code's details value, or nil.
type Failure struct {
	Code      string
	Message   string
	Retryable bool
	Details   any
}

func (f *Failure) Error() string { return f.Message }
