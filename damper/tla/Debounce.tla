---------------------------- MODULE Debounce ----------------------------
(***************************************************************************)
(* Model of damper.Debouncer (debounce.go).                                *)
(*                                                                         *)
(* Same conventions as Throttle.tla: each action named after a Go method   *)
(* is one atomic critical section of d.mu; fn() after Unlock is the        *)
(* separate RunFn step; Stop() removes a timer only from `armed`, never    *)
(* from `inflight`.                                                        *)
(***************************************************************************)
EXTENDS Integers, FiniteSets

CONSTANTS Wait, MaxOps, MaxTime

NONE == 0
Ids  == 1..MaxOps

VARIABLES
    now, ops,
    pending, gen,
    tgen,      \* gen captured by the timer d.timer points to; NONE = nil
    armed,     \* [g, at] records of scheduled, unfired, unstopped timers
    inflight,  \* gens of fired timers whose callback has not taken d.mu
    issued, committed, ran, dead, twice, lastRun, reordered,
    lastDo,    \* time of the latest Do
    early      \* a timer-driven run was committed before lastDo+Wait

vars == <<now, ops, pending, gen, tgen, armed, inflight, issued, committed,
          ran, dead, twice, lastRun, reordered, lastDo, early>>

Init ==
    /\ now = 0 /\ ops = 0
    /\ pending = NONE /\ gen = 0 /\ tgen = NONE
    /\ armed = {} /\ inflight = {}
    /\ issued = {} /\ committed = {} /\ ran = {} /\ dead = {}
    /\ twice = FALSE /\ lastRun = 0 /\ reordered = FALSE
    /\ lastDo = 0 /\ early = FALSE

Live(g) == (\E r \in armed : r.g = g) \/ g \in inflight

Commit(i) ==
    /\ committed' = committed \cup {i}
    /\ twice' = (twice \/ i \in committed)

StopTimer == {r \in armed : r.g # tgen}

Drop(f) == dead' = dead \cup (IF f = NONE THEN {} ELSE {f})

\* Do: pending = fn; gen++; d.timer.Stop(); d.timer = AfterFunc(wait).
Do ==
    /\ ops < MaxOps
    /\ ops' = ops + 1 /\ issued' = issued \cup {ops + 1}
    /\ pending' = ops + 1 /\ Drop(pending)
    /\ gen' = gen + 1 /\ tgen' = gen + 1
    /\ armed' = StopTimer \cup {[g |-> gen + 1, at |-> now + Wait]}
    /\ lastDo' = now
    /\ UNCHANGED <<now, inflight, committed, ran, twice, lastRun, reordered,
                   early>>

\* onFire(g): the whole body runs under d.mu.
OnFire(g) ==
    /\ g \in inflight
    /\ inflight' = inflight \ {g}
    /\ IF g # gen \/ pending = NONE THEN
         UNCHANGED <<pending, gen, tgen, committed, twice, early>>
       ELSE
         /\ Commit(pending)
         /\ pending' = NONE /\ tgen' = NONE /\ gen' = gen + 1
         /\ early' = (early \/ now < lastDo + Wait)
    /\ UNCHANGED <<now, ops, armed, issued, ran, dead, lastRun, reordered,
                   lastDo>>

Flush ==
    /\ ops < MaxOps
    /\ ops' = ops + 1
    /\ IF pending = NONE THEN
         UNCHANGED <<pending, gen, tgen, armed, committed, twice>>
       ELSE
         /\ Commit(pending)
         /\ pending' = NONE /\ gen' = gen + 1
         /\ armed' = StopTimer /\ tgen' = NONE
    /\ UNCHANGED <<now, inflight, issued, ran, dead, lastRun, reordered,
                   lastDo, early>>

Stop ==
    /\ ops < MaxOps
    /\ ops' = ops + 1
    /\ pending' = NONE /\ Drop(pending) /\ gen' = gen + 1
    /\ armed' = StopTimer /\ tgen' = NONE
    /\ UNCHANGED <<now, inflight, issued, committed, ran, twice, lastRun,
                   reordered, lastDo, early>>

Fire ==
    /\ \E r \in armed : r.at <= now /\ armed' = armed \ {r}
                                   /\ inflight' = inflight \cup {r.g}
    /\ UNCHANGED <<now, ops, pending, gen, tgen, issued, committed, ran, dead,
                   twice, lastRun, reordered, lastDo, early>>

RunFn ==
    /\ \E i \in committed \ ran :
         /\ ran' = ran \cup {i}
         /\ reordered' = (reordered \/ i < lastRun)
         /\ lastRun' = IF i > lastRun THEN i ELSE lastRun
    /\ UNCHANGED <<now, ops, pending, gen, tgen, armed, inflight, issued,
                   committed, dead, twice, lastDo, early>>

Tick ==
    /\ now < MaxTime \/ \E r \in armed : r.at > now
    /\ now' = now + 1
    /\ UNCHANGED <<ops, pending, gen, tgen, armed, inflight, issued, committed,
                   ran, dead, twice, lastRun, reordered, lastDo, early>>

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
RunsOnlyAfterQuiet  == ~early
\* A current-gen callback always finds pending set, so the
\* `d.pending == nil` test in onFire is redundant (harmless).
CurrentCallbackHasPending == gen \in inflight => pending # NONE
RunsInDoOrder       == ~reordered

EveryFnResolves == \A i \in Ids : i \in issued ~> (i \in ran \/ i \in dead)
=============================================================================
