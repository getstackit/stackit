package main

func (c checker) checkoutPaths() error {
	const test = "TestIgnoredCheckoutPaths/"
	const refined = "Inspect -> Compare -> Refine"
	const publish = refined + " -> Publish"
	const safe = "FilesSafe"
	return c.protocol("CheckoutPaths", "./internal/integration", []mutation{
		{"excludeIgnored", safe, "Inspect -> Compare -> Publish", "TestIgnoredSyncTrunk"},
		{"same", safe, publish, test + "same"},
		{"directory", safe, publish, test + "incoming_file"},
		{"file", safe, publish, test + "incoming_directory"},
		{"holdDirectory", "AllowSibling", refined, test + "coexist"},
	}, "TestIgnoredSiblingCheckout/plain", "TestIgnoredSiblingCheckout/managed", "TestContinueWithIgnoredSiblingFile", "TestRestackWithHarmlessUntrackedFileProceeds")
}
