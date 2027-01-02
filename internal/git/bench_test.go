package git_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getstackit/stackit/internal/git"
)

// benchRepo holds a temp repo used by benchmarks. The repo is initialized with
// a baseline configuration that avoids global git config (so numbers are
// reproducible across machines) and a runner pointed at it.
type benchRepo struct {
	dir    string
	runner git.Runner
}

// newBenchRepo creates a temp git repo with `commits` commits on main and
// `branches` extra branches each carrying one additional commit off main.
// Returns a runner pointed at the repo. Cleanup is registered via b.Cleanup.
//
// The repo is created fresh per benchmark to avoid cross-bench state leakage;
// b.ResetTimer is the caller's responsibility after any per-iteration setup.
func newBenchRepo(b *testing.B, commits, branches int) *benchRepo {
	b.Helper()
	dir := b.TempDir()

	runGit := func(args ...string) {
		b.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
		if out, err := cmd.CombinedOutput(); err != nil {
			b.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}

	if err := exec.Command("git", "-c", "init.defaultBranch=main", "init", dir, "-b", "main").Run(); err != nil {
		b.Fatalf("git init failed: %v", err)
	}
	runGit("config", "user.name", "Bench User")
	runGit("config", "user.email", "bench@example.com")

	writeAndCommit := func(name, content, message string) {
		b.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			b.Fatalf("write %s: %v", name, err)
		}
		runGit("add", name)
		runGit("commit", "-m", message)
	}

	writeAndCommit("seed.txt", "seed", "initial commit")
	for i := 1; i < commits; i++ {
		writeAndCommit("seed.txt", fmt.Sprintf("seed-%d", i), fmt.Sprintf("commit %d", i))
	}

	for i := range branches {
		name := fmt.Sprintf("branch-%d", i)
		runGit("checkout", "-b", name)
		writeAndCommit(fmt.Sprintf("file-%d.txt", i), fmt.Sprintf("branch %d content", i), fmt.Sprintf("branch %d", i))
		runGit("checkout", "main")
	}

	runner := git.NewRunnerWithPath(dir, nil)
	return &benchRepo{dir: dir, runner: runner}
}

// runGit shells out a git command in the bench repo, failing the bench on error.
func (br *benchRepo) runGit(b *testing.B, args ...string) {
	b.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = br.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		b.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// BenchmarkGetRecentCommits measures the cost of walking N recent commits via
// `git log --format=...`.
func BenchmarkGetRecentCommits(b *testing.B) {
	for _, count := range []int{50, 200} {
		b.Run(fmt.Sprintf("count=%d", count), func(b *testing.B) {
			br := newBenchRepo(b, count+5, 0)
			for b.Loop() {
				if _, err := br.runner.GetRecentCommits(b.Context(), "main", count); err != nil {
					b.Fatalf("GetRecentCommits: %v", err)
				}
			}
		})
	}
}

// BenchmarkGetRevision measures a single branch revision lookup, which resolves
// fresh via `git rev-parse` on every call.
func BenchmarkGetRevision(b *testing.B) {
	br := newBenchRepo(b, 5, 1)
	for b.Loop() {
		if _, err := br.runner.ReadRevisions(b.Context(), "branch-0").One(); err != nil {
			b.Fatalf("GetRevision: %v", err)
		}
	}
}

// BenchmarkReadAncestry models restack planning with resolved branch tips.
func BenchmarkReadAncestry(b *testing.B) {
	const branches = 20
	br := newBenchRepo(b, branches*4+1, 0)
	out, err := br.runner.Run(b.Context(), "rev-list", "HEAD")
	if err != nil {
		b.Fatal(err)
	}
	tips := strings.Fields(out)
	for _, depth := range []int{1, 4} {
		b.Run(fmt.Sprintf("depth=%d", depth), func(b *testing.B) {
			ranges := make([]git.RevRange, branches)
			for i := range ranges {
				ranges[i] = git.RevRange{Base: tips[(i+1)*depth], Head: tips[i*depth]}
			}
			for b.Loop() {
				results := br.runner.ReadAncestry(b.Context(), ranges...)
				for _, rr := range ranges {
					if ok, err := results.Get(rr.String()); err != nil || !ok {
						b.Fatalf("%s: ancestor=%t, err=%v", rr, ok, err)
					}
				}
			}
		})
	}
}

// BenchmarkCommitRangeMetadata compares the replay metadata reads with their
// former per-field subprocess path over the same 20-commit range.
func BenchmarkCommitRangeMetadata(b *testing.B) {
	for _, batch := range []bool{false, true} {
		b.Run(fmt.Sprintf("batch=%t", batch), func(b *testing.B) {
			br := newBenchRepo(b, 21, 0)
			ctx := b.Context()
			rr := git.RevRange{Base: "main~20", Head: "main"}
			for b.Loop() {
				if batch {
					if _, err := br.runner.ReadCommitRanges(ctx, rr).One(); err != nil {
						b.Fatal(err)
					}
					continue
				}
				commits, err := br.runner.ReadCommitNodes(ctx, rr).One()
				if err != nil {
					b.Fatal(err)
				}
				for _, sha := range commits {
					for _, format := range []string{"%P", "%an", "%ae", "%aI", "%B"} {
						if _, err := br.runner.Run(ctx, "log", "-1", "--format="+format, sha.SHA); err != nil {
							b.Fatal(err)
						}
					}
				}
			}
		})
	}
}

// BenchmarkReadRevisions measures bulk revision resolution, batching all
// branches into a single `git rev-parse` invocation rather than N parallel
// subprocesses.
func BenchmarkReadRevisions(b *testing.B) {
	const branches = 20
	br := newBenchRepo(b, 5, branches)
	names := make([]string, branches)
	for i := range names {
		names[i] = fmt.Sprintf("branch-%d", i)
	}
	for b.Loop() {
		if _, errs := br.runner.ReadRevisions(b.Context(), names...).ValuesAndErrors(); len(errs) > 0 {
			b.Fatalf("ReadRevisions: %v", errs[0])
		}
	}
}

// BenchmarkReadRevisionsMissing compares the previous individual fallback
// with the batched fallback for a mix of valid and unpublished branch refs.
func BenchmarkReadRevisionsMissing(b *testing.B) {
	for _, batch := range []bool{false, true} {
		b.Run(fmt.Sprintf("batch=%t", batch), func(b *testing.B) {
			br := newBenchRepo(b, 1, 0)
			names := make([]string, 1, 31)
			names[0] = "main"
			for i := range 30 {
				names = append(names, fmt.Sprintf("origin/unpublished-%d", i))
			}
			for b.Loop() {
				if batch {
					got, errs := br.runner.ReadRevisions(b.Context(), names...).ValuesAndErrors()
					if len(got) != 1 || len(errs) != 30 {
						b.Fatalf("unexpected results: %v, %v", got, errs)
					}
					continue
				}
				if _, err := br.runner.Run(b.Context(), append([]string{"rev-parse"}, names...)...); err == nil {
					b.Fatal("expected missing refs")
				}
				for i, name := range names {
					_, err := br.runner.ReadRevisions(b.Context(), name).One()
					if (err != nil) != (i > 0) {
						b.Fatalf("unexpected error for %s: %v", name, err)
					}
				}
			}
		})
	}
}

// BenchmarkGetMergeBase exercises the merge-base API, implemented as a single
// `git merge-base <a> <b>` invocation.
func BenchmarkGetMergeBase(b *testing.B) {
	br := newBenchRepo(b, 30, 2)
	for b.Loop() {
		if _, err := br.runner.GetMergeBase(b.Context(), "branch-0", "branch-1"); err != nil {
			b.Fatalf("GetMergeBase: %v", err)
		}
	}
}

// BenchmarkIsAncestor exercises ancestry checks. Phase 2 replaces
// commit.IsAncestor with `git merge-base --is-ancestor` (cheap plumbing).
func BenchmarkIsAncestor(b *testing.B) {
	br := newBenchRepo(b, 30, 1)
	ancestorSHA, err := br.runner.Run(b.Context(), "rev-parse", "main~5")
	if err != nil {
		b.Fatalf("resolve ancestor sha: %v", err)
	}
	descendantSHA, err := br.runner.Run(b.Context(), "rev-parse", "main")
	if err != nil {
		b.Fatalf("resolve descendant sha: %v", err)
	}
	for b.Loop() {
		if _, err := br.runner.IsAncestor(b.Context(), ancestorSHA, descendantSHA); err != nil {
			b.Fatalf("IsAncestor: %v", err)
		}
	}
}

// BenchmarkHasStagedChanges exercises the pre-commit guard path
// (`git diff --cached --quiet`).
func BenchmarkHasStagedChanges(b *testing.B) {
	br := newBenchRepo(b, 5, 0)
	for b.Loop() {
		if _, err := br.runner.HasStagedChanges(b.Context()); err != nil {
			b.Fatalf("HasStagedChanges: %v", err)
		}
	}
}

// BenchmarkHasStagedChanges_LargeTree measures the diff-quiet check on a tree
// with many untracked files. `git diff --cached --quiet` short-circuits on
// exit code, so the untracked count should not blow up the cost.
func BenchmarkHasStagedChanges_LargeTree(b *testing.B) {
	br := newBenchRepo(b, 5, 0)
	for i := range 1000 {
		path := filepath.Join(br.dir, fmt.Sprintf("untracked-%04d.txt", i))
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			b.Fatalf("write untracked: %v", err)
		}
	}
	for b.Loop() {
		if _, err := br.runner.HasStagedChanges(b.Context()); err != nil {
			b.Fatalf("HasStagedChanges: %v", err)
		}
	}
}

// BenchmarkStageAll measures the cost of `git add -A`.
func BenchmarkStageAll(b *testing.B) {
	iter := 0
	for b.Loop() {
		b.StopTimer()
		br := newBenchRepo(b, 5, 0)
		path := filepath.Join(br.dir, "new.txt")
		if err := os.WriteFile(path, fmt.Appendf(nil, "iter-%d", iter), 0o600); err != nil {
			b.Fatalf("write: %v", err)
		}
		iter++
		b.StartTimer()

		if err := br.runner.StageAll(b.Context()); err != nil {
			b.Fatalf("StageAll: %v", err)
		}
	}
}

// BenchmarkGetConfig measures single-key config reads via `git config --get`.
func BenchmarkGetConfig(b *testing.B) {
	br := newBenchRepo(b, 1, 0)
	br.runGit(b, "config", "stackit.bench.key", "bench-value")
	for b.Loop() {
		if _, err := br.runner.GetConfig(b.Context(), "stackit.bench.key"); err != nil {
			b.Fatalf("GetConfig: %v", err)
		}
	}
}

// BenchmarkSetConfig measures config writes. Today this is read-modify-write
// of the parsed config file; Phase 5 swaps in `git config <key> <value>`.
func BenchmarkSetConfig(b *testing.B) {
	br := newBenchRepo(b, 1, 0)
	iter := 0
	for b.Loop() {
		if err := br.runner.SetConfig("stackit.bench.iter", fmt.Sprintf("v%d", iter)); err != nil {
			b.Fatalf("SetConfig: %v", err)
		}
		iter++
	}
}

// BenchmarkCreateBlob measures single-blob writes. Today these go through
// repo.Storer.SetEncodedObject (in-process). Phase 6 swaps in
// `git hash-object -w --stdin`. Expect a regression for singletons offset by
// batched writes for stack-wide metadata.
func BenchmarkCreateBlob(b *testing.B) {
	for _, size := range []int{256, 4096} {
		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			br := newBenchRepo(b, 1, 0)
			content := make([]byte, size)
			for i := range content {
				content[i] = byte('a' + (i % 26))
			}
			s := string(content)
			for b.Loop() {
				if _, err := git.One(br.runner.CreateBlobs(b.Context(), s)); err != nil {
					b.Fatalf("CreateBlob: %v", err)
				}
			}
		})
	}
}

// BenchmarkCreateBlobs_Sequential simulates the original metadata-flush
// pattern: one CreateBlob per branch in a loop. Each call is its own
// subprocess.
func BenchmarkCreateBlobs_Sequential(b *testing.B) {
	for _, n := range []int{1, 10, 50} {
		b.Run(fmt.Sprintf("blobs=%d", n), func(b *testing.B) {
			br := newBenchRepo(b, 1, 0)
			iter := 0
			for b.Loop() {
				for j := range n {
					content := fmt.Sprintf("blob-iter-%d-idx-%d", iter, j)
					if _, err := git.One(br.runner.CreateBlobs(b.Context(), content)); err != nil {
						b.Fatalf("CreateBlob: %v", err)
					}
				}
				iter++
			}
		})
	}
}

// BenchmarkCreateBlobs exercises the optimized batched path used by
// MarkBranchesForPRBodyUpdate and transaction commits — temp-file staging
// plus a single `git hash-object -w --stdin-paths` invocation.
func BenchmarkCreateBlobs(b *testing.B) {
	for _, n := range []int{1, 10, 50} {
		b.Run(fmt.Sprintf("blobs=%d", n), func(b *testing.B) {
			br := newBenchRepo(b, 1, 0)
			iter := 0
			for b.Loop() {
				contents := make([]string, n)
				for j := range n {
					contents[j] = fmt.Sprintf("blob-iter-%d-idx-%d", iter, j)
				}
				if _, err := br.runner.CreateBlobs(b.Context(), contents...); err != nil {
					b.Fatalf("CreateBlobs: %v", err)
				}
				iter++
			}
		})
	}
}

// BenchmarkReadObjects measures blob reads. Phase 6 swaps in `git cat-file blob`.
func BenchmarkReadObjects(b *testing.B) {
	br := newBenchRepo(b, 1, 0)
	sha, err := git.One(br.runner.CreateBlobs(b.Context(), "read-bench-content"))
	if err != nil {
		b.Fatalf("CreateBlob: %v", err)
	}
	for b.Loop() {
		if _, err := git.ObjectContent(br.runner.ReadObjects(b.Context(), sha)); err != nil {
			b.Fatalf("ReadObjects: %v", err)
		}
	}
}

// BenchmarkParallelGetRevision measures the parallel-resolution path: N
// goroutines resolving distinct branch names concurrently. Each call spawns its
// own `git rev-parse` subprocess and there's no process-wide lock in the runner.
func BenchmarkParallelGetRevision(b *testing.B) {
	const branches = 20
	br := newBenchRepo(b, 5, branches)
	names := make([]string, branches)
	for i := range names {
		names[i] = fmt.Sprintf("branch-%d", i)
	}

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			name := names[i%branches]
			i++
			if _, err := br.runner.ReadRevisions(b.Context(), name).One(); err != nil {
				b.Fatalf("GetRevision: %v", err)
			}
		}
	})
}

// BenchmarkParallelGetMergeBase mirrors BenchmarkParallelGetRevision for
// merge-base. `git merge-base` is parallel-safe — each call spawns its own
// subprocess and there's no process-wide lock in the runner.
func BenchmarkParallelGetMergeBase(b *testing.B) {
	br := newBenchRepo(b, 30, 4)
	pairs := [][2]string{
		{"branch-0", "branch-1"},
		{"branch-1", "branch-2"},
		{"branch-2", "branch-3"},
		{"branch-3", "branch-0"},
	}

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			p := pairs[i%len(pairs)]
			i++
			if _, err := br.runner.GetMergeBase(b.Context(), p[0], p[1]); err != nil {
				b.Fatalf("GetMergeBase: %v", err)
			}
		}
	})
}
