--------------------------- MODULE AbsorbStash ---------------------------
CONSTANT Fault
VARIABLES pc, peer, ref, shared
vars == <<pc, peer, ref, shared>>
Init == pc = "ready" /\ peer = FALSE /\ ref = "empty" /\ shared = "empty"
Save == /\ pc = "ready" /\ pc' = "saved" /\ ref' = "ours"
        /\ shared' = IF Fault = "dropOrdinal" THEN "ours" ELSE shared
        /\ UNCHANGED peer
Restore == /\ pc = "saved" /\ pc' = "restored"
           /\ UNCHANGED <<peer, ref, shared>>
Push == /\ pc = "restored" /\ ~peer /\ peer' = TRUE /\ shared' = "peer"
        /\ UNCHANGED <<pc,ref>>
Replace == /\ peer /\ pc = "restored" /\ ref = "ours" /\ ref' = "other"
           /\ UNCHANGED <<pc,peer,shared>>
Cleanup == /\ pc = "restored" /\ pc' = IF ref = "ours" THEN "done" ELSE "stale"
           /\ ref' = IF ref = "ours" \/ Fault = "unconditional" THEN "empty" ELSE ref
           /\ shared' = IF Fault = "dropOrdinal" THEN "empty" ELSE shared
           /\ UNCHANGED peer
Next == Save \/ Restore \/ Push \/ Replace \/ Cleanup
        \/ (pc \in {"done","stale"} /\ UNCHANGED vars)
KeepShared == peer => shared = "peer"
KeepNewCapture == pc = "stale" => ref = "other"
NoSuccessYet == pc # "done"
=========================================================================
