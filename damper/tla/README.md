# TLA+ models of damper

Each module models one type. Every mutex-held section is one atomic action.
A callback `fn()` runs as a separate, later step. `Timer.Stop` cannot cancel a
timer that has already fired.

| module | type |
| :----- | :--- |
| `Throttle.tla` | `Throttler` |
| `Debounce.tla` | `Debouncer` |
| `ThrottlingDebounce.tla` | `ThrottlingDebouncer`, bounded number of calls |
| `ThrottlingDebounceLive.tla` | `ThrottlingDebouncer`, endless stream of `Do` |

## Run

The first line of each `.cfg` states the expected result.

```sh
tlc -workers auto -deadlock -noGenerateSpecTE -metadir "$(mktemp -d)" \
  -config ThrottlingDebounce.cfg ThrottlingDebounce.tla
```

The module of a config is the part of its name before the first `_`.
