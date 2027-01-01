-------------------------- MODULE UndoIgnored --------------------------
CONSTANT Fault
\* An ignored file can be absent from both trees or tracked by either.
\* Only the saved tree is checked before leaving the current branch.
VARIABLES pc, live, saved, intact, published
vars == <<pc, live, saved, intact, published>>
Init ==
    /\ pc = "ready" /\ live \in BOOLEAN /\ saved \in BOOLEAN
    /\ intact = TRUE /\ published = FALSE

Inspect ==
    /\ pc = "ready"
    /\ pc' = IF saved /\ Fault # "skipSaved" THEN "refused" ELSE "checked"
    /\ UNCHANGED <<live, saved, intact, published>>

Checkout ==
    /\ pc = "checked"
    /\ pc' = IF live /\ Fault # "overwriteIgnored" THEN "refused" ELSE "switched"
    /\ intact' = ~(live /\ Fault = "overwriteIgnored")
    /\ UNCHANGED <<live, saved, published>>

Publish ==
    /\ pc = "switched" /\ published' = TRUE /\ pc' = "reset"
    /\ UNCHANGED <<live, saved, intact>>

Reset ==
    /\ pc = "reset" /\ pc' = "done" /\ intact' = (intact /\ ~saved)
    /\ UNCHANGED <<live, saved, published>>

Next == Inspect \/ Checkout \/ Publish \/ Reset
        \/ (pc \in {"refused","done"} /\ UNCHANGED vars)
KeepFile == intact
RefuseBeforePublication == pc = "refused" => ~published
AllowUnrelated == (~live /\ ~saved) => pc # "refused"
NoSuccessYet == pc # "done"
=========================================================================
