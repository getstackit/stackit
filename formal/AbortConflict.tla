------------------------- MODULE AbortConflict -------------------------
CONSTANT Fault
\* A command changed the parent and Git replayed one child commit before
\* stopping at a conflict. Stackit records both tips before returning.
VARIABLES pc, tip, lease, head, saved, pending, snapshot, legacy, proof
vars == <<pc, tip, lease, head, saved, pending, snapshot, legacy, proof>>

Init ==
    /\ snapshot \in BOOLEAN /\ legacy \in BOOLEAN
    /\ pc = "live" /\ tip = "amended" /\ proof = "checkpoint"
    /\ lease \in (IF legacy /\ snapshot THEN {"amended", "unrecorded"} ELSE {"amended"})
    /\ head = "replayed" /\ saved = "none" /\ pending = FALSE

ManualUnwind ==
    /\ pc = "live" /\ head = "replayed" /\ pc' = "manual"
    /\ head' = "child" /\ UNCHANGED <<tip, lease, saved, pending, snapshot, legacy, proof>>

CommitBranch ==
    /\ snapshot /\ pc \in {"live", "manual"} /\ saved = "none"
    /\ tip' = "new" /\ saved' = pc
    /\ UNCHANGED <<pc, lease, head, pending, snapshot, legacy, proof>>

CommitDetached ==
    /\ (pc = "live" \/ (pc = "manual" /\ snapshot)) /\ saved = "none"
    /\ head' = "new" /\ saved' = "detached" /\ proof' = "ordinary"
    /\ UNCHANGED <<pc, tip, lease, pending, snapshot, legacy>>

Continue ==
    /\ pc = "live" /\ head = "replayed" /\ saved = "live"
    /\ pc' = "nextConflict" /\ head' = "nextReplay"
    /\ lease' = IF Fault = "recapture" THEN tip ELSE lease
    /\ UNCHANGED <<tip, saved, pending, snapshot, legacy, proof>>

\* A Stackit continue may replay another commit or retry a still-unresolved
\* conflict after a Git continue. Keep the first checkpoint for this rebase.
StopAgain ==
    /\ pc \in {"live", "gitLive"} /\ ~legacy
    /\ saved \in {"none", "detached"}
    /\ pc' = "nextConflict"
    /\ head' = IF saved = "detached" THEN "mixed" ELSE "gitReplay"
    /\ proof' = IF (pc = "live" /\ Fault = "trustContinue")
                    \/ (pc = "gitLive" /\ Fault = "trustRetry")
                THEN "recaptured" ELSE IF saved = "detached" THEN proof ELSE "replay"
    /\ UNCHANGED <<tip, lease, saved, pending, snapshot, legacy>>

\* A completed branch now holds the prior detached history. Another branch
\* conflicts. We can roll back the completed branch only for a pure replay.
Publish ==
    /\ pc \in {"live", "gitLive"} /\ snapshot /\ ~legacy
    /\ saved \in {"none", "detached"}
    /\ pc' = "nextConflict" /\ head' = "nextReplay"
    /\ tip' = IF saved = "detached" THEN "new" ELSE "rebased"
    /\ saved' = IF saved = "detached" THEN "published" ELSE "none"
    /\ lease' = IF (proof \in {"checkpoint", "replay"} /\ Fault # "rejectPublication")
                    \/ Fault = "trustPublication"
                THEN tip' ELSE lease
    /\ UNCHANGED <<pending, snapshot, legacy, proof>>

\* Manual Git continue/skip can replay commits and stop again or finish.
\* A pick on top of an ordinary commit does not authorize the latter.
GitAdvance(t) ==
    /\ pc \in {"live", "gitLive"}
    /\ pc' = t
    /\ head' = IF saved = "detached" THEN "mixed" ELSE "gitReplay"
    /\ proof' = IF saved = "detached" THEN proof
                ELSE IF legacy /\ t = "gitFinished" THEN "legacyFinished"
                ELSE "replay"
    /\ UNCHANGED <<tip, lease, saved, pending, snapshot, legacy>>

GitContinue == GitAdvance("gitLive")
GitFinish == snapshot /\ GitAdvance("gitFinished")

DropReflogEntry ==
    /\ pc = "gitLive" /\ head = "mixed" /\ proof = "ordinary"
    /\ proof' = "gap" /\ UNCHANGED <<pc, tip, lease, head, saved, pending, snapshot, legacy>>

Abort ==
    /\ pc \in {"live", "manual", "nextConflict", "gitLive", "gitFinished"}
    /\ LET expectedHead == CASE pc = "live" -> "replayed"
                             [] pc = "manual" -> "child"
                             [] OTHER -> "nextReplay"
           replayOK == \/ (pc = "nextConflict" /\ proof = "recaptured")
                       \/ (pc = "nextConflict" /\ proof = "replay" /\ Fault # "rejectContinue")
                       \/ (pc = "gitLive" /\ proof = "replay" /\ Fault # "rejectLiveReplay"
                           /\ (~legacy \/ Fault # "rejectLegacyReplay"))
                       \/ (pc = "gitFinished" /\ proof = "replay" /\ Fault # "rejectFinishedReplay")
                       \/ (pc = "gitFinished" /\ proof = "legacyFinished" /\ Fault = "trustFinishedLegacy")
                       \/ (pc = "gitLive" /\ head = "mixed" /\ proof = "ordinary" /\ Fault = "trustLastPick")
                       \/ (pc = "gitLive" /\ proof = "gap" /\ Fault = "ignoreReflogGap")
           headOK == head = expectedHead
                     \/ replayOK
                     \/ (pc = "live" /\ snapshot /\ Fault = "skipLiveHead")
                     \/ (pc = "live" /\ ~snapshot /\ Fault = "skipWithoutSnapshot")
                     \/ (pc = "manual" /\ Fault = "skipManualHead")
           tipOK == tip = lease
                    \/ (pc = "live" /\ lease # "unrecorded" /\ Fault = "adoptLiveTip")
                    \/ (pc = "manual" /\ lease # "unrecorded" /\ Fault = "adoptManualTip")
                    \/ (pc = "gitLive" /\ lease = "unrecorded" /\ Fault = "trustLegacyBranch")
       IN IF headOK /\ tipOK
          THEN /\ pc' = "done" /\ tip' = IF snapshot THEN "original" ELSE tip
               /\ head' = IF snapshot THEN "parent" ELSE "child"
               /\ pending' = TRUE
          ELSE /\ pc' = "refused" /\ UNCHANGED <<tip, head, pending>>
    /\ UNCHANGED <<lease, saved, snapshot, legacy, proof>>

Next == ManualUnwind \/ CommitBranch \/ CommitDetached \/ Continue
        \/ StopAgain \/ Publish \/ GitContinue \/ GitFinish \/ DropReflogEntry \/ Abort
        \/ (pc \in {"refused", "done"} /\ UNCHANGED vars)

KeepBranch == saved \in {"live", "manual", "published"} => tip = "new" /\ ~pending
KeepDetached == saved = "detached" => head \in {"new", "mixed"} /\ ~pending
AllowRestore == (saved = "none" /\ lease # "unrecorded" /\ proof # "legacyFinished") => pc # "refused"
NeedBranchLease == lease = "unrecorded" => ~pending
NeedFinishedCheckpoint == proof = "legacyFinished" => ~pending
NoSuccessYet == pc # "done"
=========================================================================
