package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/getstackit/stackit/internal/git"
	"github.com/getstackit/stackit/internal/github"
	"github.com/getstackit/stackit/internal/xslices"
)

// GitConfig provides typed access to stackit configuration stored in git config.
// This replaces the JSON-based config storage with native git config.
// Configuration follows a layered system: personal git config > team project config > defaults.
type GitConfig struct {
	repoRoot string
	store    *git.ConfigStore
	project  *ProjectConfig // Team config from .stackit.yaml for fallback
}

// LoadGitConfig loads configuration from git config.
// If JSON config exists and needs migration, it will be migrated automatically.
// This function does NOT load project config (.stackit.yaml) - use LoadGitConfigWithProject for that.
func LoadGitConfig(repoRoot string) (*GitConfig, error) {
	store := git.NewConfigStore(repoRoot)

	cfg := &GitConfig{
		repoRoot: repoRoot,
		store:    store,
	}

	// Check if we need to migrate from JSON
	if needsMigration(repoRoot) {
		if err := migrateFromJSON(repoRoot, store); err != nil {
			return nil, fmt.Errorf("config migration failed: %w", err)
		}
	}

	return cfg, nil
}

// LoadGitConfigWithProject loads configuration from git config with project config fallback.
// The layered system follows: personal git config > team project config (.stackit.yaml) > defaults.
func LoadGitConfigWithProject(repoRoot string) (*GitConfig, error) {
	cfg, err := LoadGitConfig(repoRoot)
	if err != nil {
		return nil, err
	}

	// Load project config for fallback
	project, err := LoadProjectConfig(repoRoot)
	if err != nil {
		return nil, fmt.Errorf("failed to load project config: %w", err)
	}

	cfg.project = project
	return cfg, nil
}

// IsInitialized checks if stackit has been initialized (trunk is set).
func (c *GitConfig) IsInitialized() bool {
	return c.store.Exists(KeyTrunk)
}

// ProjectConfig returns the loaded project config (.stackit.yaml) attached to
// this GitConfig, or nil if this instance was loaded without project fallback.
// Callers must not mutate the returned value.
func (c *GitConfig) ProjectConfig() *ProjectConfig {
	return c.project
}

// Trunk returns the primary trunk branch name.
// Priority: personal git config > team project config > default.
func (c *GitConfig) Trunk() string {
	// Check personal git config first
	trunk, _ := c.store.Get(KeyTrunk)
	if trunk != "" {
		return trunk
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasTrunk() {
		return c.project.Trunk
	}
	// Return default
	return DefaultTrunk
}

// SetTrunk sets the primary trunk branch name.
func (c *GitConfig) SetTrunk(trunk string) error {
	return c.store.Set(KeyTrunk, trunk)
}

// AllTrunks returns all configured trunk branches (primary + additional).
// Merges trunks from git config and project config (deduplicated).
func (c *GitConfig) AllTrunks() []string {
	trunks := []string{c.Trunk()}

	// Add additional trunks from git config
	additional, _ := c.store.GetAll(KeyTrunks)
	for _, t := range additional {
		if !slices.Contains(trunks, t) {
			trunks = append(trunks, t)
		}
	}

	// Add additional trunks from project config
	if c.project != nil && c.project.HasTrunks() {
		for _, t := range c.project.Trunks {
			if !slices.Contains(trunks, t) {
				trunks = append(trunks, t)
			}
		}
	}

	return trunks
}

// IsTrunk checks if a branch is configured as a trunk.
func (c *GitConfig) IsTrunk(branch string) bool {
	return slices.Contains(c.AllTrunks(), branch)
}

// AddTrunk adds an additional trunk branch.
func (c *GitConfig) AddTrunk(trunk string) error {
	if c.IsTrunk(trunk) {
		return fmt.Errorf("'%s' is already configured as a trunk", trunk)
	}
	return c.store.Add(KeyTrunks, trunk)
}

// ClearTrunks removes all additional trunks from personal git config.
// Note: Trunks from team config (.stackit.yaml) will still be visible in AllTrunks().
func (c *GitConfig) ClearTrunks() error {
	return c.store.Unset(KeyTrunks)
}

// RemoveTrunk removes a trunk from the additional trunks list.
// Cannot remove the primary trunk (use SetTrunk to change it).
func (c *GitConfig) RemoveTrunk(trunk string) error {
	// Check if it's the primary trunk
	if trunk == c.Trunk() {
		return fmt.Errorf("cannot remove primary trunk '%s'; use 'config set trunk <new-trunk>' to change it", trunk)
	}

	// Get current additional trunks from git config
	currentTrunks, _ := c.store.GetAll(KeyTrunks)
	if !slices.Contains(currentTrunks, trunk) {
		// Check if it's from project config - give a better error message
		if c.project != nil && c.project.HasTrunks() && slices.Contains(c.project.Trunks, trunk) {
			return fmt.Errorf("'%s' is defined in .stackit.yaml (team config), not in your personal config; edit .stackit.yaml to remove it", trunk)
		}
		return fmt.Errorf("'%s' is not in the additional trunks list", trunk)
	}

	// Remove all and re-add without the specified trunk
	if err := c.store.Unset(KeyTrunks); err != nil {
		return fmt.Errorf("failed to remove trunk: %w", err)
	}

	for _, t := range currentTrunks {
		if t != trunk {
			if err := c.store.Add(KeyTrunks, t); err != nil {
				return fmt.Errorf("failed to restore trunks: %w", err)
			}
		}
	}
	return nil
}

// BranchNamePattern returns the branch name pattern.
// Priority: personal git config > team project config > default.
func (c *GitConfig) BranchNamePattern() string {
	// Check personal git config first
	pattern, _ := c.store.Get(KeyBranchPattern)
	if pattern != "" {
		// Validate
		if _, err := NewBranchPattern(pattern); err != nil {
			return DefaultBranchPattern.String()
		}
		return pattern
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasBranchPattern() {
		// Already validated during LoadProjectConfig
		return c.project.Branch.Pattern
	}
	// Return default
	return DefaultBranchPattern.String()
}

// SetBranchNamePattern sets the branch name pattern.
func (c *GitConfig) SetBranchNamePattern(pattern string) error {
	// Validate the pattern
	if _, err := NewBranchPattern(pattern); err != nil {
		return err
	}
	return c.store.Set(KeyBranchPattern, pattern)
}

// GetBranchPattern returns the branch pattern object.
func (c *GitConfig) GetBranchPattern() BranchPattern {
	pattern, err := NewBranchPattern(c.BranchNamePattern())
	if err != nil {
		return DefaultBranchPattern
	}
	return pattern.WithDefault()
}

// StackShape returns the allowed stack topology. Personal git config takes
// precedence over team project config; tree remains the backwards-compatible
// default.
func (c *GitConfig) StackShape() string {
	shape, _ := c.store.Get(KeyStackShape)
	if slices.Contains(ValidStackShapes, shape) {
		return shape
	}
	if c.project != nil && c.project.HasStackShape() {
		return c.project.Stack.Shape
	}
	return StackShapeTree
}

// LinearStacks reports whether the configured stack shape is linear.
func (c *GitConfig) LinearStacks() bool {
	return c.StackShape() == StackShapeLinear
}

// SetStackShape sets the allowed stack topology.
func (c *GitConfig) SetStackShape(shape string) error {
	if !slices.Contains(ValidStackShapes, shape) {
		return fmt.Errorf("invalid stack.shape: %s (must be one of: %s)", shape, strings.Join(ValidStackShapes, ", "))
	}
	return c.store.Set(KeyStackShape, shape)
}

// SubmitFooter returns whether to include PR footer.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SubmitFooter() bool {
	// Check personal git config first
	if c.store.Exists(KeySubmitFooter) {
		return c.store.GetBoolWithDefault(KeySubmitFooter, DefaultSubmitFooter)
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasSubmitFooter() {
		return c.project.GetSubmitFooter()
	}
	// Return default
	return DefaultSubmitFooter
}

// SetSubmitFooter sets whether to include PR footer.
func (c *GitConfig) SetSubmitFooter(enabled bool) error {
	return c.store.SetBool(KeySubmitFooter, enabled)
}

// UndoStackDepth returns the max undo depth.
// Priority: personal git config > team project config > default.
func (c *GitConfig) UndoStackDepth() int {
	// Check personal git config first
	if c.store.Exists(KeyUndoDepth) {
		depth := c.store.GetIntWithDefault(KeyUndoDepth, DefaultUndoDepth)
		if depth < 1 {
			return DefaultUndoDepth
		}
		return depth
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasUndoDepth() {
		if c.project.Undo.Depth < 1 {
			return DefaultUndoDepth
		}
		return c.project.Undo.Depth
	}
	// Return default
	return DefaultUndoDepth
}

// UndoEnabled reports whether undo snapshots should be taken.
// When false, TakeBestEffortSnapshot is a no-op, eliminating snapshot overhead
// for users who never run `stackit undo`.
func (c *GitConfig) UndoEnabled() bool {
	if c.store.Exists(KeyUndoEnabled) {
		return c.store.GetBoolWithDefault(KeyUndoEnabled, DefaultUndoEnabled)
	}
	if c.project != nil && c.project.Undo.Enabled != nil {
		return *c.project.Undo.Enabled
	}
	return DefaultUndoEnabled
}

// SetUndoStackDepth sets the max undo depth.
func (c *GitConfig) SetUndoStackDepth(depth int) error {
	if depth < 1 {
		return errors.New("undo depth must be at least 1")
	}
	return c.store.SetInt(KeyUndoDepth, depth)
}

// SetUndoEnabled sets whether undo snapshots are taken before mutations.
func (c *GitConfig) SetUndoEnabled(enabled bool) error {
	return c.store.SetBool(KeyUndoEnabled, enabled)
}

// WorktreeBasePath returns the worktree base path.
// Priority: personal git config > team project config > empty (not set).
func (c *GitConfig) WorktreeBasePath() string {
	// Check personal git config first
	path, _ := c.store.Get(KeyWorktreeBasePath)
	if path != "" {
		return path
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasWorktreeBasePath() {
		return c.project.Worktree.BasePath
	}
	// Return empty (not set)
	return ""
}

// SetWorktreeBasePath sets the worktree base path.
func (c *GitConfig) SetWorktreeBasePath(path string) error {
	return c.store.Set(KeyWorktreeBasePath, path)
}

// WorktreeAutoClean returns whether to auto-clean worktrees.
// Priority: personal git config > team project config > default.
func (c *GitConfig) WorktreeAutoClean() bool {
	// Check personal git config first
	if c.store.Exists(KeyWorktreeAutoClean) {
		return c.store.GetBoolWithDefault(KeyWorktreeAutoClean, DefaultWorktreeAutoClean)
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasWorktreeAutoClean() {
		return c.project.GetWorktreeAutoClean()
	}
	// Return default
	return DefaultWorktreeAutoClean
}

// SetWorktreeAutoClean sets whether to auto-clean worktrees.
func (c *GitConfig) SetWorktreeAutoClean(enabled bool) error {
	return c.store.SetBool(KeyWorktreeAutoClean, enabled)
}

// MergeMethod returns the configured merge method (empty if not set).
// Priority: personal git config > team project config > empty (not set).
func (c *GitConfig) MergeMethod() github.MergeMethod {
	// Check personal git config first
	method, _ := c.store.Get(KeyMergeMethod)
	if method != "" {
		return github.MergeMethod(method)
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasMergeMethod() {
		return github.MergeMethod(c.project.Merge.Method)
	}
	// Return empty (not set)
	return ""
}

// SetMergeMethod sets the merge method preference.
func (c *GitConfig) SetMergeMethod(method github.MergeMethod) error {
	if !method.Valid() {
		return fmt.Errorf("invalid merge method: %s (must be one of: %s)", method, strings.Join(ValidMergeMethods, ", "))
	}
	return c.store.Set(KeyMergeMethod, string(method))
}

// CICommand returns the CI validation command.
// Priority: personal git config > team project config > empty (not set).
func (c *GitConfig) CICommand() string {
	// Check personal git config first
	cmd, _ := c.store.Get(KeyCICommand)
	if cmd != "" {
		return cmd
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasCICommand() {
		return c.project.CI.Command
	}
	// Return empty (not set)
	return ""
}

// SetCICommand sets the CI validation command.
func (c *GitConfig) SetCICommand(cmd string) error {
	return c.store.Set(KeyCICommand, cmd)
}

// CITimeout returns the CI timeout in seconds.
// Priority: personal git config > team project config > default.
func (c *GitConfig) CITimeout() int {
	// Check personal git config first
	if c.store.Exists(KeyCITimeout) {
		timeout := c.store.GetIntWithDefault(KeyCITimeout, DefaultCITimeout)
		if timeout < 1 {
			return DefaultCITimeout
		}
		return timeout
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasCITimeout() {
		return c.project.CI.Timeout
	}
	// Return default
	return DefaultCITimeout
}

// SetCITimeout sets the CI timeout in seconds.
// Must be at least 1 second. To revert to the default timeout,
// use UnsetCITimeout() instead of setting to 0.
func (c *GitConfig) SetCITimeout(seconds int) error {
	if seconds < 1 {
		return fmt.Errorf("CI timeout must be at least 1 second; use 'config unset ci.timeout' to revert to default (%d seconds)", DefaultCITimeout)
	}
	return c.store.SetInt(KeyCITimeout, seconds)
}

// SplitHunkSelector returns the hunk selector mode.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SplitHunkSelector() string {
	// Check personal git config first
	selector, _ := c.store.Get(KeySplitHunkSelector)
	if selector != "" {
		if !slices.Contains(ValidHunkSelectors, selector) {
			return DefaultSplitHunkSelector
		}
		return selector
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasSplitHunkSelector() {
		// Already validated during LoadProjectConfig
		return c.project.Split.HunkSelector
	}
	// Return default
	return DefaultSplitHunkSelector
}

// SetSplitHunkSelector sets the hunk selector mode.
func (c *GitConfig) SetSplitHunkSelector(selector string) error {
	if !slices.Contains(ValidHunkSelectors, selector) {
		return fmt.Errorf("invalid hunk selector: %s (must be one of: %s)", selector, strings.Join(ValidHunkSelectors, ", "))
	}
	return c.store.Set(KeySplitHunkSelector, selector)
}

// ApprovedHooks returns the list of approved hook commands for the given phase.
//
// For PhasePostWorktreeCreate, results include any approvals stored under the
// legacy single-key form (KeyApprovedHooks) in addition to the new per-phase
// key. Approvals appearing in both keys are deduplicated.
func (c *GitConfig) ApprovedHooks(phase string) []string {
	primary, _ := c.store.GetAll(KeyApprovedHookPrefix + phase)
	if phase != PhasePostWorktreeCreate {
		return primary
	}
	legacy, _ := c.store.GetAll(KeyApprovedHooks)
	if len(legacy) == 0 {
		return primary
	}
	return xslices.Unique(slices.Concat(primary, legacy))
}

// IsHookApproved reports whether the command is approved for the given phase.
func (c *GitConfig) IsHookApproved(phase, command string) bool {
	return slices.Contains(c.ApprovedHooks(phase), command)
}

// AddApprovedHook records an approval for the given phase. Approvals are
// written to the per-phase key; the legacy key is read but never written.
func (c *GitConfig) AddApprovedHook(phase, command string) error {
	if c.IsHookApproved(phase, command) {
		return nil
	}
	return c.store.Add(KeyApprovedHookPrefix+phase, command)
}

// RemoveApprovedHook removes the approval for the given phase. For
// PhasePostWorktreeCreate, the command is removed from both the per-phase
// key and the legacy key if present in either.
func (c *GitConfig) RemoveApprovedHook(phase, command string) error {
	if err := removeFromMultiKey(c.store, KeyApprovedHookPrefix+phase, command); err != nil {
		return err
	}
	if phase == PhasePostWorktreeCreate {
		return removeFromMultiKey(c.store, KeyApprovedHooks, command)
	}
	return nil
}

// ClearApprovedHooks removes all approvals for the given phase. For
// PhasePostWorktreeCreate, this also clears the legacy key.
func (c *GitConfig) ClearApprovedHooks(phase string) error {
	if err := c.store.Unset(KeyApprovedHookPrefix + phase); err != nil {
		return err
	}
	if phase == PhasePostWorktreeCreate {
		return c.store.Unset(KeyApprovedHooks)
	}
	return nil
}

// removeFromMultiKey removes a single value from a multi-value git config key
// by reading all values, unsetting the key, and re-adding the remaining ones.
// If the value is absent the key is left untouched. On a re-add failure the
// original values are restored on a best-effort basis; any errors during
// recovery are joined into the returned error so the caller can see both the
// primary failure and any incomplete rollback.
func removeFromMultiKey(store *git.ConfigStore, key, value string) error {
	current, _ := store.GetAll(key)
	if !slices.Contains(current, value) {
		return nil
	}
	keep := make([]string, 0, len(current)-1)
	for _, v := range current {
		if v != value {
			keep = append(keep, v)
		}
	}
	if err := store.Unset(key); err != nil {
		return err
	}
	for _, v := range keep {
		if err := store.Add(key, v); err != nil {
			recoveryErrs := []error{fmt.Errorf("failed to update %s: %w", key, err)}
			for _, original := range current {
				if recoveryErr := store.Add(key, original); recoveryErr != nil {
					recoveryErrs = append(recoveryErrs, fmt.Errorf("recovery: failed to restore %q: %w", original, recoveryErr))
				}
			}
			return errors.Join(recoveryErrs...)
		}
	}
	return nil
}

// MaxConcurrency returns the maximum number of concurrent validation operations.
// Priority: personal git config > team project config > default (0 = auto based on CPU count).
func (c *GitConfig) MaxConcurrency() int {
	// Check personal git config first
	if c.store.Exists(KeyMaxConcurrency) {
		concurrency, _ := c.store.GetInt(KeyMaxConcurrency)
		if concurrency >= 0 {
			return concurrency
		}
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasMaxConcurrency() {
		return c.project.GetMaxConcurrency()
	}
	return DefaultMaxConcurrency
}

// SetMaxConcurrency sets the maximum number of concurrent validation operations.
func (c *GitConfig) SetMaxConcurrency(n int) error {
	if n < 0 {
		return errors.New("max concurrency must be >= 0")
	}
	return c.store.SetInt(KeyMaxConcurrency, n)
}

// NavigationWhen returns when navigation should be displayed.
// Priority: personal git config > team project config > default.
func (c *GitConfig) NavigationWhen() string {
	// Check personal git config first
	when, _ := c.store.Get(KeyNavigationWhen)
	if when != "" {
		if !slices.Contains(ValidNavigationWhen, when) {
			return DefaultNavigationWhen
		}
		return when
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasNavigationWhen() {
		return c.project.Navigation.When
	}
	// Return default
	return DefaultNavigationWhen
}

// SetNavigationWhen sets when navigation should be displayed.
func (c *GitConfig) SetNavigationWhen(when string) error {
	if !slices.Contains(ValidNavigationWhen, when) {
		return fmt.Errorf("invalid navigation.when: %s (must be one of: %s)", when, strings.Join(ValidNavigationWhen, ", "))
	}
	return c.store.Set(KeyNavigationWhen, when)
}

// NavigationMarker returns the marker symbol for the current branch.
// Priority: personal git config > team project config > default.
func (c *GitConfig) NavigationMarker() string {
	// Check personal git config first
	marker, _ := c.store.Get(KeyNavigationMarker)
	if marker != "" {
		return marker
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasNavigationMarker() {
		return c.project.Navigation.Marker
	}
	// Return default
	return DefaultNavigationMarker
}

// SetNavigationMarker sets the marker symbol for the current branch.
func (c *GitConfig) SetNavigationMarker(marker string) error {
	// Check for newlines before trimming (since TrimSpace removes trailing newlines)
	if strings.ContainsAny(marker, "\n\r") {
		return errors.New("navigation.marker cannot contain newlines")
	}
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return errors.New("navigation.marker cannot be empty")
	}
	if utf8.RuneCountInString(marker) > 10 {
		return errors.New("navigation.marker cannot exceed 10 characters")
	}
	return c.store.Set(KeyNavigationMarker, marker)
}

// NavigationLocation returns where navigation should appear.
// Priority: personal git config > team project config > default.
func (c *GitConfig) NavigationLocation() string {
	// Check personal git config first
	location, _ := c.store.Get(KeyNavigationLocation)
	if location != "" {
		if !slices.Contains(ValidNavigationLocation, location) {
			return DefaultNavigationLocation
		}
		return location
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasNavigationLocation() {
		return c.project.Navigation.Location
	}
	// Return default
	return DefaultNavigationLocation
}

// SetNavigationLocation sets where navigation should appear.
func (c *GitConfig) SetNavigationLocation(location string) error {
	if !slices.Contains(ValidNavigationLocation, location) {
		return fmt.Errorf("invalid navigation.location: %s (must be one of: %s)", location, strings.Join(ValidNavigationLocation, ", "))
	}
	return c.store.Set(KeyNavigationLocation, location)
}

// NavigationShowMerged returns whether to show merged branch history.
// Priority: personal git config > team project config > default.
func (c *GitConfig) NavigationShowMerged() bool {
	// Check personal git config first
	if c.store.Exists(KeyNavigationShowMerged) {
		return c.store.GetBoolWithDefault(KeyNavigationShowMerged, DefaultNavigationShowMerged)
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasNavigationShowMerged() {
		return c.project.GetNavigationShowMerged()
	}
	// Return default
	return DefaultNavigationShowMerged
}

// SetNavigationShowMerged sets whether to show merged branch history.
func (c *GitConfig) SetNavigationShowMerged(show bool) error {
	return c.store.SetBool(KeyNavigationShowMerged, show)
}

// SubmitDraft returns whether to create PRs as drafts by default.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SubmitDraft() bool {
	// Check personal git config first
	if c.store.Exists(KeySubmitDraft) {
		return c.store.GetBoolWithDefault(KeySubmitDraft, DefaultSubmitDraft)
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasSubmitDraft() {
		return c.project.GetSubmitDraft()
	}
	// Return default
	return DefaultSubmitDraft
}

// SetSubmitDraft sets whether to create PRs as drafts by default.
func (c *GitConfig) SetSubmitDraft(draft bool) error {
	return c.store.SetBool(KeySubmitDraft, draft)
}

// GitHubStack returns whether Stackit should sync native GitHub Stack metadata.
// Priority: personal git config > team project config > default.
func (c *GitConfig) GitHubStack() bool {
	if c.store.Exists(KeyGitHubStack) {
		return c.store.GetBoolWithDefault(KeyGitHubStack, DefaultGitHubStack)
	}
	if c.project != nil && c.project.HasGitHubStack() {
		return c.project.GetGitHubStack()
	}
	return DefaultGitHubStack
}

// SetGitHubStack sets whether Stackit syncs native GitHub Stack metadata.
func (c *GitConfig) SetGitHubStack(enabled bool) error {
	return c.store.SetBool(KeyGitHubStack, enabled)
}

// SubmitWeb returns when to open PRs in browser.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SubmitWeb() string {
	// Check personal git config first
	web, _ := c.store.Get(KeySubmitWeb)
	if web != "" {
		if !slices.Contains(ValidSubmitWeb, web) {
			return DefaultSubmitWeb
		}
		return web
	}
	// Fall back to team project config
	if c.project != nil && c.project.HasSubmitWeb() {
		return c.project.Submit.Web
	}
	// Return default
	return DefaultSubmitWeb
}

// SetSubmitWeb sets when to open PRs in browser.
func (c *GitConfig) SetSubmitWeb(web string) error {
	if !slices.Contains(ValidSubmitWeb, web) {
		return fmt.Errorf("invalid submit.web: %s (must be one of: %s)", web, strings.Join(ValidSubmitWeb, ", "))
	}
	return c.store.Set(KeySubmitWeb, web)
}

// submitList keeps personal values first, then adds any new project defaults.
func (c *GitConfig) submitList(key string, defaults func(SubmitConfig) []string) []string {
	values, _ := c.store.GetAll(key)
	if c.project != nil {
		values = slices.Concat(values, defaults(c.project.Submit))
	}
	return xslices.Unique(values)
}

func (c *GitConfig) addSubmitValue(key, value string) error {
	personal, _ := c.store.GetAll(key)
	if slices.Contains(personal, value) {
		return nil
	}
	return c.store.Add(key, value)
}

// SubmitLabels returns the default labels for PRs.
func (c *GitConfig) SubmitLabels() []string {
	return c.submitList(KeySubmitLabels, func(s SubmitConfig) []string { return s.Labels })
}

// AddSubmitLabel adds a personal default label.
func (c *GitConfig) AddSubmitLabel(label string) error {
	return c.addSubmitValue(KeySubmitLabels, label)
}

// SubmitReviewers returns the default reviewers for PRs.
func (c *GitConfig) SubmitReviewers() []string {
	return c.submitList(KeySubmitReviewers, func(s SubmitConfig) []string { return s.Reviewers })
}

// AddSubmitReviewer adds a personal default reviewer.
func (c *GitConfig) AddSubmitReviewer(reviewer string) error {
	return c.addSubmitValue(KeySubmitReviewers, reviewer)
}

// SubmitAssignees returns the default assignees for PRs.
func (c *GitConfig) SubmitAssignees() []string {
	return c.submitList(KeySubmitAssignees, func(s SubmitConfig) []string { return s.Assignees })
}

// AddSubmitAssignee adds a personal default assignee.
func (c *GitConfig) AddSubmitAssignee(assignee string) error {
	return c.addSubmitValue(KeySubmitAssignees, assignee)
}

// Save is a no-op for GitConfig since git config writes are immediate.
// This method exists for API compatibility with the old Config type.
func (c *GitConfig) Save() error {
	return nil
}

// UnsetTrunk removes the personal trunk setting, reverting to project/default.
// Note: This only makes sense if there's a project config with a trunk set,
// otherwise the effective trunk will be the built-in default ("main").
func (c *GitConfig) UnsetTrunk() error {
	return c.store.Unset(KeyTrunk)
}

// UnsetBranchNamePattern removes the personal branch name pattern, reverting to project/default.
func (c *GitConfig) UnsetBranchNamePattern() error {
	return c.store.Unset(KeyBranchPattern)
}

// UnsetSubmitFooter removes the personal submit footer setting, reverting to project/default.
func (c *GitConfig) UnsetSubmitFooter() error {
	return c.store.Unset(KeySubmitFooter)
}

// UnsetMergeMethod removes the personal merge method setting, reverting to project/default.
func (c *GitConfig) UnsetMergeMethod() error {
	return c.store.Unset(KeyMergeMethod)
}

// UnsetCICommand removes the personal CI command setting, reverting to project/default.
func (c *GitConfig) UnsetCICommand() error {
	return c.store.Unset(KeyCICommand)
}

// UnsetCITimeout removes the personal CI timeout setting, reverting to project/default.
func (c *GitConfig) UnsetCITimeout() error {
	return c.store.Unset(KeyCITimeout)
}

// UnsetMaxConcurrency removes the personal max concurrency setting, reverting to default.
func (c *GitConfig) UnsetMaxConcurrency() error {
	return c.store.Unset(KeyMaxConcurrency)
}

// UnsetSubmitDraft removes the personal submit.draft setting, reverting to project/default.
func (c *GitConfig) UnsetSubmitDraft() error {
	return c.store.Unset(KeySubmitDraft)
}

// UnsetGitHubStack removes the personal GitHub Stack sync setting.
func (c *GitConfig) UnsetGitHubStack() error {
	return c.store.Unset(KeyGitHubStack)
}

// UnsetSubmitWeb removes the personal submit.web setting, reverting to project/default.
func (c *GitConfig) UnsetSubmitWeb() error {
	return c.store.Unset(KeySubmitWeb)
}

// UnsetSubmitLabels removes all personal submit.labels, reverting to project/default.
func (c *GitConfig) UnsetSubmitLabels() error {
	return c.store.Unset(KeySubmitLabels)
}

// UnsetSubmitReviewers removes all personal submit.reviewers, reverting to project/default.
func (c *GitConfig) UnsetSubmitReviewers() error {
	return c.store.Unset(KeySubmitReviewers)
}

// UnsetSubmitAssignees removes all personal submit.assignees, reverting to project/default.
func (c *GitConfig) UnsetSubmitAssignees() error {
	return c.store.Unset(KeySubmitAssignees)
}

// ResetAllPersonal clears registered local overrides and hook approvals.
// Keep going on error so one failed write cannot prevent the other resets.
func (c *GitConfig) ResetAllPersonal() error {
	// Discover approvals even for phases no longer present in .stackit.yaml.
	keys, firstErr := c.store.StackitKeys(KeyApprovedHookPrefix)
	keys = append(keys, KeyApprovedHooks)
	for _, opt := range Options {
		if opt.GitKey != "" {
			keys = append(keys, opt.GitKey)
		}
	}
	for _, key := range keys {
		if err := c.store.Unset(key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
