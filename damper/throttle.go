// Package damper implements the three rate-control primitives an event
// stream usually needs — [Throttler], [Debouncer], [ThrottlingDebouncer] —
// on top of the standard library alone.
//
// Which one to use:
//
//   - [Throttler]: rate-cap a hot stream, responding immediately. The first
//     call runs on the spot (leading edge); further calls within the interval
//     collapse into a single trailing run when the interval closes.
//   - [Debouncer]: wait for quiet. Nothing runs until calls stop arriving for
//     the whole wait, then the latest one runs. A stream that never goes quiet
//     never runs.
//   - [ThrottlingDebouncer]: wait for quiet, but with a latency bound. Same as
//     [Debouncer] plus a maxWait deadline measured from the first call of the
//     burst, so a never-quiet stream still runs every maxWait.
//
// Contracts shared by all three:
//
//   - Every method is safe for concurrent use.
//   - Callbacks NEVER run while the instance's internal mutex is held, so a
//     callback may call back into the same instance without deadlocking.
//   - A callback runs on the caller's goroutine only for a leading-edge
//     [Throttler.Do] and for Flush; every other execution runs on the timer
//     goroutine ([time.AfterFunc]'s). Callbacks must therefore be safe to run
//     from an arbitrary goroutine, and the caller must not assume the
//     callback has finished — or even started — when Do returns.
//   - There is NO single-flight guarantee: a trailing execution can overlap a
//     callback still running from a previous one. Guard shared state inside
//     the callback if that matters.
//   - There is NO ordering guarantee between callbacks. An instance picks a
//     callback under its mutex and calls it after unlocking, so a callback
//     picked later can start first.
//   - Stop and Flush do not wait for, and cannot cancel, a callback that was
//     already picked to run. Such a callback can still start after Stop or
//     Flush returns.
//   - Stored callbacks are latest-wins: only the newest fn passed to Do
//     survives to the pending execution; the ones it replaced never run.
//   - Constructors panic on misconfiguration (non-positive durations, and
//     maxWait < wait). Those are programming errors, not runtime conditions.
//   - Stop leaves the instance usable: it drops what is pending, and the next
//     Do starts over from scratch.
//   - Do with a nil fn is a no-op: nothing runs, and nothing already pending
//     is disturbed or rescheduled.
package damper

import (
	"sync"
	"time"
)

// All scheduling goes through [time.AfterFunc] and [time.Now] directly, with
// no clock abstraction: inside a [testing/synctest] bubble the runtime already
// fakes both, which is how this package's own tests drive fires without
// sleeping in real time.
//
// [time.Timer.Stop]'s return value is never trusted anywhere below — false
// means the timer already fired and its callback may be running, or blocked on
// the instance mutex, right now. Correctness comes from the generation check
// in each callback instead.

// mustPositive panics unless d is strictly positive. A zero or negative
// interval has no sensible rate-control meaning, so it is rejected at
// construction rather than silently degenerating into "run everything".
func mustPositive(name string, d time.Duration) {
	if d <= 0 {
		panic("throttle: " + name + " must be positive, got " + d.String())
	}
}

// Throttler caps how often fn runs, leading edge first: the first call runs
// immediately and opens a window; calls during the window collapse into one
// trailing call when it closes.
//
// The zero value is not usable; build one with [NewThrottler].
type Throttler struct {
	interval time.Duration

	mu sync.Mutex
	// open reports whether a window is currently open, i.e. an execution
	// happened less than interval ago and timer is counting it down.
	open bool
	// pending is the latest fn handed to Do during the open window, nil when
	// nothing is scheduled to run at the window's close.
	pending func()
	// timer closes the current window; nil when no window is open.
	timer *time.Timer
	// gen invalidates timer callbacks. Every state change that schedules a
	// timer or drops pending state bumps it; a callback that observes a
	// different generation than the one it captured returns without running
	// anything. A fired timer cannot be stopped, so without this check its
	// callback would act on state that belongs to a later window: it would
	// run a newer pending fn before that window closes.
	// gen does not guard against running one fn twice. Taking pending and
	// setting it to nil under mu does.
	gen uint64
}

// NewThrottler returns a Throttler that runs at most one leading and one
// trailing execution per interval. [Throttler.Flush] and [Throttler.Stop] are
// exempt: each Flush runs the pending fn at once, and the Do after a Stop is
// a leading-edge run. It panics if interval is not positive.
func NewThrottler(interval time.Duration) *Throttler {
	mustPositive("interval", interval)
	return &Throttler{
		interval: interval,
	}
}

// Do runs fn now, on the calling goroutine, if no execution happened within
// the last interval; that run opens a fresh window. Otherwise fn is stored as
// the window's pending execution — replacing any fn stored earlier in the same
// window — and runs once when the window closes, on the timer goroutine.
//
// Do never blocks on anything but the internal mutex. A leading-edge Do
// returns only after fn returns; every other Do returns immediately.
func (t *Throttler) Do(fn func()) {
	if fn == nil {
		return
	}
	t.mu.Lock()
	if t.open {
		// Inside the window: collapse into the single trailing execution.
		// The already-scheduled timer stays as is — the window's end does not
		// move just because more calls arrived.
		t.pending = fn
		t.mu.Unlock()
		return
	}
	t.openWindowLocked()
	t.mu.Unlock()
	fn()
}

// openWindowLocked marks a window open and schedules its close. The caller
// must hold t.mu and must have accounted for any previous timer.
func (t *Throttler) openWindowLocked() {
	t.gen++
	gen := t.gen
	t.open = true
	t.timer = time.AfterFunc(t.interval, func() { t.onWindowClose(gen) })
}

// onWindowClose ends the window opened by the generation gen: it runs the
// trailing execution, if any, and reopens the window for it; otherwise the
// throttler goes idle and the next Do is a leading-edge run again.
func (t *Throttler) onWindowClose(gen uint64) {
	t.mu.Lock()
	if gen != t.gen {
		// Superseded by Flush, Stop, or another window. Nothing to do.
		t.mu.Unlock()
		return
	}
	fn := t.pending
	t.pending = nil
	t.timer = nil
	if fn == nil {
		t.open = false
		t.gen++
		t.mu.Unlock()
		return
	}
	// A trailing execution is an execution: it opens the next window.
	t.openWindowLocked()
	t.mu.Unlock()
	fn()
}

// Flush runs the pending trailing execution now, on the calling goroutine,
// and cancels its timer; it is a no-op when nothing is pending.
//
// Because the flushed call is an execution, it opens a new window: the next
// Do within interval is a trailing call, not a leading-edge run.
func (t *Throttler) Flush() {
	t.mu.Lock()
	fn := t.pending
	if fn == nil {
		t.mu.Unlock()
		return
	}
	t.pending = nil
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
	t.openWindowLocked()
	t.mu.Unlock()
	fn()
}

// Stop drops the pending trailing execution without running it and closes the
// current window. The Throttler stays usable: the next Do is a leading-edge
// run again.
func (t *Throttler) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gen++
	t.pending = nil
	t.open = false
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
}
