------------------------- MODULE AbortBranches -------------------------
CONSTANT Fault
\* The original command moved a stack branch. An unrelated Git branch
\* has the same tip in both the snapshot and the conflict checkpoint.
VARIABLES pc, change, stack, side, added
vars == <<pc, change, stack, side, added>>
Init ==
    /\ pc = "conflict" /\ change = "none"
    /\ stack = "moved" /\ side = "old" /\ added = "absent"

\* A saved branch contains a new commit made after a manual Git unwind.
Edit(t) ==
    /\ pc \in {"conflict", "unwound"} /\ change = "none"
    /\ t = "saved" => pc = "conflict"
    /\ change' = IF pc = "unwound" /\ t = "renamed" THEN "lateRename" ELSE t
    /\ UNCHANGED pc
    /\ stack' = IF t = "stacked" THEN "absent" ELSE stack
    /\ side' = IF t \in {"deleted", "renamed"} THEN "absent" ELSE side
    /\ added' = CASE t = "created" -> stack
                   [] t = "renamed" -> side
                   [] t = "saved" -> "commit"
                   [] OTHER -> "absent"

\* Check once before Git abort and again before the ref transaction.
Blocked ==
    \/ stack = "absent" /\ Fault # "ignoreStack"
    \/ Fault = "extra" /\ change = "created"
    \/ Fault = "missing" /\ change = "deleted"
    \/ Fault = "recheck" /\ change = "lateRename"
Inspect ==
    /\ pc = "conflict"
    /\ pc' = IF Blocked THEN "held" ELSE "unwound"
    /\ UNCHANGED <<change, stack, side, added>>
Publish ==
    /\ pc = "unwound"
    /\ IF Blocked
       THEN /\ pc' = "held" /\ UNCHANGED <<stack, side, added>>
       ELSE /\ pc' = "done" /\ stack' = "original"
            /\ side' = IF Fault = "resurrect" /\ change = "deleted" THEN "old" ELSE side
            /\ added' = IF (Fault = "remove" /\ change = "created")
                           \/ (Fault = "discard" /\ change = "saved")
                        THEN "absent" ELSE added
    /\ UNCHANGED change
Repair ==
    /\ pc = "held" /\ change = "stacked"
    /\ stack' = "moved" /\ change' = "repaired" /\ pc' = "conflict"
    /\ UNCHANGED <<side, added>>

Next == (\E t \in {"created","deleted","renamed","stacked","saved"} : Edit(t))
        \/ Inspect \/ Publish \/ Repair
        \/ (pc \in {"done","held"} /\ UNCHANGED vars)
KeepAdded == CASE change = "created" -> added = "moved"
               [] change = "saved" -> added = "commit"
               [] change \in {"renamed", "lateRename"} -> added = "old"
               [] OTHER -> TRUE
KeepDeletion == change \in {"deleted","renamed","lateRename"} => side = "absent"
RequireStack == change = "stacked" => stack = "absent" /\ pc # "done"
AllowUnrelated == change # "stacked" => pc # "held"
RolledBack == pc = "done" => stack = "original"
NoSuccessYet == ~(pc = "done" /\ change = "repaired")
========================================================================
