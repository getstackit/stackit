-------------------------- MODULE UndoTransfer --------------------------
CONSTANT Fault
VARIABLES pc, owner, edge, observed, restored
vars == <<pc, owner, edge, observed, restored>>
Init ==
    /\ pc = "ready" /\ owner \in {"none","local"} /\ edge = "base"
    /\ observed = "" /\ restored = FALSE
Inspect ==
    /\ pc = "ready" /\ observed' = owner /\ pc' = "pending"
    /\ UNCHANGED <<owner, edge, restored>>
Claim ==
    /\ pc = "pending" /\ owner = "none" /\ owner' = "peer"
    /\ UNCHANGED <<pc, edge, observed, restored>>
Replace ==
    /\ pc = "pending" /\ owner = "local" /\ owner' = "peer"
    /\ UNCHANGED <<pc, edge, observed, restored>>
Untrack ==
    /\ pc = "pending" /\ edge = "base" /\ edge' = ""
    /\ UNCHANGED <<pc, owner, observed, restored>>
Publish ==
    /\ pc = "pending" /\ pc' = "done"
    /\ restored' = ((edge = "base" \/ Fault = "ignoreEdge") /\
         (owner = observed \/ (Fault = "ignoreAbsent" /\ observed = "none")
                           \/ (Fault = "ignorePresent" /\ observed = "local")))
    /\ UNCHANGED <<owner, edge, observed>>
Next == Inspect \/ Claim \/ Replace \/ Untrack \/ Publish \/ (pc = "done" /\ UNCHANGED vars)
StillAuthorized == restored => (owner # "peer" /\ edge = "base")
NoSuccessYet == ~restored
=========================================================================
