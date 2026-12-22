package identity

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity/internal/identitydb"
	"github.com/nvims/sms/internal/platform/outbox"
)

// User is a person known to the SMS.
type User struct {
	ID           uuid.UUID
	Issuer       string
	Subject      string
	Email        string
	DisplayName  string
	LastSignInAt *time.Time
	Roles        []string
}

// ListUsers returns every user with their roles.
func (s *Service) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.q.ListUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}

	users := make([]User, len(rows))
	for i, r := range rows {
		users[i] = User(r)
	}

	return users, nil
}

// GrantRole gives role to the user identified by issuer and subject,
// creating the user if they have not signed in yet. It reports whether
// anything changed. The permission.changed audit event is written to the
// outbox in the same transaction, so the change cannot commit without it.
func (s *Service) GrantRole(ctx context.Context, issuer, subject, role string) (bool, error) {
	return s.changeRole(ctx, issuer, subject, role, true)
}

// RevokeRole takes role away from the user identified by issuer and subject.
// It reports whether anything changed.
func (s *Service) RevokeRole(ctx context.Context, issuer, subject, role string) (bool, error) {
	return s.changeRole(ctx, issuer, subject, role, false)
}

func (s *Service) changeRole(ctx context.Context, issuer, subject, role string, grant bool) (bool, error) {
	if !RoleExists(role) {
		return false, fmt.Errorf("unknown role %q (roles: %v)", role, Roles())
	}

	if issuer == "" || subject == "" {
		return false, fmt.Errorf("issuer and subject are required")
	}

	changed := false

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := identitydb.New(tx)

		userID, err := q.EnsureUser(ctx, identitydb.EnsureUserParams{
			ID: uuid.Must(uuid.NewV7()), Issuer: issuer, Subject: subject,
		})
		if err != nil {
			return fmt.Errorf("find user: %w", err)
		}

		var n int64

		reason := "role_granted"
		if grant {
			n, err = q.GrantRole(ctx, identitydb.GrantRoleParams{UserID: userID, Role: role})
		} else {
			reason = "role_revoked"
			n, err = q.RevokeRole(ctx, identitydb.RevokeRoleParams{UserID: userID, Role: role})
		}

		if err != nil {
			return fmt.Errorf("change role: %w", err)
		}

		if n == 0 {
			return nil // already so; nothing to record
		}

		changed = true

		msg, err := audit.OutboxMessage(ctx, audit.Event{
			Type:       audit.PermissionChanged,
			Outcome:    audit.Success,
			ActorID:    actor(ctx),
			RecordType: "user",
			RecordID:   userID,
			Permission: role,
			Reason:     reason,
			Source:     source,
		})
		if err != nil {
			return err //nolint:wrapcheck // describes itself
		}

		_, err = outbox.Write(ctx, tx, msg)

		return err //nolint:wrapcheck // describes itself
	})
	if err != nil {
		return false, err //nolint:wrapcheck // wrapped inside
	}

	return changed, nil
}

// actor is the signed-in user, or uuid.Nil for the command line.
func actor(ctx context.Context) uuid.UUID {
	if p, ok := PrincipalFrom(ctx); ok {
		return p.UserID
	}

	return uuid.Nil
}
