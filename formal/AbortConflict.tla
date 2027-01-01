------------------------- MODULE AbortConflict -------------------------
CONSTANT Fault
\* A command changed the parent and Git replayed one child commit before
\* stopping at a conflict. Stackit records both tips before returning.
VARIABLES pc, tip, lease, head, saved, pending, snapshot
vars == <<pc, tip, lease, head, saved, pending, snapshot>>

Init ==
    /\ snapshot \in BOOLEAN
    /\ pc = "live" /\ tip = "amended" /\ lease = "amended"
    /\ head = "replayed" /\ saved = "none" /\ pending = FALSE

ManualUnwind ==
    /\ pc = "live" /\ head = "replayed" /\ pc' = "manual"
    /\ head' = "child" /\ UNCHANGED <<tip, lease, saved, pending, snapshot>>

CommitBranch ==
    /\ snapshot /\ pc \in {"live", "manual"} /\ saved = "none"
    /\ tip' = "new" /\ saved' = pc
    /\ UNCHANGED <<pc, lease, head, pending, snapshot>>

CommitDetached ==
    /\ (pc = "live" \/ (pc = "manual" /\ snapshot)) /\ saved = "none"
    /\ head' = "new" /\ saved' = "detached"
    /\ UNCHANGED <<pc, tip, lease, pending, snapshot>>

Continue ==
    /\ pc = "live" /\ head = "replayed" /\ saved = "live"
    /\ pc' = "nextConflict" /\ head' = "nextReplay"
    /\ lease' = IF Fault = "recapture" THEN tip ELSE lease
    /\ UNCHANGED <<tip, saved, pending, snapshot>>

Abort ==
    /\ pc \in {"live", "manual", "nextConflict"}
    /\ LET expectedHead == CASE pc = "live" -> "replayed"
                             [] pc = "manual" -> "child"
                             [] OTHER -> "nextReplay"
           headOK == head = expectedHead
                     \/ (pc = "live" /\ snapshot /\ Fault = "skipLiveHead")
                     \/ (pc = "live" /\ ~snapshot /\ Fault = "skipWithoutSnapshot")
                     \/ (pc = "manual" /\ Fault = "skipManualHead")
           tipOK == tip = lease
                    \/ (pc = "live" /\ Fault = "adoptLiveTip")
                    \/ (pc = "manual" /\ Fault = "adoptManualTip")
       IN IF headOK /\ tipOK
          THEN /\ pc' = "done" /\ tip' = IF snapshot THEN "original" ELSE tip
               /\ head' = IF snapshot THEN "parent" ELSE "child"
               /\ pending' = TRUE
          ELSE /\ pc' = "refused" /\ UNCHANGED <<tip, head, pending>>
    /\ UNCHANGED <<lease, saved, snapshot>>

Next == ManualUnwind \/ CommitBranch \/ CommitDetached \/ Continue \/ Abort
        \/ (pc \in {"refused", "done"} /\ UNCHANGED vars)

KeepBranch == saved \in {"live", "manual"} => tip = "new" /\ ~pending
KeepDetached == saved = "detached" => head = "new" /\ ~pending
AllowRestore == saved = "none" => pc # "refused"
NoSuccessYet == pc # "done"
=========================================================================
