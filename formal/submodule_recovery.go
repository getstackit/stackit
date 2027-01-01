package main

func (c checker) submoduleRecovery() error {
	const late = "TestRestoreWithLateSubmoduleEdits/"
	const files = "TestRestoreWithSubmoduleFiles/"
	const peer = "Unwind -> Peer("
	const allowed = "AllowedToRestore"
	return c.protocol("SubmoduleRecovery", "./internal/integration", []mutation{
		{"hideIndex", "SafeToRestore", peer + "staged) -> Check", late + "abort/staged_gitlink"},
		{"rejectTracked", allowed, peer + "tracked) -> Check", late + "undo/tracked_edit"},
		{"rejectOutput", allowed, peer + "output) -> Check", late + "abort/untracked"},
		{"rejectDrift", allowed, peer + "drift) -> Check", late + "abort/checkout_drift"},
		{"ignoreConfig", allowed, peer + "tracked) -> Check", late + "undo/ignored_edit"},
		{"dropRetry", "KeepRetry", peer + "staged) -> Check", late + "abort/staged_gitlink"},
		{"unwindNested", "KeepNested", "Unwind", "TestRestorePreservesNestedIndex/abort"},
		{"resetNested", "KeepNested", "Unwind -> Check -> Restore", "TestRestorePreservesNestedIndex/undo"},
	}, "TestUndoNestedHardReset", late+"abort/ignored_edit", late+"abort/tracked_edit", late+"undo/staged_gitlink",
		late+"abort/drift_with_output", late+"undo/drift_with_output",
		late+"undo/untracked", late+"undo/checkout_drift",
		files+"abort/untracked", files+"abort/ignored_edits", files+"abort/tracked_edits",
		files+"undo/untracked", files+"undo/ignored_edits", files+"undo/tracked_edits")
}
