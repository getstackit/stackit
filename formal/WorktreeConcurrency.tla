----------------------- MODULE WorktreeConcurrency -----------------------
CONSTANT Fault
\* A content command starts in the original checkout. A transfer changes
\* both the parent and registration. A second transfer may race the first.
VARIABLES edit, transfer, owner, observed, stale, overlap
vars == <<edit, transfer, owner, observed, stale, overlap>>
Init ==
    /\ edit = "idle" /\ transfer = "idle" /\ owner = "original"
    /\ observed = "none" /\ stale = FALSE /\ overlap = FALSE
Read ==
    /\ edit = "idle" /\ owner = "original"
    /\ transfer # "changing" \/ Fault = "lateLock"
    /\ edit' = "checked" /\ observed' = owner
    /\ UNCHANGED <<transfer, owner, stale, overlap>>
Begin ==
    /\ transfer = "idle" /\ (edit # "checked" \/ Fault = "earlyUnlock")
    /\ transfer' = "changing"
    /\ UNCHANGED <<edit, owner, observed, stale, overlap>>
Compete ==
    /\ transfer = "changing" /\ overlap' = (Fault = "twoTransfers")
    /\ UNCHANGED <<edit, transfer, owner, observed, stale>>
Crash ==
    /\ transfer = "changing"
    /\ transfer' = IF Fault = "leakLock" THEN "stranded" ELSE "idle"
    /\ UNCHANGED <<edit, owner, observed, stale, overlap>>
Finish ==
    /\ transfer = "changing" /\ owner' = "new" /\ transfer' = "done"
    /\ UNCHANGED <<edit, observed, stale, overlap>>
Publish ==
    /\ edit = "checked" /\ edit' = "done"
    /\ stale' = (observed # owner \/ transfer = "changing")
    /\ UNCHANGED <<transfer, owner, observed, overlap>>
Next == Read \/ Begin \/ Compete \/ Crash \/ Finish \/ Publish \/ UNCHANGED vars
Authority == ~stale
CanRetry == transfer # "stranded"
Exclusive == ~overlap
NoSuccessYet == ~(edit = "done" /\ transfer = "done")
=========================================================================
