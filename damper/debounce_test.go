package damper

import (
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	wait    = 100 * time.Millisecond
	maxWait = 250 * time.Millisecond
)

func TestNewDebouncer_PanicsOnNonPositiveWait(t *testing.T) {
	mustPanic(t, "wait=0", func() { NewDebouncer(0) })
	mustPanic(t, "wait<0", func() { NewDebouncer(-time.Second) })
}

// TestDebouncer_RestartsAndLatestWins asserts each Do pushes the deadline out
// and that only the newest fn ever runs.
func TestDebouncer_RestartsAndLatestWins(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		rec := &recorder{}

		d.Do(rec.fn("a"))
		settle(wait / 2)
		d.Do(rec.fn("b")) // restarts the wait: the "a" deadline never arrives
		settle(wait / 2)
		if got := rec.got(); len(got) != 0 {
			t.Fatalf("fired before the wait elapsed quietly: %v", got)
		}

		settle(wait / 2)
		if got := rec.got(); !equal(got, []string{"b"}) {
			t.Fatalf("got %v, want the newest fn once", got)
		}

		// Idle again: a new burst works from scratch.
		settle(10 * wait)
		d.Do(rec.fn("c"))
		settle(wait)
		if got := rec.got(); !equal(got, []string{"b", "c"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// TestDebouncer_Flush asserts Flush runs the pending fn on the caller, is a
// no-op when idle, and leaves nothing armed behind.
func TestDebouncer_Flush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		rec := &recorder{}

		d.Flush()
		if got := rec.got(); len(got) != 0 {
			t.Fatalf("Flush while idle ran %v", got)
		}

		d.Do(rec.fn("a"))
		d.Flush()
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("Flush = %v, want the pending fn", got)
		}
		settle(10 * wait)
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("the flushed fn also fired from its timer: %v", got)
		}
	})
}

// TestDebouncer_FlushAfterTimerFiredDoesNotRerun covers the deterministic half
// of the double-run guard: after the timer ran the pending fn, Flush finds
// nothing pending.
func TestDebouncer_FlushAfterTimerFiredDoesNotRerun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		rec := &recorder{}

		d.Do(rec.fn("a"))
		settle(wait)
		d.Flush()
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("got %v, want exactly one run", got)
		}
	})
}

// TestDebouncer_FlushRacingTimerRunsOnce issues a Flush at the very instant
// the timer comes due: whichever wins the mutex, the fn runs exactly once.
func TestDebouncer_FlushRacingTimerRunsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		rec := &recorder{}

		d.Do(rec.fn("a"))
		done := make(chan struct{})
		go func() {
			defer close(done)
			time.Sleep(wait)
			d.Flush()
		}()
		settle(wait)
		<-done
		synctest.Wait()

		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("got %v, want exactly one run", got)
		}
	})
}

// TestDebouncer_StopThenReuse asserts Stop discards the pending fn and that
// the Debouncer works again afterwards.
func TestDebouncer_StopThenReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		rec := &recorder{}

		d.Do(rec.fn("a"))
		d.Stop()
		settle(10 * wait)
		if got := rec.got(); len(got) != 0 {
			t.Fatalf("Stop did not discard the pending fn: %v", got)
		}

		d.Do(rec.fn("b"))
		settle(wait)
		if got := rec.got(); !equal(got, []string{"b"}) {
			t.Fatalf("got %v, want the Debouncer usable after Stop", got)
		}
	})
}

func TestNewThrottlingDebouncer_PanicsOnMisconfiguration(t *testing.T) {
	mustPanic(t, "wait=0", func() { NewThrottlingDebouncer(0, time.Second) })
	mustPanic(t, "maxWait=0", func() { NewThrottlingDebouncer(time.Second, 0) })
	mustPanic(t, "maxWait<wait", func() {
		NewThrottlingDebouncer(2*time.Second, time.Second)
	})
	// maxWait == wait is legal.
	_ = NewThrottlingDebouncer(time.Second, time.Second)
}

// TestThrottlingDebouncer_QuietBurstFiresAtWait asserts that when the calls do
// go quiet before maxWait, it behaves exactly like a Debouncer.
func TestThrottlingDebouncer_QuietBurstFiresAtWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewThrottlingDebouncer(wait, maxWait)
		defer d.Stop()
		rec := &recorder{}

		d.Do(rec.fn("a"))
		settle(wait / 2)
		d.Do(rec.fn("b"))
		settle(wait / 2)
		if got := rec.got(); len(got) != 0 {
			t.Fatalf("fired early: %v", got)
		}
		settle(wait / 2)
		if got := rec.got(); !equal(got, []string{"b"}) {
			t.Fatalf("got %v, want the newest fn at lastDo+wait", got)
		}
	})
}

// TestThrottlingDebouncer_MaxWaitFiresUnderConstantCalls asserts a stream that
// never goes quiet still fires at firstDo+maxWait, exactly once, and that the
// next Do starts a fresh deadline.
func TestThrottlingDebouncer_MaxWaitFiresUnderConstantCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewThrottlingDebouncer(wait, maxWait)
		defer d.Stop()
		rec := &recorder{}

		// Do every wait/2 — never quiet for a full wait, so only the maxWait
		// deadline (2.5*wait, i.e. between two calls) can fire.
		d.Do(rec.fn("burst-0"))
		for i := 1; i <= 4; i++ {
			settle(wait / 2)
			if got := rec.got(); len(got) != 0 {
				t.Fatalf("fired before the maxWait deadline: %v", got)
			}
			d.Do(rec.fn("burst-" + strconv.Itoa(i)))
		}
		// Now at firstDo+2*wait with burst-4 stored; the deadline is half a
		// wait away, so the next fire is deadline-driven, not wait-driven.
		settle(wait / 2)
		if got := rec.got(); !equal(got, []string{"burst-4"}) {
			t.Fatalf("got %v, want a single maxWait-driven run of the newest fn", got)
		}

		// A new burst gets its own maxWait deadline.
		d.Do(rec.fn("next"))
		settle(wait / 2)
		d.Do(rec.fn("next2"))
		settle(2 * wait)
		if got := rec.got(); !equal(got, []string{"burst-4", "next2"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// TestThrottlingDebouncer_FlushAndStop asserts Flush runs the pending fn on
// the caller and Stop drops it, both ending the burst so the next Do gets a
// fresh maxWait deadline.
func TestThrottlingDebouncer_DoPastDeadlineKeepsDueTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewThrottlingDebouncer(wait, maxWait)
		defer d.Stop()
		rec := &recorder{}

		d.Do(rec.fn("first"))

		// A fake clock cannot stop between a timer firing and its callback
		// taking the mutex, so the deadline is moved into the past instead.
		// The armed timer stands in for the callback that is about to run.
		d.mu.Lock()
		d.deadline = time.Now()
		gen, timer := d.gen, d.timer
		d.mu.Unlock()

		d.Do(rec.fn("late"))

		d.mu.Lock()
		gotGen, gotTimer := d.gen, d.timer
		d.mu.Unlock()
		if gotGen != gen || gotTimer != timer {
			t.Fatalf("Do past the deadline rescheduled: gen %d -> %d, same timer = %t",
				gen, gotGen, gotTimer == timer)
		}

		settle(wait)
		if got := rec.got(); !equal(got, []string{"late"}) {
			t.Fatalf("got %v, want the already scheduled timer to run the newest fn", got)
		}
	})
}

func TestThrottlingDebouncer_FlushAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewThrottlingDebouncer(wait, maxWait)
		defer d.Stop()
		rec := &recorder{}

		d.Flush()
		if got := rec.got(); len(got) != 0 {
			t.Fatalf("Flush while idle ran %v", got)
		}

		d.Do(rec.fn("a"))
		done := make(chan struct{})
		go func() { // Flush racing the fire: exactly one run either way
			defer close(done)
			time.Sleep(wait)
			d.Flush()
		}()
		settle(wait)
		<-done
		synctest.Wait()
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("got %v, want exactly one run", got)
		}

		d.Do(rec.fn("b"))
		d.Stop()
		settle(10 * maxWait)
		if got := rec.got(); !equal(got, []string{"a"}) {
			t.Fatalf("Stop did not discard the pending fn: %v", got)
		}

		// Usable again, with a deadline measured from this Do.
		d.Do(rec.fn("c"))
		settle(wait)
		if got := rec.got(); !equal(got, []string{"a", "c"}) {
			t.Fatalf("got %v", got)
		}
	})
}

// TestDebouncers_ConcurrentUse exercises both debouncers from many goroutines
// on the real clock, outside a bubble; it asserts freedom from races and
// panics under -race.
func TestDebouncers_ConcurrentUse(t *testing.T) {
	d := NewDebouncer(time.Millisecond)
	defer d.Stop()
	td := NewThrottlingDebouncer(time.Millisecond, 2*time.Millisecond)
	defer td.Stop()

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		cnt int
	)
	hit := func() {
		mu.Lock()
		cnt++
		mu.Unlock()
	}
	for range 8 {
		wg.Go(func() {
			for j := range 200 {
				d.Do(hit)
				td.Do(hit)
				switch {
				case j%64 == 0:
					d.Flush()
					td.Flush()
				case j%97 == 0:
					d.Stop()
					td.Stop()
				}
			}
		})
	}
	wg.Wait()
	d.Stop()
	td.Stop()

	mu.Lock()
	defer mu.Unlock()
	// Every goroutine starts with a Do followed by a Flush, and no fn runs
	// twice.
	if cnt < 1 || cnt > 2*8*200 {
		t.Fatalf("ran %d callbacks, want between 1 and %d", cnt, 2*8*200)
	}
}

func TestDebouncers_NilFnIsNoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		td := NewThrottlingDebouncer(wait, maxWait)
		defer td.Stop()
		rec := &recorder{}

		d.Do(rec.fn("d"))
		td.Do(rec.fn("td"))
		settle(wait / 2)
		// A nil fn must neither replace the pending fn nor restart the wait.
		d.Do(nil)
		td.Do(nil)
		settle(wait / 2)
		if got := rec.got(); len(got) != 2 {
			t.Fatalf("got %v, want both pending fns to run on the original schedule", got)
		}
	})
}

func TestDebouncers_CallbackMayReenter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewDebouncer(wait)
		defer d.Stop()
		td := NewThrottlingDebouncer(wait, maxWait)
		defer td.Stop()
		rec := &recorder{}

		d.Do(func() {
			d.Do(rec.fn("d"))
			d.Flush()
			d.Stop()
		})
		td.Do(func() {
			td.Do(rec.fn("td"))
			td.Flush()
			td.Stop()
		})
		settle(wait)
		if got := rec.got(); len(got) != 2 {
			t.Fatalf("got %v, want both re-entrant fns to run", got)
		}
	})
}

func TestThrottlingDebouncer_MaxWaitEqualsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := NewThrottlingDebouncer(wait, wait)
		defer d.Stop()
		rec := &recorder{}

		// Calls never go quiet, so only the deadline of each burst fires.
		for i := range 5 {
			d.Do(rec.fn(strconv.Itoa(i)))
			settle(wait / 2)
		}
		if got := rec.got(); !equal(got, []string{"1", "3"}) {
			t.Fatalf("got %v, want one run per wait with the newest fn", got)
		}
	})
}
