----------------------- MODULE SplitSelection -----------------------
CONSTANT Fault
VARIABLES pc, peer, pinned, applied
vars == <<pc, peer, pinned, applied>>
Init == pc = "selected" /\ peer = FALSE /\ pinned = "none" /\ applied = "none"
Save == /\ pc = "selected" /\ pc' = "saved" /\ pinned' = "ours"
        /\ UNCHANGED <<peer, applied>>
PeerPush == /\ pc = "saved" /\ ~peer /\ peer' = TRUE /\ UNCHANGED <<pc, pinned, applied>>
Replace == /\ pc = "published" /\ peer /\ pinned = "ours"
           /\ pinned' = "peer" /\ UNCHANGED <<pc, peer, applied>>
Apply == /\ pc = "saved" /\ pc' = "applied"
         /\ applied' = IF peer /\ Fault = "ordinal" THEN "peer" ELSE "ours"
         /\ pinned' = IF Fault = "earlyDrop" THEN "none" ELSE pinned
         /\ UNCHANGED peer
Publish == /\ pc = "applied" /\ pc' = "published" /\ UNCHANGED <<peer,pinned,applied>>
Interrupt == /\ pc = "applied" /\ pc' = "interrupted" /\ UNCHANGED <<peer,pinned,applied>>
Finish == /\ pc = "published" /\ pc' = IF pinned = "ours" THEN "done" ELSE "held"
          /\ pinned' = IF pinned = "ours" \/ Fault = "blindDelete" THEN "none" ELSE pinned
          /\ UNCHANGED <<peer, applied>>
Next == Save \/ PeerPush \/ Replace \/ Apply \/ Interrupt \/ Publish \/ Finish \/ (pc \in {"done","held","interrupted"} /\ UNCHANGED vars)
PreserveReplacement == pc = "held" => pinned = "peer"
Recoverable == pc = "interrupted" => pinned = "ours"
RightSelection == applied # "peer"
NoSuccessYet == pc # "done"
=====================================================================
