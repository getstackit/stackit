------------------------- MODULE WorktreeCleanup -------------------------
CONSTANT Fault
\* Automatic cleanup of a managed checkout or a linked landed parent,
\* and explicit removal during post-create setup.
VARIABLES kind, session, files, pc, exists, parent, retried, current
vars == <<kind, session, files, pc, exists, parent, retried, current>>
Init ==
    /\ kind \in {"managed", "linked", "hook"}
    /\ session = "none" /\ files = "clean"
    /\ pc = IF kind = "hook" THEN "unpublished" ELSE "idle"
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

\* Registration publishes the checkout with its setup record in place.
\* The temporary record identifies the launcher throughout the hook.
RegisterHook ==
    /\ pc = "unpublished"
    /\ session' = "hookSetup" /\ pc' = "idle"
    /\ UNCHANGED <<kind, files, exists, parent, retried, current>>
RunHook == kind = "hook" /\ ChangeSession("hookSetup", "hookRunning")
FinishHook == kind = "hook" /\ ChangeSession("hookRunning", "none")
CancelHook == kind = "hook" /\ ChangeSession("hookRunning", "hookCancelling")
ReturnFromHook ==
    /\ pc = "idle" /\ session = "hookCancelling"
    /\ session' = IF Fault = "retainCancelledHook" THEN session ELSE "none"
    /\ pc' = "cancelled"
    /\ UNCHANGED <<kind, files, exists, parent, retried, current>>
CrashHook == kind = "hook" /\ ChangeSession("hookRunning", "hookOrphan")
StopHook == kind = "hook" /\ ChangeSession("hookOrphan", "hookInterrupted")
HookLive == session \in {"hookSetup", "hookRunning", "hookCancelling"}

Idle == pc \in {"idle", "cancelled"}
ForceRemoveHook ==
    /\ kind = "hook" /\ Idle /\ ~current
    /\ ~HookLive \/ (session = "hookRunning" /\ Fault = "forceLiveHook")
    /\ exists' = FALSE /\ pc' = "explicitlyRemoved"
    /\ UNCHANGED <<kind, session, files, parent, retried, current>>

Edit(value) ==
    /\ files # value /\ files' = value
    /\ UNCHANGED <<kind, session, pc, exists, parent, retried, current>>
Ignored == Idle /\ Edit("ignored")
Dirty == Idle /\ Edit("dirty")
Clear == Idle /\ Edit("clean")

Eligible ==
    /\ ~current \/ (kind = "linked" /\ Fault = "removeCurrent")
    /\ session \in {"none", "exited", "failed"}
       \/ (session = "starting" /\ Fault = "lateStart")
       \/ (session = "orphan" /\ Fault = "launcher")
       \/ (session = "interrupted" /\ Fault = "forgetCrash")
       \/ (session = "unknown" /\ Fault = "parse")
       \/ (session = "hookRunning" /\ Fault = "skipLiveHook")
       \/ (session = "hookOrphan" /\ Fault = "forgetHookCrash")
       \/ (session = "hookInterrupted" /\ Fault = "forgetStoppedHook")
    /\ files = "clean" \/ (files = "ignored" /\ Fault = "skipIgnored")
       \/ (files = "dirty" /\ Fault = "force")
Inspect ==
    /\ Idle /\ Eligible /\ pc' = "checked"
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
        \/ RegisterHook \/ RunHook \/ FinishHook \/ CancelHook \/ ReturnFromHook
        \/ CrashHook \/ StopHook \/ ForceRemoveHook
        \/ Ignored \/ Dirty \/ Clear \/ Inspect \/ Prepare \/ Remove
        \/ Apply \/ Reject \/ Restore \/ (pc \in {"done", "explicitlyRemoved"} /\ UNCHANGED vars)
KeepSession == ~exists /\ kind # "hook" => session \in {"none", "exited", "failed"}
KeepHook == HookLive => exists
KeepInterruptedHook == session \in {"hookOrphan", "hookInterrupted"} /\ ~exists => pc = "explicitlyRemoved"
CancelledHookReleased == pc = "cancelled" => session = "none"
KeepCurrent == current => exists
KeepFiles == ~exists /\ pc # "explicitlyRemoved" => files = "clean"
Restored == Idle => (exists /\ parent = "old")
NoSuccessYet == ~(retried /\ pc = "done" /\ parent = "new" /\ ~exists)
==========================================================================
