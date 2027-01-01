------------------------- MODULE OwnershipReplay -------------------------
EXTENDS Ownership, WorktreeTrace
Begin == BeginTrace /\ Init /\ shared = Trace.scenario
Advance ==
    \E t \in Writers :
       \/ Publish(t) /\ Observe(IF t \in rejected' THEN "reject-" \o t ELSE "publish-" \o t)
       \/ Release(t) /\ Observe("release-" \o t)
       \/ Retry(t) /\ Observe("retry-" \o t)
Done == released = Writers
Allowed == IF Done THEN ~More ELSE ENABLED Advance
Follow == Advance \/ UNCHANGED <<vars, row, cursor>>
==========================================================================
