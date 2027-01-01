------------------------- MODULE HandoffReplay -------------------------
EXTENDS Handoff, WorktreeTrace
Begin == BeginTrace /\ Init
Advance ==
    \/ Scan /\ Observe("scanned")
    \/ Claim /\ Observe("claimed")
    \/ Trace.scenario \in {"renew","release"} /\ Stale(Trace.scenario) /\ Observe(Trace.scenario)
    \/ Trace.scenario \in {"branch","detached","ignored"} /\ Edit(Trace.scenario) /\ Observe(Trace.scenario)
    \/ Check /\ Observe(IF exists' THEN "held" ELSE "removed")
    \/ Clear /\ Observe("cleared")
    \/ Remove /\ Observe("removed")
Allowed == IF pc = "done" THEN ~More ELSE ENABLED Advance
Follow == Advance \/ UNCHANGED <<vars, row, cursor>>
========================================================================
