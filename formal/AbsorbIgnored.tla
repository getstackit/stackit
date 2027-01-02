------------------------ MODULE AbsorbIgnored ------------------------
CONSTANT Fault
\* One ignored file exists in a checked-out target. It survives the
\* initial stash and can be tracked at any point in the replay.
VARIABLES pc, parent, intermediate, final, intact, published
vars == <<pc, parent, intermediate, final, intact, published>>
Init ==
    /\ pc = "saved" /\ intact = TRUE /\ published = FALSE
    /\ parent \in BOOLEAN /\ intermediate \in BOOLEAN /\ final \in BOOLEAN

\* Both temporary states belong in a detached scratch checkout.
Checkout ==
    /\ pc = "saved" /\ pc' = "parent"
    /\ intact' = ~(parent /\ Fault = "liveParent")
    /\ UNCHANGED <<parent, intermediate, final, published>>
Replay ==
    /\ pc = "parent" /\ pc' = "prepared"
    /\ intact' = (intact /\ ~(intermediate /\ Fault = "liveReplay"))
    /\ UNCHANGED <<parent, intermediate, final, published>>

Inspect ==
    /\ pc = "prepared"
    /\ pc' = IF final /\ Fault # "skipCheck" THEN "refused" ELSE "checked"
    /\ UNCHANGED <<parent, intermediate, final, intact, published>>
Publish ==
    /\ pc = "checked" /\ published' = TRUE /\ pc' = "published"
    /\ UNCHANGED <<parent, intermediate, final, intact>>
Refresh ==
    /\ pc = "published" /\ pc' = "done" /\ intact' = (intact /\ ~final)
    /\ UNCHANGED <<parent, intermediate, final, published>>

Next == Checkout \/ Replay \/ Inspect \/ Publish \/ Refresh
        \/ (pc \in {"refused", "done"} /\ UNCHANGED vars)
PreserveIgnored == intact
SafePublication == published => ~final
AllowUnrelated == pc = "refused" => final
NoSuccessYet == pc # "done" \/ ~parent
======================================================================
