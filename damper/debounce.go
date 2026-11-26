package damper

import (
	"sync"
	"time"
)

// Debouncer delays fn until the calls stop: every Do restarts the wait timer,
// and only the newest fn runs, once the stream has been quiet for the whole
// wait. A stream that never goes quiet never runs — use
// [ThrottlingDebouncer] when that is unacceptable.
//
// The zero value is not usable; build one with [NewDebouncer].
type Debouncer struct {
	wait time.Duration

	mu sync.Mutex
	// pending is the newest fn awaiting the quiet period, nil when idle.
	pending func()
	// timer fires the pending execution; nil when idle.
	timer *time.Timer
	// gen invalidates timer callbacks; see [Throttler.gen].
	gen uint64
}

// NewDebouncer returns a Debouncer that runs the newest fn once the calls
// have been quiet for wait. It panics if wait is not positive.
func NewDebouncer(wait time.Duration) *Debouncer {
	mustPositive("wait", wait)
	return &Debouncer{
		wait: wait,
	}
}

// Do stores fn — replacing any fn stored by an earlier Do that has not run
// yet — and restarts the wait timer. fn runs on the timer goroutine once wait
// elapses with no further Do. Do never runs fn on the calling goroutine and
// never blocks on anything but the internal mutex.
func (d *Debouncer) Do(fn func()) {
	if fn == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending = fn
	d.gen++
	gen := d.gen
	if d.timer != nil {
		d.timer.Stop()
	}
	d.timer = time.AfterFunc(d.wait, func() { d.onFire(gen) })
}

// onFire runs the pending execution scheduled by generation gen, unless it was
// superseded by a later Do, a Flush, or a Stop.
func (d *Debouncer) onFire(gen uint64) {
	d.mu.Lock()
	// Flush and Stop both bump gen and set pending to nil, so either check
	// alone stops a superseded callback. Both are kept: with neither, the
	// callback would call a nil fn.
	if gen != d.gen || d.pending == nil {
		d.mu.Unlock()
		return
	}
	fn := d.pending
	d.pending = nil
	d.timer = nil
	d.gen++
	d.mu.Unlock()
	fn()
}

// Flush runs the pending fn now, on the calling goroutine, and cancels its
// timer; it is a no-op when nothing is pending. The Debouncer is idle
// afterwards: the next Do starts a fresh wait.
func (d *Debouncer) Flush() {
	d.mu.Lock()
	fn := d.pending
	if fn == nil {
		d.mu.Unlock()
		return
	}
	d.pending = nil
	d.gen++
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.mu.Unlock()
	fn()
}

// Stop drops the pending fn without running it. The Debouncer stays usable:
// the next Do starts a fresh wait.
func (d *Debouncer) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending = nil
	d.gen++
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
}

// ThrottlingDebouncer is a [Debouncer] with a latency bound: the first Do of a
// burst fixes a deadline of now+maxWait, and the pending fn runs at
// min(lastDo+wait, firstDo+maxWait). A stream that keeps calling faster than
// wait therefore still runs every maxWait, instead of being starved forever.
//
// The zero value is not usable; build one with [NewThrottlingDebouncer].
type ThrottlingDebouncer struct {
	wait    time.Duration
	maxWait time.Duration

	mu sync.Mutex
	// pending is the newest fn awaiting execution, nil when idle.
	pending func()
	// deadline is firstDo+maxWait for the current burst; meaningful only
	// while pending is non-nil.
	deadline time.Time
	// timer fires the pending execution; nil when idle.
	timer *time.Timer
	// gen invalidates timer callbacks; see [Throttler.gen].
	gen uint64
}

// NewThrottlingDebouncer returns a ThrottlingDebouncer that waits for a quiet
// period of wait but never delays a pending fn by more than maxWait. It panics
// if either duration is not positive or if maxWait < wait; maxWait == wait is
// allowed and makes it behave as a plain interval timer over a busy stream.
func NewThrottlingDebouncer(wait, maxWait time.Duration) *ThrottlingDebouncer {
	mustPositive("wait", wait)
	mustPositive("maxWait", maxWait)
	if maxWait < wait {
		panic("throttle: maxWait must be greater than or equal to wait, got maxWait=" +
			maxWait.String() + ", wait=" + wait.String())
	}
	return &ThrottlingDebouncer{
		wait:    wait,
		maxWait: maxWait,
	}
}

// Do stores fn — replacing any fn stored by an earlier Do that has not run yet
// — and rearms the timer for min(now+wait, deadline), where deadline is
// now+maxWait as fixed by the first Do of the current burst. A Do at or past
// the deadline only replaces the stored fn: the timer that is already due
// runs it. fn runs on the timer goroutine. Do never runs fn on the calling
// goroutine.
func (d *ThrottlingDebouncer) Do(fn func()) {
	if fn == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.pending == nil {
		// First call of a burst: this is where the max-wait clock starts.
		d.deadline = now.Add(d.maxWait)
	} else if !now.Before(d.deadline) {
		// The current timer never targets a time past deadline, so it is due
		// or its callback is already waiting for d.mu. Rearming here would
		// bump gen and invalidate that callback; a stream of such calls would
		// then starve fn past maxWait. The callback reads d.pending under the
		// lock, so swapping fn is enough.
		d.pending = fn
		return
	}
	d.pending = fn
	d.gen++
	gen := d.gen
	if d.timer != nil {
		d.timer.Stop()
	}
	delay := d.wait
	// remaining is positive: a Do at or past the deadline returned above.
	if remaining := d.deadline.Sub(now); remaining < delay {
		delay = remaining
	}
	d.timer = time.AfterFunc(delay, func() { d.onFire(gen) })
}

// onFire runs the pending execution scheduled by generation gen, unless it was
// superseded by a later Do, a Flush, or a Stop.
func (d *ThrottlingDebouncer) onFire(gen uint64) {
	d.mu.Lock()
	// Flush and Stop both bump gen and set pending to nil, so either check
	// alone stops a superseded callback. Both are kept: with neither, the
	// callback would call a nil fn.
	if gen != d.gen || d.pending == nil {
		d.mu.Unlock()
		return
	}
	fn := d.pending
	d.pending = nil
	d.timer = nil
	d.deadline = time.Time{}
	d.gen++
	d.mu.Unlock()
	fn()
}

// Flush runs the pending fn now, on the calling goroutine, and cancels its
// timer; it is a no-op when nothing is pending. The burst ends there: the next
// Do fixes a fresh maxWait deadline.
func (d *ThrottlingDebouncer) Flush() {
	d.mu.Lock()
	fn := d.pending
	if fn == nil {
		d.mu.Unlock()
		return
	}
	d.pending = nil
	d.deadline = time.Time{}
	d.gen++
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.mu.Unlock()
	fn()
}

// Stop drops the pending fn without running it and ends the burst. The
// ThrottlingDebouncer stays usable: the next Do starts a fresh wait and a
// fresh maxWait deadline.
func (d *ThrottlingDebouncer) Stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pending = nil
	d.deadline = time.Time{}
	d.gen++
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
}
