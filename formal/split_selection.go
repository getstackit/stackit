package main

func (c checker) splitSelection() error {
	const fixture = "TestSplitSelectionIdentity/"
	const prefix = "Save -> PeerPush -> "
	return c.protocol("SplitSelection", "./internal/git", []mutation{
		{"earlyDrop", "Recoverable", "Save -> Apply -> Interrupt", fixture + "push"},
		{"ordinal", "RightSelection", prefix + "Apply", fixture + "push"},
		{"blindDelete", "PreserveReplacement", prefix + "Apply -> Publish -> Replace -> Finish", fixture + "replace"},
	}, fixture+"missing")
}
