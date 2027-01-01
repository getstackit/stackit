-------------------------- MODULE WorktreeAbort --------------------------
CONSTANT Fault
\* A publication moved a sibling before a later rebase stopped. Continue
\* may have left the sibling's drafts in place instead of refreshing it.
VARIABLES pc, change, live, tip, files, attached, checkout
vars == <<pc, change, live, tip, files, attached, checkout>>
SiblingInit ==
    /\ pc = "conflict" /\ live = TRUE /\ attached = FALSE
    /\ change = "none" /\ tip = "moved" /\ files = "moved"

Peer(t) ==
    /\ pc = "conflict" /\ change = "none" /\ change' = t
    /\ tip' = IF t = "commit" THEN "new" ELSE tip
    /\ files' = IF t \in {"edit","collision"} THEN "draft" ELSE files
    /\ UNCHANGED <<pc, live, attached, checkout>>

ContinueHeld ==
    /\ pc = "conflict" /\ change = "none" /\ change' = "held"
    /\ files' = "draft" /\ UNCHANGED <<pc, live, tip, attached, checkout>>
Restage ==
    /\ pc = "conflict" /\ change = "held" /\ change' = "restaged"
    /\ files' = "newDraft" /\ UNCHANGED <<pc, live, tip, attached, checkout>>

Allowed == CASE change \in {"none", "held"} -> TRUE
             [] change = "restaged" -> Fault = "ignoreHeldIndex"
             [] change = "commit" -> Fault = "blindTip"
             [] change = "metadata" -> Fault = "blindMetadata"
             [] change = "collision" -> Fault = "trackedOnly"
             [] change = "refLock" -> Fault = "skipPrepare"
             [] OTHER -> Fault = "ignoreEdit"
Inspect ==
    /\ pc = "conflict"
    /\ pc' = IF Allowed THEN "ready" ELSE "refused"
    /\ live' = (Fault # "earlyAbort")
    /\ UNCHANGED <<change, tip, files, attached, checkout>>
Unwind ==
    /\ pc = "ready" /\ pc' = "aborted" /\ live' = FALSE
    /\ UNCHANGED <<change, tip, files, attached, checkout>>
Restore ==
    /\ pc = "aborted" /\ pc' = "done" /\ attached' = TRUE
    /\ tip' = "original"
    /\ files' = IF Fault = "refsOnly" \/ (change = "held" /\ Fault # "overwriteHeld")
                THEN files ELSE "original"
    /\ UNCHANGED <<change, live, checkout>>

\* Separate checkout scenario: the sibling has no intervening change. An
\* autostash is off disk while Git owns the checkout, then replayed by Git.
CheckoutInit ==
    /\ pc = "checkoutConflict" /\ live = TRUE /\ attached = FALSE
    /\ change = "none" /\ tip = "moved" /\ files = "moved"
Init ==
    /\ (SiblingInit \/ CheckoutInit)
    /\ checkout = [source |-> "none", draft |-> "none", pending |-> FALSE,
                   blocked |-> FALSE, retried |-> FALSE]

AutoStash ==
    /\ pc = "checkoutConflict" /\ checkout.source = "none"
    /\ checkout' = [checkout EXCEPT !.source = "auto", !.draft = "autostash"]
    /\ UNCHANGED <<pc, change, live, tip, files, attached>>
ManualUnwind ==
    /\ pc = "checkoutConflict" /\ checkout.source = "none"
    /\ pc' = "manualCheckout" /\ live' = FALSE /\ attached' = TRUE
    /\ UNCHANGED <<change, tip, files, checkout>>
EditCheckout(t) ==
    /\ pc = "manualCheckout" /\ checkout.source = "none"
    /\ checkout' = [checkout EXCEPT !.source = t, !.draft = "worktree"]
    /\ UNCHANGED <<pc, change, live, tip, files, attached>>
DriftGitlink ==
    /\ pc = "checkoutConflict" /\ checkout.source = "none"
    /\ checkout' = [checkout EXCEPT !.source = "gitlink"]
    /\ UNCHANGED <<pc, change, live, tip, files, attached>>
OccupyBranch ==
    /\ pc = "checkoutUnwound" /\ checkout.source = "auto" /\ ~checkout.blocked
    /\ checkout' = [checkout EXCEPT !.blocked = TRUE]
    /\ UNCHANGED <<pc, change, live, tip, files, attached>>

BeginCheckoutAbort ==
    /\ pc = "checkoutConflict"
    /\ pc' = "checkoutReady"
    /\ checkout' = [checkout EXCEPT !.pending = TRUE]
    /\ UNCHANGED <<change, live, tip, files, attached>>
UnwindCheckout ==
    /\ pc = "checkoutReady"
    /\ live' = FALSE /\ pc' = "checkoutUnwound"
    /\ checkout' = [checkout EXCEPT !.draft = IF @ = "autostash" THEN "worktree" ELSE @]
    /\ UNCHANGED <<change, tip, files, attached>>

CheckoutDirty ==
    CASE checkout.source = "auto" -> checkout.draft = "worktree" /\ Fault # "ignoreAutostash"
      [] checkout.source = "stagedGitlink" -> checkout.draft = "worktree" /\ Fault # "ignoreStagedGitlink"
      [] checkout.source = "gitlink" -> Fault = "rejectGitlinkDrift"
      [] OTHER -> checkout.draft = "worktree" /\ Fault # "ignoreManualEdits"
CheckCheckout ==
    /\ pc \in {"checkoutUnwound", "manualCheckout"}
    /\ pc' = IF CheckoutDirty THEN "checkoutRefused" ELSE "checkoutRestoring"
    /\ attached' = (attached \/ (CheckoutDirty /\ pc = "checkoutUnwound"
                                 /\ (~checkout.blocked \/ Fault = "forceReattach")
                                 /\ Fault # "skipReattach"))
    /\ checkout' = [checkout EXCEPT !.pending =
          IF CheckoutDirty THEN @ /\ Fault # "forgetPending" ELSE TRUE]
    /\ UNCHANGED <<change, live, tip, files>>

StashDraft ==
    /\ pc = "checkoutRefused" /\ checkout.draft = "worktree"
    /\ checkout' = [checkout EXCEPT !.draft = "stash"]
    /\ UNCHANGED <<pc, change, live, tip, files, attached>>
\* Instead of stashing, the user may commit the restored edits. Retrying
\* cannot treat a clean index as consent to rewind that new ref or HEAD.
CommitDraft(t) ==
    /\ pc = "checkoutRefused" /\ checkout.source = "auto"
    /\ checkout.draft = "worktree" /\ ~checkout.blocked
    /\ checkout' = [checkout EXCEPT !.draft = t]
    /\ attached' = (t = "branch")
    /\ UNCHANGED <<pc, change, live, tip, files>>
ReleaseBranch ==
    /\ pc = "checkoutRefused" /\ checkout.blocked /\ checkout.draft = "stash"
    /\ checkout' = [checkout EXCEPT !.blocked = FALSE]
    /\ UNCHANGED <<pc, change, live, tip, files, attached>>
RetryCheckout ==
    /\ pc = "checkoutRefused" /\ ~checkout.blocked
    /\ checkout.draft = "stash"
       \/ (checkout.draft = "branch" /\ Fault = "blindRetry")
       \/ (checkout.draft = "detached" /\ Fault = "leaveCommit")
    /\ ~checkout.retried /\ (checkout.source # "auto" \/ checkout.pending)
    /\ pc' = "manualCheckout"
    /\ checkout' = [checkout EXCEPT !.retried = TRUE]
    /\ UNCHANGED <<change, live, tip, files, attached>>
RestoreCheckout ==
    /\ pc = "checkoutRestoring"
    /\ pc' = "checkoutDone" /\ attached' = TRUE
    /\ tip' = "original" /\ files' = "original"
    /\ checkout' = [checkout EXCEPT !.pending = FALSE,
          !.draft = IF @ = "worktree" \/ (checkout.retried /\ checkout.source = "auto"
                                          /\ Fault = "loseRetryDraft") THEN "none" ELSE @]
    /\ UNCHANGED <<change, live>>

Next == (\E t \in {"edit", "collision", "commit", "metadata", "refLock"} : Peer(t))
        \/ ContinueHeld \/ Restage \/ Inspect \/ Unwind \/ Restore
        \/ AutoStash \/ ManualUnwind \/ DriftGitlink \/ OccupyBranch
        \/ (\E t \in {"edit", "stagedGitlink"} : EditCheckout(t))
        \/ BeginCheckoutAbort \/ UnwindCheckout \/ CheckCheckout
        \/ (\E t \in {"branch","detached"} : CommitDraft(t))
        \/ StashDraft \/ ReleaseBranch \/ RetryCheckout \/ RestoreCheckout
        \/ (pc \in {"done", "refused", "checkoutDone", "checkoutRefused"} /\ UNCHANGED vars)

Retryable == pc = "refused" => live
SafeAbort == ~live => change \in {"none", "held"}
Restored == pc = "done" => (attached /\ tip = "original" /\ files = (IF change = "held" THEN "draft" ELSE tip))

CheckoutIntact ==
    /\ ((pc \in {"checkoutRefused", "checkoutDone"} /\ checkout.source \in {"auto", "edit", "stagedGitlink"})
        => checkout.draft \in {"worktree", "stash", "branch", "detached"})
    /\ (pc = "checkoutRefused" => (tip = "moved" /\ files = "moved"))
PointerDriftAllowed == checkout.source = "gitlink" => pc # "checkoutRefused"
KeepRetryCommit == checkout.draft \in {"branch","detached"} => pc = "checkoutRefused"
Reattached ==
    (pc = "checkoutRefused" /\ checkout.source = "auto" /\ checkout.draft = "worktree"
     /\ ~checkout.blocked) => attached
BlockedStaysDetached == pc = "checkoutRefused" /\ checkout.blocked => ~attached
PendingRollback ==
    pc = "checkoutRefused" => checkout.pending = (checkout.source = "auto")
CheckoutRestored ==
    pc = "checkoutDone" => (attached /\ tip = "original" /\ files = "original" /\ ~checkout.pending)
NoSuccessYet == pc # "done"
=========================================================================
