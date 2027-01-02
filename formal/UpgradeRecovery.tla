------------------------- MODULE UpgradeRecovery -------------------------
CONSTANT Fault
\* v0.32.0 recorded the child's original tip and base but no lease for
\* its already restacked parent. The child's ref matches throughout,
\* even if the operator replaces Git's rebase with another one.
VARIABLES pc, replay, child, parent, pending, staged
vars == <<pc, replay, child, parent, pending, staged>>
Init ==
    /\ pc = "upgraded" /\ replay = "original"
    /\ child = "before" /\ parent = "moved" /\ pending = TRUE /\ staged = FALSE

Abort ==
    /\ pc = "upgraded" /\ pc' = "refused"
    /\ parent' = IF Fault = "trustParent" THEN "before" ELSE parent
    /\ UNCHANGED <<replay, child, pending, staged>>

GitAbort ==
    /\ pc = "refused" /\ pc' = "idle" /\ replay' = "none"
    /\ UNCHANGED <<child, parent, pending, staged>>

Replace(t) ==
    /\ pc = "idle" /\ pc' = "replaced" /\ replay' = t
    /\ UNCHANGED <<child, parent, pending, staged>>

Continue ==
    /\ pc \in {"refused", "replaced"} /\ pending
    /\ LET sameTip == replay # "tip" \/ Fault = "skipTip"
           sameBase == replay # "base" \/ Fault = "skipBase"
           detached == replay # "attached" \/ Fault = "skipHead"
           publish == sameTip /\ sameBase /\ detached
       IN /\ pc' = IF publish THEN "continued" ELSE "blocked"
          /\ child' = IF publish THEN replay ELSE child
          /\ staged' = (publish \/ (replay = "attached" /\ Fault = "earlyStage"))
          /\ pending' = ~publish
    /\ UNCHANGED <<parent, replay>>

DirtyUndo ==
    /\ pc = "idle" /\ pc' = "dirty"
    /\ pending' = (Fault # "earlyClear")
    /\ UNCHANGED <<replay, child, parent, staged>>

StashAndUndo ==
    /\ pc = "dirty" /\ pc' = "restored" /\ parent' = "before"
    /\ pending' = (Fault = "retain")
    /\ UNCHANGED <<replay, child, staged>>

Next == Abort \/ GitAbort \/ Continue \/ DirtyUndo \/ StashAndUndo
        \/ (\E t \in {"tip", "base", "attached"} : Replace(t))
        \/ (pc \in {"continued", "blocked", "restored"} /\ UNCHANGED vars)

KeepParent == pc # "restored" => parent = "moved"
RightReplay == child \in {"before", "original"}
KeepIndex == pc = "blocked" => ~staged
Finish == pc = "blocked" => replay # "original"
KeepPending == pc \notin {"restored", "continued"} => pending
Retire == pc \in {"restored", "continued"} => ~pending
NoSuccessYet == child # "original"
=========================================================================
