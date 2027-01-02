--------------------------- MODULE AbsorbStash ---------------------------
CONSTANT Fault
VARIABLES pc, peer, ref, shared, base, disk, cursor, patch
vars == <<pc, peer, ref, shared, base, disk, cursor, patch>>
Init == /\ pc = "ready" /\ peer = FALSE /\ ref = "empty" /\ shared = "empty"
        /\ base = "full" /\ disk = "old" /\ cursor = "old" /\ patch = "full"
Save == /\ pc = "ready" /\ pc' = "saved" /\ ref' = "ours"
        /\ shared' = IF Fault = "dropOrdinal" THEN "ours" ELSE shared
        /\ UNCHANGED <<peer,base,disk,cursor,patch>>
Restore == /\ pc = "saved" /\ pc' = "restored" /\ disk' = "all" /\ cursor' = "all"
           /\ UNCHANGED <<peer,ref,shared,base,patch>>

\* The transaction changes both the branch and the private stash base.
\* Disk is the last restored layer. Cursor and patch are process-local.
Publish == /\ pc = "saved" /\ pc' = "published" /\ patch' = "remaining"
           /\ base' = IF Fault = "volatile" THEN "full" ELSE "remaining"
           /\ UNCHANGED <<peer,ref,shared,disk,cursor>>
Refresh == /\ pc = "published" /\ cursor = "old"
           /\ cursor' = "clean" /\ disk' = "clean"
           /\ UNCHANGED <<pc,peer,ref,shared,base,patch>>
Index == /\ pc = "published" /\ cursor = "clean"
         /\ cursor' = "index" /\ disk' = "index"
         /\ UNCHANGED <<pc,peer,ref,shared,base,patch>>
Worktree == /\ pc = "published" /\ cursor = "index"
            /\ cursor' = "tracked" /\ disk' = "tracked"
            /\ UNCHANGED <<pc,peer,ref,shared,base,patch>>
First == /\ pc = "published" /\ cursor = "tracked"
         /\ cursor' = "first" /\ disk' = "first"
         /\ UNCHANGED <<pc,peer,ref,shared,base,patch>>
Second == /\ pc = "published" /\ cursor = "first" /\ pc' = "restored"
          /\ cursor' = "all" /\ disk' = "all"
          /\ UNCHANGED <<peer,ref,shared,base,patch>>

Interrupt == /\ pc \in {"published","restored"} /\ pc' = "stopped"
             /\ cursor' = "unknown" /\ patch' = "unknown"
             /\ UNCHANGED <<peer,ref,shared,base,disk>>
Edit == /\ pc = "stopped" /\ disk = "tracked" /\ disk' = "changed"
        /\ UNCHANGED <<pc,peer,ref,shared,base,cursor,patch>>
Abort == /\ pc = "stopped" /\ patch' = base
         /\ pc' = CASE disk = "changed" /\ Fault # "blind" -> "held"
                    [] Fault = "dirty" /\ disk \in {"index","tracked","first"} -> "held"
                    [] disk = "all" -> "restored"
                    [] OTHER -> "published"
         /\ cursor' = IF Fault = "overwrite" /\ disk = "first" THEN "tracked" ELSE disk
         /\ UNCHANGED <<peer,ref,shared,base,disk>>
MoveAside == /\ pc = "held" /\ disk = "changed" /\ pc' = "stopped" /\ disk' = "tracked"
             /\ UNCHANGED <<peer,ref,shared,base,cursor,patch>>

Push == /\ pc = "restored" /\ ~peer /\ peer' = TRUE /\ shared' = "peer"
        /\ UNCHANGED <<pc,ref,base,disk,cursor,patch>>
Replace == /\ peer /\ pc = "restored" /\ ref = "ours" /\ ref' = "other"
           /\ UNCHANGED <<pc,peer,shared,base,disk,cursor,patch>>
Cleanup == /\ pc = "restored" /\ pc' = IF ref = "ours" THEN "done" ELSE "stale"
           /\ ref' = IF ref = "ours" \/ Fault = "unconditional" THEN "empty" ELSE ref
           /\ shared' = IF Fault = "dropOrdinal" THEN "empty" ELSE shared
           /\ UNCHANGED <<peer,base,disk,cursor,patch>>
Next == Save \/ Restore \/ Publish \/ Refresh \/ Index \/ Worktree \/ First \/ Second
        \/ Interrupt \/ Abort \/ Edit \/ MoveAside \/ Push \/ Replace \/ Cleanup
        \/ (pc \in {"done","stale"} /\ UNCHANGED vars)
KeepShared == peer => shared = "peer"
KeepNewCapture == pc = "stale" => ref = "other"
KeepRecovery == pc # "ready" /\ disk # "all" => ref = "ours"
ExactlyOnce == pc = "published" => cursor = disk /\ (cursor = "clean" => patch = "remaining")
ResumeMatching == pc = "held" => disk = "changed"
PreserveEdits == disk = "changed" => pc \in {"stopped","held"}
NoSuccessYet == pc # "done"
=========================================================================
