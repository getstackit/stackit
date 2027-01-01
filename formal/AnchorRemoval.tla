-------------------------- MODULE AnchorRemoval --------------------------
CONSTANT Fault
\* The inherited tip can be retired. A local tip needs a visible ref
\* containing it throughout the transaction that deletes the anchor.
VARIABLES pc, anchor, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout
vars == <<pc, anchor, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>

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
    /\ child = FALSE /\ proof = "none" /\ archive = "none" /\ checkout = TRUE

Commit ==
    /\ pc = "idle" /\ ~child /\ anchor = "inherited" /\ anchor' = "local"
    /\ UNCHANGED <<pc, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>
Save ==
    /\ pc = "idle" /\ ~child /\ anchor = "local" /\ saved = "none"
    /\ saved' = anchor /\ UNCHANGED <<pc, anchor, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>
Inspect ==
    /\ pc = "idle" /\ ~child /\ expected' = anchor
    /\ guard' = IF anchor = "inherited" \/ Protection = "none"
                THEN [ref |-> "none", tip |-> "none"]
                ELSE [ref |-> Protection, tip |-> Tip(Protection)]
    /\ pc' = IF anchor = "inherited" \/ Protection # "none" \/ Fault = "ignoreLocal"
             THEN "ready" ELSE "held"
    /\ UNCHANGED <<anchor, saved, rescue, rejectedDelete, child, proof, archive, checkout>>

CommitAgain ==
    /\ pc = "ready" /\ anchor = "local" /\ anchor' = "new"
    /\ UNCHANGED <<pc, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>
ResetSaved ==
    /\ pc = "ready" /\ saved = "local" /\ saved' = "inherited"
    /\ UNCHANGED <<pc, anchor, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>
DeleteSaved ==
    /\ pc = "ready" /\ saved = "local" /\ saved' = "none"
    /\ UNCHANGED <<pc, anchor, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>
Delete ==
    /\ pc = "ready"
    /\ pc' = IF (anchor = expected \/ Fault = "blindAnchor")
                /\ (guard.ref = "none" \/ Tip(guard.ref) = guard.tip
                    \/ (Fault = "blindReset" /\ Tip(guard.ref) = "inherited")
                    \/ (Fault = "blindMissing" /\ Tip(guard.ref) = "none"))
             THEN "removed" ELSE "held"
    /\ rejectedDelete' = (rejectedDelete \/ pc' = "held")
    \* Retain the tip at deletion for the reachability check.
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, child, proof, archive, checkout>>

Rescue ==
    /\ pc = "held" /\ rescue = "none" /\ rescue' = anchor
    /\ UNCHANGED <<pc, anchor, saved, expected, guard, rejectedDelete, child, proof, archive, checkout>>
Retry ==
    /\ pc = "held" /\ pc' = "idle"
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>

Stack ==
    /\ pc = "idle" /\ ~child
    /\ child' = TRUE /\ pc' = "stacked"
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete, proof, archive, checkout>>

CommitOnAnchor ==
    /\ pc = "stacked" /\ anchor # "new" /\ anchor' = "new"
    /\ UNCHANGED <<pc, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>

ReportMerged ==
    /\ pc = "stacked" /\ proof = "none" /\ proof' = "reported"
    /\ UNCHANGED <<pc, anchor, saved, rescue, expected, guard, rejectedDelete, child, archive, checkout>>

Land ==
    /\ pc = "stacked" /\ proof # "verified"
    /\ proof' = "verified"
    /\ UNCHANGED <<pc, anchor, saved, rescue, expected, guard, rejectedDelete, child, archive, checkout>>

PrepareCleanup ==
    /\ pc = "stacked" /\ proof # "none" /\ anchor # "inherited"
    /\ pc' = IF anchor = "new"
             THEN IF proof = "verified" \/ Fault = "trustIndependentReport"
                  THEN IF Fault = "holdIndependent" THEN "heldIndependent" ELSE "independentReady"
                  ELSE "stacked"
             ELSE IF proof = "verified" \/ Fault = "trustReport" THEN "archive" ELSE "stacked"
    /\ expected' = anchor
    /\ UNCHANGED <<anchor, saved, rescue, guard, rejectedDelete, child, proof, archive, checkout>>

Archive ==
    /\ pc = "archive"
    /\ pc' = "release" /\ archive' = IF Fault = "skipArchive" THEN "none" ELSE expected
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete, child, proof, checkout>>

LockArchive ==
    /\ pc = "archive"
    /\ pc' = IF Fault = "ignoreArchiveFailure" THEN "release" ELSE "stacked"
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>

RetireStack ==
    /\ pc = "release"
    /\ pc' = "retired" /\ child' = FALSE /\ checkout' = FALSE
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete, proof, archive>>

LockIndependentChild ==
    /\ pc = "independentReady"
    /\ pc' = IF Fault = "ignoreChildLock" THEN "independentClean" ELSE "stacked"
    /\ UNCHANGED <<anchor, saved, rescue, expected, guard, rejectedDelete, child, proof, archive, checkout>>

CleanIndependentChild ==
    /\ pc = "independentReady"
    /\ pc' = "independentClean" /\ child' = FALSE
    /\ anchor' = IF Fault = "loseIndependentAnchor" THEN "none" ELSE anchor
    /\ checkout' = (Fault # "loseIndependentAnchor")
    /\ UNCHANGED <<saved, rescue, expected, guard, rejectedDelete, proof, archive>>

Next == Commit \/ Save \/ Inspect \/ CommitAgain \/ ResetSaved \/ DeleteSaved
        \/ Delete \/ Rescue \/ Retry \/ Stack \/ CommitOnAnchor \/ ReportMerged \/ Land \/ PrepareCleanup
        \/ Archive \/ LockArchive \/ RetireStack \/ LockIndependentChild \/ CleanIndependentChild
        \/ (pc \in {"removed", "retired", "independentClean", "heldIndependent"} /\ UNCHANGED vars)
KeepWork == pc = "removed" => (anchor = "inherited" \/ Protection # "none")
VerifiedArchive == archive # "none" => proof = "verified"
KeepLandedTip == pc = "retired" => (~checkout /\ ~child /\ archive = anchor)
KeepIndependentTip == pc = "independentClean" => (checkout /\ anchor = expected /\ archive = "none")
VerifiedIndependent == pc = "independentClean" => proof = "verified"
DeleteIndependentChild == pc = "independentClean" => ~child
NoIndependentHold == pc # "heldIndependent"
NoIndependentCleanupYet == pc # "independentClean"
NoLandedCleanupYet == pc # "retired"
NoSuccessYet == ~(pc = "removed" /\ rejectedDelete /\ Contains(rescue, anchor))
==========================================================================
