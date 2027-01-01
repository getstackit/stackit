-------------------------- MODULE WorktreeAbort --------------------------
CONSTANT Fault
\* A publication moved a sibling before a later rebase stopped. Continue
\* may have left the sibling's drafts in place instead of refreshing it.
VARIABLES pc, change, live, tip, files, attached
vars == <<pc, change, live, tip, files, attached>>
Init ==
    /\ pc = "conflict" /\ live = TRUE /\ attached = FALSE
    /\ change = "none" /\ tip = "moved" /\ files = "moved"

Peer(t) ==
    /\ pc = "conflict" /\ change = "none" /\ change' = t
    /\ tip' = IF t = "commit" THEN "new" ELSE tip
    /\ files' = IF t \in {"edit","collision"} THEN "draft" ELSE files
    /\ UNCHANGED <<pc, live, attached>>

ContinueHeld ==
    /\ pc = "conflict" /\ change = "none" /\ change' = "held"
    /\ files' = "draft" /\ UNCHANGED <<pc, live, tip, attached>>
Restage ==
    /\ pc = "conflict" /\ change = "held" /\ change' = "restaged"
    /\ files' = "newDraft" /\ UNCHANGED <<pc, live, tip, attached>>

Allowed == CASE change \in {"none", "held"} -> TRUE
             [] change = "restaged" -> Fault = "ignoreHeldIndex"
             [] change = "commit" -> Fault = "blindTip"
             [] change = "metadata" -> Fault = "blindMetadata"
             [] change = "collision" -> Fault = "trackedOnly"
             [] change = "refLock" -> Fault = "skipPrepare"
             [] OTHER -> Fault = "ignoreEdit"
Inspect ==
    /\ pc = "conflict"
    /\ pc' = IF Allowed THEN "ready" ELSE "refused"
    /\ live' = (Fault # "earlyAbort")
    /\ UNCHANGED <<change, tip, files, attached>>
Unwind ==
    /\ pc = "ready" /\ pc' = "aborted" /\ live' = FALSE
    /\ UNCHANGED <<change, tip, files, attached>>
Restore ==
    /\ pc = "aborted" /\ pc' = "done" /\ attached' = TRUE
    /\ tip' = "original"
    /\ files' = IF Fault = "refsOnly" \/ (change = "held" /\ Fault # "overwriteHeld")
                THEN files ELSE "original"
    /\ UNCHANGED <<change, live>>

Next == (\E t \in {"edit", "collision", "commit", "metadata", "refLock"} : Peer(t))
        \/ ContinueHeld \/ Restage \/ Inspect \/ Unwind \/ Restore
        \/ (pc \in {"done","refused"} /\ UNCHANGED vars)
Retryable == pc = "refused" => live
SafeAbort == ~live => change \in {"none", "held"}
Restored == pc = "done" => (attached /\ tip = "original" /\ files = (IF change = "held" THEN "draft" ELSE tip))
NoSuccessYet == pc # "done"
=========================================================================
