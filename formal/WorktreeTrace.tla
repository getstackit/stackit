-------------------------- MODULE WorktreeTrace --------------------------
EXTENDS Json, Sequences, Naturals
VARIABLES row, cursor
Rows == JsonDeserialize("traces.json")
Trace == Rows[row]
BeginTrace == row \in DOMAIN Rows /\ cursor = 1
More == cursor <= Len(Trace.events)
Observe(event) ==
    /\ More /\ Trace.events[cursor] = event
    /\ cursor' = cursor + 1 /\ UNCHANGED row
==========================================================================
