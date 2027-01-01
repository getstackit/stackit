------------------------- MODULE ArchiveRecovery -------------------------
CONSTANT Fault
\* Start after publication of a verified ZIP. A partial retirement and a
\* partial restore have the same retry state (one matching file present).
VARIABLES files, lock, zip, lost
vars == <<files, lock, zip, lost>>
Init ==
    /\ files = "partial" /\ lock = "archive" /\ zip = TRUE /\ lost = FALSE
Edit ==
    /\ zip /\ files # "edit" /\ files' = "edit"
    /\ UNCHANGED <<lock, zip, lost>>
Resolve ==
    /\ files = "edit" /\ files' = "partial"
    /\ UNCHANGED <<lock, zip, lost>>
Unpack ==
    /\ zip /\ lock # "peer" /\ files # "complete"
    /\ (files # "edit" \/ Fault = "overwrite")
    /\ files' = "complete" /\ lost' = (files = "edit")
    /\ UNCHANGED <<zip, lock>>
Unlock ==
    /\ files = "complete" /\ lock # "free"
    /\ (lock = "archive" \/ Fault = "steal")
    /\ lost' = (lock = "peer") /\ lock' = "free"
    /\ UNCHANGED <<files, zip>>
Relock ==
    /\ zip /\ lock = "free" /\ lock' = "peer"
    /\ UNCHANGED <<files, zip, lost>>
Release ==
    /\ lock = "peer" /\ lock' = "free"
    /\ UNCHANGED <<files, zip, lost>>
Finish ==
    /\ zip /\ ((lock = "free" /\ files = "complete") \/ Fault = "early")
    /\ zip' = FALSE /\ UNCHANGED <<files, lock, lost>>
Next == Edit \/ Resolve \/ Unpack \/ Unlock \/ Relock \/ Release \/ Finish
        \/ (~zip /\ UNCHANGED vars)
Recoverable == zip \/ (files = "complete" /\ lock = "free")
KeepPeer == ~lost
NoSuccessYet == zip
=========================================================================
