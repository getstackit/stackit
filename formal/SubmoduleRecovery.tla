------------------------ MODULE SubmoduleRecovery ------------------------
CONSTANT Fault

\* The same initialized submodule occupies the path in both trees.
\* Recovery changes the superproject gitlink and does not recurse.
Kinds == {"output", "tracked", "drift", "staged"}
VARIABLES pc, mode, edits, retained, retried, pending
vars == <<pc, mode, edits, retained, retried, pending>>

Init ==
    /\ pc = "conflict"
    /\ mode \in {"default", "none", "dirty", "all", "recurse"}
    /\ edits = IF mode = "recurse" THEN {"tracked", "index"} ELSE {}
    /\ retained = edits
    /\ retried = FALSE /\ pending = TRUE

Unwind ==
    /\ pc = "conflict"
    /\ pc' = "check"
    /\ edits' = IF mode = "recurse" /\ Fault = "unwindNested" THEN {} ELSE edits
    /\ UNCHANGED <<mode, retained, retried, pending>>

\* Plain Git or another process writes after the Git rebase abort, before
\* the status read. The four dimensions can coexist in one checkout.
PeerEdits(T) == IF T = "staged" THEN {"staged", "drift"} ELSE {T}
Peer(T) ==
    /\ pc = "check" /\ ~retried
    /\ T \in Kinds \ edits
    /\ edits' = edits \cup PeerEdits(T)
    /\ retained' = retained \cup PeerEdits(T)
    /\ UNCHANGED <<pc, mode, retried, pending>>

Blocking == "staged" \in edits
BlocksRestore ==
    \/ "staged" \in edits /\ ~(mode = "all" /\ Fault = "hideIndex")
    \/ "tracked" \in edits /\ mode = "default" /\ Fault = "rejectTracked"
    \/ Fault = "rejectOutput" /\ mode = "none" /\ "output" \in edits
    \/ Fault = "rejectDrift" /\ mode # "dirty" /\ "drift" \in edits
    \/ Fault = "ignoreConfig" /\ mode = "dirty" /\ "tracked" \in edits

Check ==
    /\ pc = "check" /\ pending
    /\ pc' = IF BlocksRestore THEN "refused" ELSE "authorized"
    /\ pending' = ~(BlocksRestore /\ "staged" \in edits /\ Fault = "dropRetry")
    /\ UNCHANGED <<mode, edits, retained, retried>>

\* Unstage the superproject gitlink. Leave the nested index alone.
Retry ==
    /\ pc = "refused" /\ pending
    /\ pc' = "check" /\ retried' = TRUE
    /\ edits' = edits \ {"staged"}
    /\ retained' = retained \ {"staged"}
    /\ UNCHANGED <<mode, pending>>

Restore ==
    /\ pc = "authorized"
    /\ pc' = "done" /\ pending' = FALSE
    /\ edits' = IF mode = "recurse" /\ Fault = "resetNested" THEN {} ELSE edits
    /\ UNCHANGED <<mode, retained, retried>>

Next == Unwind \/ (\E T \in Kinds : Peer(T)) \/ Check \/ Retry \/ Restore
        \/ (pc = "done" /\ UNCHANGED vars)

SafeToRestore == pc = "authorized" => ~Blocking
AllowedToRestore == pc = "refused" => Blocking
KeepNested == edits = retained
KeepRetry == pc = "refused" => pending
NoSuccessYet == ~(pc = "done" /\ retried /\ "index" \in edits)
==========================================================================
