------------------------- MODULE CheckoutPaths -------------------------
EXTENDS Naturals, Sequences
CONSTANT Fault
\* A path is a sequence of components. Git reports a whole untracked
\* directory with one entry. Its children may coexist with incoming files.
VARIABLES pc, shape, local, incoming, inventory
vars == <<pc, shape, local, incoming, inventory>>
Init == /\ pc = "ready"
        /\ shape \in {"same", "directory", "file", "siblings", "different"}
        /\ local = IF shape \in {"directory", "siblings"} THEN <<"cache","draft">> ELSE <<"cache">>
        /\ incoming = CASE shape \in {"file","siblings"} -> <<"cache","new">>
                        [] shape = "different" -> <<"cache2">>
                        [] OTHER -> <<"cache">>
        /\ inventory = <<>>

Prefix(a,b) == Len(a) <= Len(b) /\ (\A i \in 1..Len(a) : a[i] = b[i])
Overlap(a,b) == Prefix(a,b) \/ Prefix(b,a)
Inspect == /\ pc = "ready" /\ pc' = "inspected"
           /\ inventory' = IF Fault = "excludeIgnored" THEN <<>> ELSE <<local[1]>>
           /\ UNCHANGED <<shape, local, incoming>>
Compare == /\ pc = "inspected"
           /\ pc' = IF inventory # <<>> /\ Overlap(inventory,incoming)
                    THEN "candidate" ELSE "publish"
           /\ UNCHANGED <<shape,local,incoming,inventory>>
Refine == /\ pc = "candidate"
          /\ pc' = IF Fault = "holdDirectory" \/ (Fault # shape /\ Overlap(local,incoming))
                   THEN "held" ELSE "publish"
          /\ UNCHANGED <<shape,local,incoming,inventory>>
Publish == /\ pc = "publish" /\ pc' = "done"
           /\ UNCHANGED <<shape,local,incoming,inventory>>
Next == Inspect \/ Compare \/ Refine \/ Publish \/ (pc \in {"done","held"} /\ UNCHANGED vars)
\* Independent oracle for the five concrete Git fixtures.
FilesSafe == pc = "done" => shape \in {"siblings","different"}
AllowSibling == pc = "held" => shape \notin {"siblings","different"}
NoSuccessYet == ~(pc = "done" /\ shape = "siblings")
=========================================================================
