------------------------ MODULE RepairProgress ------------------------
EXTENDS PathRepair
FairStep == Next /\ (Fault # "stall" \/ pc # "publish")
Spec == Init /\ [][Next]_vars /\ WF_vars(FairStep)
Progress == <>[](pc = "done" /\ path # "old")
========================================================================
