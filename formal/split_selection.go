package main

func (c checker) splitSelection() error {
	const fixture = "TestSplitSelectionIdentity/"
	const prefix = "Save -> PeerPush -> "
	return c.protocol("SplitSelection", "./internal/git", []mutation{
		{"ordinal", "RightSelection", prefix + "Apply", fixture + "push"},
		{"blindDelete", "PreserveReplacement", prefix + "Replace -> Apply -> Finish", fixture + "replace"},
	}, fixture+"missing")
}
