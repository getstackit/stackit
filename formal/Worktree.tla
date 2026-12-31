----------------------------- MODULE Worktree -----------------------------
CONSTANT Fault
\* Two independently owned stacks pin the same upstream name. The web
\* checkout has a pending edit. Commands can run in any order between saves.
VARIABLES source, web, docs, dirty, landed
vars == <<source, web, docs, dirty, landed>>
Init ==
    /\ source = "api" /\ web = source /\ docs = source
    /\ dirty = TRUE /\ landed = FALSE

Rename ==
    /\ source = "api" /\ ~landed
    /\ source' = "server" /\ docs' = source'
    /\ web' = IF Fault = "partialRename" THEN web ELSE source'
    /\ UNCHANGED <<dirty, landed>>

\* A rewrite that drops the source name, before any landing.
Drop ==
    /\ ~landed /\ source # "gone"
    /\ IF Fault = "dropBase" THEN source' = "gone" ELSE UNCHANGED source
    /\ UNCHANGED <<web, docs, dirty, landed>>

Land ==
    /\ ~landed /\ landed' = TRUE
    /\ UNCHANGED <<source, web, docs, dirty>>
Release ==
    /\ dirty /\ dirty' = FALSE
    /\ UNCHANGED <<source, web, docs, landed>>

\* A local restack can advance just one anchor. Restacking all stacks
\* from the main checkout must skip a dirty peer.
RestackAll ==
    /\ landed /\ docs' = "main"
    /\ web' = IF dirty /\ Fault # "ignoreHold" THEN web ELSE "main"
    /\ UNCHANGED <<source, dirty, landed>>
RestackWeb ==
    /\ landed /\ ~dirty /\ web' = "main"
    /\ UNCHANGED <<source, docs, dirty, landed>>
RestackDocs ==
    /\ landed /\ docs' = "main"
    /\ UNCHANGED <<source, web, dirty, landed>>

Clean ==
    /\ landed
    /\ source' = IF docs = "main" /\ (web = "main" \/ Fault = "firstReady")
                  THEN "gone" ELSE source
    /\ UNCHANGED <<web, docs, dirty, landed>>

Next == Rename \/ Drop \/ Land \/ Release \/ RestackAll \/ RestackWeb
        \/ RestackDocs \/ Clean
LiveBases == \A base \in {web, docs} : base = "main" \/ (source # "gone" /\ base = source)
HoldDirty == dirty => web # "main"
NoSuccessYet == ~(landed /\ source = "gone" /\ web = "main" /\ docs = "main")
=============================================================================
