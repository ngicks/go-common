------------------------- MODULE ThrottlingDebounce -------------------------
(***************************************************************************)
(* Model of damper.ThrottlingDebouncer (debounce.go).                      *)
(*                                                                         *)
(* Same conventions as Throttle.tla. deadline is NONE (time.Time{}) while  *)
(* idle; it is only read while pending is set.                             *)
(***************************************************************************)
EXTENDS Integers, FiniteSets

CONSTANTS Wait, MaxWait, MaxOps, MaxTime,
          StarveBound  \* bound checked by NoStarvation

ASSUME 0 < Wait /\ Wait <= MaxWait

NONE == 0
Ids  == 1..MaxOps
Min(a, b) == IF a < b THEN a ELSE b
Max(a, b) == IF a > b THEN a ELSE b

VARIABLES
    now, ops,
    pending, gen, deadline,
    tgen,      \* gen captured by the timer d.timer points to; NONE = nil
    armed,     \* [g, at, t0] records: t0 is when AfterFunc was called
    inflight,  \* gens of fired timers whose callback has not taken d.mu
    issued, committed, ran, dead, twice, lastRun, reordered,
    lastDo,    \* time of the latest Do
    early,     \* a timer-driven run was committed before min(lastDo+Wait, deadline)
    starve     \* Dos in a row, at or past deadline, that invalidated an
               \* in-flight current-gen callback

vars == <<now, ops, pending, gen, deadline, tgen, armed, inflight, issued,
          committed, ran, dead, twice, lastRun, reordered, lastDo, early,
          starve>>

Init ==
    /\ now = 0 /\ ops = 0
    /\ pending = NONE /\ gen = 0 /\ deadline = NONE /\ tgen = NONE
    /\ armed = {} /\ inflight = {}
    /\ issued = {} /\ committed = {} /\ ran = {} /\ dead = {}
    /\ twice = FALSE /\ lastRun = 0 /\ reordered = FALSE
    /\ lastDo = 0 /\ early = FALSE /\ starve = 0

Live(g) == (\E r \in armed : r.g = g) \/ g \in inflight

Commit(i) ==
    /\ committed' = committed \cup {i}
    /\ twice' = (twice \/ i \in committed)

StopTimer == {r \in armed : r.g # tgen}

Drop(f) == dead' = dead \cup (IF f = NONE THEN {} ELSE {f})

\* Delay computed by Do for deadline dl: min(wait, dl-now).
Delay(dl) == IF dl - now < Wait THEN dl - now ELSE Wait

\* Do, at or past the deadline of a pending burst: pending = fn only. The
\* due timer or its in-flight callback stays valid.
DoPastDeadline ==
    /\ ops < MaxOps /\ pending # NONE /\ now >= deadline
    /\ ops' = ops + 1 /\ issued' = issued \cup {ops + 1}
    /\ pending' = ops + 1 /\ Drop(pending) /\ lastDo' = now
    /\ UNCHANGED <<now, gen, deadline, tgen, armed, inflight, committed, ran,
                   twice, lastRun, reordered, early, starve>>

\* Do, otherwise: fix deadline on the first Do of a burst; pending = fn;
\* gen++; d.timer.Stop(); d.timer = AfterFunc(delay).
DoArm ==
    /\ ~(pending # NONE /\ now >= deadline)
    /\ ops < MaxOps
    /\ ops' = ops + 1 /\ issued' = issued \cup {ops + 1}
    /\ deadline' = IF pending = NONE THEN now + MaxWait ELSE deadline
    /\ pending' = ops + 1 /\ Drop(pending)
    /\ gen' = gen + 1 /\ tgen' = gen + 1
    /\ armed' = StopTimer \cup
                {[g |-> gen + 1, at |-> now + Delay(deadline'), t0 |-> now]}
    /\ lastDo' = now
    /\ starve' = IF pending # NONE /\ gen \in inflight /\ now >= deadline
                 THEN starve + 1 ELSE starve
    /\ UNCHANGED <<now, inflight, committed, ran, twice, lastRun, reordered,
                   early>>

\* onFire(g): the whole body runs under d.mu.
OnFire(g) ==
    /\ g \in inflight
    /\ inflight' = inflight \ {g}
    /\ IF g # gen \/ pending = NONE THEN
         UNCHANGED <<pending, gen, deadline, tgen, committed, twice, early,
                     starve>>
       ELSE
         /\ Commit(pending)
         /\ pending' = NONE /\ tgen' = NONE /\ deadline' = NONE
         /\ gen' = gen + 1
         /\ early' = (early \/ now < Min(lastDo + Wait, deadline))
         /\ starve' = 0
    /\ UNCHANGED <<now, ops, armed, issued, ran, dead, lastRun, reordered,
                   lastDo>>

Flush ==
    /\ ops < MaxOps
    /\ ops' = ops + 1
    /\ IF pending = NONE THEN
         UNCHANGED <<pending, gen, deadline, tgen, armed, committed, twice,
                     starve>>
       ELSE
         /\ Commit(pending)
         /\ pending' = NONE /\ deadline' = NONE /\ gen' = gen + 1
         /\ armed' = StopTimer /\ tgen' = NONE
         /\ starve' = 0
    /\ UNCHANGED <<now, inflight, issued, ran, dead, lastRun, reordered,
                   lastDo, early>>

Stop ==
    /\ ops < MaxOps
    /\ ops' = ops + 1
    /\ pending' = NONE /\ Drop(pending) /\ deadline' = NONE /\ gen' = gen + 1
    /\ armed' = StopTimer /\ tgen' = NONE
    /\ starve' = 0
    /\ UNCHANGED <<now, inflight, issued, committed, ran, twice, lastRun,
                   reordered, lastDo, early>>

Fire ==
    /\ \E r \in armed : r.at <= now /\ armed' = armed \ {r}
                                   /\ inflight' = inflight \cup {r.g}
    /\ UNCHANGED <<now, ops, pending, gen, deadline, tgen, issued, committed,
                   ran, dead, twice, lastRun, reordered, lastDo, early, starve>>

RunFn ==
    /\ \E i \in committed \ ran :
         /\ ran' = ran \cup {i}
         /\ reordered' = (reordered \/ i < lastRun)
         /\ lastRun' = IF i > lastRun THEN i ELSE lastRun
    /\ UNCHANGED <<now, ops, pending, gen, deadline, tgen, armed, inflight,
                   issued, committed, dead, twice, lastDo, early, starve>>

Tick ==
    /\ now < MaxTime \/ \E r \in armed : r.at > now
    /\ now' = now + 1
    /\ UNCHANGED <<ops, pending, gen, deadline, tgen, armed, inflight, issued,
                   committed, ran, dead, twice, lastRun, reordered, lastDo,
                   early, starve>>

Do == DoPastDeadline \/ DoArm

Next ==
    \/ Do \/ Flush \/ Stop
    \/ Fire \/ (\E g \in inflight : OnFire(g)) \/ RunFn \/ Tick

Spec == Init /\ [][Next]_vars

Fairness ==
    /\ WF_vars(Fire)
    /\ WF_vars(\E g \in inflight : OnFire(g))
    /\ WF_vars(RunFn)
    /\ WF_vars(Tick)

FairSpec == Spec /\ Fairness

---------------------------------------------------------------------------
NoDoubleRun         == ~twice
\* fn() on a nil pending would panic.
NoNilCall           == NONE \notin committed
LatestWins          == committed \cap dead = {}
PendingHasLiveTimer == pending # NONE => Live(gen)
TimerNilIffIdle     == (tgen = NONE) <=> (pending = NONE)
RunsOnlyAfterQuietOrDeadline == ~early
CurrentCallbackHasPending == gen \in inflight => pending # NONE
\* The current timer is never scheduled later than the deadline.
ArmedByDeadline     == \A r \in armed : r.g = gen => r.at <= deadline
\* The deadline does not move while a burst is pending.
DeadlineFixedInBurst ==
    [][pending # NONE /\ pending' # NONE => deadline' = deadline]_vars
\* No Do invalidates an in-flight current-gen callback at or past the deadline.
NoStarvation        == starve <= StarveBound

\* Expected to FAIL; documentation only. See Throttle_order.cfg.
RunsInDoOrder       == ~reordered

EveryFnResolves == \A i \in Ids : i \in issued ~> (i \in ran \/ i \in dead)
=============================================================================
