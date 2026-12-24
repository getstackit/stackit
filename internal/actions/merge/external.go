package merge

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/pr"
)

// Candidate is the published identity, including any recoverable partial state.
type Candidate struct {
	pr.Revision
	PR  git.PRNumber `json:"pr,omitempty"`
	URL string       `json:"url,omitempty"`
}

// ExternalResult is the v1 response shared by external queue operations.
type ExternalResult struct {
	Previous        *Candidate  `json:"previous,omitempty"`
	PreviousMembers []pr.Member `json:"previous_members,omitempty"`
	Action          string      `json:"action,omitempty"`
	Conflicts       []string    `json:"conflicts,omitempty"`
	Successor       string      `json:"successor,omitempty"`

	TrunkHead   string         `json:"trunk_head,omitempty"`
	UtilityHead string         `json:"utility_head,omitempty"`
	Queue       string         `json:"queue,omitempty"`
	PRState     string         `json:"pr_state,omitempty"`
	Command     string         `json:"command,omitempty"`
	Results     []MemberResult `json:"results,omitempty"`
	pr.Preparation
	State         string       `json:"state"`
	Consolidation *Candidate   `json:"consolidation,omitempty"`
	Reused        bool         `json:"reused"`
	Warnings      []string     `json:"warnings"`
	Code          string       `json:"code,omitempty"`
	Message       string       `json:"message,omitempty"`
	Retryable     bool         `json:"retryable"`
	MemberPR      git.PRNumber `json:"member_pr,omitempty"`
}

// External runs a single handoff operation. There is deliberately no merge
// method or wait option on this executor.
type External struct {
	deps   Deps
	client github.Client
	git    git.Runner
	remote string
	repo   string
	Result ExternalResult
}

// NewExternal checks both Git endpoints before trusting GitHub's PR numbers.
func NewExternal(ctx context.Context, d Deps) (*External, error) {
	if err := d.requireGitHub(); err != nil {
		return nil, err
	}
	e := &External{deps: d, client: d.GitHub(), git: git.NewRunnerWithPath(d.RepoRoot, nil), remote: d.Engine.GetRemote(ctx)}
	e.repo = e.client.Repo().String()
	for _, args := range [][]string{{"remote", "get-url", e.remote}, {"remote", "get-url", "--push", "--all", e.remote}} {
		raw, err := e.git.Run(ctx, args...)
		if err != nil {
			return nil, err
		}
		remote, err := git.ParseRemoteRepository(raw)
		if err != nil || strings.Contains(raw, "\n") || !strings.EqualFold(remote.Host+"/"+remote.Owner+"/"+remote.Name, "github.com/"+e.repo) {
			return nil, errors.New("fetch and push remotes must match the GitHub repository")
		}
	}
	return e, nil
}

func (e *External) start(ctx context.Context) error {
	e.Result = ExternalResult{Preparation: pr.Preparation{Version: 1, Repository: "github.com/" + e.repo, Base: pr.Revision{Branch: e.deps.Engine.Trunk().Name()}}, Warnings: []string{}, Code: "invalid_selection"}
	shallow, err := e.git.Run(ctx, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if shallow != "false" {
		return errors.New("fetch complete history with git fetch --unshallow first")
	}
	return nil
}

func (e *External) matches(p *github.PullRequestInfo, m pr.Member) bool {
	return p != nil && p.Number == m.PR && p.Head == m.Branch && p.HeadSHA == m.SHA && p.Base == m.Base &&
		strings.EqualFold(e.repo, p.HeadRepo) && strings.EqualFold(e.repo, p.BaseRepo)
}

// readCandidate binds the record to the actual Git object. The first and
// second parents must be exactly the captured trunk and selected stack tip.
func (e *External) readCandidate(ctx context.Context, c Candidate) (pr.Preparation, error) {
	var empty pr.Preparation
	if !pr.FullOID(c.SHA) {
		return empty, errors.New("expected a full commit ID")
	}
	raw, err := e.git.Run(ctx, "--no-replace-objects", "show", "-s", "--format=%H %P %T%n%B", c.SHA)
	if err != nil {
		return empty, err
	}
	header, msg, _ := strings.Cut(raw, "\n")
	p, err := pr.ParsePreparation(msg)
	if err != nil {
		return empty, err
	}
	if p.Repository != e.Result.Repository || p.Base.Branch != e.Result.Base.Branch || p.UtilityBranch() != c.Branch {
		return empty, errors.New("preparation repository, target or utility branch mismatch")
	}
	tree, err := e.mergeTree(ctx, p)
	if err != nil {
		return empty, err
	}
	tip := p.Members[len(p.Members)-1].SHA
	if header != strings.Join([]string{c.SHA, p.Base.SHA, tip, tree}, " ") {
		return empty, errors.New("candidate parents or tree do not match preparation")
	}
	return p, nil
}

func (e *External) mergeTree(ctx context.Context, p pr.Preparation) (string, error) {
	for i, m := range p.Members {
		if _, err := e.git.Run(ctx, "check-ref-format", "refs/heads/"+m.Branch); err != nil {
			return "", err
		}
		if i > 0 {
			prev := p.Members[i-1]
			if prev.SHA == m.SHA {
				return "", fmt.Errorf("empty member %s", m.Branch)
			}
			if _, err := e.git.Run(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", prev.SHA, m.SHA); err != nil {
				return "", fmt.Errorf("%s must contain %s: %w", m.Branch, prev.Branch, err)
			}
		}
	}
	tip := p.Members[len(p.Members)-1].SHA
	tree, err := e.git.Run(ctx, "--no-replace-objects", "merge-tree", "--write-tree", p.Base.SHA, tip)
	if err != nil {
		return "", fmt.Errorf("cannot cleanly merge %s into %s: %w", tip, p.Base.SHA, err)
	}
	return tree, nil
}

func (e *External) refs(ctx context.Context, names ...string) (map[string]string, error) {
	raw, err := e.git.Run(ctx, append([]string{"ls-remote", "--refs", e.remote}, names...)...)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for line := range strings.SplitSeq(raw, "\n") {
		if sha, name, ok := strings.Cut(line, "\t"); ok {
			refs[name] = sha
		}
	}
	return refs, nil
}

// Fetch only objects. In particular, don't apply the remote's configured
// refspecs to the developer's branches or overwrite FETCH_HEAD.
func (e *External) fetch(ctx context.Context, refs ...string) error {
	if len(refs) == 0 {
		return nil
	}
	_, err := e.git.Run(ctx, append([]string{"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", e.remote}, refs...)...)
	return err
}

func headRef(name string) string { return "refs/heads/" + name }

func (e *External) trunk(ctx context.Context) (string, error) {
	name := headRef(e.Result.Base.Branch)
	refs, err := e.refs(ctx, name)
	if err != nil {
		return "", err
	}
	if refs[name] == "" {
		return "", fmt.Errorf("missing remote trunk %s", name)
	}
	return refs[name], e.fetch(ctx, name)
}
