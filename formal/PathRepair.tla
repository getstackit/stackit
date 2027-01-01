-------------------------- MODULE PathRepair --------------------------
CONSTANT Fault
\* A crashed legacy removal can leave a path claim without a forward ref.
\* A second process may reclaim that path before this repair publishes.
VARIABLES pc, path, anchor, first, candidate, restarted
vars == <<pc, path, anchor, first, candidate, restarted>>
Init ==
    /\ pc = "start" /\ path \in {"old", "none"} /\ anchor = "none"
    /\ first = "none" /\ candidate = "none" /\ restarted = FALSE
Scan ==
    /\ pc = "start" /\ pc' = "second"
    /\ first' = IF Fault = "reverseOrder" THEN anchor ELSE path
    /\ UNCHANGED <<path, anchor, candidate, restarted>>
Check ==
    /\ pc = "second" /\ pc' = "publish"
    /\ LET p == IF Fault = "reverseOrder" THEN path ELSE first
           a == IF Fault = "reverseOrder" THEN first ELSE anchor
       IN candidate' = IF p = a THEN "none" ELSE p
    /\ UNCHANGED <<path, anchor, first, restarted>>
Claim ==
    /\ path = "none" /\ anchor' = "new" /\ path' = "new"
    /\ UNCHANGED <<pc, first, candidate, restarted>>
Replace ==
    /\ path = "old" /\ pc = "publish"
    /\ anchor' = "new" /\ path' = "new"
    /\ UNCHANGED <<pc, first, candidate, restarted>>
Sweep ==
    /\ pc = "publish" /\ pc' = "done"
    /\ path' = IF candidate # "none" /\ (path = candidate \/ Fault = "blindSweep")
               THEN "none" ELSE path
    /\ UNCHANGED <<anchor, first, candidate, restarted>>
Restart ==
    /\ pc # "start" /\ ~restarted /\ restarted' = TRUE /\ pc' = "start"
    /\ first' = "none" /\ candidate' = "none" /\ UNCHANGED <<path, anchor>>
Next == Scan \/ Check \/ Claim \/ Replace \/ Sweep \/ Restart \/ UNCHANGED vars
KeepRegistration == anchor = "new" => path = "new"
Clean == pc = "done" => path # "old"
NoSuccessYet == ~(restarted /\ pc = "done" /\ path = "new")
=======================================================================
