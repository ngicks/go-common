----------------------- MODULE ThrottlingDebounceLive -----------------------
(***************************************************************************)
(* Liveness of ThrottlingDebouncer under an endless stream of Do calls.    *)
(*                                                                         *)
(* ThrottlingDebounce.tla bounds the number of calls, so it cannot express *)
(* "a stream that keeps calling ... still runs every maxWait". This module *)
(* lets Do repeat forever and keeps the state finite with an encoding that *)
(* is exact for this code:                                                 *)
(*  - gen is only ever compared for equality with the current gen, and     *)
(*    every gen++ makes all in-flight callbacks stale. Stale callbacks     *)
(*    only unlock and return, so they are omitted; `cur` says whether the  *)
(*    current-gen callback is in flight.                                   *)
(*  - Times enter the code only as deadline-now and the timer's remaining  *)
(*    delay, and Do clamps deadline-now at 0. Both are stored relative to  *)
(*    now and clamped at 0.                                                *)
(*  - Only Do is called; Flush and Stop would only end a burst sooner.     *)
(*  - fn() after Unlock is dropped: the property is about pending.         *)
(***************************************************************************)
EXTENDS Integers

CONSTANTS Wait, MaxWait

ASSUME 0 < Wait /\ Wait <= MaxWait

NONE == -1

VARIABLES
    pending,  \* d.pending != nil
    dl,       \* deadline - now, clamped at 0; meaningful while pending
    armed,    \* remaining delay of the armed current timer, or NONE
    cur       \* the current-gen callback has fired and waits for d.mu

vars == <<pending, dl, armed, cur>>

Init == pending = FALSE /\ dl = 0 /\ armed = NONE /\ cur = FALSE

\* Do: the deadline is fixed by the first Do of a burst; gen++ invalidates
\* the in-flight callback; the timer is re-armed with min(wait, deadline-now).
Do ==
    /\ pending' = TRUE
    /\ dl' = IF pending THEN dl ELSE MaxWait
    /\ armed' = IF dl' < Wait THEN dl' ELSE Wait
    /\ cur' = FALSE

Fire ==
    /\ armed = 0
    /\ armed' = NONE /\ cur' = TRUE
    /\ UNCHANGED <<pending, dl>>

\* onFire with gen == d.gen: takes pending, d.timer = nil, gen++.
OnFire ==
    /\ cur
    /\ cur' = FALSE /\ pending' = FALSE
    /\ UNCHANGED <<dl, armed>>

Tick ==
    /\ dl' = IF dl > 0 THEN dl - 1 ELSE 0
    /\ armed' = IF armed > 0 THEN armed - 1 ELSE armed
    /\ UNCHANGED <<pending, cur>>

Next == Do \/ Fire \/ OnFire \/ Tick

Spec == Init /\ [][Next]_vars

\* Runtime fairness as in the other modules. Do is not fair: callers may
\* stop or keep calling.
WeakFairSpec == Spec /\ WF_vars(Fire) /\ WF_vars(OnFire) /\ WF_vars(Tick)


\* The callback must eventually win the mutex even though every Do that gets
\* there first disables it (by making it stale).
StrongFairSpec == Spec /\ WF_vars(Fire) /\ SF_vars(OnFire) /\ WF_vars(Tick)

---------------------------------------------------------------------------
\* The documented claim: even a never-quiet stream gets its pending fn run.
StreamServed == pending ~> ~pending

\* Once calls stop, the pending fn runs.
QuietServed == (<>[][~Do]_vars) => (pending ~> ~pending)
=============================================================================
