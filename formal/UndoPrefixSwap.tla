-------------------------- MODULE UndoPrefixSwap --------------------------
CONSTANT Fault
\* Undo wants to restore a shorter ref name that a newer nested ref excludes.
\* Git cannot lock both names for writing in the same transaction.
VARIABLES pc, nested, archived, prefix, claimed, reused
vars == <<pc, nested, archived, prefix, claimed, reused>>
Init ==
    /\ pc = "ready" /\ nested = TRUE /\ archived = FALSE
    /\ prefix = FALSE /\ claimed = FALSE /\ reused = FALSE

Park ==
    /\ pc = "ready" /\ pc' = "parked" /\ nested' = FALSE
    /\ archived' = (Fault # "dropBackup")
    /\ UNCHANGED <<prefix, claimed, reused>>

Claim ==
    /\ pc = "parked" /\ ~claimed /\ ~reused /\ claimed' = TRUE
    /\ UNCHANGED <<pc, nested, archived, prefix, reused>>

Reuse ==
    /\ pc = "parked" /\ ~claimed /\ ~reused
    /\ reused' = TRUE /\ prefix' = TRUE
    /\ UNCHANGED <<pc, nested, archived, claimed>>

Publish ==
    /\ pc = "parked"
    /\ IF ~reused /\ (~claimed \/ Fault = "ignoreClaim")
       THEN /\ pc' = "done" /\ prefix' = TRUE /\ archived' = FALSE
       ELSE /\ pc' = "refused" /\ UNCHANGED <<prefix, archived>>
    /\ UNCHANGED <<nested, claimed, reused>>

Rollback ==
    /\ pc = "refused" /\ pc' = "failed"
    /\ IF reused \/ Fault = "forgetRollback"
       THEN UNCHANGED <<nested, archived>>
       ELSE /\ nested' = TRUE /\ archived' = FALSE
    /\ UNCHANGED <<prefix, claimed, reused>>

Next == Park \/ Claim \/ Reuse \/ Publish \/ Rollback
        \/ (pc \in {"done","failed"} /\ UNCHANGED vars)
KeepNewer == pc # "done" => (nested \/ archived)
RespectClaim == pc = "done" => ~claimed
RestoreOnFailure == (pc = "failed" /\ ~reused) => nested
NoSuccessYet == pc # "done"
=========================================================================
