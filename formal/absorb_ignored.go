package main

func (c checker) absorbIgnored() error {
	const replay = "TestAbsorbPreservesIgnoredFilesDuringReplay/"
	return c.protocol("AbsorbIgnored", "./internal/integration", []mutation{
		{"liveParent", "PreserveIgnored", "Checkout", replay + "parent"},
		{"liveReplay", "PreserveIgnored", "Checkout -> Replay", replay + "intermediate_commit"},
		{"skipCheck", "SafePublication", "Checkout -> Replay -> Inspect -> Publish", "TestAbsorbRefusesIgnoredFileAtDestination"},
	})
}
