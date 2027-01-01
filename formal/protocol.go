package main

import (
	"fmt"
	"slices"

	"github.com/getstackit/stackit/formal/internal/replay"
)

// A mutation must fail for the intended reason, at a sequence of operations
// that the corresponding Go fixture can actually reproduce.
type mutation struct {
	fault, invariant, schedule, fixture string
}

func (c checker) protocol(model, pkg string, mutations []mutation, extra ...string) error {
	for _, violation := range []string{"", witness} {
		if _, err := c.run(check{model: model, fault: noFault, violation: violation}); err != nil {
			return err
		}
	}
	cases := extra
	for _, m := range mutations {
		trace, err := c.run(check{model: model, fault: m.fault, violation: m.invariant})
		if err != nil {
			return err
		}
		schedule, _, err := replay.Schedule(trace)
		if err != nil {
			return err
		}
		if schedule != m.schedule {
			return fmt.Errorf("%s %s: %s cannot replay %q (expected %q)", model, m.fault, m.fixture, schedule, m.schedule)
		}
		cases = append(cases, m.fixture)
	}
	slices.Sort(cases)
	cases = slices.Compact(cases)
	rows, err := replay.Run(pkg, cases)
	if err != nil {
		return err
	}
	switch model {
	case "Handoff":
		return c.replayWorktrees(model+"Replay", rows, cases)
	case "Ownership":
		return c.replayWorktrees(model+"Replay", rows, []string{"TestCompetingWorktreeRegistrations/anchor", "TestCompetingWorktreeRegistrations/path"})
	}
	return nil
}

func (c checker) reservation() error {
	const overlap = "Plan -> PlanPrefix -> PushPrefix -> Push"
	const compete = "TestExternalCompetingReservations"
	return c.protocol("Reservation", "./internal/actions/merge", []mutation{
		{"noLease", "Exclusive", overlap, compete},
		{"split", "Complete", overlap, compete},
		{"reopen", "Retired", "Plan -> Push -> Interrupt -> Abort -> Retry -> SyncLocal -> Create", "TestExternalLostPushReply/abort"},
		{"duplicate", "OnePR", "Plan -> Push -> SyncLocal -> Create -> Interrupt -> Retry -> SyncLocal -> Create", "TestExternalPrepare"},
		{"stale", "Prepared", "Plan -> Push -> SyncLocal -> Create -> Change -> Bind -> Verify", "TestExternalRechecksAfterPublication"},
	}, "TestExternalLostPushReply/retry")
}

func (c checker) metadata() error {
	// Run the full matrix, so every schedule is exercised with both
	// missing and existing refs, irrespective of TLC's first failing state.
	const prefix = "TestMetadataPairRetry/"
	cases := make([]string, 0, 20)
	for _, initial := range []string{"00", "01", "10", "11"} {
		for _, point := range []string{"shared/between", "shared/before", "shared/after", "local/before", "local/after"} {
			cases = append(cases, prefix+initial+"/"+point)
		}
	}
	const reads = "Read(shared) -> Read(local) -> "
	const race = reads + "Stage -> Write(shared) -> Commit"
	return c.protocol("Metadata", "./internal/engine", []mutation{
		{"adopt", "Preserve", reads + "Write(shared) -> Stage -> Commit", prefix + "00/shared/before"},
		{"blindCreate", "Preserve", race, prefix + "00/shared/after"},
		{"split", "Atomic", reads + "Stage -> Write(local) -> Commit", prefix + "00/local/after"},
		{"keepCache", "FreshRetry", race + " -> Retry -> " + reads + "Stage -> Commit", prefix + "00/shared/after"},
	}, cases...)
}

func (c checker) anchorReplay() error {
	const keep = "KeepLocal"
	const exact = "ExactReplay"
	const create = "Commit -> Create -> Plan -> "
	const localReplay = create + "Move -> Replay"
	const transition = "TestRestackWorktreeAfterAnchorSwitchesToTrunk"
	const landed = "TestSyncRestackWorktreeAfterParentLands/"
	const local = "TestRestackPreservesCommitMadeOnWorktreeAnchor/"
	const dependent = "TestRestackPreservesLocalCommitOnDependentAnchor/"
	const from = "CommitOnSource -> Create -> Plan -> Move -> Replay"
	const detach = " -> Create -> Detach -> ReplayDetached"
	const detaching = "TestDetachPreservesCommitMadeOnWorktreeAnchor/"
	return c.protocol("AnchorReplay", "./internal/integration", []mutation{
		{"trustDependent", keep, from, dependent + "restack"},
		{"detachTrunkFork", keep, "Commit" + detach, detaching + "main"},
		{"detachSourceFork", keep, "CommitOnSource" + detach, detaching + "api"},
		{"loseSource", exact, from, "TestRestackPreservesLocalCommitAfterDependentAnchorSwitchesToTrunk"},
		{"trustFork", keep, localReplay, local + "restack"},
		{"moveAlone", keep, "Commit -> Plan -> Move", "TestRestackKeepsAnchorCommitWithoutChild"},
		{"staleChild", keep, create + "ReplaceChild -> Move", "TestRestackAnchorAfterChildMoves"},
		{"forgetParent", exact, "Reparent -> Replay", landed + "squash-with-edits"},
		{"forgetSource", exact, "LandSource -> Replay", transition},
		{"reuseSource", keep, "LandSource -> Replay -> " + localReplay, transition},
	}, local+"sync_--restack", dependent+"sync_--restack", landed+"squash", landed+"rebase",
		detaching+"api-rewritten", "TestRestackPreservesRecordedAnchorCommitAfterMarkerMoves")
}

func (c checker) worktree() error {
	const liveBases = "LiveBases"
	const original = "TestWorktreeRetention/original"
	return c.protocol("Worktree", "./internal/integration", []mutation{
		{"dropBase", liveBases, "Drop", "TestWorktreeBaseRemoval"},
		{"partialRename", liveBases, "Rename", "TestWorktreeRetention/renamed"},
		{"ignoreHold", "HoldDirty", "Land -> RestackAll", original},
		{"firstReady", liveBases, "Land -> RestackAll -> Clean", original},
	}, "TestDependentWorktreeHoldsActiveSession")
}

func (c checker) checkout() error {
	return c.protocol("Checkout", "./internal/integration", []mutation{
		{"staleCheck", "KeepOwner", "Inspect -> Claim -> Recheck -> Remove", "TestClaimDuringCleanup"},
		{"earlyUnlock", "KeepOwner", "Inspect -> Recheck -> Claim -> Remove", "TestRemovalHoldsClaimLock"},
		{"doubleUnlock", "RetryCompletes", "Park -> Unpack -> Unlock -> Retry", "TestWorktreeRestoreRetry"},
	})
}

func (c checker) ownership() error {
	const collision = "Publish(red) -> Publish(blue)"
	const anchor = "TestCompetingWorktreeRegistrations/anchor"
	const path = "TestCompetingWorktreeRegistrations/path"
	return c.protocol("Ownership", "./internal/git", []mutation{
		{"blindAnchor", "UniqueAnchor", collision, anchor},
		{"blindPath", "UniquePath", collision, path},
		{"splitPair", "Paired", collision, path},
		{"leak", "Paired", collision + " -> Release(red)", anchor},
	})
}

func (c checker) worktreeLifecycle() error {
	const transfer = "TestWorktreeTransfer/"
	const repair = "Reparent -> DropLegacy"
	const recovered = "Recovered"
	const rollback = " -> Fail -> Rollback"
	return c.protocol("WorktreeLifecycle", "./internal/actions/worktree", []mutation{
		{"missingOwner", "Quarantine", repair, transfer + "repair"},
		{"anchorOnly", "RightPath", repair + " -> Publish", transfer + "repair"},
		{"leakCheckout", recovered, "Reparent -> Checkout" + rollback, transfer + "attach"},
		{"lostLegacy", recovered, repair + rollback, transfer + "repair"},
		{"lostBase", recovered, "RemoveCheckout -> Unparent" + rollback, "TestDetachRestoresDependency"},
		{"lostChild", recovered, "RemoveCheckout -> Unparent" + rollback, transfer + "detach"},
	})
}

func (c checker) anchorRemoval() error {
	const keep = "KeepWork"
	const race = "Commit -> Save -> Inspect -> "
	const fixture = "TestWorktreeAnchorDeletionChecksRefChanges/"
	if err := c.protocol("AnchorRemoval", "./internal/actions/worktree", []mutation{
		{"ignoreLocal", keep, "Commit -> Inspect -> Delete", "TestWorktreeRemovalProtectsAnchorCommits/trunk"},
		{"blindAnchor", keep, race + "CommitAgain -> Delete", fixture + "anchor"},
		{"blindReset", keep, race + "ResetSaved -> Delete", fixture + "reset"},
		{"blindMissing", keep, race + "DeleteSaved -> Delete", fixture + "delete"},
	}, "TestWorktreeRemovalProtectsAnchorCommits/from", "TestWorktreeRemoveAcceptsRecordedUpstreamMarker"); err != nil {
		return err
	}
	if _, err := replay.Run("./internal/actions/sync", []string{"TestSyncKeepsPlainGitCommitsOnWorktreeAnchor"}); err != nil {
		return err
	}
	for _, invariant := range []string{"NoLandedCleanupYet", "NoIndependentCleanupYet"} {
		if _, err := c.run(check{model: "AnchorRemoval", fault: noFault, violation: invariant}); err != nil {
			return err
		}
	}
	const cleanup = "TestSyncRetiresAnchorAfterRewrittenLanding/"
	const prepared = "Commit -> Stack -> Land -> PrepareCleanup -> "
	const independent = "TestSyncCleansIndependentlyLandedChild/"
	const lateCommit = "Stack -> CommitOnAnchor -> "
	return c.protocol("AnchorRemoval", "./internal/integration", []mutation{
		{"trustReport", "VerifiedArchive", "Commit -> Stack -> ReportMerged -> PrepareCleanup -> Archive", cleanup + "unverified"},
		{"skipArchive", "KeepLandedTip", prepared + "Archive -> RetireStack", cleanup + "squash"},
		{"ignoreArchiveFailure", "KeepLandedTip", prepared + "LockArchive -> RetireStack", cleanup + "ref_locked"},
		{"holdIndependent", "NoIndependentHold", lateCommit + "Land -> PrepareCleanup", independent + "merge"},
		{"loseIndependentAnchor", "KeepIndependentTip", lateCommit + "Land -> PrepareCleanup -> CleanIndependentChild", independent + "squash_with_child_checked_out"},
		{"trustIndependentReport", "VerifiedIndependent", lateCommit + "ReportMerged -> PrepareCleanup -> CleanIndependentChild", independent + "unverified"},
		{"ignoreChildLock", "DeleteIndependentChild", lateCommit + "Land -> PrepareCleanup -> LockIndependentChild", independent + "child_ref_locked"},
	}, cleanup+"rebase", "TestRemoveAnchorAfterInterruptedSyncCleanup", independent+"rebase")
}

func (c checker) worktreeCleanup() error {
	const session = "KeepSession"
	const remove = " -> Inspect -> Remove"
	const crash = "Begin -> Start -> Crash"
	const orphan = "TestWorktreeSessionSurvivesLauncherCrash"
	const failure = "TestSyncCleanupRetainsCheckoutOnFailure/"
	const hook = "RegisterHook -> RunHook"
	const liveHook = "TestWorktreeCreateHooksProtectCheckoutFromCleanup"
	const crashedHook = "TestWorktreeCreateHookLauncherCrash"
	return c.protocol("WorktreeCleanup", "./internal/integration", []mutation{
		{"lateStart", session, "Begin" + remove, "TestAutomaticCleanupDuringSetup"},
		{"launcher", session, crash + remove, orphan},
		{"forgetCrash", session, crash + " -> Stop" + remove, orphan},
		{"parse", session, "Begin -> Start -> Finish -> Corrupt" + remove, "TestWorktreeSessionUnreadable"},
		{"skipLiveHook", "KeepHook", hook + remove, liveHook},
		{"forceLiveHook", "KeepHook", hook + " -> ForceRemoveHook", liveHook},
		{"forgetHookCrash", "KeepInterruptedHook", hook + " -> CrashHook" + remove, crashedHook},
		{"forgetStoppedHook", "KeepInterruptedHook", hook + " -> CrashHook -> StopHook" + remove, crashedHook},
		{"retainCancelledHook", "CancelledHookReleased", hook + " -> CancelHook -> ReturnFromHook", "TestWorktreeCreateHookCancellation"},
		{"skipIgnored", "KeepFiles", "Ignored" + remove, "TestSyncProtectsIgnoredEmptyManagedCheckout"},
		{"force", "KeepFiles", "Dirty" + remove, "TestAutomaticCleanupWithDraft"},
		{"noRestore", "Restored", "Inspect -> Prepare -> Remove -> Reject -> Restore", failure + "apply"},
		{"removeCurrent", "KeepCurrent", "Inspect -> Prepare -> Remove", "TestSyncPreservesCurrentMergedWorktree/unmanaged"},
	}, failure+"prepare", failure+"inspect", "TestWorktreeSessionCleanup", "TestSyncProtectsIgnoredLinkedCheckout", "TestSyncPreservesCurrentMergedWorktree/managed")
}

func (c checker) worktreeAbort() error {
	const fixture = "TestAbortRestackedWorktree/"
	const unwind = " -> Inspect -> Unwind"
	const safe = "SafeAbort"
	const restored = "Restored"
	const autoFixture = "TestAbortAutoStash/safe"
	const retry = "TestAbortRetryPreservesNewCommit/"
	const auto = "AutoStash -> BeginCheckoutAbort -> UnwindCheckout -> CheckCheckout"
	const manual = "ManualUnwind -> "
	const publish = " -> CheckCheckout -> RestoreCheckout"
	const intact = "CheckoutIntact"
	return c.protocol("WorktreeAbort", "./internal/integration", []mutation{
		{"earlyAbort", "Retryable", "Peer(commit) -> Inspect", fixture + "commit"},
		{"ignoreEdit", safe, "Peer(edit)" + unwind, fixture + "edit"},
		{"blindTip", safe, "Peer(commit)" + unwind, fixture + "commit"},
		{"blindMetadata", safe, "Peer(metadata)" + unwind, fixture + "metadata"},
		{"trackedOnly", safe, "Peer(collision)" + unwind, fixture + "collision"},
		{"skipPrepare", safe, "Peer(refLock)" + unwind, "TestAbortRefPreflight"},
		{"refsOnly", restored, "Inspect -> Unwind -> Restore", fixture + "clean"},
		{"overwriteHeld", restored, "ContinueHeld -> Inspect -> Unwind -> Restore", "TestAbortAfterContinueHeldSibling/unchanged"},
		{"ignoreHeldIndex", safe, "ContinueHeld -> Restage" + unwind, "TestAbortAfterContinueHeldSibling/restaged"},
		{"ignoreAutostash", intact, auto + " -> RestoreCheckout", autoFixture},
		{"loseRetryDraft", intact, auto + " -> StashDraft -> RetryCheckout" + publish, autoFixture},
		{"forgetPending", "PendingRollback", auto, autoFixture},
		{"blindRetry", "KeepRetryCommit", auto + " -> CommitDraft(branch) -> RetryCheckout", retry + "main"},
		{"leaveCommit", "KeepRetryCommit", auto + " -> CommitDraft(detached) -> RetryCheckout", retry + "detached"},
		{"skipReattach", "Reattached", auto, autoFixture},
		{"forceReattach", "BlockedStaysDetached", "AutoStash -> BeginCheckoutAbort -> UnwindCheckout -> OccupyBranch -> CheckCheckout", "TestAbortAutoStash/occupied"},
		{"rejectGitlinkDrift", "PointerDriftAllowed", "DriftGitlink -> BeginCheckoutAbort -> UnwindCheckout -> CheckCheckout", "TestAbortSubmodule/checkout_drift"},
		{"ignoreStagedGitlink", intact, manual + "EditCheckout(stagedGitlink)" + publish, "TestAbortSubmodule/staged_gitlink"},
		{"ignoreManualEdits", intact, manual + "EditCheckout(edit)" + publish, "TestAbortProtectsLocalEditsAfterManualRebaseAbort/b"},
	}, "TestRollbackAfterPrefixRename/feat", "TestRollbackAfterPrefixRename/feat/one",
		"TestAbortSubmodule/tracked_edit", "TestAbortProtectsLocalEditsAfterManualRebaseAbort/a",
		retry+"stashed", retry+"child", retry+"new_branch", retry+"legacy_pending",
		"TestAbortPreservesRestoredAutostashOnOriginalBranch")
}

func (c checker) worktreeUndo() error {
	const sibling = "TestUndoSibling/"
	const intact = "PeerIntact"
	const concurrent = "Inspect -> LocalCommit -> Publish"
	const conflict = "TestUndoRefConflict"
	if err := c.protocol("WorktreeUndo", "./internal/engine", []mutation{
		{"pathOnly", "LocalAllowed", "Inspect", "TestUndoGitDirectory/separate"},
		{"skipHolder", intact, "PeerWrite(commit) -> Inspect -> Publish", sibling + "commit"},
		{"headsOnly", intact, "PeerWrite(metadata) -> Inspect -> Publish", sibling + "metadata"},
		{"skipNew", intact, "PeerWrite(create) -> Inspect -> Publish", sibling + "create"},
		{"skipCurrent", intact, "PeerWrite(managed) -> Inspect -> Publish", sibling + "managed"},
		{"skipSaved", intact, "PeerWrite(former) -> Inspect -> Publish", sibling + "former"},
		{"rewriteAll", intact, "Inspect -> PeerWrite(commit) -> Publish", sibling + "late"},
		{"blindRestore", "KeepLocal", concurrent, conflict},
		{"earlyDelete", "Atomic", concurrent, conflict},
	}, "TestUndoGitDirectory/submodule", sibling+"unchanged", "TestUndoCreateInLinkedCheckout"); err != nil {
		return err
	}
	const swap = "TestUndoPrefixSwap/"
	return c.protocol("UndoPrefixSwap", "./internal/engine", []mutation{
		{"dropBackup", "KeepNewer", "Park", swap + "name-reused"},
		{"ignoreClaim", "RespectClaim", "Park -> Claim -> Publish", swap + "claimed"},
		{"forgetRollback", "RestoreOnFailure", "Park -> Claim -> Publish -> Rollback", swap + "claimed"},
	}, swap+"success", swap+"changed-tip")
}

func (c checker) worktreeConcurrency() error {
	const fixture = "TestWorktreeAuthority/"
	return c.protocol("WorktreeConcurrency", "./internal/integration", []mutation{
		{"earlyUnlock", "Authority", "Read -> Begin -> Publish", fixture + "modify"},
		{"lateLock", "Authority", "Begin -> Read -> Publish", fixture + "worktree_attach"},
		{"leakLock", "CanRetry", "Begin -> Crash", "TestCommandLockCrash"},
		{"twoTransfers", "Exclusive", "Begin -> Compete", fixture + "worktree_repair"},
	}, fixture+"create", fixture+"worktree_detach", fixture+"undo", fixture+"abort",
		"TestConcurrentWorktreeRemoval", "TestWorktreeTransferHooksCanCreateBranches", "TestWorktreeCreateHooksReleaseOwnership")
}

func (c checker) pathRepair() error {
	const fixture = "TestInterruptedPathRepair/"
	return c.protocol("PathRepair", "./internal/engine", []mutation{
		{"reverseOrder", "KeepRegistration", "Scan -> Claim -> Check -> Sweep", fixture + "between"},
		{"blindSweep", "KeepRegistration", "Scan -> Check -> Replace -> Sweep", fixture + "replace"},
	}, fixture+"restart")
}

func (c checker) worktreeCrash() error {
	const fixture = "TestWorktreeCrash/"
	const attach = "Parent -> Add"
	const detach = attach + " -> Register -> Remove"
	const retry = " -> Crash -> Restart"
	return c.protocol("WorktreeCrash", "./internal/actions/worktree", []mutation{
		{"strand", "Finished", "Parent" + retry, fixture + "parent"},
		{"replace", "KeepDraft", attach + retry, fixture + "checkout"},
		{"skipParent", "Reachable", detach + retry + " -> Delete", fixture + "remove"},
		{"skipRepair", "Finished", detach + " -> Unparent -> Delete" + retry, fixture + "delete"},
		{"acceptIncomplete", "Populated", "Parent -> InterruptAdd -> Restart -> Register", "TestResumeAttachRequiresPopulatedCheckout/no-checkout"},
	}, fixture+"unparent", "TestResumeAttachRequiresPopulatedCheckout/missing-file")
}

func (c checker) handoff() error {
	const fixture = "TestCleanupAfterScan/"
	const claim = "Scan -> Claim -> Stale("
	const keep = "KeepCheckout"
	return c.protocol("Handoff", "./internal/integration", []mutation{
		{"release", "PreserveSuccessor", claim + "release)", fixture + "release"},
		{"renew", "PreserveSuccessor", claim + "renew)", fixture + "renew"},
		{"ignoreClaim", keep, claim + "renew) -> Check", fixture + "renew"},
		{"branch", keep, "Scan -> Edit(branch) -> Check", fixture + "branch"},
		{"detached", keep, "Scan -> Edit(detached) -> Check", fixture + "detached"},
		{"ignored", keep, "Scan -> Edit(ignored) -> Check", fixture + "ignored"},
	})
}

func (c checker) archiveRecovery() error {
	const partial = "TestWorktreePartialRestore"
	return c.protocol("ArchiveRecovery", "./internal/integration", []mutation{
		{"early", "Recoverable", "Finish", partial},
		{"overwrite", "KeepPeer", "Edit -> Unpack", partial},
		{"steal", "KeepPeer", "Unpack -> Unlock -> Relock -> Unlock", "TestWorktreeRestoreRetry"},
	}, "TestWorktreeArchive", "TestWorktreeArchiveGuards")
}

func (c checker) worktreeGraph() error {
	const chain = "TestWorktreeDependencyChain/"
	const parents = "Parents"
	const web = "Rename -> DetachWeb"
	return c.protocol("WorktreeGraph", "./internal/integration", []mutation{
		{"recursive", parents, "Rename", chain + "web"},
		{"cascade", parents, web, chain + "web"},
		{"flatten", parents, web + " -> DetachDocs", chain + "web"},
		{"moveChild", parents, "Rename -> DetachDocs -> DetachWeb", chain + "docs"},
	}, "TestMissingWorktreeBaseHoldsOnlyDependentStack", "TestDependentWorktreeHoldsActiveSession")
}

func (c checker) undoTransfer() error {
	const fixture = "TestUndoOwnershipConflict/"
	const authority = "StillAuthorized"
	return c.protocol("UndoTransfer", "./internal/engine", []mutation{
		{"ignoreAbsent", authority, "Inspect -> Claim -> Publish", fixture + "claim"},
		{"ignorePresent", authority, "Inspect -> Replace -> Publish", fixture + "replace"},
		{"ignoreEdge", authority, "Inspect -> Untrack -> Publish", fixture + "parent"},
	})
}

func (c checker) progress() error {
	for _, model := range []string{"OwnershipProgress", "RepairProgress", "RecoveryProgress", "CleanupProgress", "RestackProgress", "AbortRetryProgress"} {
		if _, err := c.run(check{model: model, fault: noFault}); err != nil {
			return err
		}
		if _, err := c.run(check{model: model, fault: "stall", violation: progressProperty}); err != nil {
			return err
		}
	}
	return nil
}

func (c checker) undoIgnored() error {
	const fixture = "TestUndoIgnoredFiles/"
	return c.protocol("UndoIgnored", "./internal/integration", []mutation{
		{"overwriteIgnored", "KeepFile", "Inspect -> Checkout", fixture + "checkout"},
		{"skipSaved", "KeepFile", "Inspect -> Checkout -> Publish -> Reset", fixture + "reset"},
	}, fixture+"unrelated")
}
