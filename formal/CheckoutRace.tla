-------------------------- MODULE CheckoutRace -------------------------
CONSTANT Fault
\* The holder was clean at preflight. External writes occur before the
\* ref transaction or between it and the final checkout inspection.
VARIABLES pc, peer, tip, file, saved
vars == <<pc,peer,tip,file,saved>>
Init == pc = "ready" /\ peer = FALSE /\ tip = "old" /\ file = "base" /\ saved = "none"
Commit == /\ pc = "ready" /\ ~peer /\ peer' = TRUE /\ tip' = "peer"
          /\ UNCHANGED <<pc,file,saved>>
Publish == /\ pc = "ready"
           /\ LET allow == ~peer \/ Fault = "blindMove" IN
              /\ pc' = IF allow THEN "moved" ELSE "held"
              /\ tip' = IF allow THEN "incoming" ELSE tip
           /\ UNCHANGED <<peer,file,saved>>
Save == /\ pc = "moved" /\ saved = "none" /\ saved' \in {"tracked","ignored","unrelated"}
        /\ file' = saved' /\ UNCHANGED <<pc,peer,tip>>
Refresh == /\ pc = "moved"
           /\ LET unsafe == saved \in {"tracked","ignored"} /\ Fault # saved IN
              /\ pc' = IF unsafe THEN "held" ELSE "done"
              /\ file' = IF unsafe \/ saved = "unrelated" THEN file ELSE "incoming"
           /\ UNCHANGED <<peer,tip,saved>>
Next == Commit \/ Publish \/ Save \/ Refresh \/ (pc \in {"done","held"} /\ UNCHANGED vars)
PeerTip == peer => tip = "peer"
PeerFile == saved # "none" => file = saved
NoSuccessYet == ~(pc = "done" /\ saved = "unrelated")
========================================================================
