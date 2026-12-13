package submit

import (
	"context"
	"errors"
	"fmt"

	"github.com/getstackit/stackit/internal/engine"
	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
)

type nativeStackSyncMode uint8

const (
	nativeStackSyncDisabled nativeStackSyncMode = iota
	nativeStackSyncConfigured
	nativeStackSyncExplicit
)

func (m nativeStackSyncMode) IsExplicit() bool {
	return m == nativeStackSyncExplicit
}

// nativeStackChain is one root-to-tip branch chain that GitHub can represent
// as a native Stack. A submit selection may contain several such chains.
type nativeStackChain struct {
	Root     engine.Branch
	Branches engine.Branches
}

type nativeStackChainSkip struct {
	Chain  nativeStackChain
	Reason error
}

func (s nativeStackChainSkip) Error() string {
	return fmt.Sprintf("native GitHub Stack rooted at %q: %v", s.Chain.Root.Name(), s.Reason)
}

// nativeStackSyncPlan keeps valid chains separate from components that cannot
// be represented by GitHub. This lets configured sync proceed for every
// eligible chain while still reporting invalid components individually.
type nativeStackSyncPlan struct {
	Eligible []nativeStackChain
	Skipped  []nativeStackChainSkip
}

func (p nativeStackSyncPlan) HasEligibleChains() bool {
	return len(p.Eligible) > 0
}

func nativeStackSyncModeFor(cfg Config, opts Options) nativeStackSyncMode {
	if opts.CreateGitHubStack {
		return nativeStackSyncExplicit
	}
	if opts.ConfigGitHubStack || cfg != nil && cfg.GitHubStack() {
		return nativeStackSyncConfigured
	}
	return nativeStackSyncDisabled
}

func publishGitHubStackMetadata(ctx context.Context, deps Deps, chains []nativeStackChain, handler Handler) error {
	var errs []error
	for _, chain := range chains {
		stack, pullRequests, action, err := createGitHubStackMetadata(ctx, deps, chain.Branches)
		if err != nil {
			errs = append(errs, fmt.Errorf("native GitHub Stack rooted at %q: %w", chain.Root.Name(), err))
			continue
		}
		handler.OnEvent(GitHubStackSyncedEvent{Number: stack.Number, PullRequests: pullRequests, Action: action})
	}
	return errors.Join(errs...)
}

// planNativeStackSync partitions the submitted forest and classifies every
// component. Singleton chains are intentionally ignored: GitHub requires at
// least two pull requests for a native Stack.
func planNativeStackSync(ctx context.Context, cfg Config, eng engine.StackNavigator, branches engine.Branches) (nativeStackSyncPlan, error) {
	if cfg == nil || !cfg.LinearStacks() {
		return nativeStackSyncPlan{}, errors.New("native GitHub Stack creation requires stack.shape=linear; run 'stackit config set stack.shape linear'")
	}

	chains := partitionGitHubStackChains(ctx, eng, branches)
	plan := nativeStackSyncPlan{Eligible: make([]nativeStackChain, 0, len(chains))}
	for _, chain := range chains {
		component := nativeStackChain{Root: chain[0], Branches: chain}
		switch {
		case len(chain) < github.MinStackPullRequests:
			continue
		case len(chain) > github.MaxStackPullRequests:
			plan.Skipped = append(plan.Skipped, nativeStackChainSkip{
				Chain:  component,
				Reason: fmt.Errorf("a GitHub Stack supports at most %d pull requests (got %d)", github.MaxStackPullRequests, len(chain)),
			})
			continue
		}
		if err := validateGitHubStackChain(ctx, eng, chain); err != nil {
			plan.Skipped = append(plan.Skipped, nativeStackChainSkip{Chain: component, Reason: err})
			continue
		}
		plan.Eligible = append(plan.Eligible, component)
	}
	return plan, nil
}

// partitionGitHubStackChains separates a submission's branches by the first
// selected ancestor. `submit --stack` from trunk intentionally includes every
// independent Stackit stack; GitHub needs those roots synchronized as distinct
// native Stacks rather than one invalid combined chain.
func partitionGitHubStackChains(ctx context.Context, eng engine.StackNavigator, branches engine.Branches) []engine.Branches {
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	selected := make(map[string]bool, len(branches))
	for _, branch := range branches {
		selected[branch.Name()] = true
	}

	chainsByRoot := make(map[string]int)
	chains := make([]engine.Branches, 0)
	for _, branch := range branches {
		root := branch
		for parentName := graph.Parent(root); selected[parentName]; parentName = graph.Parent(root) {
			root = eng.GetBranch(parentName)
		}

		index, ok := chainsByRoot[root.Name()]
		if !ok {
			index = len(chains)
			chainsByRoot[root.Name()] = index
			chains = append(chains, nil)
		}
		chains[index] = append(chains[index], branch)
	}
	return chains
}

// validateGitHubStackChain requires the submitted branches to form one
// contiguous chain, each stacked directly on the one before it. Branches arrive
// bottom-to-top from StackGraph.Range.
//
// A selected component with a fork cannot be represented as a native GitHub
// Stack. Independent roots are partitioned before this validation runs.
func validateGitHubStackChain(ctx context.Context, eng engine.StackNavigator, branches engine.Branches) error {
	graph := eng.Graph(ctx, engine.SortStrategyAlphabetical)
	trunk := eng.Trunk().Name()
	for i := 1; i < len(branches); i++ {
		parent := graph.Parent(branches[i])
		previous := branches[i-1].Name()
		if parent == previous {
			continue
		}
		if parent == trunk {
			return fmt.Errorf("branches %q and %q are in different stacks; native GitHub Stacks require a single linear chain", previous, branches[i].Name())
		}
		return fmt.Errorf("branch %q is stacked on %q, not on %q; native GitHub Stacks require a single linear chain", branches[i].Name(), parent, previous)
	}
	return nil
}

// createGitHubStackMetadata reconciles GitHub's native Stack resource after the
// normal submit flow has created or updated every PR in the selected chain.
func createGitHubStackMetadata(ctx context.Context, deps Deps, branches engine.Branches) (*github.StackInfo, []git.PRNumber, github.StackSyncAction, error) {
	if err := github.ValidateStackPullRequestCount(len(branches)); err != nil {
		return nil, nil, "", err
	}

	pullRequests := make([]git.PRNumber, 0, len(branches))
	for _, branch := range branches {
		pr, err := branch.PrInfo()
		if err != nil || pr == nil || pr.Number() == nil {
			return nil, nil, "", fmt.Errorf("branch %q has no submitted pull request", branch.Name())
		}
		pullRequests = append(pullRequests, *pr.Number())
	}

	client, err := deps.requireGitHub()
	if err != nil {
		return nil, nil, "", err
	}
	stackClient, ok := client.(github.StackClient)
	if !ok {
		return nil, nil, "", errors.New("GitHub Stack API is unavailable for this client")
	}

	remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
	defer cancel()
	stack, action, err := github.EnsureStack(remoteCtx, stackClient, pullRequests)
	if err != nil {
		return nil, nil, "", err
	}
	return stack, pullRequests, action, nil
}

// dissolveGitHubStack removes the native GitHub Stack containing pullRequest.
// GitHub's Stacks API has no endpoint that drops a single pull request, so
// unstacking the whole resource is the only way to free a PR's base branch.
func dissolveGitHubStack(ctx context.Context, deps Deps, pullRequest git.PRNumber) error {
	client, err := deps.requireGitHub()
	if err != nil {
		return err
	}
	stackClient, ok := client.(github.StackClient)
	if !ok {
		return errors.New("GitHub Stack API is unavailable for this client")
	}

	remoteCtx, cancel := git.WithRemoteOperationTimeout(ctx)
	defer cancel()

	stack, err := stackClient.FindStackByPullRequest(remoteCtx, pullRequest)
	if err != nil {
		return err
	}
	if stack == nil {
		return fmt.Errorf("pull request %d is not in a native GitHub Stack", pullRequest)
	}
	remainingPRs, err := stackClient.UnstackStack(remoteCtx, stack.Number)
	if err != nil {
		return err
	}
	if len(remainingPRs) == 0 {
		return nil
	}

	// GitHub refuses to unstack merged or queued pull requests, so a stack that
	// outlived one of its members never dissolves outright — and after any
	// member merges, that is the normal state. What actually gates the base
	// change is whether *this* pull request is still stacked, not whether the
	// stack is empty: the leftovers belong to PRs that have already landed.
	remaining, err := stackClient.FindStackByPullRequest(remoteCtx, pullRequest)
	if err != nil {
		return err
	}
	if remaining != nil {
		return fmt.Errorf("GitHub Stack #%d still holds pull request %d, which is merged or queued to merge", remaining.Number, pullRequest)
	}
	return nil
}
