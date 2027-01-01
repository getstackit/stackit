---------------------------- MODULE UndoRetry ----------------------------
CONSTANT Fault
\* The selected snapshot predates the creation of a child branch and
\* records the edits consumed by that command. The saved parent tracks
\* one path that is absent from the child's live tree.
VARIABLES pc, change, tip, head, edit, stash, restored, tag
vars == <<pc, change, tip, head, edit, stash, restored, tag>>

Init ==
    /\ pc = "ready" /\ change = "none" /\ tip = "child"
    /\ tag = "none"
    /\ head = "child" /\ edit = "draft" /\ stash = "empty" /\ restored = "empty"

Refuse ==
    /\ pc = "ready" /\ pc' = "refused"
    /\ UNCHANGED <<change, tip, head, edit, stash, restored, tag>>

Stash ==
    /\ pc = "refused" /\ pc' = "stashed"
    /\ stash' = edit /\ edit' = "empty"
    /\ UNCHANGED <<change, tip, head, restored, tag>>

Change(t) ==
    /\ pc = "stashed" /\ change = "none" /\ change' = t
    /\ tip' = IF t = "commit" THEN "new" ELSE tip
    /\ tag' = IF t = "commit" THEN "new" ELSE tag
    /\ head' = IF t = "peer" THEN "trunk" ELSE head
    /\ edit' = IF t \in {"tracked", "collision"} THEN t ELSE edit
    /\ UNCHANGED <<pc, stash, restored>>

Retry ==
    /\ pc = "stashed"
    /\ LET blocked == CASE change = "tracked" -> Fault # "skipTracked"
                          [] change = "collision" -> Fault # "skipCollision"
                          [] change = "peer" -> Fault # "skipOwner"
                          [] change = "commit" -> Fault = "reuseTip"
                          [] OTHER -> FALSE
       IN IF blocked
          THEN /\ pc' = "blocked" /\ UNCHANGED <<tip, head, edit, restored>>
          ELSE /\ pc' = "done" /\ tip' = "deleted" /\ head' = "parent"
               /\ edit' = "empty"
               /\ restored' = IF Fault = "useStashTip" THEN stash ELSE "capture"
    /\ UNCHANGED <<change, stash>>
    /\ tag' = IF Fault = "dropTag" THEN "none" ELSE tag

Next == Refuse \/ Stash \/ Retry
        \/ (\E t \in {"tracked", "collision", "peer", "commit"} : Change(t))
        \/ (pc \in {"done", "blocked"} /\ UNCHANGED vars)

KeepEdits == change \in {"tracked", "collision"} => edit = change /\ tip = "child" /\ head = "child"
RespectCheckout == change = "peer" => tip = "child" /\ head = "trunk"
KeepStash == pc \in {"stashed", "done", "blocked"} => stash = "draft"
RestoreCapture == pc = "done" => restored = "capture"
AllowRestore == change \in {"none", "commit"} => pc # "blocked"
NoSuccessYet == pc # "done"
KeepTag == change = "commit" => tag = "new"
=========================================================================
