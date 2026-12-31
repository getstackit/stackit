----------------------------- MODULE Ownership -----------------------------
CONSTANT Fault
\* Both writers observed free names. Each ref stores the writer's distinct
\* registration blob. One pair collides either on anchor or canonical path.
VARIABLES shared, forward, reverse, pending, rejected, released
vars == <<shared, forward, reverse, pending, rejected, released>>
Writers == {"red", "blue"}
Init ==
    /\ shared \in {"anchor", "path"}
    /\ forward = {} /\ reverse = {}
    /\ pending = Writers /\ rejected = {} /\ released = {}

\* A failed create-only transaction must not leak the uncontested half.
Publish(t) ==
    /\ t \in pending
    /\ LET freeA == shared # "anchor" \/ forward = {}
           freeP == shared # "path" \/ reverse = {}
           ok == (freeA \/ Fault = "blindAnchor") /\ (freeP \/ Fault = "blindPath")
       IN /\ forward' = IF ok \/ (Fault = "splitPair" /\ freeA) THEN forward \cup {t} ELSE forward
          /\ reverse' = IF ok THEN reverse \cup {t} ELSE reverse
          /\ rejected' = IF ok THEN rejected ELSE rejected \cup {t}
    /\ pending' = pending \ {t}
    /\ UNCHANGED <<shared, released>>

Release(t) ==
    /\ t \in forward /\ pending = {}
    /\ forward' = forward \ {t}
    /\ reverse' = IF Fault = "leak" THEN reverse ELSE reverse \ {t}
    /\ released' = released \cup {t}
    /\ UNCHANGED <<shared, pending, rejected>>

Retry(t) ==
    /\ t \in rejected /\ released # {}
    /\ pending' = {t} /\ rejected' = {}
    /\ UNCHANGED <<shared, forward, reverse, released>>

Next == (\E t \in Writers : Publish(t) \/ Release(t) \/ Retry(t)) \/ UNCHANGED vars
UniqueAnchor == shared = "anchor" => forward # Writers
UniquePath == shared = "path" => reverse # Writers
Paired == forward = reverse
NoSuccessYet == released # Writers
=============================================================================
