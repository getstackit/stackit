-------------------------- MODULE WorktreeAbort --------------------------
CONSTANT Fault
\* A successful publication refreshed a sibling before a later rebase
\* stopped. The continuation binds both ref pairs to this operation.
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

Allowed == CASE change = "none" -> TRUE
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
    /\ files' = IF Fault = "refsOnly" THEN files ELSE "original"
    /\ UNCHANGED <<change, live>>

Next == (\E t \in {"edit", "collision", "commit", "metadata", "refLock"} : Peer(t))
        \/ Inspect \/ Unwind \/ Restore
        \/ (pc \in {"done","refused"} /\ UNCHANGED vars)
Retryable == pc = "refused" => live
SafeAbort == ~live => change = "none"
Restored == pc = "done" => (attached /\ tip = "original" /\ files = tip)
NoSuccessYet == pc # "done"
=========================================================================
