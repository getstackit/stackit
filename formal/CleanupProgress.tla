------------------------ MODULE CleanupProgress ------------------------
EXTENDS WorktreeCleanup
FairStep == Next /\ (Fault # "stall" \/ pc # "checked")
Spec == Init /\ [][Next]_vars /\ WF_vars(FairStep)
Progress == (<>[]Eligible) => <>(pc = "done" /\ ~exists)
========================================================================
