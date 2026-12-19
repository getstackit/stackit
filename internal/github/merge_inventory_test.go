package github

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeInventoryPages(t *testing.T) {
	t.Parallel()
	const first = `{"data":{"viewer":{"login":"me"},"repository":{"pullRequests":{"nodes":[{"number":1,"headRefOid":"abc"}],"pageInfo":{"hasNextPage":true,"endCursor":"next"}}}}}`
	inventory, err := readInventoryPages(func(cursor string) ([]byte, error) {
		if cursor == "" {
			return []byte(first), nil
		}
		require.Equal(t, "next", cursor)
		return []byte(`{"data":{"viewer":{"login":"me"},"repository":{"pullRequests":{"nodes":[{"number":2,"isCrossRepository":true}]}}}}`), nil
	})
	require.NoError(t, err)
	require.Equal(t, "me", inventory.Viewer)
	require.Len(t, inventory.PRs, 2)
	require.Equal(t, "abc", inventory.PRs[0].HeadRefOID)
	require.True(t, inventory.PRs[1].IsCrossRepository)
	for _, response := range []string{first, `{"data":{"repository":null}}`, ""} {
		got, err := readInventoryPages(func(cursor string) ([]byte, error) {
			if cursor == "" {
				return []byte(first), nil
			}
			if response == "" {
				return nil, errors.New("offline")
			}
			return []byte(response), nil
		})
		require.Error(t, err)
		require.Empty(t, got.PRs)
	}
}
