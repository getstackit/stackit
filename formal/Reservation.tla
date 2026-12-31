--------------------------- MODULE Reservation ---------------------------
EXTENDS Naturals
CONSTANT Fault
\* The full stack and its prefix share member a. Their utility refs differ.
\* Each plans once. The prefix can publish between the full plan and push.
\* A successful remote push and local cache updates are separate effects.
VARIABLES pc, prefix, owner, heads, closed, local, creates, bound, changed, retried
vars == <<pc, prefix, owner, heads, closed, local, creates, bound, changed, retried>>
Init ==
    /\ pc = "start" /\ prefix = "start" /\ owner = "free" /\ heads = {}
    /\ closed = FALSE /\ local = FALSE /\ creates = 0 /\ bound = FALSE
    /\ changed = FALSE /\ retried = FALSE

\* External.snapshot / editLocks reject another utility's reservation.
Plan ==
    /\ pc = "start" /\ owner = "free" /\ pc' = "push"
    /\ UNCHANGED <<prefix,owner,heads,closed,local,creates,bound,changed,retried>>
PlanPrefix ==
    /\ prefix = "start" /\ owner = "free"
    /\ prefix' = IF closed THEN "released" ELSE "push"
    /\ UNCHANGED <<pc,owner,heads,closed,local,creates,bound,changed,retried>>
PushPrefix ==
    /\ prefix \in {"push","released"} /\ prefix' = "done"
    /\ IF owner = "free" /\ (closed = (prefix = "released"))
       THEN owner' = "prefix" /\ heads' = heads \cup {"prefix"}
       ELSE UNCHANGED <<owner,heads>>
    /\ UNCHANGED <<pc,closed,local,creates,bound,changed,retried>>

\* applyLocks uses --atomic and per-ref leases. A stale member must
\* reject the entire transaction, including the create-only utility head.
Push ==
    /\ pc = "push"
    /\ IF owner = "free" \/ Fault = "noLease"
       THEN /\ heads' = heads \cup {"full"} /\ owner' = "full" /\ pc' = "local"
       ELSE /\ heads' = IF Fault = "split" THEN heads \cup {"full"} ELSE heads
            /\ UNCHANGED owner /\ pc' = "stop"
    /\ UNCHANGED <<prefix,closed,local,creates,bound,changed,retried>>
SyncLocal ==
    /\ pc = "local" /\ local' = TRUE
    /\ pc' = IF creates = 1 /\ Fault # "duplicate" THEN "bind" ELSE "create"
    /\ UNCHANGED <<prefix,owner,heads,closed,creates,bound,changed,retried>>
Create ==
    /\ pc = "create" /\ creates' = creates+1 /\ pc' = "bind"
    /\ UNCHANGED <<prefix,owner,heads,closed,local,bound,changed,retried>>
\* A push or PR creation can succeed with a lost reply. Prepare recovers
\* by utility identity, including when no PR number has been bound yet.
Interrupt ==
    /\ pc \in {"local","create","bind"} /\ ~retried /\ pc' = "interrupted"
    /\ UNCHANGED <<prefix,owner,heads,closed,local,creates,bound,changed,retried>>
Retry ==
    /\ pc \in {"interrupted","aborted"} /\ ~retried /\ retried' = TRUE
    /\ pc' = IF closed /\ Fault # "reopen" THEN "stop" ELSE "local"
    /\ UNCHANGED <<prefix,owner,heads,closed,local,creates,bound,changed>>
\* Branch-only abort assumes withdrawal and no consolidation PR. The
\* utility remains as a tombstone even after its members are released.
Abort ==
    /\ pc = "interrupted" /\ creates = 0 /\ pc' = "aborted"
    /\ closed' = TRUE /\ owner' = "free" /\ local' = FALSE
    /\ UNCHANGED <<prefix,heads,creates,bound,changed,retried>>
Bind ==
    /\ pc = "bind" /\ bound' = TRUE /\ pc' = "verify"
    /\ UNCHANGED <<prefix,owner,heads,closed,local,creates,changed,retried>>
\* A member changes on GitHub after creation but before verifyMembers.
Change ==
    /\ pc = "bind" /\ ~changed /\ changed' = TRUE
    /\ UNCHANGED <<pc,prefix,owner,heads,closed,local,creates,bound,retried>>
Verify ==
    /\ pc = "verify"
    /\ pc' = IF changed /\ Fault # "stale" THEN "stop" ELSE "prepared"
    /\ UNCHANGED <<prefix,owner,heads,closed,local,creates,bound,changed,retried>>

Next == Plan \/ PlanPrefix \/ PushPrefix \/ Push \/ SyncLocal \/ Create
        \/ Interrupt \/ Retry \/ Abort \/ Bind \/ Change \/ Verify \/ UNCHANGED vars
Exclusive == "prefix" \in heads => owner = "prefix"
Complete == ("full" \in heads /\ ~closed) => owner = "full"
OnePR == creates <= 1
Retired == closed => creates = 0
Prepared == pc = "prepared" => (owner = "full" /\ local /\ bound /\ creates = 1 /\ ~changed)
NoSuccessYet == ~(pc = "prepared" /\ retried /\ prefix = "done")
=========================================================================
