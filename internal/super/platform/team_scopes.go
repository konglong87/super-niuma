package platform

import (
	"context"
	"sort"
)

// openScopeLister is implemented by a store that can name the scopes holding
// tasks still to be driven.
type openScopeLister interface {
	ListOpenTaskScopes(ctx context.Context) ([]string, error)
}

// reconcileScopes are the scopes one Reconcile pass covers: every scope the
// configuration names, plus every scope the database holds an open task in.
// The second part keeps tasks moving after their scope left the configuration
// or when it was never in the profiles and bindings. A store that cannot
// list scopes, or fails to, leaves only the configured ones; the pass still
// runs for them.
func (t *Team) reconcileScopes(ctx context.Context, c Config) []string {
	scopes := teamScopes(c)
	lister, ok := t.store.(openScopeLister)
	if !ok {
		return scopes
	}
	stored, err := lister.ListOpenTaskScopes(ctx)
	if err != nil {
		if ctx.Err() == nil {
			t.logger.WarnContext(ctx, "Super open task scopes not read", "action", "team.reconcile", "code", reconcileCode(err))
		}
		return scopes
	}
	seen := make(map[string]bool, len(scopes)+len(stored))
	for _, s := range scopes {
		seen[s] = true
	}
	for _, s := range stored {
		if !seen[s] {
			seen[s] = true
			scopes = append(scopes, s)
		}
	}
	sort.Strings(scopes)
	return scopes
}
