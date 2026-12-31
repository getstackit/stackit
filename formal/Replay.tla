------------------------------ MODULE Replay ------------------------------
EXTENDS Restack, Json, Sequences
Traces == JsonDeserialize("traces.json")
VARIABLES row, cursor
trace == Traces[row]
Begin == Init /\ row \in DOMAIN Traces /\ cursor = 1 /\ conflict = trace.conflict
Done == pc \in {"done","error","held","stop"}
More == cursor <= Len(trace.events)

\* The Go runner records successful ref transactions and the editor save.
\* Infer checks and the two-tree checkout between those observations.
Advance ==
    /\ UNCHANGED row
    /\ CASE pc = "prepared" -> Preflight /\ UNCHANGED cursor
         [] pc = "inspect" -> Inspect /\ UNCHANGED cursor
         [] More /\ trace.events[cursor] = "save" -> SaveB /\ cursor' = cursor+1
         [] pc = "recheck" /\ (~More \/ trace.events[cursor] # "save") ->
                 Recheck /\ UNCHANGED cursor
         [] pc = "checkout" /\ (~More \/ trace.events[cursor] # "save") ->
                 Checkout /\ UNCHANGED cursor
         [] pc \in {"a","b","c"} /\ More /\ trace.events[cursor] = pc ->
                 (PublishA \/ PublishB \/ PublishC) /\ cursor' = cursor+1
         [] OTHER -> FALSE
Allowed ==
    IF Done THEN /\ ~More /\ draft = trace.draft
                 /\ (pc = "held") = trace.held /\ (pc = "error") = trace.failed
                 /\ ("b" \in moved) = trace.b /\ ("c" \in moved) = trace.c
    ELSE ENABLED Advance
Follow == IF Done THEN UNCHANGED <<vars,row,cursor>> ELSE Advance
============================================================================
