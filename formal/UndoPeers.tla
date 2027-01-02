---------------------------- MODULE UndoPeers ----------------------------
CONSTANT Fault
\* One peer owns an existing branch. The local snapshot predates a local
\* change. A peer commit, possibly on a new branch, first blocks undo.
VARIABLES pc, saved, peer, local, operation, draft
vars == <<pc, saved, peer, local, operation, draft>>
Init ==
    /\ pc = "ready" /\ saved = "base" /\ peer = "base" /\ local = "edit"
    /\ operation = "none" /\ draft = FALSE

Commit(t) ==
    /\ pc = "ready" /\ pc' = "attached"
    /\ saved' = t /\ peer' = t
    /\ UNCHANGED <<local, operation, draft>>

Refuse ==
    /\ pc = "attached" /\ pc' = "refused"
    /\ UNCHANGED <<saved, peer, local, operation, draft>>

\* Git detaches HEAD but still needs the original branch, or a branch
\* scheduled for an update by a rebase started from detached HEAD.
Begin(t) ==
    /\ pc \in {"ready", "refused"}
    /\ (pc = "ready" => t = "merge")
    /\ (peer = "created") = (t = "apply")
    /\ pc' = "detached" /\ operation' = t
    /\ UNCHANGED <<saved, peer, local, draft>>

Edit ==
    /\ pc = "detached" /\ pc' = "pending" /\ draft' = TRUE
    /\ UNCHANGED <<saved, peer, local, operation>>

Undo ==
    /\ pc = "pending"
    /\ LET reserved == operation # Fault
           touched == peer # "base" \/ Fault = "blockAll"
       IN IF reserved /\ touched
          THEN /\ pc' = "blocked" /\ UNCHANGED <<local, peer>>
          ELSE /\ pc' = "done" /\ local' = "base"
               /\ peer' = IF peer = "created" THEN "deleted" ELSE "base"
    /\ draft' = IF Fault = "clearDraft" THEN FALSE ELSE draft
    /\ UNCHANGED <<saved, operation>>

Next == (\E t \in {"commit", "created"} : Commit(t)) \/ Refuse
        \/ (\E t \in {"merge", "apply", "update", "bisect"} : Begin(t))
        \/ Edit \/ Undo \/ (pc \in {"done", "blocked"} /\ UNCHANGED vars)

KeepBranch == peer = saved
KeepDraft == pc \in {"done", "blocked"} => draft
Atomic == pc = "blocked" => local = "edit"
AllowUnrelated == saved = "base" => pc # "blocked"
NoSuccessYet == ~(pc = "done" /\ local = "base")
=========================================================================
