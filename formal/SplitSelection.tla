----------------------- MODULE SplitSelection -----------------------
CONSTANT Fault
VARIABLES pc, peer, pinned, applied
vars == <<pc, peer, pinned, applied>>
Init == pc = "selected" /\ peer = FALSE /\ pinned = "none" /\ applied = "none"
Save == /\ pc = "selected" /\ pc' = "saved" /\ pinned' = "ours"
        /\ UNCHANGED <<peer, applied>>
PeerPush == /\ pc = "saved" /\ ~peer /\ peer' = TRUE /\ UNCHANGED <<pc, pinned, applied>>
Replace == /\ pc = "saved" /\ peer /\ pinned = "ours"
           /\ pinned' = "peer" /\ UNCHANGED <<pc, peer, applied>>
Apply == /\ pc = "saved" /\ pc' = "applied"
         /\ applied' = IF peer /\ Fault = "ordinal" THEN "peer" ELSE "ours"
         /\ UNCHANGED <<peer, pinned>>
Finish == /\ pc = "applied" /\ pc' = IF pinned = "ours" THEN "done" ELSE "held"
          /\ pinned' = IF pinned = "ours" \/ Fault = "blindDelete" THEN "none" ELSE pinned
          /\ UNCHANGED <<peer, applied>>
Next == Save \/ PeerPush \/ Replace \/ Apply \/ Finish \/ (pc \in {"done","held"} /\ UNCHANGED vars)
PreserveReplacement == pc = "held" => pinned = "peer"
RightSelection == applied # "peer"
NoSuccessYet == pc # "done"
=====================================================================
