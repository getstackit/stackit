-------------------------- MODULE WorktreeCrash --------------------------
EXTENDS Naturals
CONSTANT Fault
VARIABLES anchor, child, checkout, owner, pc, crashes, draft
vars == <<anchor, child, checkout, owner, pc, crashes, draft>>
Init ==
    /\ anchor = TRUE /\ child = FALSE /\ checkout = FALSE /\ owner = FALSE /\ draft = FALSE
    /\ pc = "attach" /\ crashes = 0
Parent ==
    /\ pc = "attach" /\ child' = TRUE /\ pc' = "add"
    /\ UNCHANGED <<anchor, checkout, owner, crashes, draft>>
Add ==
    /\ pc = "add" /\ checkout' = TRUE /\ pc' = "publish"
    /\ UNCHANGED <<anchor, child, owner, crashes, draft>>
Register ==
    /\ pc = "publish" /\ owner' = TRUE /\ pc' = "attached"
    /\ UNCHANGED <<anchor, child, checkout, crashes, draft>>
Remove ==
    /\ pc = "attached" /\ ~draft /\ checkout' = FALSE /\ pc' = "unparent"
    /\ UNCHANGED <<anchor, child, owner, crashes, draft>>
Unparent ==
    /\ pc = "unparent" /\ child' = FALSE /\ pc' = "delete"
    /\ UNCHANGED <<anchor, checkout, owner, crashes, draft>>
Delete ==
    /\ pc = "delete" /\ anchor' = FALSE /\ pc' = "release"
    /\ UNCHANGED <<child, checkout, owner, crashes, draft>>
Release ==
    /\ pc = "release" /\ owner' = FALSE /\ pc' = "done"
    /\ UNCHANGED <<anchor, child, checkout, crashes, draft>>
Crash ==
    /\ pc \in {"add","publish","unparent","delete","release"} /\ crashes < 2
    /\ crashes' = crashes+1 /\ pc' = "restart"
    /\ draft' = checkout
    /\ UNCHANGED <<anchor, child, checkout, owner>>
Restart ==
    /\ pc = "restart"
    /\ pc' = CASE ~anchor -> IF Fault = "skipRepair" THEN "done" ELSE "release"
               [] owner -> IF Fault = "skipParent" THEN "delete" ELSE "unparent"
               [] checkout -> IF Fault = "replace" THEN "add" ELSE "publish"
               [] OTHER -> IF Fault = "strand" THEN "done" ELSE "add"
    /\ UNCHANGED <<anchor, child, checkout, owner, crashes, draft>>
SaveDraft ==
    /\ pc = "attached" /\ draft /\ draft' = FALSE
    /\ UNCHANGED <<anchor, child, checkout, owner, pc, crashes>>
Next == Parent \/ Add \/ Register \/ Remove \/ Unparent \/ Delete \/ Release
        \/ Crash \/ Restart \/ SaveDraft \/ (pc = "done" /\ UNCHANGED vars)
KeepDraft == draft => (checkout /\ pc # "add")
Reachable == child => anchor
Finished == pc = "done" => (~owner /\ ~anchor /\ ~checkout /\ ~child)
NoSuccessYet == ~(pc = "done" /\ crashes = 2)
==========================================================================
