-------------------------- MODULE WorktreeGraph --------------------------
CONSTANT Fault
\* A branch has either an ordinary parent or an anchor with a pinned base.
VARIABLES source, web, docs, ui, guide
vars == <<source, web, docs, ui, guide>>
Init ==
    /\ source = "api" /\ web = source /\ docs = "ui"
    /\ ui = "webAnchor" /\ guide = "docsAnchor"
Rename ==
    /\ source = "api" /\ source' = "server" /\ web' = source'
    /\ docs' = IF Fault = "recursive" THEN source' ELSE docs
    /\ UNCHANGED <<ui, guide>>
DetachWeb ==
    /\ source = "server" /\ web # ""
    /\ ui' = web /\ web' = ""
    /\ docs' = IF Fault = "cascade" THEN "" ELSE docs
    /\ guide' = IF Fault = "moveChild" /\ docs = "" THEN ui' ELSE guide
    /\ UNCHANGED source
DetachDocs ==
    /\ source = "server" /\ docs # ""
    /\ guide' = IF Fault = "flatten" /\ web = "" THEN source ELSE docs
    /\ docs' = ""
    /\ UNCHANGED <<source, web, ui>>
Next == Rename \/ DetachWeb \/ DetachDocs \/ (web = "" /\ docs = "" /\ UNCHANGED vars)
Parents ==
    /\ (IF ui = "webAnchor" THEN web ELSE ui) = source
    /\ (IF guide = "docsAnchor" THEN docs ELSE guide) = "ui"
Anchors == (web # "" <=> ui = "webAnchor") /\ (docs # "" <=> guide = "docsAnchor")
NoSuccessYet == web # "" \/ docs # ""
=========================================================================
