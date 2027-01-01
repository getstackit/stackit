package main

func (c checker) undoRetry() error {
	const fixture = "TestUndoRetryAfterGitChanges/"
	const retry = "Refuse -> Stash -> "
	return c.protocol("UndoRetry", "./internal/integration", []mutation{
		{"skipTracked", "KeepEdits", retry + "Change(tracked) -> Retry", fixture + "tracked"},
		{"skipCollision", "KeepEdits", retry + "Change(collision) -> Retry", fixture + "collision"},
		{"skipOwner", "RespectCheckout", retry + "Change(peer) -> Retry", fixture + "peer"},
		{"reuseTip", "AllowRestore", retry + "Change(commit) -> Retry", fixture + "commit"},
		{"dropTag", "KeepTag", retry + "Change(commit) -> Retry", fixture + "commit"},
		{"useStashTip", "RestoreCapture", retry + "Retry", fixture + "stash"},
	}, fixture+"staged")
}
