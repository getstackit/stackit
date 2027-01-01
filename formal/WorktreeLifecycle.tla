------------------------ MODULE WorktreeLifecycle ------------------------
CONSTANT Fault
\* A child follows its stack root through attach, legacy conversion or
\* detach. Pause at the registration write. One failure permits one retry.
VARIABLES op, pc, rooted, path, registration, failed, linked
vars == <<op, pc, rooted, path, registration, failed, linked>>
InitialReg == CASE op = "repair" -> "legacy" [] op = "detach" -> "new" [] OTHER -> "none"
Init ==
    /\ op \in {"attach", "repair", "detach"} /\ pc = "ready"
    /\ rooted = (op = "detach") /\ path = (op # "attach")
    /\ registration = InitialReg /\ failed = FALSE /\ linked = (op = "detach")

Reparent ==
    /\ pc = "ready" /\ op # "detach"
    /\ rooted' = TRUE /\ pc' = "preparing"
    /\ UNCHANGED <<op, path, registration, failed, linked>>
Checkout ==
    /\ pc = "preparing" /\ op = "attach"
    /\ path' = TRUE /\ pc' = "publish"
    /\ UNCHANGED <<op, rooted, registration, failed, linked>>
DropLegacy ==
    /\ pc = "preparing" /\ op = "repair"
    /\ registration' = "none" /\ pc' = "publish"
    /\ UNCHANGED <<op, rooted, path, failed, linked>>
RemoveCheckout ==
    /\ pc = "ready" /\ op = "detach"
    /\ path' = FALSE /\ pc' = "removed"
    /\ UNCHANGED <<op, rooted, registration, failed, linked>>
Unparent ==
    /\ pc = "removed" /\ rooted' = FALSE /\ pc' = "publish" /\ linked' = FALSE
    /\ UNCHANGED <<op, path, registration, failed>>

Publish ==
    /\ pc = "publish" /\ pc' = "done"
    /\ registration' = IF op = "detach" THEN "none" ELSE "new"
    /\ UNCHANGED <<op, rooted, path, failed, linked>>
Fail ==
    /\ pc = "publish" /\ ~failed /\ failed' = TRUE /\ pc' = "undo"
    /\ UNCHANGED <<op, rooted, path, registration, linked>>
Rollback ==
    /\ pc = "undo" /\ pc' = "ready"
    /\ path' = IF op = "attach" /\ Fault = "leakCheckout" THEN path ELSE op # "attach"
    /\ rooted' = (op = "detach" /\ Fault # "lostChild")
    /\ registration' = IF Fault = "lostLegacy" THEN registration ELSE InitialReg
    /\ linked' = (op = "detach" /\ Fault # "lostBase")
    /\ UNCHANGED <<op, failed>>

Next == Reparent \/ Checkout \/ DropLegacy \/ RemoveCheckout \/ Unparent
        \/ Publish \/ Fail \/ Rollback \/ (pc = "done" /\ UNCHANGED vars)

\* The guard resolves the child's current root, then looks it up in the
\* registry. A stale caller can have the right anchor but the wrong path.
Matched == IF rooted THEN registration = "new" ELSE registration = "legacy"
MainAllowed == ~Matched /\ (~rooted \/ Fault = "missingOwner")
Quarantine == (pc = "publish" /\ rooted) => ~MainAllowed
ManagedAllowed(caller) == rooted /\ Matched /\ (caller = "current" \/ Fault = "anchorOnly")
RightPath == pc = "done" => ~ManagedAllowed("old")
Recovered == pc = "ready" => (rooted = (op = "detach") /\ path = (op # "attach")
                              /\ registration = InitialReg /\ linked = (op = "detach"))
Transferred == pc = "done" => (rooted = path /\ ManagedAllowed("current") = path /\ MainAllowed = ~path)
NoSuccessYet == ~(pc = "done" /\ failed)
==========================================================================
