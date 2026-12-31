----------------------------- MODULE Checkout -----------------------------
CONSTANT Fault
\* One claimant, one cleanup, and a checkout that can be parked and restored.
\* The session lock is held from the last ownership check through removal.
VARIABLES exists, active, cleanup, archive, lock, retried
vars == <<exists, active, cleanup, archive, lock, retried>>
Init ==
    /\ exists = TRUE /\ active = FALSE /\ cleanup = "idle"
    /\ archive = "none" /\ lock = "none" /\ retried = FALSE

Claim ==
    /\ exists /\ ~active /\ archive = "none"
    /\ cleanup # "removing" \/ Fault = "earlyUnlock"
    /\ active' = TRUE
    /\ UNCHANGED <<exists, cleanup, archive, lock, retried>>
Release ==
    /\ active /\ active' = FALSE
    /\ UNCHANGED <<exists, cleanup, archive, lock, retried>>
Inspect ==
    /\ exists /\ ~active /\ archive = "none" /\ cleanup = "idle"
    /\ cleanup' = "selected"
    /\ UNCHANGED <<exists, active, archive, lock, retried>>
Recheck ==
    /\ cleanup = "selected" /\ archive = "none"
    /\ ~active \/ Fault = "staleCheck"
    /\ cleanup' = "removing"
    /\ UNCHANGED <<exists, active, archive, lock, retried>>
Remove ==
    /\ cleanup = "removing"
    /\ cleanup' = "done" /\ exists' = FALSE
    /\ UNCHANGED <<active, archive, lock, retried>>

Park ==
    /\ exists /\ ~active /\ cleanup # "removing" /\ archive = "none"
    /\ archive' = "packed" /\ lock' = "archive"
    /\ retried' = FALSE /\ UNCHANGED <<exists, active, cleanup>>
\* Unpack ends only after all files match. Unlock may succeed just before
\* the process dies, leaving the ZIP as the remaining recovery marker.
Unpack ==
    /\ archive = "packed" /\ archive' = "verified"
    /\ UNCHANGED <<exists, active, cleanup, lock, retried>>
Unlock ==
    /\ archive = "verified" /\ lock = "archive" /\ lock' = "none"
    /\ UNCHANGED <<exists, active, cleanup, archive, retried>>
Finish ==
    /\ archive = "verified" /\ lock = "none"
    /\ archive' = "none"
    /\ UNCHANGED <<exists, active, cleanup, lock, retried>>
Retry ==
    /\ archive = "verified" /\ lock = "none" /\ ~retried
    /\ retried' = TRUE
    /\ archive' = IF Fault = "doubleUnlock" THEN "verified" ELSE "none"
    /\ UNCHANGED <<exists, active, cleanup, lock>>

Next == Claim \/ Release \/ Inspect \/ Recheck \/ Remove
        \/ Park \/ Unpack \/ Unlock \/ Finish \/ Retry \/ (~exists /\ UNCHANGED vars)
KeepOwner == active => exists
RetryCompletes == retried => archive = "none"
NoSuccessYet == ~(retried /\ ~exists)
=============================================================================
