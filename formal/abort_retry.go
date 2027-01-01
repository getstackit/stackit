package main

func (c checker) abortRetry() error {
	const fixture = "TestAbortCheckpoint/"
	const stopped = "Unwind -> Interrupt -> "
	const stash = "Unwind -> Reattach -> Stash -> "
	const child = "KeepChild"
	const draft = "KeepDraft"
	return c.protocol("AbortRetry", "./internal/integration", []mutation{
		{"skipAfterCrash", draft, stopped + "Retry", fixture + "interrupt"},
		{"clearEarly", "Retryable", stopped + "Retry", fixture + "interrupt"},
		{"trustDetached", "KeepDetached", stopped + "CommitDetached -> Retry", fixture + "detached"},
		{"currentOnly", child, stash + "CommitElsewhere -> Retry", fixture + "commit"},
		{"replan", child, stash + "EditRef(reset) -> Retry", fixture + "reset"},
		{"skipMissing", child, stash + "EditRef(deleted) -> Retry", fixture + "delete"},
		{"skipAfterPop", draft, stash + "Pop -> Retry", fixture + "pop"},
	})
}
