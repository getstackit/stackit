package engine

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/getstackit/stackit/internal/git"
)

func TestRestackPlanProvesAncestryOnlyForPositiveReads(t *testing.T) {
	t.Parallel()
	rr := git.RevRange{Base: "base", Head: "head"}
	plan := &RestackPlan{}
	require.False(t, plan.ProvesAncestry(rr))

	plan.ancestry.Fail(rr.String(), errors.New("read failed"))
	require.False(t, plan.ProvesAncestry(rr))
	plan.ancestry.Set(rr.String(), false)
	require.False(t, plan.ProvesAncestry(rr))
	plan.ancestry.Set(rr.String(), true)
	require.True(t, plan.ProvesAncestry(rr))
}
