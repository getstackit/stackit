------------------------- MODULE WorktreeCleanup -------------------------
CONSTANT Fault
\* An automatic cleanup of an empty managed checkout or a linked checkout
\* holding a landed parent. A session is visible from registration onwards.
VARIABLES kind, session, files, pc, exists, parent, retried, current
vars == <<kind, session, files, pc, exists, parent, retried, current>>
Init ==
    /\ kind \in {"managed", "linked"}
    /\ session = "none" /\ files = "clean" /\ pc = "idle"
    /\ exists = TRUE /\ parent = "old" /\ retried = FALSE
    /\ current \in BOOLEAN

ChangeSession(before, after) ==
    /\ pc = "idle" /\ session = before
    /\ session' = after
    /\ UNCHANGED <<kind, files, pc, exists, parent, retried, current>>
Begin == kind = "managed" /\ ChangeSession("none", "starting")
FailedStart == kind = "managed" /\ ChangeSession("starting", "failed")
Start == kind = "managed" /\ ChangeSession("starting", "running")
Crash == kind = "managed" /\ ChangeSession("running", "orphan")
Stop == kind = "managed" /\ ChangeSession("orphan", "interrupted")
Finish == kind = "managed" /\ ChangeSession("running", "exited")
Corrupt == kind = "managed" /\ ChangeSession("exited", "unknown")

Edit(value) ==
    /\ files # value /\ files' = value
    /\ UNCHANGED <<kind, session, pc, exists, parent, retried, current>>
Ignored == pc = "idle" /\ Edit("ignored")
Dirty == pc = "idle" /\ Edit("dirty")
Clear == pc = "idle" /\ Edit("clean")

Eligible ==
    /\ ~current \/ (kind = "linked" /\ Fault = "removeCurrent")
    /\ session \in {"none", "exited", "failed"}
       \/ (session = "starting" /\ Fault = "lateStart")
       \/ (session = "orphan" /\ Fault = "launcher")
       \/ (session = "interrupted" /\ Fault = "forgetCrash")
       \/ (session = "unknown" /\ Fault = "parse")
    /\ files = "clean" \/ (files = "ignored" /\ Fault = "skipIgnored")
       \/ (files = "dirty" /\ Fault = "force")
Inspect ==
    /\ pc = "idle" /\ Eligible /\ pc' = "checked"
    /\ UNCHANGED <<kind, session, files, exists, parent, retried, current>>
Prepare ==
    /\ pc = "checked" /\ kind = "linked" /\ pc' = "prepared"
    /\ UNCHANGED <<kind, session, files, exists, parent, retried, current>>
Remove ==
    /\ IF kind = "linked" THEN pc = "prepared" ELSE pc = "checked"
    /\ exists' = FALSE /\ pc' = IF kind = "linked" THEN "removed" ELSE "done"
    /\ UNCHANGED <<kind, session, files, parent, retried, current>>
Apply ==
    /\ pc = "removed" /\ parent' = "new" /\ pc' = "done"
    /\ UNCHANGED <<kind, session, files, exists, retried, current>>
Reject ==
    /\ pc = "removed" /\ ~retried /\ pc' = "restore"
    /\ UNCHANGED <<kind, session, files, exists, parent, retried, current>>
Restore ==
    /\ pc = "restore" /\ exists' = (Fault # "noRestore")
    /\ retried' = TRUE /\ pc' = "idle"
    /\ UNCHANGED <<kind, session, files, parent, current>>

Next == Begin \/ FailedStart \/ Start \/ Crash \/ Stop \/ Finish \/ Corrupt
        \/ Ignored \/ Dirty \/ Clear \/ Inspect \/ Prepare \/ Remove
        \/ Apply \/ Reject \/ Restore \/ (pc = "done" /\ UNCHANGED vars)
KeepSession == ~exists => session \in {"none", "exited", "failed"}
KeepCurrent == current => exists
KeepFiles == ~exists => files = "clean"
Restored == pc = "idle" => (exists /\ parent = "old")
NoSuccessYet == ~(retried /\ pc = "done" /\ parent = "new" /\ ~exists)
==========================================================================
