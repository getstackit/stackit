----------------------------- MODULE Restack -----------------------------
EXTENDS Naturals
CONSTANT Fault
\* Prepared chain main -> a -> b -> c. Only b has a linked checkout.
\* Commits and metadata versions are opaque. Each conflicting writer acts
\* at most once. Git publishes a branch and its metadata in one transaction.
VARIABLES pc, tipC, metaA, committed, edited, expectedC, moved,
          draft, saved, conflict, dirty, canceled, refreshed
vars == <<pc, tipC, metaA, committed, edited, expectedC, moved,
          draft, saved, conflict, dirty, canceled, refreshed>>
Init ==
    /\ pc = "prepared" /\ moved = {} /\ expectedC = "old"
    /\ tipC = "old" /\ metaA = "old" /\ committed = FALSE /\ edited = FALSE
    /\ draft = FALSE /\ saved = FALSE /\ conflict \in BOOLEAN /\ dirty = FALSE
    /\ canceled = FALSE /\ refreshed = FALSE

CommitC ==
    /\ ~committed /\ committed' = TRUE /\ tipC' = "other"
    /\ UNCHANGED <<pc,metaA,edited,expectedC,moved,draft,saved,conflict,dirty,canceled,refreshed>>
EditMetadataA ==
    /\ ~edited /\ edited' = TRUE /\ metaA' = "other"
    /\ UNCHANGED <<pc,tipC,committed,expectedC,moved,draft,saved,conflict,dirty,canceled,refreshed>>
SaveB ==
    /\ ~saved /\ saved' = TRUE /\ draft' = TRUE
    /\ UNCHANGED <<pc,tipC,metaA,committed,edited,expectedC,moved,conflict,dirty,canceled,refreshed>>

\* engine_sync.go checks the entire selection before the first write.
\* The lateTip fault accepts the apply-time tip for an older replay.
Preflight ==
    /\ pc = "prepared"
    /\ pc' = IF tipC = "old" \/ Fault = "lateTip" THEN "inspect" ELSE "stop"
    /\ expectedC' = IF Fault = "lateTip" THEN tipC ELSE "old"
    /\ UNCHANGED <<tipC,metaA,committed,edited,moved,draft,saved,conflict,dirty,canceled,refreshed>>
Inspect ==
    /\ pc = "inspect" /\ pc' = "a" /\ dirty' = draft
    /\ UNCHANGED <<tipC,metaA,committed,edited,expectedC,moved,draft,saved,conflict,canceled,refreshed>>
PublishA ==
    /\ pc = "a"
    /\ IF metaA = "old" \/ Fault = "noLease"
       THEN /\ metaA' = "replay" /\ moved' = {"a"}
            /\ pc' = IF dirty THEN "held" ELSE "recheck"
       ELSE /\ pc' = "stop" /\ UNCHANGED <<metaA,moved>>
    /\ UNCHANGED <<tipC,committed,edited,expectedC,draft,saved,conflict,dirty,canceled,refreshed>>

\* RestackCheckouts.Commit rechecks the linked checkout immediately before
\* publication. A hold also excludes c, whose replay assumes b moved.
Recheck ==
    /\ pc = "recheck" /\ dirty' = draft
    /\ pc' = IF draft /\ Fault # "noRecheck" THEN "held" ELSE "b"
    /\ UNCHANGED <<tipC,metaA,committed,edited,expectedC,moved,draft,saved,conflict,canceled,refreshed>>
PublishB ==
    /\ pc = "b" /\ moved' = moved \cup {"b"} /\ pc' = "checkout"
    /\ UNCHANGED <<tipC,metaA,committed,edited,expectedC,draft,saved,conflict,dirty,canceled,refreshed>>
Cancel ==
    /\ pc = "checkout" /\ ~canceled /\ canceled' = TRUE
    /\ UNCHANGED <<pc,tipC,metaA,committed,edited,expectedC,moved,draft,saved,conflict,dirty,refreshed>>

\* RefreshRestackCheckout uses Git's two-tree checkout. A conflicting
\* save leaves the refs published, the file intact and c untouched.
Checkout ==
    /\ pc = "checkout"
    /\ draft' = IF Fault = "hardReset" THEN FALSE ELSE draft
    /\ refreshed' = (~(draft /\ conflict) \/ Fault = "hardReset")
    /\ pc' = IF ~refreshed' THEN "error" ELSE IF canceled THEN "stop" ELSE "c"
    /\ UNCHANGED <<tipC,metaA,committed,edited,expectedC,moved,saved,conflict,dirty,canceled>>
PublishC ==
    /\ pc = "c"
    /\ IF tipC = expectedC
       THEN /\ pc' = "done" /\ tipC' = "replay" /\ moved' = moved \cup {"c"}
       ELSE /\ pc' = "stop" /\ UNCHANGED <<tipC,moved>>
    /\ UNCHANGED <<metaA,committed,edited,expectedC,draft,saved,conflict,dirty,canceled,refreshed>>

Next == Preflight \/ Inspect \/ PublishA \/ Recheck \/ PublishB \/ Checkout
        \/ PublishC \/ Cancel \/ CommitC \/ EditMetadataA \/ SaveB
        \/ (pc \in {"stop","done","held","error"} /\ UNCHANGED vars)
KeepCommit == committed => tipC = "other"
KeepMetadata == edited => metaA = "other"
KeepSave == saved => draft
HoldDirty == dirty => "b" \notin moved
ParentFirst == "c" \in moved => ({"a","b"} \subseteq moved /\ refreshed /\ ~canceled)
FinishCheckout == "b" \in moved => (pc \in {"checkout","error"} \/ refreshed)
NoSuccessYet == pc # "done"
=============================================================================
