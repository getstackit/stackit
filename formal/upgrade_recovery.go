package main

func (c checker) upgradeRecovery() error {
	const fixture = "TestUpgradeConflict/"
	const idle = "Abort -> GitAbort -> "
	const dirty = idle + "DirtyUndo"
	const right = "RightReplay"
	return c.protocol("UpgradeRecovery", "./internal/integration", []mutation{
		{"trustParent", "KeepParent", "Abort", fixture + "resume"},
		{"skipTip", right, idle + "Replace(tip) -> Continue", fixture + "tip"},
		{"skipBase", right, idle + "Replace(base) -> Continue", fixture + "base"},
		{"skipHead", right, idle + "Replace(attached) -> Continue", fixture + "attached"},
		{"earlyStage", "KeepIndex", idle + "Replace(attached) -> Continue", fixture + "attached"},
		{"earlyClear", "KeepPending", dirty, fixture + "undo"},
		{"retain", "Retire", dirty + " -> StashAndUndo", fixture + "undo"},
	}, "TestUpgradeSnapshot")
}
