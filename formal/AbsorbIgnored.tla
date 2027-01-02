------------------------ MODULE AbsorbIgnored ------------------------
CONSTANT Fault
\* A staged deletion can leave an ignored file where the original
\* tree will be restored. The two paths may also overlap by prefix.
VARIABLES pc, parent, intermediate, final, intact, published, overlap
vars == <<pc, parent, intermediate, final, intact, published, overlap>>
Init ==
    /\ pc = "ready" /\ intact = TRUE /\ published = FALSE
    /\ parent \in BOOLEAN /\ intermediate \in BOOLEAN /\ final \in BOOLEAN
    /\ overlap \in {"directory", "file", "exact", "unrelated"}

Preflight ==
    /\ pc = "ready"
    /\ pc' = IF overlap = "unrelated" \/ Fault = overlap THEN "checkedBase" ELSE "refused"
    /\ UNCHANGED <<parent, intermediate, final, intact, published, overlap>>
Save ==
    /\ pc = "checkedBase" /\ pc' = "saved"
    /\ intact' = (overlap = "unrelated")
    /\ UNCHANGED <<parent, intermediate, final, published, overlap>>

\* Both temporary states belong in a detached scratch checkout.
Checkout ==
    /\ pc = "saved" /\ pc' = "parent"
    /\ intact' = ~(parent /\ Fault = "liveParent")
    /\ UNCHANGED <<parent, intermediate, final, published, overlap>>
Replay ==
    /\ pc = "parent" /\ pc' = "prepared"
    /\ intact' = (intact /\ ~(intermediate /\ Fault = "liveReplay"))
    /\ UNCHANGED <<parent, intermediate, final, published, overlap>>

Inspect ==
    /\ pc = "prepared"
    /\ pc' = IF final /\ Fault # "skipCheck" THEN "refused" ELSE "checked"
    /\ UNCHANGED <<parent, intermediate, final, intact, published, overlap>>
Publish ==
    /\ pc = "checked" /\ published' = TRUE /\ pc' = "published"
    /\ UNCHANGED <<parent, intermediate, final, intact, overlap>>
Refresh ==
    /\ pc = "published" /\ pc' = "done" /\ intact' = (intact /\ ~final)
    /\ UNCHANGED <<parent, intermediate, final, published, overlap>>

Next == Preflight \/ Save \/ Checkout \/ Replay \/ Inspect \/ Publish \/ Refresh
        \/ (pc \in {"refused", "done"} /\ UNCHANGED vars)
PreserveIgnored == intact
SafePublication == published => ~final
AllowUnrelated == pc = "refused" => (final \/ overlap # "unrelated")
NoSuccessYet == pc # "done" \/ ~parent
======================================================================
