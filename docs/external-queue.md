# Shipping through an external merge queue

Use this workflow for a linear stack of open, non-draft PRs in one GitHub.com
repository. The queue owns approval policy, testing against current trunk,
submission, withdrawal and landing. Stackit never asks GitHub to merge or
enable automerge in this mode. Ordinary `ship --wait=false` enables automerge.

## Prepare in the developer clone

Use a full clone with Stackit initialized, submitted branches, Git supporting
`merge-tree --write-tree` and an atomic-push remote. Authenticate Git and
GitHub with access to the same repository. Both fetch and push URLs must
identify that repository. Use a writable checkout with a Git author identity.

```sh
stackit merge ship --branch docs/confidence --prepare-only --dry-run --json --no-interactive
stackit merge ship --branch docs/confidence --prepare-only --yes --json --no-interactive > prepared.json
```

Check the exit code before reading the result. Omit `--branch` to select the
current branch. Stackit follows its ancestors to trunk, skipping an empty
worktree anchor. Siblings and descendants stay out of the selection. Verify
that the ordered PR numbers, bases and heads are the ones you intend to ship.
Resolve conflicts or stale branches locally and resubmit before trying again.
The flags `--wait` (including `--wait=false`), `--force`, `--method`, `--scope`,
`--stacks` and `--skip-local-ci` are incompatible with preparation.

The dry run validates the selection and computes a clean merge without
publishing refs. It can fetch objects and write tree objects. Preparation
uses Git plumbing to build a two-parent commit from the remote trunk and
selected tip, leaving the index, checkout and working files alone. Each
intermediate tip must be an ancestor of the next. One atomic push creates
the utility branch, its Stackit metadata and the member lock associations.
The consolidation PR targets trunk. Stackit adds an advisory notice to each
original without changing its head or base.

## Consume the response

Each `--json` command writes one JSON object and a newline to stdout.
Diagnostics go to stderr. JSON disables confirmation prompts. Pass `--yes`
for mutations in JSON or noninteractive mode. Interactive users can omit
both flags and review the confirmation.

The [prepared response](examples/external-prepared.json) comes from a real
six-member Git fixture with a local bare remote and fake GitHub identities.
It shows recovery after a lost creation response. Treat OIDs as opaque
strings and PR numbers as integers. Allow additional fields.

| State | Caller action |
| --- | --- |
| `planned` | Inspect the captured base and ordered members. No PR is created. |
| `prepared` | Persist the entire result. Independently verify the candidate and members before submitting one queue request. |
| `finalized` | Inspect `results` for preserved or previously closed members. |
| `aborted` | The preparation has been withdrawn and reconciled. Source PRs remain intact. |
| `error` | Exit is nonzero. Read `code`, `message`, `retryable`, optional `member_pr`, `consolidation` and `results`. |

The queue should recheck repository, PR identities, branch edges, revisions
and reviews immediately before landing. Treat the record as a membership
claim. A pending review does not authorize landing. Preserve the exact
prepared commit in trunk history. A queue merge commit is supported.
Squashing or rebasing the candidate prevents finalization.

## Finalize from a fresh clone

Use a full authenticated clone with the same trunk configuration. No local
Stackit branch metadata or utility branch is required. Without initialization,
the project trunk setting applies, defaulting to `main`.

```sh
number=$(jq -er '.consolidation.pr' prepared.json)
head=$(jq -er '.consolidation.sha' prepared.json)
stackit merge finalize --pr "$number" --head "$head" --yes --json --no-interactive
```

Stackit checks the PR head and base and verifies ancestry from freshly fetched
remote trunk. It can recover membership after the queue deletes the utility
branch. To inspect the landed record manually, fetch trunk and read the
`Stackit-Preparation` trailer from the exact prepared SHA.

```sh
git fetch origin main
git merge-base --is-ancestor "$head" origin/main &&
  git show -s --format='%(trailers:key=Stackit-Preparation,valueonly)' "$head" | jq .
```

The v1 trailer is canonical compact JSON with `version`, `repository`,
`base` and ordered `members` from the response. The commit keeps the usual
stack trailers. The utility name hashes the record with the base SHA blank,
so a normal trunk advance allows reuse of the original candidate and base.
The candidate SHA comes from Git and the PR number from GitHub. The utility
metadata records the prepared SHA and subsequently the PR number.

After proving ancestry, Stackit adds a landing notice above the author’s
text on matching member PRs and closes those still open. The notice links
the exact prepared commit included on trunk. GitHub may already have
merged or closed some members. Per-member actions include
`closed`, `already_merged`, `already_closed`, `preserved_changed`, `preserved`
and `failed`. GitHub checks and body or state updates are separate requests.
Avoid concurrent edits during cleanup. Run `stackit sync --restack` in the
developer clone for local branch cleanup and descendant restacking.

## Recover or withdraw

- For `incomplete_preparation` with `retryable: true`, repeat the identical
  preparation. The same candidate can recover after branch publication,
  PR creation or a lost response. Check for an existing queue request before
  enqueueing a reused PR.
- For `not_landed`, wait for ancestry to be established. For
  `cleanup_incomplete`, retry the same reconciliation to finish missing
  actions. Never repeat a landing to fix cleanup.
- For `member_changed`, `already_preparing` or `head_mismatch`, inspect the
  previous candidate and the queue first. Never substitute an unexpected
  head or force-push a replacement.
- **Withdraw the request in the external queue and confirm it is inactive
  before aborting.** Stackit cannot verify withdrawal. A timeout or failed
  check alone is insufficient.

```sh
stackit merge abort --pr "$number" --head "$head" --yes --json --no-interactive
```

If publication stopped before a PR existed, use the returned utility branch
and SHA with `merge abort --branch "$utility" --head "$head" --yes --json`.
Abort refuses landed work. It closes only the matching utility PR, removes
owned notices on unchanged open members and releases matching locks.
It retains the utility branch and marks its metadata closed. A closed
candidate blocks silent republication of that identical selection. Prepare
a new revision after updating the stack. Repeating abort is safe.

## Inspect a preparation

From a full clone, run `stackit merge status --pr "$number" --json` or
`stackit merge status --branch "$member" --json`. Member lookup follows
the remote lock. After cleanup use the PR number. A utility branch also
works if publication stopped before PR creation. Inspection fetches objects
without updating tracking refs. Compare each pinned SHA with its remote
head and check which members still have locks or need closing.

Queue state is unknown. Verify withdrawal separately before using the
reported abort command. Abort retains the utility ref for recovery. Only
consider deleting it once the queue is inactive, cleanup has finished and
the remote ref still matches the recorded SHA. Use an explicit Git lease
on that exact SHA. Investigate any moved ref and leave it intact.

## Refresh an existing preparation

In the developer clone with the submitted member branches, preview the
original PR and full SHA before making changes.

```sh
stackit merge refresh --pr "$number" --head "$head" --dry-run --json --no-interactive
```

A clean trunk advance with unchanged members returns `action=reuse` and
keeps the original PR, head and captured base. For conflicts, withdraw
the exact request, resolve on the source stack, test, submit the corrected
members and preview again. Compare `previous_members` with `members`.
Refresh requires the same ordered PRs, branches and targets.

A changed SHA changes the v1 utility name. For `action=replace`, confirm
the old request has been withdrawn or was never active before running

```sh
stackit merge refresh --pr "$number" --head "$head" --withdrawn --yes --json --no-interactive
```

The flag attests to withdrawal for that exact pair. Stackit cannot query
the queue. It reserves one successor, links both PRs and closes the old
utility PR. Repeat the identical command after interruption. The response
includes `previous` and `consolidation`. Submit only the new identity to
the queue for fresh approval and checks. No approval is copied.
