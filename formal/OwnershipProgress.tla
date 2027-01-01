------------------------ MODULE OwnershipProgress ------------------------
EXTENDS Ownership
FairStep == Next /\ (Fault # "stall" \/ rejected = {})
Spec == Init /\ [][Next]_vars /\ WF_vars(FairStep)
Progress == <>(released = Writers)
========================================================================
