----------------------------- MODULE Metadata -----------------------------
EXTENDS Naturals
CONSTANT Fault
\* One MetadataTx changes the shared lock and local frozen flag. A separate
\* process changes an unrelated field in one tier after that tier was read.
\* 0 is a missing ref, 1 an existing record, 2 the competing writer's value.
Tiers == {"shared","local"}
VARIABLES pc, disk, seen, expected, other, published, retry, cached
vars == <<pc, disk, seen, expected, other, published, retry, cached>>
Init ==
    /\ pc = "shared" /\ disk \in [Tiers -> {0,1}]
    /\ seen = [t \in Tiers |-> 0] /\ expected = seen
    /\ other = {} /\ published = {} /\ retry = FALSE /\ cached = FALSE

\* Reads are separate. After a rejected commit the next transaction
\* should miss the cache even when the engine has not been rebuilt.
Read(t, next) ==
    /\ pc = t /\ pc' = next
    /\ seen' = IF cached THEN seen ELSE [seen EXCEPT ![t] = disk[t]]
    /\ UNCHANGED <<disk,expected,other,published,retry,cached>>
ReadShared == Read("shared","local")
ReadLocal == Read("local","stage")
Write(t) ==
    /\ other = {} /\ pc \in (IF t = "shared" THEN {"local","stage","commit"} ELSE {"stage","commit"})
    /\ other' = {t} /\ disk' = [disk EXCEPT ![t] = 2]
    /\ UNCHANGED <<pc,seen,expected,published,retry,cached>>
WriteShared == Write("shared")
WriteLocal == Write("local")

\* UpdateMeta and UpdateLocalMeta derive new records from seen. The
\* expected ref versions must still belong to exactly those reads.
Stage ==
    /\ pc = "stage" /\ pc' = "commit"
    /\ expected' = IF Fault = "adopt" THEN disk ELSE seen
    /\ UNCHANGED <<disk,seen,other,published,retry,cached>>
Matches(t) == expected[t] = disk[t] \/ (Fault = "blindCreate" /\ expected[t] = 0)

\* Commit submits both ref updates together. Disk tracks the unrelated
\* fields and published records which of our two edits became visible.
Commit ==
    /\ pc = "commit"
    /\ IF \A t \in Tiers : Matches(t)
       THEN /\ disk' = seen /\ published' = Tiers /\ pc' = "done"
            /\ UNCHANGED cached
       ELSE /\ published' = IF Fault = "split" /\ Matches("shared") THEN {"shared"} ELSE {}
            /\ pc' = IF retry THEN "stuck" ELSE "retry"
            /\ cached' = (Fault = "keepCache") /\ UNCHANGED disk
    /\ UNCHANGED <<seen,expected,other,retry>>
Retry ==
    /\ pc = "retry" /\ pc' = "shared" /\ retry' = TRUE
    /\ UNCHANGED <<disk,seen,expected,other,published,cached>>

Next == ReadShared \/ ReadLocal \/ Stage \/ Commit \/ WriteShared \/ WriteLocal
        \/ Retry \/ (pc \in {"done","stuck"} /\ UNCHANGED vars)
Preserve == \A t \in other : disk[t] = 2
Atomic == published = {} \/ published = Tiers
FreshRetry == pc # "stuck"
NoSuccessYet == ~(pc = "done" /\ retry /\ published = Tiers)
===========================================================================
