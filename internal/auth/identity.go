// Package auth implements trusted-proxy identity extraction and tier resolution.
package auth

import "context"

// Tier classifies a caller's authorization tier for policy enforcement and metrics.
type Tier string

const (
	// TierAnonymous represents an unauthenticated or local-dev caller.
	TierAnonymous Tier = "anonymous"
	// TierUser represents an authenticated standard caller.
	TierUser Tier = "user"
	// TierAdmin represents an authenticated caller holding the configured admin role.
	TierAdmin Tier = "admin"
)

// Identity represents the authenticated caller attached to a request context.
type Identity struct {
	User          string
	Roles         []string
	Tier          Tier
	Authenticated bool
}

type contextKey struct{}

// WithIdentity returns a child context carrying the given Identity.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// FromContext extracts the Identity attached by the auth middleware, if present.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(contextKey{}).(Identity)
	return id, ok
}
