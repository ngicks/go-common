# atomicsignal

`atomicsignal` keeps a single `os/signal` source registered while allowing its
destination to be replaced. This avoids the default-signal window created by
stopping one runtime signal channel before registering another.

```go
handler := atomicsignal.NewHandler(
	1,
	func(sig os.Signal) {
		log.Printf("unhandled signal: %v", sig)
	},
	map[os.Signal]func(os.Signal){
		syscall.SIGTERM: func(sig os.Signal) {
			cancel()
		},
	},
)
go handler.Run()
defer handler.Stop()

relay := atomicsignal.NewRelay(
	handler.Dest(),
	os.Interrupt,
	syscall.SIGTERM,
)
go relay.Run()
defer relay.Stop()

childSignals := make(chan os.Signal, 1)
previous := relay.Swap(childSignals)

// Restore the earlier destination. Once Swap returns, childSignals is no
// longer used and can safely be closed.
relay.Swap(previous)
```

Destinations should be buffered. Delivery is non-blocking, matching the
best-effort nature of `os/signal`; a signal is dropped when the current
destination is nil or cannot receive immediately.

`NotifyContext` combines a `Relay` and a `Handler` into signal-driven context
cancellation. Unlike `signal.NotifyContext`, the cancellation cause is a
`*SignalReceivedError` carrying the signal, and handling can be suspended and
resumed without unregistering the process signal handler.

Only signals in `cancelSigs` cancel the context; the union of `cancelSigs` and
the variadic argument is registered with the process. The registered set
cannot grow later, so register a wider set up front — extra signals are
discarded until a swapped-in handler uses them:

```go
n, ctx, cancel := atomicsignal.NotifyContext(
	ctx,
	[]os.Signal{os.Interrupt, syscall.SIGTERM},
	syscall.SIGWINCH,
)
defer cancel(nil)
go n.Run()
defer n.Stop()

// Forward signals to a child process instead of canceling ctx, e.g. while a
// subshell is in the foreground.
n.Swap(childHandler)
// ...
n.Restore()

// Code receiving ctx can reach the notifier without threading it explicitly.
if n, ok := atomicsignal.CtxValueNotifier(ctx); ok {
	n.Swap(childHandler)
}
```
