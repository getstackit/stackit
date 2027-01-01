------------------------ MODULE CleanupProgress ------------------------
EXTENDS WorktreeCleanup
FairStep == Next /\ (Fault # "stall" \/ pc # "checked")
Spec == Init /\ [][Next]_vars /\ WF_vars(FairStep)
\* Explicit removal can finish before automatic cleanup inspects a released hook.
Progress == (<>[]Eligible) => <>(pc \in {"done", "explicitlyRemoved"} /\ ~exists)
========================================================================
