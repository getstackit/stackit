-------------------------- MODULE AnchorRemoval --------------------------
CONSTANT Fault
\* The inherited tip can be retired. A local tip needs a visible ref
\* containing it throughout the transaction that deletes the anchor.
VARIABLES pc, anchor, saved, rescue, expected, guard, rejectedDelete
vars == <<pc, anchor, saved, rescue, expected, guard, rejectedDelete>>

Tip(ref) == IF ref = "saved" THEN saved ELSE rescue
Contains(tip, commit) == tip = commit \/ (tip = "new" /\ commit = "local")
Protection ==
    IF Contains(saved, anchor) THEN "saved"
    ELSE IF Contains(rescue, anchor) THEN "rescue"
    ELSE "none"

Init ==
    /\ pc = "idle" /\ anchor = "inherited" /\ saved = "none" /\ rescue = "none"
    /\ expected = "none" /\ guard = [ref |-> "none", tip |-> "none"]
    /\ rejectedDelete = FALSE

Commit ==
    /\ pc = "idle" /\ anchor = "inherited" /\ anchor' = "local"
    /\ UNCHANGED <<pc, saved, rescue, expected, guard, rejectedDelete>>
Save ==
    /\ pc = "idle" /\ anchor = "local" /\ saved = "none"
    /\ saved' = anchor /\ UNCHANGED <<pc, anchor, rescue, expected, guard, rejectedDelete>>
Inspect ==
    /\ pc = "idle" /\ expected' = anchor
    /\ guard' = IF anchor = "inherited" \/ Protection = "none"
                THEN [ref |-> "none", tip |-> "none"]
                ELSE [ref |-> Protection, tip |-> Tip(Protection)]
    /\ pc' = IF anchor = "inherited" \/ Protection # "none" \/ Fault = "ignoreLocal"
             THEN "ready" ELSE "held"
    /\ UNCHANGED <<anchor, saved, rescue, rejectedDelete>>

CommitAgain ==
    /\ pc = "ready" /\ anchor = "local" /\ anchor' = "new"
    /\ UNCHANGED <<pc, saved, rescue, expected, guard, rejectedDelete>>
ResetSaved ==
    /\ pc = "ready" /\ saved = "local" /\ saved' = "inherited"
    /\ UNCHANGED <<pc, anchor, rescue, expected, guard, rejectedDelete>>
DeleteSaved ==
    /\ pc = "ready" /\ saved = "local" /\ saved' = "none"
    /\ UNCHANGED <<pc, anchor, rescue, expected, guard, rejectedDelete>>
Delete ==
    /\ pc = "ready"
    /\ pc' = IF (anchor = expected \/ Fault = "blindAnchor")
                /\ (guard.ref = "none" \/ Tip(guard.ref) = guard.tip
                    \/ (Fault = "blindReset" /\ Tip(guard.ref) = "inherited")
                    \/ (Fault = "blindMissing" /\ Tip(guard.ref) = "none"))
             THEN "removed" ELSE "held"
    /\ rejectedDelete' = (rejectedDelete \/ pc' = "held")
    \* Retain the tip at deletion for the reachability check.
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard>>

Rescue ==
    /\ pc = "held" /\ rescue = "none" /\ rescue' = anchor
    /\ UNCHANGED <<pc, anchor, saved, expected, guard, rejectedDelete>>
Retry ==
    /\ pc = "held" /\ pc' = "idle"
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete>>

Next == Commit \/ Save \/ Inspect \/ CommitAgain \/ ResetSaved \/ DeleteSaved
        \/ Delete \/ Rescue \/ Retry \/ (pc = "removed" /\ UNCHANGED vars)
KeepWork == pc = "removed" => (anchor = "inherited" \/ Protection # "none")
NoSuccessYet == ~(pc = "removed" /\ rejectedDelete /\ Contains(rescue, anchor))
==========================================================================
