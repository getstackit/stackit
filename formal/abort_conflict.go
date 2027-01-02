package main

func (c checker) abortConflict() error {
	const fixture = "TestAbortPreservesFirstAttemptCommit/"
	const keepBranch = "KeepBranch"
	const keepDetached = "KeepDetached"
	const manual = "ManualUnwind -> "
	const branch = "CommitBranch -> Abort"
	const detached = "CommitDetached -> Abort"
	const progress = "TestAbortAfterGitRebaseProgress/"
	const live = "GitAdvance(gitLive) -> Abort"
	const finish = "GitFinish -> Abort"
	const resumed = "TestAbortAfterStackitContinue/"
	const allowRestore = "AllowRestore"
	return c.protocol("AbortConflict", "./internal/integration", []mutation{
		{"adoptLiveTip", keepBranch, branch, fixture + "live_branch"},
		{"adoptManualTip", keepBranch, manual + branch, fixture + "unwound_branch"},
		{"skipLiveHead", keepDetached, detached, fixture + "live_detached"},
		{"skipWithoutSnapshot", keepDetached, detached, fixture + "no_snapshot"},
		{"skipManualHead", keepDetached, manual + detached, fixture + "unwound_detached"},
		{"recapture", keepBranch, "CommitBranch -> Continue -> Abort", fixture + "continued"},
		{"rejectContinue", allowRestore, "StopAgain -> Abort", resumed + "same_branch"},
		{"rejectPublication", allowRestore, "Publish -> Abort", resumed + "next_branch"},
		{"trustContinue", keepDetached, "CommitDetached -> StopAgain -> Abort", resumed + "manual"},
		{"trustRetry", keepDetached, "CommitDetached -> GitAdvance(gitLive) -> StopAgain -> Abort", resumed + "failed_retry"},
		{"trustPublication", keepBranch, "CommitDetached -> Publish -> Abort", resumed + "manual_next_branch"},
		{"rejectLiveReplay", allowRestore, live, progress + "continue_live"},
		{"rejectFinishedReplay", allowRestore, finish, progress + "continue_finished"},
		{"rejectLegacyReplay", allowRestore, live, progress + "legacy_live"},
		{"trustFinishedLegacy", "NeedFinishedCheckpoint", finish, progress + "legacy_finished"},
		{"trustLegacyBranch", "NeedBranchLease", live, progress + "legacy_moved_branch"},
		{"trustLastPick", keepDetached, "CommitDetached -> " + live, progress + "manual_commit_live"},
		{"ignoreReflogGap", keepDetached, "CommitDetached -> GitAdvance(gitLive) -> DropReflogEntry -> Abort", progress + "missing_reflog_entry"},
	}, fixture+"replayed", progress+"skip_live", progress+"skip_finished", progress+"continue_attached",
		progress+"manual_commit_finished", progress+"legacy_manual_commit")
}
