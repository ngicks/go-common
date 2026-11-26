package damper

import (
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const interval = 100 * time.Millisecond

// The tests run inside [synctest.Test] bubbles, where the runtime fakes the
// time package: time.Sleep advances the bubble's clock instantly and
// [time.AfterFunc] fires against that same clock, so a "wait for the window to
// close" is exact and costs no wall-clock time.
//
// Two rules apply throughout:
//
//   - Sleep to the instant a timer is due, then call [synctest.Wait] before
//     asserting. A callback runs on its own goroutine inside the bubble; Wait
//     returns only once every other bubbled goroutine is durably blocked or
//     finished, which is what makes "did it run?" a decidable question.
//   - Stop each instance before the bubble ends so no timer is left armed.

// recorder collects the labels of the callbacks that ran, in order.
type recorder struct {
	mu   sync.Mutex
	seen []string
}

// fn returns a callback that records label when run.
func (r *recorder) fn(label string) func() {
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.seen = append(r.seen, label)
	}
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// mustPanic fails unless fn panics.
func mustPanic(t *testing.T, what string, fn func()) {
	t.Helper()
	defer func() {
		switch msg, _ := recover().(string); {
		case msg == "":
			t.Errorf("%s: did not panic with a message", what)
		case !strings.HasPrefix(msg, "damper: "):
			t.Errorf("%s: panic message %q lacks the package prefix", what, msg)
		}
	}()
	fn()
}

// settle advances the bubble's fake clock by d and waits for every callback it
// set off to finish.
func settle(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestNewThrottler_PanicsOnNonPositiveInterval(t *testing.T) {
	mustPanic(t, "interval=0", func() { NewThrottler(0) })
	mustPanic(t, "interval<0", func() { NewThrottler(-time.Second) })
}

// TestThrottler_LeadingThenTrailingLatestWins asserts the first Do runs on the
// caller, that calls inside the window collapse into one trailing run of the
// newest fn, and that the trailing run itself opens the next window.
func TestThrottler_LeadingThenTrailingLatestWins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Do(rec.fn("a"))
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("leading edge did not run synchronously: %v", got)
		}

		th.Do(rec.fn("b"))
		th.Do(rec.fn("c"))
		synctest.Wait()
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("calls inside the window ran early: %v", got)
		}

		settle(interval)
		if got := rec.got(); !equal(got, []string{"a", "c"}) {
			t.Fatalf("trailing run = %v, want the newest fn only", got)
		}

		// The trailing run opened a new window, so the next Do is trailing too.
		th.Do(rec.fn("d"))
		if got := rec.got(); !equal(got, []string{"a", "c"}) {
			t.Fatalf("Do after a trailing run was treated as leading edge: %v", got)
		}
		settle(interval)
		if got := rec.got(); !equal(got, []string{"a", "c", "d"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// TestThrottler_IdleWindowClosesAndNextDoIsLeading asserts a window that
// closes with nothing pending leaves the Throttler idle, so the next Do runs
// immediately again.
func TestThrottler_IdleWindowClosesAndNextDoIsLeading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Do(rec.fn("a"))
		settle(interval)

		th.Do(rec.fn("b"))
		if got := rec.got(); !equal(got, []string{"a", "b"}) {
			t.Fatalf("Do after an idle window did not run on the leading edge: %v", got)
		}
	})
}

// TestThrottler_FlushRunsPendingAndReopensWindow asserts Flush runs the
// pending fn on the caller and that the flushed execution restarts the window.
func TestThrottler_FlushRunsPendingAndReopensWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Do(rec.fn("a"))
		th.Do(rec.fn("b"))
		th.Flush()
		if got := rec.got(); !equal(got, []string{"a", "b"}) {
			t.Fatalf("Flush = %v, want the pending fn to have run", got)
		}

		// Window reopened by the flush: the next Do is trailing, not leading.
		th.Do(rec.fn("c"))
		if got := rec.got(); !equal(got, []string{"a", "b"}) {
			t.Fatalf("Do after Flush ran on the leading edge: %v", got)
		}
		settle(interval)
		if got := rec.got(); !equal(got, []string{"a", "b", "c"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// TestThrottler_FlushWithoutPendingIsNoop asserts Flush neither runs anything
// nor disturbs an open window when nothing is pending.
func TestThrottler_FlushWithoutPendingIsNoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Flush()
		if got := rec.got(); len(got) != 0 {
			t.Fatalf("Flush on an idle Throttler ran %v", got)
		}

		th.Do(rec.fn("a"))
		th.Flush()
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("Flush with an open but empty window ran %v", got)
		}
		settle(interval)
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// TestThrottler_FlushAfterTimerFiredDoesNotRerun asserts the deterministic
// half of the Flush-versus-fire guard: once the window-close timer has run the
// pending fn, a Flush finds nothing pending and must not run it again.
func TestThrottler_FlushAfterTimerFiredDoesNotRerun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Do(rec.fn("a"))
		th.Do(rec.fn("b"))
		settle(interval) // the trailing run happens here
		th.Flush()
		if got := rec.got(); !equal(got, []string{"a", "b"}) {
			t.Fatalf("got %v, want the trailing fn to have run exactly once", got)
		}
	})
}

// TestThrottler_FlushRacingTimerRunsOnce asserts the racing half: a Flush
// issued at the very instant the window-close timer comes due must yield
// exactly one run, whichever of the two wins the mutex — the loser hits the
// generation check.
func TestThrottler_FlushRacingTimerRunsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Do(rec.fn("a"))
		th.Do(rec.fn("b"))

		done := make(chan struct{})
		go func() {
			defer close(done)
			time.Sleep(interval) // wakes at the same instant the timer fires
			th.Flush()
		}()
		settle(interval)
		<-done
		synctest.Wait()

		if got := rec.got(); !equal(got, []string{"a", "b"}) {
			t.Fatalf("got %v, want exactly one run of the pending fn", got)
		}
	})
}

// TestThrottler_StopThenReuse asserts Stop drops the pending fn, closes the
// window, and leaves the Throttler usable.
func TestThrottler_StopThenReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		th.Do(rec.fn("a"))
		th.Do(rec.fn("b"))
		th.Stop()
		settle(interval)
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("Stop did not drop the pending fn: %v", got)
		}

		th.Do(rec.fn("c"))
		if got := rec.got(); !equal(got, []string{"a", "c"}) {
			t.Fatalf("Do after Stop was not a leading-edge run: %v", got)
		}
	})
}

// TestThrottler_ConcurrentUse exercises Do/Flush/Stop from many goroutines on
// the real clock, outside a bubble; it asserts nothing but freedom from races
// and panics, and is meaningful under -race.
func TestThrottler_ConcurrentUse(t *testing.T) {
	th := NewThrottler(time.Millisecond)
	defer th.Stop()

	var (
		wg  sync.WaitGroup
		cnt int
		mu  sync.Mutex
	)
	for range 8 {
		wg.Go(func() {
			for j := range 200 {
				th.Do(func() {
					mu.Lock()
					cnt++
					mu.Unlock()
				})
				if j%64 == 0 {
					th.Flush()
				}
				if j%97 == 0 {
					th.Stop()
				}
			}
		})
	}
	wg.Wait()
	th.Stop()

	mu.Lock()
	defer mu.Unlock()
	// Every goroutine starts with a Do that either runs at once or is
	// flushed, and no fn runs twice.
	if cnt < 1 || cnt > 8*200 {
		t.Fatalf("ran %d callbacks, want between 1 and %d", cnt, 8*200)
	}
}

func TestThrottler_NilFnIsNoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		// A nil fn must not open a window: the next Do is still leading.
		th.Do(nil)
		th.Do(rec.fn("lead"))
		th.Do(rec.fn("trail"))
		th.Do(nil)
		if got := rec.got(); !equal(got, []string{"lead"}) {
			t.Fatalf("got %v, want only the leading run", got)
		}

		settle(interval)
		if got := rec.got(); !equal(got, []string{"lead", "trail"}) {
			t.Fatalf("got %v, want nil to leave the pending fn in place", got)
		}
	})
}

func TestThrottler_CallbackMayReenter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		th := NewThrottler(interval)
		defer th.Stop()
		rec := &recorder{}

		// The leading fn runs inside Do, the trailing one on the timer
		// goroutine. Both call back into th.
		th.Do(func() {
			rec.fn("lead")()
			th.Do(func() {
				rec.fn("trail")()
				th.Flush()
				th.Stop()
			})
		})

		settle(interval)
		if got := rec.got(); !equal(got, []string{"lead", "trail"}) {
			t.Fatalf("got %v", got)
		}
	})
}
