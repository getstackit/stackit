-------------------------- MODULE WorktreeUndo --------------------------
CONSTANT Fault
\* The snapshot predates a local edit and a possible new local branch.
\* A sibling can change a held ref or a managed descendant, including
\* deleting a branch whose old parent is only in snapshot metadata.
VARIABLES pc, peer, saved, local, extra, lease, written, raced
vars == <<pc, peer, saved, local, extra, lease, written, raced>>
Init ==
    /\ pc = "ready" /\ peer = "base" /\ saved = "base"
    /\ local = "edit" /\ extra = TRUE /\ lease = "none" /\ written = FALSE /\ raced = FALSE

PeerWrite(t) ==
    /\ pc \in {"ready", "planned"} /\ peer = "base"
    /\ (pc = "ready" \/ t = "commit")
    /\ peer' = t /\ saved' = t
    /\ UNCHANGED <<pc, local, extra, lease, written, raced>>

\* Both current and saved parent chains are needed for managed descendants.
Inspect ==
    /\ pc = "ready"
    /\ LET protected == CASE peer = "base" -> FALSE
                          [] peer = "managed" -> Fault # "skipCurrent"
                          [] peer = "former" -> Fault # "skipSaved"
                          [] peer = "metadata" -> Fault # "headsOnly"
                          [] peer = "create" -> Fault # "skipNew"
                          [] OTHER -> Fault # "skipHolder"
       IN pc' = IF protected THEN "refused" ELSE "planned"
    /\ written' = (peer # "base" \/ Fault = "rewriteAll")
    /\ lease' = local
    /\ UNCHANGED <<peer, saved, local, extra, raced>>

LocalCommit ==
    /\ pc = "planned" /\ local = "edit" /\ local' = "new" /\ raced' = TRUE
    /\ UNCHANGED <<pc, peer, saved, extra, lease, written>>
Publish ==
    /\ pc = "planned"
    /\ IF lease = local \/ Fault = "blindRestore"
       THEN /\ pc' = "done" /\ local' = "base" /\ extra' = FALSE
            /\ peer' = IF written THEN "base" ELSE peer
       ELSE /\ pc' = "refused" /\ UNCHANGED <<local, peer>>
            /\ extra' = IF Fault = "earlyDelete" THEN FALSE ELSE extra
    /\ UNCHANGED <<saved, lease, written, raced>>

Next == (\E t \in {"commit", "metadata", "create", "managed", "former"} : PeerWrite(t))
        \/ Inspect \/ LocalCommit \/ Publish
        \/ (pc \in {"done", "refused"} /\ UNCHANGED vars)
PeerIntact == peer = saved
KeepLocal == raced => local = "new"
Atomic == pc = "refused" => extra
NoSuccessYet == ~(pc = "done" /\ saved = "commit" /\ local = "base")
=========================================================================
