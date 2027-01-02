package main

func (c checker) submoduleRecovery() error {
	const model = "SubmoduleRecovery"
	if _, err := c.run(check{model: model, fault: noFault, violation: "NoRetryYet"}); err != nil {
		return err
	}
	const late = "TestRestoreWithLateSubmoduleEdits/"
	const files = "TestRestoreWithSubmoduleFiles/"
	const recursive = "TestUndoRecursiveSubmoduleRestack/"
	const peer = "Unwind -> Peer("
	const allowed = "AllowedToRestore"
	const align = "Check -> Restore -> Align"
	const safe = "SafeAlignment"
	const conflict = "TestRestoreConflictGitlink/"
	const nested = "TestUndoNestedSubmoduleRestack/"
	const alignClean = "AlignClean"
	return c.protocol(model, "./internal/integration", []mutation{
		{"hideIndex", "SafeToRestore", peer + "staged) -> Check", late + "abort/staged_gitlink"},
		{"rejectTracked", allowed, peer + "tracked) -> Check", late + "undo/tracked_edit"},
		{"rejectOutput", allowed, peer + "output) -> Check", late + "abort/untracked"},
		{"rejectDrift", allowed, peer + "drift) -> Check", late + "abort/checkout_drift"},
		{"ignoreConfig", allowed, peer + "tracked) -> Check", late + "undo/ignored_edit"},
		{"dropRetry", "KeepRetry", peer + "staged) -> Check", late + "abort/staged_gitlink"},
		{"unwindNested", "KeepNested", "Unwind", "TestRestorePreservesNestedIndex/abort"},
		{"resetNested", "KeepNested", "Unwind -> Check -> Restore", "TestRestorePreservesNestedIndex/undo"},
		{"skipAlignment", alignClean, align, recursive + "clean"},
		{"lateCapture", alignClean, "Unwind -> " + align, conflict + "undo/clean"},
		{"skipAbort", alignClean, "Unwind -> " + align, conflict + "abort/clean"},
		{"skipLeaf", "AlignLeaf", align, nested + "clean"},
		{"moveDiverged", safe, "Peer(drift) -> " + align, recursive + "diverged"},
		{"moveDirty", safe, "Peer(tracked) -> " + align, recursive + "dirty"},
		{"moveUntracked", safe, "Peer(output) -> " + align, recursive + "untracked"},
		{"overwriteIgnored", safe, "Peer(ignoredCollision) -> " + align, recursive + "ignored_collision"},
		{"ignoreMissingCommit", safe, "Peer(missingCommit) -> " + align, recursive + "missing_commit"},
		{"skipWarning", "WarnSkipped", "Peer(drift) -> " + align, recursive + "diverged"},
		{"ignoreRecurse", safe, align, recursive + "no_recursion"},
	}, "TestUndoNestedHardReset", late+"abort/ignored_edit", late+"abort/tracked_edit", late+"undo/staged_gitlink",
		late+"abort/drift_with_output", late+"undo/drift_with_output",
		late+"undo/untracked", late+"undo/checkout_drift",
		files+"abort/untracked", files+"abort/ignored_edits", files+"abort/tracked_edits",
		files+"undo/untracked", files+"undo/ignored_edits", files+"undo/tracked_edits",
		recursive+"attached", recursive+"staged_gitlink", nested+"ignored_collision",
		conflict+"abort/dirty", conflict+"undo/dirty", conflict+"abort/diverged", conflict+"undo/diverged")
}
