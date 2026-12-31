# Checking restack with TLA+

Run the same check as Trib from the repository root.

```sh
bash scripts/with-tools.sh go python3 formal/check.py
```

You need Git, Python 3 and mise. The first run installs a pinned Java runtime
and caches a checksum-verified TLC jar. Ordinary Go tests need neither.

## What the check covers

[Restack.tla](../formal/Restack.tla) starts after successful preparation of
`main → a → b → c`. A linked worktree holds `b`. TLC explores one competing
commit on `c`, one metadata edit on `a`, one file save in `b` and cancellation
between publishing `b` and refreshing its checkout. The save can overlap an
incoming change or affect an unrelated file.

The model treats a conditional ref transaction as atomic. It splits worktree
inspection, the last safety check, publication and checkout into separate steps.
A hold leaves the branch and its descendants untouched. A collision after
the last check can stop the run with the refs moved and the file intact.
The model assumes Git's two-tree checkout semantics. It does not model writes
inside a Git operation, process crashes, replay content or other stack shapes.

## Reading failures

The unmodified model must satisfy every invariant. A separate run must reach
a successful restack. Each fault below must violate the named invariant.
The runner checks TLC's action order against the interruptions available in
the Go fixtures, runs those tests on the real implementation and verifies
the individual subtests passed.

| Fault | Expected violation | What the Go test protects |
| --- | --- | --- |
| `lateTip` | `KeepCommit` | A commit after validation cannot become the expected tip for an older replay. |
| `noLease` | `KeepMetadata` | A concurrent metadata write rejects the ref transaction. |
| `noRecheck` | `HoldDirty` | A save before the last worktree check holds the branch. |
| `hardReset` | `KeepSave` | A save after publication survives checkout. |

[Replay.tla](../formal/Replay.tla) checks the other direction. The Go fixture
records successful branch updates and saves, then reads the file and refs
back. Replay infers preflight and initial inspection before the first event,
the final check before publishing `b`, and checkout after any save injected
by that publication. It also checks reported holds and errors. Adding a
child update after a hold or reporting a lost edit must fail replay.

When a schedule changes, compare the trace with the Go calls before updating
the mapping in [check.py](../formal/check.py). Add an injection point if the
fixture cannot reproduce the order. Keep the failing schedule as a Go test.
