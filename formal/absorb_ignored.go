package main

func (c checker) absorbIgnored() error {
	const preserve = "PreserveIgnored"
	const before = "TestAbsorbIgnoredBeforeSave/"
	const start = "Preflight -> Save"
	const replay = "TestAbsorbPreservesIgnoredFilesDuringReplay/"
	return c.protocol("AbsorbIgnored", "./internal/integration", []mutation{
		{"directory", preserve, start, before + "directory"},
		{"file", preserve, start, before + "file"},
		{"exact", preserve, start, before + "exact"},
		{"liveParent", preserve, start + " -> Checkout", replay + "parent"},
		{"liveReplay", preserve, start + " -> Checkout -> Replay", replay + "intermediate_commit"},
		{"skipCheck", "SafePublication", start + " -> Checkout -> Replay -> Inspect -> Publish", "TestAbsorbRefusesIgnoredFileAtDestination"},
	}, before+"unrelated")
}
