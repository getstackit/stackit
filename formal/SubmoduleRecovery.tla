------------------------ MODULE SubmoduleRecovery ------------------------
CONSTANT Fault

\* The same initialized submodule occupies the path in both trees.
\* Recovery changes the superproject gitlink and does not recurse.
Kinds == {"output", "tracked", "drift", "staged"}
VARIABLES pc, mode, edits, retained, retried, pending
vars == <<pc, mode, edits, retained, retried, pending>>

Init ==
    /\ pc = "conflict"
    /\ mode \in {"default", "none", "dirty"}
    /\ edits = {} /\ retained = {}
    /\ retried = FALSE /\ pending = TRUE

Unwind ==
    /\ pc = "conflict"
    /\ pc' = "check"
    /\ UNCHANGED <<mode, edits, retained, retried, pending>>

\* Plain Git or another process writes after the Git rebase abort, before
\* the status read. The four dimensions can coexist in one checkout.
PeerEdits(T) == IF T = "staged" THEN {"staged", "drift"} ELSE {T}
Peer(T) ==
    /\ pc = "check" /\ ~retried
    /\ T \in Kinds \ edits
    /\ edits' = edits \cup PeerEdits(T)
    /\ retained' = retained \cup PeerEdits(T)
    /\ UNCHANGED <<pc, mode, retried, pending>>

Blocking == "staged" \in edits \/ ("tracked" \in edits /\ mode # "dirty")
BlocksRestore ==
    \/ "staged" \in edits /\ Fault # "worktreeOnly"
    \/ "tracked" \in edits /\ mode # "dirty" /\ Fault # "staleTrackedStatus"
    \/ Fault = "rejectOutput" /\ mode = "none" /\ "output" \in edits
    \/ Fault = "rejectDrift" /\ mode # "dirty" /\ "drift" \in edits
    \/ Fault = "ignoreConfig" /\ "tracked" \in edits

Check ==
    /\ pc = "check" /\ pending
    /\ pc' = IF BlocksRestore THEN "refused" ELSE "authorized"
    /\ pending' = ~(BlocksRestore /\ "staged" \in edits /\ Fault = "dropRetry")
    /\ UNCHANGED <<mode, edits, retained, retried>>

\* The user saves nested work or unstages the gitlink before retrying.
\* The output and the checked-out submodule commit stay in place.
Retry ==
    /\ pc = "refused" /\ pending
    /\ pc' = "check" /\ retried' = TRUE
    /\ edits' = edits \ {"staged", "tracked"}
    /\ retained' = retained \ {"staged", "tracked"}
    /\ UNCHANGED <<mode, pending>>

Restore ==
    /\ pc = "authorized"
    /\ pc' = "done" /\ pending' = FALSE
    /\ edits' = edits \ ({"staged"} \cup IF Fault = "resetNested" THEN {"tracked"} ELSE {})
    /\ UNCHANGED <<mode, retained, retried>>

Next == Unwind \/ (\E T \in Kinds : Peer(T)) \/ Check \/ Retry \/ Restore
        \/ (pc = "done" /\ UNCHANGED vars)

SafeToRestore == pc = "authorized" => ~Blocking
AllowedToRestore == pc = "refused" => Blocking
KeepNested == pc = "done" => edits = retained
KeepRetry == pc = "refused" => pending
NoSuccessYet == ~(pc = "done" /\ retried)
==========================================================================
