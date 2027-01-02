package main

func (c checker) absorbStash() error {
	const prefix = "Save -> Restore -> Push -> "
	const test = "TestAbsorbStashIdentity/"
	return c.protocol("AbsorbStash", "./internal/actions/absorb", []mutation{
		{"dropOrdinal", "KeepShared", prefix + "Cleanup", test + "push"},
		{"unconditional", "KeepNewCapture", prefix + "Replace -> Cleanup", test + "replace"},
	}, test+"legacy")
}
