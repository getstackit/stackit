package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Resolve endpoints and read their parents together. Git caches replacement
// refs inside cat-file, so share the process across generations of one walk
// only. A later walk must see any intervening git replace or fetch.
func (r *runner) walkCommitNodes(ctx context.Context, ranges ...RevRange) ReadResults[commitWalk[CommitNode]] {
	fallback := func() ReadResults[commitWalk[CommitNode]] {
		return walkCommitRanges(r, ctx, nodeCodec, ranges...)
	}
	if len(ranges) < 2 || !r.canReadRawParents() {
		return fallback()
	}

	ids := make([]string, 0, 2*len(ranges))
	seen := make(map[string]bool)
	for _, rr := range ranges {
		for _, ref := range []string{rr.Head, rr.Base} {
			if !isHexSHA(ref) {
				return fallback()
			}
			if !seen[ref] {
				ids = append(ids, ref)
				seen[ref] = true
			}
		}
	}

	results, err := r.walkObjectParents(ctx, ranges, ids)
	if err != nil {
		return fallback()
	}
	return results
}

func (r *runner) walkObjectParents(ctx context.Context, ranges []RevRange, ids []string) (results ReadResults[commitWalk[CommitNode]], err error) {
	start := time.Now()
	defer func() {
		r.traceLog("git.cat-file", time.Since(start), err == nil, err, slog.String("cmd", "git cat-file --batch-command --buffer"))
	}()
	ctx, cancel := context.WithTimeout(ctx, DefaultCommandTimeout)
	defer cancel()
	var reader objectReader
	cmd := exec.CommandContext(ctx, gitBinary, "cat-file", "--batch-command", "--buffer")
	if err := reader.startCommand(cmd, r.getRepoRoot()); err != nil {
		return results, err
	}
	defer func() {
		if err != nil {
			cancel() // Git may still be writing responses to the pipe.
		}
		reader.Close()
	}()
	known, err := reader.readNodeTips(ctx, ids)
	if err != nil {
		return results, err
	}
	var revs ReadResults[string]
	for _, sha := range ids {
		revs.Set(sha+"^{commit}", sha)
	}
	results = walkResolvedRanges(ctx, ranges, revs, known, reader.readNodeTips)
	return results, errors.Join(results.Errs()...)
}

// Shallow boundaries and grafts override the parents stored in commit objects.
// Check once per walk since a fetch can change these between calls.
func (r *runner) canReadRawParents() bool {
	for _, key := range []string{"GIT_SHALLOW_FILE", "GIT_GRAFT_FILE", "GIT_DIR", "GIT_COMMON_DIR"} {
		if _, set := os.LookupEnv(key); set {
			return false
		}
	}
	dir := GetGitCommonDir(r.getRepoRoot())
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	for _, name := range []string{"shallow", "info/grafts"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func (r *objectReader) readNodeTips(ctx context.Context, shas []string) (map[string]CommitNode, error) {
	if err := ctx.Err(); err != nil || len(shas) == 0 {
		return nil, err
	}
	// Buffer requests until flush so Git never blocks on a full output
	// pipe while we're still sending a wide generation of requests.
	var batch strings.Builder
	for _, sha := range shas {
		batch.WriteString("contents " + sha + "\n")
	}
	batch.WriteString("flush\n")
	if _, err := io.WriteString(r.stdin, batch.String()); err != nil {
		return nil, err
	}
	nodes := make(map[string]CommitNode, len(shas))
	for _, sha := range shas {
		content, id, found, err := r.readTypedResponse(sha, "commit")
		if err != nil {
			return nil, err
		}
		parents, ok := commitParents(content)
		if !found || id != sha || !ok {
			return nil, fmt.Errorf("expected commit %s", sha)
		}
		nodes[sha] = CommitNode{SHA: sha, Parents: parents}
	}
	return nodes, nil
}

// Only accept canonical commit headers. Let Git interpret anything else.
func commitParents(content string) ([]string, bool) {
	tree, rest, ok := strings.Cut(content, "\n")
	treeID, hasTree := strings.CutPrefix(tree, "tree ")
	if !ok || !hasTree || !isHexSHA(treeID) {
		return nil, false
	}
	var parents []string
	for strings.HasPrefix(rest, "parent ") {
		var parent string
		parent, rest, ok = strings.Cut(rest[len("parent "):], "\n")
		if !ok || len(parent) != len(treeID) || !isHexSHA(parent) {
			return nil, false
		}
		// Don't retain the entire commit message for each parent.
		parents = append(parents, strings.Clone(parent))
	}
	return parents, strings.HasPrefix(rest, "author ")
}
