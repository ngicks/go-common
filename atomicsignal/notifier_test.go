package atomicsignal

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func runNotifier(t *testing.T, n *Notifier) {
	t.Helper()

	done := make(chan struct{})
	go func() {
		defer close(done)
		n.Run()
	}()
	t.Cleanup(func() {
		n.Stop()
		<-done
	})
}

func waitDone(t *testing.T, ctx context.Context) {
	t.Helper()

	select {
	case <-ctx.Done():
	case <-time.After(testTimeout):
		t.Fatal("timed out waiting for context cancellation")
	}
}

func TestNotifyContextCancelsWithSignalReceivedError(t *testing.T) {
	want := testSignal("cancel")
	n, ctx, cancel := NotifyContext(context.Background(), []os.Signal{want}, os.Interrupt)
	defer cancel(nil)
	runNotifier(t, n)

	// Handled in order by the same handler; the cause below proves this one
	// did not cancel.
	n.relay.source <- testSignal("ignored")
	n.relay.source <- want
	waitDone(t, ctx)

	var sigErr *SignalReceivedError
	cause := context.Cause(ctx)
	if !errors.As(cause, &sigErr) || sigErr.Sig != want {
		t.Fatalf("cause is %v, want SignalReceivedError for %v", cause, want)
	}
	if got := sigErr.Error(); got != `signal received: "cancel"` {
		t.Fatalf("Error() = %q", got)
	}
}

func TestNotifierSwapAndRestore(t *testing.T) {
	restored := testSignal("restored")
	n, ctx, cancel := NotifyContext(context.Background(), []os.Signal{restored}, os.Interrupt)
	defer cancel(nil)
	runNotifier(t, n)

	swapped := make(chan os.Signal, 1)
	alternate := NewHandler(1, func(sig os.Signal) {
		swapped <- sig
	}, nil)
	runHandler(t, alternate)

	n.Swap(alternate)
	want := testSignal("swapped")
	n.relay.source <- want
	if got := receiveSignal(t, swapped); got != want {
		t.Fatalf("received %v, want %v", got, want)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("context canceled while swapped: %v", err)
	}

	n.Restore()
	n.relay.source <- testSignal("restored")
	waitDone(t, ctx)
}

func TestCtxValueNotifier(t *testing.T) {
	n, ctx, cancel := NotifyContext(context.Background(), []os.Signal{os.Interrupt})
	defer cancel(nil)
	t.Cleanup(n.Stop)

	if got, ok := CtxValueNotifier(ctx); !ok || got != n {
		t.Fatalf("CtxValueNotifier returned (%v, %v), want the stored notifier", got, ok)
	}
	if _, ok := CtxValueNotifier(context.Background()); ok {
		t.Fatal("CtxValueNotifier found a notifier in an unrelated context")
	}
}
