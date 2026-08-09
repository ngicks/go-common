package atomicsignal

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
)

// SignalReceivedError is the cancellation cause [NotifyContext] uses when a
// signal cancels the context.
type SignalReceivedError struct {
	Sig os.Signal
}

func (e *SignalReceivedError) Error() string {
	return fmt.Sprintf("signal received: %q", e.Sig)
}

type notifierKeyType struct{}

var notifierKey notifierKeyType

// Notifier bundles a [Relay] and its initial [Handler] so signal-driven
// context cancellation can be suspended with [Notifier.Swap] and resumed with
// [Notifier.Restore].
//
// A Notifier must not be copied after first use.
type Notifier struct {
	relay   *Relay
	handler *Handler
}

// NotifyContext returns a context canceled with a [*SignalReceivedError]
// cause when one of cancelSigs is received.
//
// The union of cancelSigs and signals is registered with the process and
// relayed. The registered set is fixed for the Notifier's lifetime, so use
// signals to register a wider set up front when swapped-in handlers may need
// the extra signals later; they are discarded until [Notifier.Swap] routes
// them to another handler. If both cancelSigs and signals are empty, all
// incoming signals are relayed and none cancel the context.
//
// The Notifier is also stored in the returned context and can be retrieved
// with [CtxValueNotifier].
//
// NotifyContext registers the signals immediately but does not start a
// goroutine. Call [Notifier.Run] in another goroutine, and call
// [Notifier.Stop] and cancel to release resources:
//
//	n, ctx, cancel := atomicsignal.NotifyContext(ctx, []os.Signal{os.Interrupt})
//	defer cancel(nil)
//	go n.Run()
//	defer n.Stop()
func NotifyContext(
	ctx context.Context,
	cancelSigs []os.Signal,
	signals ...os.Signal,
) (*Notifier, context.Context, context.CancelCauseFunc) {
	ctx, cancel := context.WithCancelCause(ctx)

	cancelHandler := func(sig os.Signal) {
		cancel(&SignalReceivedError{Sig: sig})
	}
	handlers := make(map[os.Signal]func(os.Signal), len(cancelSigs))
	for _, sig := range cancelSigs {
		handlers[sig] = cancelHandler
	}
	handler := NewHandler(32, nil, handlers)
	n := &Notifier{
		relay:   NewRelay(handler.Dest(), slices.Concat(cancelSigs, signals)...),
		handler: handler,
	}

	return n, context.WithValue(ctx, notifierKey, n), cancel
}

// Run runs the relay and the canceling handler until [Notifier.Stop] is
// called.
//
// Run blocks and should normally be called exactly once in another goroutine:
//
//	go n.Run()
func (n *Notifier) Run() {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		n.relay.Run()
	}()
	n.handler.Run()
	wg.Wait()
}

// Stop unregisters the process signal handler and causes Run to return. It is
// safe to call Stop more than once.
func (n *Notifier) Stop() {
	n.relay.Stop()
	n.handler.Stop()
}

// Swap routes signals to h instead of canceling the context. The caller is
// responsible for running h.
func (n *Notifier) Swap(h *Handler) {
	_ = n.relay.Swap(h.Dest())
}

// Restore routes signals back to the canceling handler, undoing
// [Notifier.Swap].
func (n *Notifier) Restore() {
	_ = n.relay.Swap(n.handler.Dest())
}

// CtxValueNotifier returns the [Notifier] stored in ctx by [NotifyContext].
func CtxValueNotifier(ctx context.Context) (*Notifier, bool) {
	n, ok := ctx.Value(notifierKey).(*Notifier)
	return n, ok
}
