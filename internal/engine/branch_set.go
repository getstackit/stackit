package engine

import (
	"slices"

	"github.com/getstackit/stackit/internal/xslices"
)

// BranchNames is an ordered sequence of names without live engine handles.
type BranchNames []string

// Clone returns an independent copy with the same order and duplicates.
func (n BranchNames) Clone() BranchNames { return slices.Clone(n) }

// Contains scans the list. Use Set for repeated lookups.
func (n BranchNames) Contains(name string) bool { return slices.Contains(n, name) }

// Set builds an independent index for membership checks.
func (n BranchNames) Set() BranchNameSet { return xslices.Set(n) }

// BranchSet provides O(1) branch name lookups with a cached set.
// Use BranchNames() on StackNavigator to get a cached instance.
type BranchSet struct {
	names BranchNameSet
	list  BranchNames
}

// newBranchSet creates a BranchSet from a slice of branch names.
func newBranchSet(branches BranchNames) *BranchSet {
	return &BranchSet{
		names: branches.Set(),
		list:  branches.Clone(),
	}
}

// Contains returns true if the branch name exists in the set.
func (s *BranchSet) Contains(name string) bool {
	return s.names.Contains(name)
}

// Names returns a detached copy in repository order.
func (s *BranchSet) Names() BranchNames {
	return s.list.Clone()
}

// Len returns the number of branches in the set.
func (s *BranchSet) Len() int {
	return len(s.names)
}

// FilterBranches returns branches matching the predicate.
func FilterBranches(eng StackNavigator, predicate func(Branch) bool) Branches {
	return eng.AllBranches().Filter(predicate)
}
