package main

func (c checker) undoPeers() error {
	const fixture = "TestUndoPeerOperation/"
	const retry = "Commit(commit) -> Refuse -> "
	const finish = " -> Edit -> Undo"
	const intact = "KeepBranch"
	return c.protocol("UndoPeers", "./internal/engine", []mutation{
		{"merge", intact, retry + "Begin(merge)" + finish, fixture + "merge"},
		{"apply", intact, "Commit(created) -> Refuse -> Begin(apply)" + finish, fixture + "apply"},
		{"update", intact, retry + "Begin(update)" + finish, fixture + "update"},
		{"bisect", intact, retry + "Begin(bisect)" + finish, fixture + "bisect"},
		{"blockAll", "AllowUnrelated", "Begin(merge)" + finish, fixture + "unrelated"},
		{"clearDraft", "KeepDraft", "Begin(merge)" + finish, fixture + "unrelated"},
	})
}
