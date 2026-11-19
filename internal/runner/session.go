package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/backendlock"
	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// The call Session is the only scope for Backend work apart from the
// startup gate's `version`. A Host fixes what one Server knows about its
// Profile; Begin starts a call and takes the Profile lock; Invoke runs one
// process of a closed kind; Close ends the call. Nothing here retries.

// Tool-call timings. They are variables of the Host only in tests.
const (
	defaultCeiling = 180 * time.Second // a child is killed this long after it was spawned
	defaultReadCap = 25 * time.Second  // the most a read invocation is waited for
)

// sessionKinds holds the fixed rows of the Session kinds: the flags a
// kind adds beyond the caller's own arguments. Environment and stdio are the
// same for all of them; the lock is the Session's.
var sessionKinds = map[Kind]struct {
	name  string
	flags []string
}{
	KindRead:          {"read", []string{"--confirm=mutations=deny"}},
	KindPreviewDryRun: {"preview_dryrun", []string{"--dry-run"}},
	KindExecution:     {"execution", []string{"--confirm=default", "--yes"}},
}

// reservedFlags are the flags a kind sets itself. A caller cannot pass them, so
// a read can never be made to mutate and an execution is never half-confirmed.
var reservedFlags = map[string]bool{"confirm": true, "yes": true, "y": true, "dry-run": true}

var (
	profileRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	wordRe    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	flagRe    = regexp.MustCompile(`^-{1,2}([A-Za-z][A-Za-z0-9-]*)=`)
)

// Refusal is a decision of the Session that already is an error: a lock
// wait that ran out, a budget, a deadline, a changed Backend. Process failures
// (a non-zero exit, too much output) are *Failure values for the adapter's
// error table.
type Refusal struct{ E domain.Error }

func (r *Refusal) Error() string { return r.E.Message }

func refuse(e domain.Error) *Refusal { return &Refusal{E: e} }

func invalid(msg string) *Refusal {
	return refuse(domain.NewError(domain.CodeValidation, msg, domain.ValidationDetails{Reason: domain.ReasonInvalidInput}))
}

// Late describes a child that exited after its invocation had already been
// answered (a deadline, a cancellation): the app writes it to the audit log as
// a late_outcome. It carries no Backend output.
type Late struct {
	Tool     string
	Kind     Kind
	Command  []string
	ExitCode int
	Killed   bool // the 180 s ceiling killed it
	Spawned  time.Time
	Exited   time.Time
}

// Host is what one Server fixes for its Profile. Gate and Accepted are the
// startup gate and the result it accepted: the gate's hash re-check runs
// before every spawn. Allowed is the closed set of command paths ("calendar
// events list"); an empty or missing set refuses everything. Reads is the part
// of it that only reads. Unless AllowWrites is set (read-write mode), a Host
// runs nothing but the read kind of a command on Reads, and refuses the rest
// before it starts a process. OnLate may be nil.
type Host struct {
	Profile     string
	StateDir    string
	BackendPath string
	Gate        backendlock.Gate
	Accepted    backendlock.Result
	Allowed     map[string]bool
	Reads       map[string]bool
	AllowWrites bool
	OnLate      func(Late)

	ceiling, readCap time.Duration // test seams; zero means the constants above
	afterAnswer      func()        // test seam: runs in the waiter right after the child's result is published
	active           sync.WaitGroup
}

// CallSpec describes one Tool call: its name, the number of Backend invocations
// it may make, and its deadline, from which lock wait and every invocation draw.
type CallSpec struct {
	Tool     string
	Budget   int
	Deadline time.Duration
}

func (h *Host) lockPath() string {
	return filepath.Join(h.StateDir, "locks", h.Profile+".lock")
}

func (h *Host) home() string { return filepath.Join(h.StateDir, "backend-home", h.Profile) }

func (h *Host) ceilingOrDefault() time.Duration {
	if h.ceiling > 0 {
		return h.ceiling
	}
	return defaultCeiling
}

func (h *Host) readCapOrDefault() time.Duration {
	if h.readCap > 0 {
		return h.readCap
	}
	return defaultReadCap
}

func lockWait(msg string) *Refusal {
	return refuse(domain.NewError(domain.CodeTimeout, msg, domain.TimeoutDetails{Reason: domain.TimeoutLockWait}))
}

// Begin starts a call: it takes the in-process gate and the OS lock of the
// Profile (in that order), both bounded by the call's deadline, or answers
// timeout with details.reason lock_wait and has executed nothing.
func (h *Host) Begin(ctx context.Context, spec CallSpec) (*Session, error) {
	switch {
	case !profileRe.MatchString(h.Profile):
		return nil, errors.New("runner: the Profile name is not valid")
	case !filepath.IsAbs(h.StateDir):
		return nil, errors.New("runner: the state directory must be absolute")
	case !filepath.IsAbs(h.BackendPath) && !windowsAbs(h.BackendPath):
		return nil, errors.New("runner: the Backend path must be absolute")
	case spec.Tool == "" || spec.Deadline <= 0 || spec.Budget < 0:
		return nil, errors.New("runner: a call needs a Tool, a deadline and a non-negative budget")
	}
	deadline := time.Now().Add(spec.Deadline)
	lctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	releaseGate, err := acquireGate(lctx, h.lockPath())
	if err != nil {
		return nil, lockWait("another call holds the Profile and the wait ran out")
	}
	fl, err := lockFile(lctx, h.lockPath())
	if err != nil {
		releaseGate()
		if lctx.Err() != nil {
			return nil, lockWait("another Server instance holds the Profile and the wait ran out")
		}
		return nil, fail(FailStart, "could not take the Profile lock")
	}
	if err := os.MkdirAll(h.home(), 0o700); err != nil {
		fl.release()
		releaseGate()
		return nil, fail(FailStart, "could not prepare the Backend home")
	}
	h.active.Add(1)
	return &Session{host: h, spec: spec, deadline: deadline, gate: releaseGate, lock: fl, done: make(chan struct{})}, nil
}

// Session is one Tool call's scope for Backend work. It is safe for the
// invocations of one call to be made one after another; the Profile lock makes
// calls exclusive, and a Session starts at most one child at a time.
type Session struct {
	host     *Host
	spec     CallSpec
	deadline time.Time
	gate     func()
	lock     *fileLock
	done     chan struct{}

	mu       sync.Mutex
	used     int
	running  int
	closed   bool
	released bool
}

// Remaining is the number of invocations the call may still make.
func (s *Session) Remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spec.Budget - s.used
}

func budgetRefusal() *Refusal {
	return refuse(domain.NewError(domain.CodeValidation, "the call would exceed its Backend invocation budget",
		domain.ValidationDetails{Reason: domain.ReasonBudget}))
}

// Reserve checks that n more invocations fit the budget, so that a pipeline can
// reserve its execution and read-back before it starts. It spends nothing.
func (s *Session) Reserve(n int) error {
	if n < 0 {
		return invalid("a reservation cannot be negative")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used+n > s.spec.Budget {
		return budgetRefusal()
	}
	return nil
}

// Invocation is one Backend process to run: a kind, the command path and the
// arguments. Arguments are the caller's typed values, each flag as --name=value;
// the kind adds its own fixed flags.
type Invocation struct {
	Kind    Kind
	Command []string
	Args    []string
}

func (h *Host) allowed(command []string) bool {
	for _, w := range command {
		if !wordRe.MatchString(w) {
			return false
		}
	}
	return len(command) > 0 && h.Allowed[strings.Join(command, " ")]
}

func checkArgs(args []string) error {
	for _, a := range args {
		switch {
		case a == "":
			return errors.New("an empty argument")
		case strings.HasPrefix(a, "-"):
			m := flagRe.FindStringSubmatch(a)
			if m == nil {
				return errors.New("a flag must be written --name=value")
			}
			if reservedFlags[strings.ToLower(m[1])] {
				return errors.New("a flag that belongs to the invocation kind")
			}
		}
	}
	return nil
}

// answerFor is the answer for a deadline or a cancellation: what the caller
// is told depends on the kind and on whether the process had been spawned.
func answerFor(kind Kind, spawned bool, cancelled bool) *Refusal {
	why := "the call's deadline passed"
	if cancelled {
		why = "the call was cancelled"
	}
	if spawned && kind == KindExecution {
		return refuse(domain.NewError(domain.CodeOutcomeUnknown, why+" while the Backend was executing; the outcome is unknown: "+domain.OutcomeUnknownAdvice, nil))
	}
	if kind == KindRead {
		return refuse(domain.NewError(domain.CodeTimeout, why+" before the read finished", nil))
	}
	return refuse(domain.NewError(domain.CodeTimeout, why+" before the execution started",
		domain.TimeoutDetails{Reason: domain.TimeoutPreExecution}))
}

// Invoke runs one process and waits for it, but not past the call's deadline
// (a read: not past min(remaining, 25 s)) or the caller's cancellation. In that
// case it answers at once and the child is left alone: it runs to its exit, or
// is killed 180 s after it was spawned, and its late exit goes to OnLate.
func (s *Session) Invoke(ctx context.Context, inv Invocation) (Result, error) {
	row, ok := sessionKinds[inv.Kind]
	if !ok {
		return Result{}, fail(FailInvalid, "request has an unknown invocation kind")
	}
	h := s.host
	if !h.allowed(inv.Command) {
		return Result{}, invalid("the command is not one of the allowed Backend commands")
	}
	if err := checkArgs(inv.Args); err != nil {
		return Result{}, invalid("an argument was refused: " + err.Error())
	}
	if !h.AllowWrites && (inv.Kind != KindRead || !h.Reads[strings.Join(inv.Command, " ")]) {
		return Result{}, refuse(domain.NewError(domain.CodeWriteNotAllowed,
			"the Server is in read-only mode and this Backend command is not a read; it was not run", nil))
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Result{}, fail(FailInvalid, "the call is already closed")
	}
	if s.running > 0 {
		// One Backend process at a time per Profile also holds inside a call: a
		// child that outlived its answer must exit first, or the next start
		// would overlap it (and would be a retry).
		s.mu.Unlock()
		return Result{}, fail(FailInvalid, "an earlier invocation of this call is still running")
	}
	remaining := time.Until(s.deadline)
	switch {
	case ctx.Err() != nil:
		s.mu.Unlock()
		return Result{}, answerFor(inv.Kind, false, true)
	case remaining <= 0:
		s.mu.Unlock()
		return Result{}, answerFor(inv.Kind, false, false)
	case s.used >= s.spec.Budget:
		s.mu.Unlock()
		return Result{}, budgetRefusal()
	}
	// The gate's hash re-check, before every spawn.
	if chk := h.Gate.Recheck(h.BackendPath, h.Accepted); !chk.OK {
		s.mu.Unlock()
		return Result{}, refuse(domain.NewError(domain.CodeBackendVersionMismatch, "the Backend is not the locked build",
			domain.BackendMismatchDetails{Expected: chk.ExpectedVersion, Actual: chk.ActualVersion, Reason: string(chk.Reason)}))
	}
	if err := checkPath(runtime.GOOS, h.BackendPath); err != nil {
		s.mu.Unlock()
		return Result{}, fail(FailInvalid, "path refused: %v", err)
	}
	// The re-check reads the binary and can take time. The deadline is absolute
	// and the caller may have gone meanwhile: look at both again, and start
	// nothing past either (what is left is measured after the preflight, so the
	// wait below never exceeds the deadline). Only the instant between this
	// look and the process start is unguarded.
	if ctx.Err() != nil {
		s.mu.Unlock()
		return Result{}, answerFor(inv.Kind, false, true)
	}
	if remaining = time.Until(s.deadline); remaining <= 0 {
		s.mu.Unlock()
		return Result{}, answerFor(inv.Kind, false, false)
	}
	s.used++
	s.running++
	s.mu.Unlock()

	wait := remaining
	if inv.Kind == KindRead && h.readCapOrDefault() < wait {
		wait = h.readCapOrDefault()
	}
	child, err := s.start(ctx, inv, row.name, append(append(append([]string{}, inv.Command...), inv.Args...), row.flags...))
	if err != nil {
		s.childExited()
		return Result{}, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-child.done:
		return child.result, child.err
	case <-ctx.Done():
		return child.abandon(answerFor(inv.Kind, true, true))
	case <-timer.C:
		return child.abandon(answerFor(inv.Kind, true, false))
	}
}

// child is one running process and the single decision about who answers for it.
type child struct {
	mu        sync.Mutex
	answered  bool // the waiter returned the result, or the caller was answered without it
	abandoned bool
	done      chan struct{}
	result    Result
	err       error
}

// abandon answers the caller without the result, unless the child finished
// first, in which case its result is returned instead.
func (c *child) abandon(answer *Refusal) (Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.answered {
		return c.result, c.err
	}
	c.answered, c.abandoned = true, true
	return Result{}, answer
}

// start spawns the child, the one place in the program that starts a Backend
// for a Session. It is called once per Invoke and never in a loop.
func (s *Session) start(ctx context.Context, inv Invocation, name string, argv []string) (*child, error) {
	h := s.host
	// The child is bound to its own ceiling and never to the request context.
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.ceilingOrDefault())
	cmd := exec.CommandContext(cctx, h.BackendPath, argv...)
	cmd.Env = Env(runtime.GOOS, os.Getenv, h.home())
	cmd.Dir = h.home()
	cmd.WaitDelay = waitDelay
	cmd.ExtraFiles = s.lock.inherited()
	var out, errOut capped
	cmd.Stdout, cmd.Stderr = &out, &errOut // stdin stays nil: the null device
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fail(FailStart, "could not be started")
	}
	spawned := time.Now()
	c := &child{done: make(chan struct{})}
	go func() {
		runErr := cmd.Wait()
		killed := errors.Is(cctx.Err(), context.DeadlineExceeded)
		cancel()
		res := Result{Stdout: out.buf.Bytes(), Stderr: errOut.buf.Bytes(), Truncated: out.truncated || errOut.truncated}
		if cmd.ProcessState != nil {
			res.ExitCode = cmd.ProcessState.ExitCode()
		}
		err := classify(runErr, res, killed)
		c.mu.Lock()
		late := c.abandoned
		if !c.answered {
			// The child has exited. It is no longer running before anyone can
			// see its result, so a caller that goes straight on to its next
			// invocation is not told that this one is still running.
			s.endRun()
			c.answered, c.result, c.err = true, res, err
			close(c.done)
		}
		c.mu.Unlock()
		if h.afterAnswer != nil {
			h.afterAnswer()
		}
		if late {
			// The caller was answered without this result: report it before the
			// Profile is released.
			if h.OnLate != nil {
				h.OnLate(Late{Tool: s.spec.Tool, Kind: inv.Kind, Command: append([]string(nil), inv.Command...),
					ExitCode: res.ExitCode, Killed: killed, Spawned: spawned, Exited: time.Now()})
			}
			s.endRun()
		}
		s.maybeRelease()
	}()
	return c, nil
}

func classify(runErr error, res Result, killed bool) error {
	var exitErr *exec.ExitError
	switch {
	case killed:
		return fail(FailTimeout, "was stopped at its ceiling")
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		f := fail(FailExit, "exited with status %d", res.ExitCode)
		f.ExitCode = res.ExitCode
		return f
	case errors.Is(runErr, exec.ErrWaitDelay):
		return fail(FailOutput, "left a process holding its output open")
	default:
		return fail(FailStart, "could not be run")
	}
	if res.Truncated {
		return fail(FailOutput, "printed more than %d bytes", OutputLimit)
	}
	return nil
}

// endRun records that one child has exited.
func (s *Session) endRun() {
	s.mu.Lock()
	s.running--
	s.mu.Unlock()
}

// childExited is endRun for a child that never started, followed by the
// release if that was the last thing the call held.
func (s *Session) childExited() {
	s.endRun()
	s.maybeRelease()
}

// Close ends the call. It does not wait: the call has already been answered.
// The locks are released when the last child has exited; Done reports it.
func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.maybeRelease()
}

func (s *Session) maybeRelease() {
	s.mu.Lock()
	if !s.closed || s.running > 0 || s.released {
		s.mu.Unlock()
		return
	}
	s.released = true
	s.mu.Unlock()
	s.lock.release()
	s.gate()
	s.host.active.Done()
	close(s.done)
}

// Done is closed once the call is closed and every child it started has exited,
// that is, once the Profile is free again.
func (s *Session) Done() <-chan struct{} { return s.done }

// Wait is the shutdown wait: it returns when every call of the Host
// has released the Profile, or with the context's error.
func (h *Host) Wait(ctx context.Context) error {
	idle := make(chan struct{})
	go func() { h.active.Wait(); close(idle) }()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("runner: children still running: %w", ctx.Err())
	}
}
