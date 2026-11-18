package runner

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ezopek/proton-calendar-manager/internal/domain"
)

// slowGate makes the gate's hash re-check take as long as the test wants: the
// gate reads its clock (Gate.Now) at the start of every Recheck, so a clock that
// blocks is a controlled slow preflight. Only the re-checks made after arm are
// held. enter is signalled when one is held; release lets it go on.
type slowGate struct {
	mu      sync.Mutex
	armed   bool
	hold    time.Duration
	block   chan struct{} // when set, the re-check waits for it to be closed
	entered chan struct{}
}

func (g *slowGate) install(e *env) {
	g.entered = make(chan struct{}, 4)
	e.host.Gate.Now = func() time.Time {
		g.mu.Lock()
		armed, hold, block := g.armed, g.hold, g.block
		g.mu.Unlock()
		if armed {
			g.entered <- struct{}{}
			if block != nil {
				<-block
			}
			time.Sleep(hold)
		}
		return time.Now()
	}
}

func (g *slowGate) arm(hold time.Duration, block chan struct{}) {
	g.mu.Lock()
	g.armed, g.hold, g.block = true, hold, block
	g.mu.Unlock()
}

// The deadline is absolute. Time spent in the preflight (the hash
// re-check) is time spent: when it ends past the deadline, or the caller has
// cancelled meanwhile, nothing is spawned.
func TestADeadlineOrCancelPassingDuringThePreflightStartsNothing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    Kind
		details string
		cancel  bool
	}{
		{"deadline/execution", KindExecution, `{"reason":"pre_execution"}`, false},
		{"deadline/preview", KindPreviewDryRun, `{"reason":"pre_execution"}`, false},
		{"deadline/read", KindRead, `{}`, false},
		{"cancel/execution", KindExecution, `{"reason":"pre_execution"}`, true},
		{"cancel/read", KindRead, `{}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			var g slowGate
			g.install(e)
			s := e.begin(t, 2, 400*time.Millisecond)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			block := make(chan struct{})
			g.arm(0, block)
			errc := make(chan error, 1)
			go func() { _, err := s.Invoke(ctx, e.run(tc.kind, "--fake-sleep-ms=600")); errc <- err }()
			select {
			case <-g.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("the invocation never reached the re-check")
			}
			// the invocation is inside the preflight, with time left: now the time (or the caller) goes
			if tc.cancel {
				cancel()
			} else {
				time.Sleep(time.Until(s.deadline) + 50*time.Millisecond)
			}
			close(block)
			var err error
			select {
			case err = <-errc:
			case <-time.After(5 * time.Second):
				t.Fatal("no answer")
			}
			got := refusal(t, err)
			if got.Code != domain.CodeTimeout || !got.Retryable || detailsJSON(got) != tc.details {
				t.Fatalf("%+v %s", got, detailsJSON(got))
			}
			s.Close()
			select {
			case <-s.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("not released")
			}
			if n := len(events(readLog(t, e.log), "start")); n != 0 {
				t.Fatalf("%d child(ren) started after the deadline or cancellation had passed", n)
			}
			if s.Remaining() != 2 {
				t.Fatalf("budget charged for nothing: %d left", s.Remaining())
			}
		})
	}
}

// Controls: an ordinary preflight, even a slow one, that ends inside the
// deadline still runs, and what it took is charged against the same absolute
// deadline (the wait is not restarted after the preflight).
func TestAPreflightInsideTheDeadlineStillRunsAndIsChargedToIt(t *testing.T) {
	e := newEnv(t)
	var g slowGate
	g.install(e)
	s := e.begin(t, 2, 30*time.Second)
	g.arm(50*time.Millisecond, nil)
	res, err := s.Invoke(context.Background(), e.run(KindExecution, "--fake-print=ok"))
	if err != nil || string(res.Stdout) != "ok" {
		t.Fatalf("%q %v", res.Stdout, err)
	}
	s.Close()

	// 300 ms of a 500 ms deadline go to the preflight; the child is then waited
	// for only until the deadline (about 200 ms more), not for a fresh 500 ms.
	l := newEnv(t)
	var lg slowGate
	lg.install(l)
	ls := l.begin(t, 1, 500*time.Millisecond)
	begun := time.Now()
	lg.arm(300*time.Millisecond, nil)
	_, err = ls.Invoke(context.Background(), l.run(KindExecution, "--fake-sleep-ms=1500"))
	got := refusal(t, err)
	took := time.Since(begun)
	if got.Code != domain.CodeOutcomeUnknown {
		t.Fatalf("%+v", got)
	}
	if took < 450*time.Millisecond || took > 700*time.Millisecond {
		t.Fatalf("answered after %v; the absolute deadline is 500ms after Begin", took)
	}
	ls.Close()
	<-l.late
}

// A call's invocations run one after the other. When one has
// returned its result, the next may start at once: the child has exited, so
// "an earlier invocation is still running" would be false. The hook holds the
// completing child's goroutine right after its result is published, so the
// caller wins every ordering race deterministically.
func TestTheNextInvocationMayStartAsSoonAsTheLastOneHasReturned(t *testing.T) {
	e := newEnv(t)
	gate := make(chan struct{})
	var held atomic.Int32
	e.host.afterAnswer = func() { // only the first completion is held
		if held.Add(1) == 1 {
			<-gate
		}
	}
	s := e.begin(t, 3, 30*time.Second)
	if _, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=one")); err != nil {
		t.Fatal(err)
	}
	res, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-print=two"))
	close(gate)
	if err != nil || string(res.Stdout) != "two" {
		t.Fatalf("the sequential invocation failed (%q): %v", res.Stdout, err)
	}
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not released")
	}
	if n := len(events(readLog(t, e.log), "start")); n != 2 {
		t.Fatalf("%d starts, want 2", n)
	}
}

// A late exit is reported before the Profile is released. A slow
// callback holds the Profile; the call is not Done, and the next call cannot
// begin, until it returns. (Releasing the running count early, as the fix to
// the ordering of ordinary completions does, must not change this.)
func TestTheLateCallbackRunsBeforeTheProfileIsReleased(t *testing.T) {
	e := newEnv(t)
	e.host.readCap = 100 * time.Millisecond
	inCallback, finish := make(chan struct{}), make(chan struct{})
	e.host.OnLate = func(Late) { close(inCallback); <-finish }
	s := e.begin(t, 2, 30*time.Second)
	if _, err := s.Invoke(context.Background(), e.run(KindRead, "--fake-sleep-ms=400")); err == nil {
		t.Fatal("no timeout")
	}
	s.Close()
	select {
	case <-inCallback:
	case <-time.After(5 * time.Second):
		t.Fatal("no late callback")
	}
	if n := len(events(readLog(t, e.log), "exit")); n != 1 {
		t.Fatalf("the callback ran before the child had exited (%d exits)", n)
	}
	select {
	case <-s.Done():
		t.Fatal("the Profile was released while the late callback was still running")
	case <-time.After(150 * time.Millisecond):
	}
	_, err := e.host.Begin(context.Background(), CallSpec{Tool: "t", Budget: 1, Deadline: 200 * time.Millisecond})
	if got := refusal(t, err); detailsJSON(got) != `{"reason":"lock_wait"}` {
		t.Fatalf("the next call got in during the late callback: %+v", got)
	}
	close(finish)
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("not released after the callback returned")
	}
}
