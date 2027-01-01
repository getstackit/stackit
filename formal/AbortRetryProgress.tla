------------------------ MODULE AbortRetryProgress ------------------------
EXTENDS AbortRetry
FairRetry == Retry /\ Fault # "stall"
Spec == Init /\ [][Next]_vars /\ WF_vars(FairRetry)
Progress == (<>[](Ready \/ pc = "done")) => <>(pc = "done")
===========================================================================
