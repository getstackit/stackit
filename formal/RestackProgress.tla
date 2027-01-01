------------------------ MODULE RestackProgress ------------------------
EXTENDS Worktree
Spec == Init /\ [][Next]_vars /\ WF_vars(RestackAll)
        /\ WF_vars(Clean /\ Fault # "stall")
Progress == (<>(landed /\ ~dirty)) => <>(web = "main" /\ docs = "main" /\ source = "gone")
========================================================================
