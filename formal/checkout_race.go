package main

func (c checker) checkoutRace() error {
	const test = "TestCheckoutRace/"
	const late = "Publish -> Save -> Refresh"
	return c.protocol("CheckoutRace", "./internal/git", []mutation{
		{"blindMove", "PeerTip", "Commit -> Publish", test + "commit"},
		{"tracked", "PeerFile", late, test + "tracked"},
		{"ignored", "PeerFile", late, test + "ignored"},
	}, test+"clean", test+"unrelated")
}
