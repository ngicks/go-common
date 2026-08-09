//go:build unix

package atomicsignal

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
)

func TestRelayRelaysRuntimeSignal(t *testing.T) {
	sink := make(chan os.Signal, 1)
	relay := NewRelay(sink, syscall.SIGUSR1)
	runRelay(t, relay)

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatalf("failed to send signal: %v", err)
	}

	if got := receiveSignal(t, sink); got != syscall.SIGUSR1 {
		t.Fatalf("received %v, want %v", got, syscall.SIGUSR1)
	}
}

func TestNotifyContextCancelsOnRuntimeSignal(t *testing.T) {
	n, ctx, cancel := NotifyContext(context.Background(), []os.Signal{syscall.SIGUSR1})
	defer cancel(nil)
	runNotifier(t, n)

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatalf("failed to send signal: %v", err)
	}

	waitDone(t, ctx)
	var sigErr *SignalReceivedError
	cause := context.Cause(ctx)
	if !errors.As(cause, &sigErr) || sigErr.Sig != syscall.SIGUSR1 {
		t.Fatalf("cause is %v, want SignalReceivedError for %v", cause, syscall.SIGUSR1)
	}
}
