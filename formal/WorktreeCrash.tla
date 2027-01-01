-------------------------- MODULE WorktreeCrash --------------------------
EXTENDS Naturals
CONSTANT Fault
VARIABLES anchor, child, checkout, owner, pc, crashes, draft, populated
vars == <<anchor, child, checkout, owner, pc, crashes, draft, populated>>
Init ==
    /\ anchor = TRUE /\ child = FALSE /\ checkout = FALSE /\ owner = FALSE /\ draft = FALSE
    /\ pc = "attach" /\ crashes = 0 /\ populated = FALSE
Parent ==
    /\ pc = "attach" /\ child' = TRUE /\ pc' = "add"
    /\ UNCHANGED <<anchor, checkout, owner, crashes, draft, populated>>
Add ==
    /\ pc = "add" /\ checkout' = TRUE /\ pc' = "publish" /\ populated' = TRUE
    /\ UNCHANGED <<anchor, child, owner, crashes, draft>>
InterruptAdd ==
    /\ pc = "add" /\ crashes < 2
    /\ checkout' = TRUE /\ populated' = FALSE /\ draft' = TRUE
    /\ crashes' = crashes + 1 /\ pc' = "restart"
    /\ UNCHANGED <<anchor, child, owner>>
Register ==
    /\ pc = "publish" /\ owner' = TRUE /\ pc' = "attached"
    /\ UNCHANGED <<anchor, child, checkout, crashes, draft, populated>>
Remove ==
    /\ pc = "attached" /\ ~draft /\ checkout' = FALSE /\ pc' = "unparent"
    /\ populated' = FALSE
    /\ UNCHANGED <<anchor, child, owner, crashes, draft>>
Unparent ==
    /\ pc = "unparent" /\ child' = FALSE /\ pc' = "delete"
    /\ UNCHANGED <<anchor, checkout, owner, crashes, draft, populated>>
Delete ==
    /\ pc = "delete" /\ anchor' = FALSE /\ pc' = "release"
    /\ UNCHANGED <<child, checkout, owner, crashes, draft, populated>>
Release ==
    /\ pc = "release" /\ owner' = FALSE /\ pc' = "done"
    /\ UNCHANGED <<anchor, child, checkout, crashes, draft, populated>>
Crash ==
    /\ pc \in {"add","publish","unparent","delete","release"} /\ crashes < 2
    /\ crashes' = crashes+1 /\ pc' = "restart"
    /\ draft' = checkout
    /\ UNCHANGED <<anchor, child, checkout, owner, populated>>
Restart ==
    /\ pc = "restart"
    /\ pc' = CASE ~anchor -> IF Fault = "skipRepair" THEN "done" ELSE "release"
               [] owner -> IF Fault = "skipParent" THEN "delete" ELSE "unparent"
               [] checkout /\ ~populated -> IF Fault = "acceptIncomplete" THEN "publish" ELSE "finish"
               [] checkout -> IF Fault = "replace" THEN "add" ELSE "publish"
               [] OTHER -> IF Fault = "strand" THEN "done" ELSE "add"
    /\ UNCHANGED <<anchor, child, checkout, owner, crashes, draft, populated>>
FinishCheckout ==
    /\ pc = "finish" /\ populated' = TRUE /\ pc' = "publish"
    /\ UNCHANGED <<anchor, child, checkout, owner, crashes, draft>>
SaveDraft ==
    /\ pc = "attached" /\ draft /\ draft' = FALSE
    /\ UNCHANGED <<anchor, child, checkout, owner, pc, crashes, populated>>
Next == Parent \/ Add \/ Register \/ Remove \/ Unparent \/ Delete \/ Release
        \/ Crash \/ Restart \/ SaveDraft \/ InterruptAdd \/ FinishCheckout
        \/ (pc = "done" /\ UNCHANGED vars)
KeepDraft == draft => (checkout /\ pc # "add")
Reachable == child => anchor
Populated == (owner /\ checkout) => populated
Finished == pc = "done" => (~owner /\ ~anchor /\ ~checkout /\ ~child)
NoSuccessYet == ~(pc = "done" /\ crashes = 2)
==========================================================================
