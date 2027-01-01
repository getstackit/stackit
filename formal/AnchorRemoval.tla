-------------------------- MODULE AnchorRemoval --------------------------
CONSTANT Fault
\* The inherited tip can be retired. A local commit needs another ref
\* to carry it throughout the transaction that deletes the anchor.
VARIABLES pc, anchor, saved, expected, guard
vars == <<pc, anchor, saved, expected, guard>>
Init ==
    /\ pc = "idle" /\ anchor = "inherited" /\ saved = "none"
    /\ expected = "none" /\ guard = "none"

Commit ==
    /\ pc = "idle" /\ anchor = "inherited" /\ anchor' = "local"
    /\ UNCHANGED <<pc, saved, expected, guard>>
Save ==
    /\ pc = "idle" /\ anchor = "local" /\ saved = "none"
    /\ saved' = anchor /\ UNCHANGED <<pc, anchor, expected, guard>>
Inspect ==
    /\ pc = "idle" /\ expected' = anchor /\ guard' = saved
    /\ pc' = IF anchor = "inherited" \/ anchor = saved \/ Fault = "ignoreLocal"
             THEN "ready" ELSE "held"
    /\ UNCHANGED <<anchor, saved>>
ChangeAnchor ==
    /\ pc = "ready" /\ anchor = "local" /\ anchor' = "new"
    /\ UNCHANGED <<pc, saved, expected, guard>>
ChangeSaved ==
    /\ pc = "ready" /\ saved = "local" /\ saved' = "other"
    /\ UNCHANGED <<pc, anchor, expected, guard>>
Delete ==
    /\ pc = "ready"
    /\ pc' = IF (anchor = expected \/ Fault = "blindAnchor")
                /\ (saved = guard \/ Fault = "blindSaved") THEN "removed" ELSE "held"
    \* Retain the tip at deletion for the reachability check.
    /\ UNCHANGED <<anchor, saved, expected, guard>>

Next == Commit \/ Save \/ Inspect \/ ChangeAnchor \/ ChangeSaved \/ Delete
        \/ (pc \in {"held","removed"} /\ UNCHANGED vars)
KeepWork == pc = "removed" => (anchor = "inherited" \/ saved = anchor)
NoSuccessYet == ~(pc = "removed" /\ saved = "local")
==========================================================================
