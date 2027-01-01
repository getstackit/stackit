---------------------------- MODULE Handoff ----------------------------
CONSTANT Fault
VARIABLES pc, owner, change, saved, exists
vars == <<pc, owner, change, saved, exists>>
Init ==
    /\ pc = "ready" /\ owner = "none" /\ exists = TRUE /\ change = "none" /\ saved = FALSE
Scan ==
    /\ pc = "ready" /\ pc' = "scanned"
    /\ UNCHANGED <<owner, change, saved, exists>>
Claim ==
    /\ pc = "scanned" /\ owner = "none" /\ owner' = "new"
    /\ UNCHANGED <<pc, change, saved, exists>>
Stale(t) ==
    /\ pc = "scanned" /\ owner = "new" /\ pc' = "changed" /\ change' = t
    /\ owner' = IF Fault = t THEN "old" ELSE owner
    /\ UNCHANGED <<saved, exists>>
Edit(t) ==
    /\ pc = "scanned" /\ owner = "none" /\ pc' = "changed" /\ change' = t
    /\ saved' = TRUE /\ UNCHANGED <<owner, exists>>
Check ==
    /\ pc = "changed"
    /\ exists' = IF owner = "new" THEN Fault # "ignoreClaim" ELSE Fault # change
    /\ pc' = "held" /\ UNCHANGED <<owner, change, saved>>
Clear ==
    /\ pc = "held" /\ owner' = "none" /\ saved' = FALSE /\ pc' = "retry"
    /\ UNCHANGED <<exists, change>>
Remove ==
    /\ pc = "retry" /\ exists' = FALSE /\ pc' = "done"
    /\ UNCHANGED <<owner, change, saved>>
Next == Scan \/ Claim \/ (\E t \in {"renew","release"} : Stale(t))
        \/ (\E t \in {"branch","detached","ignored"} : Edit(t)) \/ Check \/ Clear \/ Remove
        \/ (pc = "done" /\ UNCHANGED vars)
PreserveSuccessor == owner # "old"
KeepCheckout == (owner = "new" \/ saved) => exists
NoSuccessYet == ~(pc = "done" /\ ~exists)
========================================================================
