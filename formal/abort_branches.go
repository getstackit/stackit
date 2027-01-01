package main

func (c checker) abortBranches() error {
	const fixture = "TestAbortExternalBranches/"
	const allow = "AllowUnrelated"
	const created = "Edit(created) -> Inspect"
	const deleted = "Edit(deleted) -> Inspect"
	const publish = " -> Publish"
	return c.protocol("AbortBranches", "./internal/integration", []mutation{
		{"extra", allow, created, fixture + "created"},
		{"missing", allow, deleted, fixture + "deleted"},
		{"remove", "KeepAdded", created + publish, fixture + "created"},
		{"resurrect", "KeepDeletion", deleted + publish, fixture + "deleted"},
		{"discard", "KeepAdded", "Edit(saved) -> Inspect" + publish, fixture + "saved"},
		{"ignoreStack", "RequireStack", "Edit(stacked) -> Inspect" + publish, fixture + "stacked"},
		{"recheck", allow, "Inspect -> Edit(renamed)" + publish, fixture + "late"},
	}, fixture+"renamed")
}
