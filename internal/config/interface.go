package config

import "github.com/getstackit/stackit/internal/github"

// Configurer is the interface for stackit configuration.
// The git-based GitConfig implements this interface.
type Configurer interface {
	// Initialization
	IsInitialized() bool

	// Trunk configuration
	Trunk() string
	AllTrunks() []string
	IsTrunk(branch string) bool

	// Branch naming
	BranchNamePattern() string
	GetBranchPattern() BranchPattern
	StackShape() string
	LinearStacks() bool

	// Submit settings
	SubmitFooter() bool
	SubmitDraft() bool
	SubmitWeb() string
	SubmitLabels() []string
	SubmitReviewers() []string
	SubmitAssignees() []string

	// GitHub integration settings
	GitHubStack() bool

	// Undo settings
	UndoStackDepth() int
	UndoEnabled() bool

	// Worktree settings
	WorktreeBasePath() string
	WorktreeAutoClean() bool

	// Merge settings
	MergeMethod() github.MergeMethod
	SetMergeMethod(method github.MergeMethod) error

	// CI settings
	CICommand() string
	CITimeout() int

	// Split settings
	SplitHunkSelector() string

	// Concurrency settings
	MaxConcurrency() int

	// Navigation settings
	NavigationWhen() string
	NavigationMarker() string
	NavigationLocation() string
	NavigationShowMerged() bool

	// Project config access (.stackit.yaml). Returns nil if unloaded.
	ProjectConfig() *ProjectConfig

	// Hook approvals
	ApprovedHooks(phase string) []string
	IsHookApproved(phase, command string) bool
	AddApprovedHook(phase, command string) error
}

// Ensure GitConfig implements the interface
var _ Configurer = (*GitConfig)(nil)
