package store

import (
	"context"
	"strings"
)

// WikiSpaceHeldPermissions reports which of the space permissions this product
// enforces the caller holds in a space they can see, through roles assigned to
// them, their groups or an access class, through direct grants, or through a
// space that says nothing about who may do what. With no requested permissions
// it returns the entire catalogue.
func (s *Store) WikiSpaceHeldPermissions(ctx context.Context, ws, actor, spaceID string, permissions ...string) (map[string]bool, error) {
	if len(permissions) == 0 {
		permissions = wikiSpacePermissionCatalogue()
	}
	columns := make([]string, len(permissions))
	for i, permission := range permissions {
		columns[i] = wikiSpacePermissionAllowed(permission)
	}
	values := make([]bool, len(permissions))
	targets := make([]any, len(permissions))
	for i := range values {
		targets[i] = &values[i]
	}
	err := s.Pool.QueryRow(ctx, `SELECT `+strings.Join(columns, ",")+` FROM wiki_spaces s
		WHERE s.workspace_id=$1 AND `+wikiSpaceVisible+` AND s.id::text=$3`, ws, actor, spaceID).Scan(targets...)
	if err != nil {
		return nil, err
	}
	held := make(map[string]bool, len(permissions))
	for i, permission := range permissions {
		held[permission] = values[i]
	}
	return held, nil
}
