package identity

import (
	"context"
	"maps"
	"slices"

	"github.com/google/uuid"
)

// Principal is the signed-in user making a request.
type Principal struct {
	UserID uuid.UUID
	// Email and DisplayName come from the identity provider and are for
	// display only: never use them to decide access.
	Email       string
	DisplayName string
	Roles       []string
	permissions map[string]bool
}

// NewPrincipal builds a principal and works out its permissions from roles.
func NewPrincipal(userID uuid.UUID, email, displayName string, roles []string) *Principal {
	return &Principal{
		UserID:      userID,
		Email:       email,
		DisplayName: displayName,
		Roles:       roles,
		permissions: permissionsFor(roles),
	}
}

// Has reports whether the principal holds permission.
func (p *Principal) Has(permission string) bool { return p.permissions[permission] }

// Permissions lists the principal's permissions, sorted.
func (p *Principal) Permissions() []string { return slices.Sorted(maps.Keys(p.permissions)) }

type principalKey struct{}

// WithPrincipal returns a copy of ctx carrying p.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFrom returns the signed-in user, if there is one.
func PrincipalFrom(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)

	return p, ok && p != nil
}
