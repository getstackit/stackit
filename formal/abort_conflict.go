package main

func (c checker) abortConflict() error {
	const fixture = "TestAbortPreservesFirstAttemptCommit/"
	const keepBranch = "KeepBranch"
	const keepDetached = "KeepDetached"
	const manual = "ManualUnwind -> "
	const branch = "CommitBranch -> Abort"
	const detached = "CommitDetached -> Abort"
	return c.protocol("AbortConflict", "./internal/integration", []mutation{
		{"adoptLiveTip", keepBranch, branch, fixture + "live_branch"},
		{"adoptManualTip", keepBranch, manual + branch, fixture + "unwound_branch"},
		{"skipLiveHead", keepDetached, detached, fixture + "live_detached"},
		{"skipWithoutSnapshot", keepDetached, detached, fixture + "no_snapshot"},
		{"skipManualHead", keepDetached, manual + detached, fixture + "unwound_detached"},
		{"recapture", keepBranch, "CommitBranch -> Continue -> Abort", fixture + "continued"},
	}, fixture+"replayed")
}
