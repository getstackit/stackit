package main

func (c checker) absorbStash() error {
	const prefix = "Save -> Restore -> Push -> "
	const refresh = "Save -> Publish -> Refresh -> "
	const index = refresh + "Index -> "
	const tracked = index + "Worktree -> "
	const interrupted = "TestInterruptedAbsorb/"
	const test = "TestAbsorbStashIdentity/"
	return c.protocol("AbsorbStash", "./internal/actions/absorb", []mutation{
		{"dropOrdinal", "KeepShared", prefix + "Cleanup", test + "push"},
		{"unconditional", "KeepNewCapture", prefix + "Replace -> Cleanup", test + "replace"},
		{"volatile", "ExactlyOnce", refresh + "Interrupt -> Abort", interrupted + "refresh"},
		{"dirty", "ResumeMatching", index + "Interrupt -> Abort", interrupted + "index"},
		{"overwrite", "ExactlyOnce", tracked + "First -> Interrupt -> Abort", interrupted + "partial"},
		{"blind", "PreserveEdits", tracked + "Interrupt -> Edit -> Abort", interrupted + "edit"},
	}, "TestInterruptedAbsorbOnAncestor", test+"legacy", interrupted+"publish", interrupted+"worktree", interrupted+"complete", interrupted+"collision")
}
