------------------------ MODULE SubmoduleRecovery ------------------------
CONSTANT Fault

\* The same initialized submodule occupies the path in both trees.
\* Snapshot restore changes the superproject gitlink without recursing.
Kinds == {"output", "tracked", "drift", "staged", "ignoredCollision", "missingCommit"}
ConflictFaults == {"hideIndex", "rejectTracked", "rejectOutput", "rejectDrift", "ignoreConfig",
                   "dropRetry", "unwindNested", "resetNested"}
VARIABLES pc, mode, edits, retained, retried, pending, command, changed, observed, leaf, alignment
vars == <<pc, mode, edits, retained, retried, pending, command, changed, observed, leaf, alignment>>

Init ==
    /\ pc \in {"conflict", "check"}
    /\ command \in {"abort", "undo"}
    /\ pc = "check" => command = "undo"
    \* Replay mutations of the shared guard through the interrupted operation.
    /\ Fault \in ConflictFaults => pc = "conflict"
    /\ mode \in {"default", "none", "dirty", "all", "recurse"}
    \* A clean conflict models git submodule update during resolution.
    /\ edits \in (IF pc = "conflict" /\ mode = "recurse" THEN {{"tracked", "index"}, {}} ELSE {{}})
    /\ retained = edits
    /\ changed \in BOOLEAN
    \* The snapshot restores A. With a changed gitlink, Git's index and
    \* a clean checkout start at B. A second level can also have moved.
    /\ observed = IF changed THEN "B" ELSE "A"
    /\ leaf \in (IF changed /\ mode = "recurse" THEN {"none", "B"} ELSE {"none"})
    /\ alignment = "unchanged"
    /\ retried = FALSE /\ pending = TRUE

Unwind ==
    /\ pc = "conflict"
    /\ pc' = "check"
    /\ edits' = IF mode = "recurse" /\ Fault = "unwindNested" THEN {} ELSE edits
    \* A late read sees the already-restored index after Git aborts.
    /\ observed' = IF Fault = "lateCapture" THEN "A" ELSE observed
    /\ UNCHANGED <<mode, retained, retried, pending, command, changed, leaf, alignment>>

\* Plain Git or another process writes after the Git rebase abort, before
\* the status read. With no conflict, this models edits after a command
\* such as restack succeeds and before undo starts.
PeerEdits(T) == IF T = "staged" THEN {"staged", "drift"} ELSE {T}
Peer(T) ==
    /\ pc = "check" /\ ~retried
    /\ T \in Kinds \ edits
    /\ edits' = edits \cup PeerEdits(T)
    /\ retained' = retained \cup PeerEdits(T)
    /\ UNCHANGED <<pc, mode, retried, pending, command, changed, observed, leaf, alignment>>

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
    /\ UNCHANGED <<mode, edits, retained, retried, command, changed, observed, leaf, alignment>>

\* Unstage the superproject gitlink. Leave the nested index alone.
Retry ==
    /\ pc = "refused" /\ pending
    /\ pc' = "check" /\ retried' = TRUE
    /\ edits' = edits \ {"staged"}
    /\ retained' = retained \ {"staged"}
    /\ UNCHANGED <<mode, pending, command, changed, observed, leaf, alignment>>

Restore ==
    /\ pc = "authorized"
    /\ pc' = "restored" /\ pending' = FALSE
    /\ edits' = IF mode = "recurse" /\ Fault = "resetNested" THEN {} ELSE edits
    /\ UNCHANGED <<mode, retained, retried, command, changed, observed, leaf, alignment>>

WantsAlignment == changed /\ mode = "recurse"
AttemptsAlignment ==
    \/ observed # "A" /\ mode = "recurse" /\ ~(Fault = "skipAbort" /\ command = "abort")
    \/ Fault = "ignoreRecurse" /\ command = "undo" /\ changed

\* By default HEAD is at the old gitlink. Drift means a different HEAD.
\* An ignored collision is invisible to status but blocks a safe checkout.
\* A missing commit also prevents checkout, even with a clean worktree.
CanAlign == edits = {}
TryAlignment ==
    \/ CanAlign
    \/ Fault = "moveDiverged" /\ edits = {"drift"}
    \/ Fault = "moveDirty" /\ edits = {"tracked"}
    \/ Fault = "moveUntracked" /\ edits = {"output"}
    \/ Fault = "overwriteIgnored" /\ edits = {"ignoredCollision"}
    \/ Fault = "ignoreMissingCommit" /\ edits = {"missingCommit"}

Align ==
    /\ pc = "restored"
    /\ pc' = "done"
    /\ alignment' =
        IF AttemptsAlignment
        THEN CASE TryAlignment /\ Fault # "skipAlignment" -> "aligned"
               [] ~TryAlignment /\ ~(Fault = "skipWarning" /\ edits = {"drift"}) -> "warning"
               [] OTHER -> "unchanged"
        ELSE "unchanged"
    /\ leaf' = IF alignment' = "aligned" /\ leaf = "B" /\ Fault # "skipLeaf" THEN "A" ELSE leaf
    /\ UNCHANGED <<mode, edits, retained, retried, pending, command, changed, observed>>

Next == Unwind \/ (\E T \in Kinds : Peer(T)) \/ Check \/ Retry \/ Restore \/ Align
        \/ (pc = "done" /\ UNCHANGED vars)

SafeToRestore == pc = "authorized" => ~Blocking
AllowedToRestore == pc = "refused" => Blocking
KeepNested == edits = retained
KeepRetry == pc = "refused" => pending
SafeAlignment == alignment = "aligned" => WantsAlignment /\ CanAlign
AlignClean == pc = "done" /\ WantsAlignment /\ CanAlign => alignment = "aligned"
AlignLeaf == alignment = "aligned" => leaf # "B"
WarnSkipped == pc = "done" /\ WantsAlignment /\ ~CanAlign => alignment = "warning"
NoSuccessYet == alignment # "aligned"
NoRetryYet == ~(pc = "done" /\ retried /\ "index" \in edits)
==========================================================================
