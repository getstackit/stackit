------------------------ MODULE RecoveryProgress ------------------------
EXTENDS WorktreeCrash
FairStep == Next /\ (Fault # "stall" \/ pc # "restart")
Spec == Init /\ [][Next]_vars /\ WF_vars(FairStep)
Progress == <>(pc = "done")
========================================================================
