---------------------------- MODULE Throttle ----------------------------
(***************************************************************************)
(* Model of damper.Throttler (throttle.go).                                *)
(*                                                                         *)
(* Each action whose name starts with a Go method name is one critical     *)
(* section of t.mu, executed atomically. Running fn() after Unlock is the  *)
(* separate RunFn step, so callbacks overlap with everything.              *)
(*                                                                         *)
(* Timers: time.AfterFunc adds a record to `armed`. Fire moves a due timer *)
(* to `inflight` (its goroutine exists but has not taken t.mu yet).        *)
(* timer.Stop() removes the record from `armed` only; an inflight          *)
(* callback cannot be stopped and may take the mutex arbitrarily later.    *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Interval, MaxOps, MaxTime

NONE == 0
Ids  == 1..MaxOps

VARIABLES
    now,       \* fake clock
    ops,       \* Do/Flush/Stop calls so far; a Do's fn id is ops+1
    open, pending, gen,
    tgen,      \* gen captured by the timer t.timer points to; NONE = nil
    armed,     \* [g, at] records of scheduled, unfired, unstopped timers
    inflight,  \* gens of fired timers whose callback has not taken t.mu
    issued,    \* ids passed to Do
    committed, \* ids a critical section decided to run
    ran,       \* ids whose fn() has executed
    dead,      \* ids replaced by a later Do or dropped by Stop
    twice,     \* some id was committed a second time
    lastRun,   \* largest id run so far
    reordered, \* some fn ran after a fn from a later Do
    lastCommit, forced, rateBad  \* rate-limit history, see Commit

vars == <<now, ops, open, pending, gen, tgen, armed, inflight, issued,
          committed, ran, dead, twice, lastRun, reordered,
          lastCommit, forced, rateBad>>

Init ==
    /\ now = 0 /\ ops = 0
    /\ open = FALSE /\ pending = NONE /\ gen = 0 /\ tgen = NONE
    /\ armed = {} /\ inflight = {}
    /\ issued = {} /\ committed = {} /\ ran = {} /\ dead = {}
    /\ twice = FALSE /\ lastRun = 0 /\ reordered = FALSE
    /\ lastCommit = 0 /\ forced = TRUE /\ rateBad = FALSE

Live(g) == (\E r \in armed : r.g = g) \/ g \in inflight

\* Records that a locked section hands fn id i to a later fn() call.
\* `exempt` marks Flush, which may run early by design. Any other execution
\* must come at least Interval after the previous one unless a Stop reset
\* the throttler in between.
Commit(i, exempt) ==
    /\ committed' = committed \cup {i}
    /\ twice' = (twice \/ i \in committed)
    /\ rateBad' = (rateBad \/ (~exempt /\ ~forced /\ now < lastCommit + Interval))
    /\ lastCommit' = now
    /\ forced' = FALSE

\* openWindowLocked: gen++, open = true, t.timer = AfterFunc(interval).
\* `keep` is the armed set left after any earlier Stop in the same section.
OpenWindow(keep) ==
    /\ gen' = gen + 1
    /\ open' = TRUE
    /\ tgen' = gen + 1
    /\ armed' = keep \cup {[g |-> gen + 1, at |-> now + Interval]}

StopTimer == {r \in armed : r.g # tgen}

Drop(f) == dead' = dead \cup (IF f = NONE THEN {} ELSE {f})

\* Do, open branch: pending = fn.
DoTrailing ==
    /\ ops < MaxOps /\ open
    /\ ops' = ops + 1 /\ issued' = issued \cup {ops + 1}
    /\ pending' = ops + 1 /\ Drop(pending)
    /\ UNCHANGED <<now, open, gen, tgen, armed, inflight, committed, ran,
                   twice, lastRun, reordered, lastCommit, forced, rateBad>>

\* Do, closed branch: openWindowLocked, then fn() after Unlock.
DoLeading ==
    /\ ops < MaxOps /\ ~open
    /\ ops' = ops + 1 /\ issued' = issued \cup {ops + 1}
    /\ OpenWindow(armed) /\ Commit(ops + 1, FALSE)
    /\ UNCHANGED <<now, pending, inflight, ran, dead, lastRun, reordered>>

\* onWindowClose(g): the whole body runs under t.mu.
OnWindowClose(g) ==
    /\ g \in inflight
    /\ inflight' = inflight \ {g}
    /\ IF g # gen THEN
         UNCHANGED <<open, pending, gen, tgen, armed, committed, twice,
                     lastCommit, forced, rateBad>>
       ELSE IF pending = NONE THEN
         /\ open' = FALSE /\ tgen' = NONE /\ gen' = gen + 1
         /\ UNCHANGED <<pending, armed, committed, twice,
                        lastCommit, forced, rateBad>>
       ELSE
         /\ pending' = NONE
         /\ OpenWindow(armed) /\ Commit(pending, FALSE)
    /\ UNCHANGED <<now, ops, issued, ran, dead, lastRun, reordered>>

Flush ==
    /\ ops < MaxOps
    /\ ops' = ops + 1
    /\ IF pending = NONE THEN
         UNCHANGED <<open, pending, gen, tgen, armed, committed, twice,
                     lastCommit, forced, rateBad>>
       ELSE
         /\ pending' = NONE
         /\ OpenWindow(StopTimer) /\ Commit(pending, TRUE)
    /\ UNCHANGED <<now, issued, inflight, ran, dead, lastRun, reordered>>

Stop ==
    /\ ops < MaxOps
    /\ ops' = ops + 1
    /\ gen' = gen + 1 /\ pending' = NONE /\ Drop(pending) /\ open' = FALSE
    /\ armed' = StopTimer /\ tgen' = NONE
    /\ forced' = TRUE
    /\ UNCHANGED <<now, issued, inflight, committed, ran, twice, lastRun,
                   reordered, lastCommit, rateBad>>

\* The runtime fires a due timer: its goroutine starts and heads for t.mu.
Fire ==
    /\ \E r \in armed : r.at <= now /\ armed' = armed \ {r}
                                   /\ inflight' = inflight \cup {r.g}
    /\ UNCHANGED <<now, ops, open, pending, gen, tgen, issued, committed, ran,
                   dead, twice, lastRun, reordered, lastCommit, forced, rateBad>>

\* fn() after Unlock, on whichever goroutine committed it.
RunFn ==
    /\ \E i \in committed \ ran :
         /\ ran' = ran \cup {i}
         /\ reordered' = (reordered \/ i < lastRun)
         /\ lastRun' = IF i > lastRun THEN i ELSE lastRun
    /\ UNCHANGED <<now, ops, open, pending, gen, tgen, armed, inflight, issued,
                   committed, dead, twice, lastCommit, forced, rateBad>>

\* Past MaxTime the clock only runs on to the next armed timer, which keeps
\* the state space finite without freezing a timer that is not yet due.
Tick ==
    /\ now < MaxTime \/ \E r \in armed : r.at > now
    /\ now' = now + 1
    /\ UNCHANGED <<ops, open, pending, gen, tgen, armed, inflight, issued,
                   committed, ran, dead, twice, lastRun, reordered,
                   lastCommit, forced, rateBad>>

Next ==
    \/ DoTrailing \/ DoLeading \/ Flush \/ Stop
    \/ Fire \/ (\E g \in inflight : OnWindowClose(g)) \/ RunFn \/ Tick

Spec == Init /\ [][Next]_vars

\* Fairness for the runtime only: timers fire, callbacks get the mutex,
\* committed fns run, time passes. Callers (Do/Flush/Stop) are not fair.
Fairness ==
    /\ WF_vars(Fire)
    /\ WF_vars(\E g \in inflight : OnWindowClose(g))
    /\ WF_vars(RunFn)
    /\ WF_vars(Tick)

FairSpec == Spec /\ Fairness

---------------------------------------------------------------------------
\* Safety

NoDoubleRun        == ~twice
\* fn() on a nil pending would panic.
NoNilCall          == NONE \notin committed
LatestWins         == committed \cap dead = {}
OpenHasLiveTimer   == open => Live(gen)
PendingImpliesOpen == pending # NONE => open
TimerNilIffClosed  == (tgen = NONE <=> ~open) /\ (open => tgen = gen)
\* Without Flush/Stop, executions are at least Interval apart. This is the
\* "one leading + one trailing per interval" claim in its strongest form.
RateLimited        == ~rateBad
\* Not claimed by the docs; checked to document the behaviour.
RunsInDoOrder      == ~reordered

\* Liveness: once calls stop (MaxOps bounds them), every fn passed to Do
\* either runs or was replaced/dropped.
EveryFnResolves == \A i \in Ids : i \in issued ~> (i \in ran \/ i \in dead)
=============================================================================
