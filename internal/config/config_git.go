package config

import (
	"cmp"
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
	store   *git.ConfigStore
	project *ProjectConfig // Team config from .stackit.yaml for fallback
}

// LoadGitConfig loads configuration from git config.
// If JSON config exists and needs migration, it will be migrated automatically.
// This function does NOT load project config (.stackit.yaml) - use LoadGitConfigWithProject for that.
func LoadGitConfig(repoRoot string) (*GitConfig, error) {
	store := git.NewConfigStore(repoRoot)

	// Check if we need to migrate from JSON
	if needsMigration(repoRoot) {
		if err := migrateFromJSON(repoRoot, store); err != nil {
			return nil, fmt.Errorf("config migration failed: %w", err)
		}
	}

	return &GitConfig{store: store}, nil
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

// team returns a zero-valued project when only personal config was loaded.
func (c *GitConfig) team() *ProjectConfig {
	if c.project != nil {
		return c.project
	}
	return &ProjectConfig{}
}

// A personal key takes precedence even when it contains an invalid value.
// In that case use the built-in default.
func (c *GitConfig) boolValue(key string, team *bool, fallback bool) bool {
	if c.store.Exists(key) {
		return c.store.GetBoolWithDefault(key, fallback)
	}
	if team != nil {
		return *team
	}
	return fallback
}

func (c *GitConfig) positiveInt(key string, team, fallback int) int {
	if c.store.Exists(key) {
		team = c.store.GetIntWithDefault(key, fallback)
	}
	if team > 0 {
		return team
	}
	return fallback
}

func (c *GitConfig) enumValue(key, team, fallback string, valid []string) string {
	v, _ := c.store.Get(key)
	if v == "" {
		return cmp.Or(team, fallback)
	}
	if !slices.Contains(valid, v) {
		return fallback
	}
	return v
}

func (c *GitConfig) setEnum(key, label, value string, valid []string) error {
	if !slices.Contains(valid, value) {
		return fmt.Errorf("invalid %s: %s (must be one of: %s)", label, value, strings.Join(valid, ", "))
	}
	return c.store.Set(key, value)
}

// Trunk returns the primary trunk branch name.
// Priority: personal git config > team project config > default.
func (c *GitConfig) Trunk() string {
	personal, _ := c.store.Get(KeyTrunk)
	return cmp.Or(personal, c.team().Trunk, DefaultTrunk)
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
	return cmp.Or(c.team().Stack.Shape, StackShapeTree)
}

// LinearStacks reports whether the configured stack shape is linear.
func (c *GitConfig) LinearStacks() bool {
	return c.StackShape() == StackShapeLinear
}

// SetStackShape sets the allowed stack topology.
func (c *GitConfig) SetStackShape(shape string) error {
	return c.setEnum(KeyStackShape, "stack.shape", shape, ValidStackShapes)
}

// SubmitFooter returns whether to include PR footer.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SubmitFooter() bool {
	return c.boolValue(KeySubmitFooter, c.team().Submit.Footer, DefaultSubmitFooter)
}

// SetSubmitFooter sets whether to include PR footer.
func (c *GitConfig) SetSubmitFooter(enabled bool) error {
	return c.store.SetBool(KeySubmitFooter, enabled)
}

// UndoStackDepth returns the max undo depth.
// Priority: personal git config > team project config > default.
func (c *GitConfig) UndoStackDepth() int {
	return c.positiveInt(KeyUndoDepth, c.team().Undo.Depth, DefaultUndoDepth)
}

// UndoEnabled reports whether undo snapshots should be taken.
// When false, TakeBestEffortSnapshot is a no-op, eliminating snapshot overhead
// for users who never run `stackit undo`.
func (c *GitConfig) UndoEnabled() bool {
	return c.boolValue(KeyUndoEnabled, c.team().Undo.Enabled, DefaultUndoEnabled)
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
	personal, _ := c.store.Get(KeyWorktreeBasePath)
	return cmp.Or(personal, c.team().Worktree.BasePath)
}

// SetWorktreeBasePath sets the worktree base path.
func (c *GitConfig) SetWorktreeBasePath(path string) error {
	return c.store.Set(KeyWorktreeBasePath, path)
}

// WorktreeAutoClean returns whether to auto-clean worktrees.
// Priority: personal git config > team project config > default.
func (c *GitConfig) WorktreeAutoClean() bool {
	return c.boolValue(KeyWorktreeAutoClean, c.team().Worktree.AutoClean, DefaultWorktreeAutoClean)
}

// SetWorktreeAutoClean sets whether to auto-clean worktrees.
func (c *GitConfig) SetWorktreeAutoClean(enabled bool) error {
	return c.store.SetBool(KeyWorktreeAutoClean, enabled)
}

// MergeMethod returns the configured merge method (empty if not set).
// Priority: personal git config > team project config > empty (not set).
func (c *GitConfig) MergeMethod() github.MergeMethod {
	personal, _ := c.store.Get(KeyMergeMethod)
	return github.MergeMethod(cmp.Or(personal, c.team().Merge.Method))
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
	personal, _ := c.store.Get(KeyCICommand)
	return cmp.Or(personal, c.team().CI.Command)
}

// SetCICommand sets the CI validation command.
func (c *GitConfig) SetCICommand(cmd string) error {
	return c.store.Set(KeyCICommand, cmd)
}

// CITimeout returns the CI timeout in seconds.
// Priority: personal git config > team project config > default.
func (c *GitConfig) CITimeout() int {
	return c.positiveInt(KeyCITimeout, c.team().CI.Timeout, DefaultCITimeout)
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
	return c.enumValue(KeySplitHunkSelector, c.team().Split.HunkSelector, DefaultSplitHunkSelector, ValidHunkSelectors)
}

// SetSplitHunkSelector sets the hunk selector mode.
func (c *GitConfig) SetSplitHunkSelector(selector string) error {
	return c.setEnum(KeySplitHunkSelector, "hunk selector", selector, ValidHunkSelectors)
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
	if n := c.team().MaxConcurrency; n != nil {
		return *n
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
	return c.enumValue(KeyNavigationWhen, c.team().Navigation.When, DefaultNavigationWhen, ValidNavigationWhen)
}

// SetNavigationWhen sets when navigation should be displayed.
func (c *GitConfig) SetNavigationWhen(when string) error {
	return c.setEnum(KeyNavigationWhen, "navigation.when", when, ValidNavigationWhen)
}

// NavigationMarker returns the marker symbol for the current branch.
// Priority: personal git config > team project config > default.
func (c *GitConfig) NavigationMarker() string {
	personal, _ := c.store.Get(KeyNavigationMarker)
	return cmp.Or(personal, c.team().Navigation.Marker, DefaultNavigationMarker)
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
	return c.enumValue(KeyNavigationLocation, c.team().Navigation.Location, DefaultNavigationLocation, ValidNavigationLocation)
}

// SetNavigationLocation sets where navigation should appear.
func (c *GitConfig) SetNavigationLocation(location string) error {
	return c.setEnum(KeyNavigationLocation, "navigation.location", location, ValidNavigationLocation)
}

// NavigationShowMerged returns whether to show merged branch history.
// Priority: personal git config > team project config > default.
func (c *GitConfig) NavigationShowMerged() bool {
	return c.boolValue(KeyNavigationShowMerged, c.team().Navigation.ShowMerged, DefaultNavigationShowMerged)
}

// SetNavigationShowMerged sets whether to show merged branch history.
func (c *GitConfig) SetNavigationShowMerged(show bool) error {
	return c.store.SetBool(KeyNavigationShowMerged, show)
}

// SubmitDraft returns whether to create PRs as drafts by default.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SubmitDraft() bool {
	return c.boolValue(KeySubmitDraft, c.team().Submit.Draft, DefaultSubmitDraft)
}

// SetSubmitDraft sets whether to create PRs as drafts by default.
func (c *GitConfig) SetSubmitDraft(draft bool) error {
	return c.store.SetBool(KeySubmitDraft, draft)
}

// GitHubStack returns whether Stackit should sync native GitHub Stack metadata.
// Priority: personal git config > team project config > default.
func (c *GitConfig) GitHubStack() bool {
	return c.boolValue(KeyGitHubStack, c.team().GitHub.Stack, DefaultGitHubStack)
}

// SetGitHubStack sets whether Stackit syncs native GitHub Stack metadata.
func (c *GitConfig) SetGitHubStack(enabled bool) error {
	return c.store.SetBool(KeyGitHubStack, enabled)
}

// SubmitWeb returns when to open PRs in browser.
// Priority: personal git config > team project config > default.
func (c *GitConfig) SubmitWeb() string {
	return c.enumValue(KeySubmitWeb, c.team().Submit.Web, DefaultSubmitWeb, ValidSubmitWeb)
}

// SetSubmitWeb sets when to open PRs in browser.
func (c *GitConfig) SetSubmitWeb(web string) error {
	return c.setEnum(KeySubmitWeb, "submit.web", web, ValidSubmitWeb)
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
