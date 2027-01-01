--------------------------- MODULE AnchorReplay ---------------------------
CONSTANT Fault
\* Commit identities represent changes above the merge base with trunk.
\* A rewritten landing leaves "source" in the old child history. "local"
\* is an ordinary Git commit, including one made before upgrade.
VARIABLES pc, anchor, child, recorded, parentProof, sourceProof, local
vars == <<pc, anchor, child, recorded, parentProof, sourceProof, local>>
Init ==
    /\ pc = "start" /\ anchor = {} /\ child = {} /\ recorded = {}
    /\ parentProof = {} /\ sourceProof = {} /\ local = FALSE

\* Cleanup removes a merged parent. Its child can be replayed in a later
\* command, using only the evidence that survived in the child's metadata.
Reparent ==
    /\ pc = "start" /\ pc' = "moved"
    /\ recorded' = {"source"} /\ child' = recorded' \cup {"own"}
    /\ parentProof' = IF Fault = "forgetParent" THEN {} ELSE recorded'
    /\ UNCHANGED <<anchor, sourceProof, local>>

\* A dependent marker switches to trunk before its child is selected.
LandSource ==
    /\ pc = "start" /\ pc' = "moved"
    /\ recorded' = {"source"} /\ child' = recorded' \cup {"own"}
    /\ sourceProof' = IF Fault = "forgetSource" THEN {} ELSE recorded'
    /\ UNCHANGED <<anchor, parentProof, local>>

\* Once the dependent child has settled, a new child on the same marker
\* must not inherit the old child's right to skip a commit.
Commit ==
    /\ pc = "start" \/ (pc = "done" /\ sourceProof # {} /\ ~local)
    /\ pc' = "committed" /\ local' = TRUE /\ anchor' = {"local"}
    /\ child' = {} /\ recorded' = {}
    /\ UNCHANGED <<parentProof, sourceProof>>
\* A --from marker starts with the upstream's change. The local commit
\* extends that history before the child records its fork.
CommitOnSource ==
    /\ pc = "start" /\ pc' = "committed" /\ local' = TRUE
    /\ sourceProof' = {"source"} /\ anchor' = sourceProof' \cup {"local"}
    /\ UNCHANGED <<child, recorded, parentProof>>
Create ==
    /\ pc = "committed" /\ pc' = "created"
    /\ recorded' = anchor /\ child' = anchor \cup {"own"}
    /\ UNCHANGED <<anchor, parentProof, sourceProof, local>>

(* Detach makes the effective base the direct parent. Later ordinary
   restack only has the child's stored replay boundary. *)
Detach ==
    /\ pc = "created" /\ pc' = "detached"
    /\ recorded' = IF (Fault = "detachTrunkFork" /\ sourceProof = {})
                      \/ (Fault = "detachSourceFork" /\ sourceProof # {})
                   THEN recorded
                   ELSE recorded \cap sourceProof
    /\ anchor' = {}
    /\ UNCHANGED <<child, parentProof, sourceProof, local>>
ReplayDetached ==
    /\ pc = "detached" /\ pc' = "detachedDone"
    /\ child' = child \ recorded
    /\ recorded' = {}
    /\ UNCHANGED <<anchor, parentProof, sourceProof, local>>

Plan ==
    /\ pc \in {"committed", "created"}
    /\ pc' = IF anchor \subseteq child \/ Fault = "moveAlone" THEN "planned" ELSE "held"
    /\ UNCHANGED <<anchor, child, recorded, parentProof, sourceProof, local>>
ReplaceChild ==
    /\ pc = "planned" /\ child # {} /\ child' = {}
    /\ UNCHANGED <<pc, anchor, recorded, parentProof, sourceProof, local>>
Move ==
    /\ pc = "planned"
    \* If we planned against a child, Git verifies its tip in the same
    \* transaction as the marker move. The only competing tip here is {}.
    /\ pc' = IF recorded # {} /\ child = {} /\ Fault # "staleChild"
             THEN "held" ELSE "moved"
    /\ anchor' = IF pc' = "held" THEN anchor ELSE {}
    /\ UNCHANGED <<child, recorded, parentProof, sourceProof, local>>

\* The recorded fork can be above the merge base in both cases. Only a
\* matching proof permits excluding those changes from the replay range.
Replay ==
    /\ pc = "moved" /\ pc' = "done"
    /\ LET mixed == {"local","source"} \subseteq recorded
           skip == CASE Fault = "trustFork" -> recorded
                     [] Fault = "trustDependent" /\ mixed -> recorded
                     [] Fault = "loseSource" /\ mixed -> {}
                     [] Fault = "reuseSource" /\ ~mixed /\ sourceProof # {} -> recorded
                     [] OTHER -> recorded \cap (parentProof \cup sourceProof)
       IN child' = child \ skip
    /\ recorded' = {} /\ parentProof' = {}
    /\ UNCHANGED <<anchor, sourceProof, local>>

Next == Reparent \/ LandSource \/ Commit \/ CommitOnSource \/ Create \/ Plan \/ ReplaceChild
        \/ Detach \/ ReplayDetached \/ Move \/ Replay
        \/ (pc \in {"held","done","detachedDone"} /\ UNCHANGED vars)
KeepLocal == local => "local" \in (anchor \cup child)
ExactReplay == pc \in {"done","detachedDone"} => child = (IF local THEN {"local","own"} ELSE {"own"})
NoSuccessYet == ~(pc = "done" /\ local /\ sourceProof # {})
=============================================================================
