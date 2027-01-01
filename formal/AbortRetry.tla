--------------------------- MODULE AbortRetry ---------------------------
CONSTANT Fault
\* Earlier branch a moved before child conflicted. Rollback may reverse a,
\* but child wasn't in the original ref transaction. Its tip must still
\* match the snapshot, even if the user has since switched back to main.
VARIABLES pc, pending, a, child, head, draft, saved, refused
vars == <<pc, pending, a, child, head, draft, saved, refused>>

Init ==
    /\ pc = "conflict" /\ pending = FALSE /\ refused = FALSE
    /\ a = "moved" /\ child = "original" /\ head = "rebase"
    /\ draft = "auto" /\ saved = "none"

Unwind ==
    /\ pc = "conflict" /\ pc' = "unwound" /\ pending' = TRUE
    /\ head' = "detached" /\ draft' = "work"
    /\ UNCHANGED <<a, child, saved, refused>>

\* Git has already applied the autostash. A lost reply leaves no recorded
\* HEAD. Only the pre-rebase tip is a known safe detached checkout.
Interrupt ==
    /\ pc = "unwound" /\ pc' = "retry"
    /\ UNCHANGED <<pending, a, child, head, draft, saved, refused>>
Reattach ==
    /\ pc = "unwound" /\ pc' = "retry" /\ head' = "main"
    /\ UNCHANGED <<pending, a, child, draft, saved, refused>>

Stash ==
    /\ pc = "retry" /\ draft \in {"work", "popped"} /\ draft' = "stash"
    /\ UNCHANGED <<pc, pending, a, child, head, saved, refused>>
Pop ==
    /\ pc = "retry" /\ head = "main" /\ draft = "stash" /\ draft' = "popped"
    /\ UNCHANGED <<pc, pending, a, child, head, saved, refused>>
CommitDetached ==
    /\ pc = "retry" /\ head = "detached" /\ draft = "work"
    /\ draft' = "commit" /\ head' = "new" /\ saved' = "detached"
    /\ UNCHANGED <<pc, pending, a, child, refused>>
EditRef(t) ==
    /\ pc = "retry" /\ head = "main" /\ draft = "stash"
    /\ child = "original" /\ saved = "none" /\ child' = t /\ saved' = t
    /\ UNCHANGED <<pc, pending, a, head, draft, refused>>
\* Checkout child, commit, then switch back. This single step contains no
\* Stackit invocation. Retry cannot rely on the current branch alone.
CommitElsewhere ==
    /\ pc = "retry" /\ head = "main" /\ draft = "stash"
    /\ child = "original" /\ saved = "none" /\ child' = "new" /\ saved' = "new"
    /\ UNCHANGED <<pc, pending, a, head, draft, refused>>

\* The user tags any new commit, returns to main and repairs child.
Repair ==
    /\ pc = "retry" /\ (head = "new" \/ child # "original")
    /\ head' = "main" /\ child' = "original"
    /\ saved' = IF head = "new" \/ child = "new" THEN "tag" ELSE "none"
    /\ UNCHANGED <<pc, pending, a, draft, refused>>

Dirty == draft \in {"work", "popped"}
Ready == pc = "retry" /\ head # "new" /\ child = "original" /\ ~Dirty
Allowed ==
    /\ head # "new" \/ Fault = "trustDetached"
    /\ child = "original" \/ (child = "new" /\ Fault = "currentOnly")
       \/ (child = "reset" /\ Fault = "replan") \/ (child = "deleted" /\ Fault = "skipMissing")
    /\ ~Dirty \/ (head = "detached" /\ Fault = "skipAfterCrash")
       \/ (draft = "popped" /\ Fault = "skipAfterPop")
Retry ==
    /\ pc = "retry"
    /\ IF Allowed
       THEN /\ pc' = "done" /\ pending' = FALSE /\ a' = "original"
            /\ head' = "main" /\ child' = "original"
            /\ draft' = IF Dirty THEN "lost" ELSE draft
            /\ UNCHANGED <<saved, refused>>
       ELSE /\ refused' = TRUE /\ pending' = (Fault # "clearEarly" \/ head # "detached")
            /\ UNCHANGED <<pc, a, child, head, draft, saved>>

Next == Unwind \/ Interrupt \/ Reattach \/ Stash \/ Pop \/ CommitDetached
        \/ (\E t \in {"reset", "deleted"} : EditRef(t))
        \/ CommitElsewhere \/ Repair \/ Retry \/ (pc = "done" /\ UNCHANGED vars)

KeepDraft == draft # "lost"
KeepDetached == saved = "detached" => head = "new"
KeepChild == saved \in {"new", "reset", "deleted"} => child = saved
Retryable == pc = "retry" => pending /\ a = "moved"
Restored == pc = "done" => ~pending /\ a = "original" /\ head = "main" /\ child = "original"
NoSuccessYet == ~(pc = "done" /\ refused /\ saved = "tag" /\ draft = "stash")
=========================================================================
