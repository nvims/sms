package api_test

import (
	"testing"

	"github.com/nvims/sms/api"
)

// TestEveryPublicOperationDeclaresARateLimit makes leaving an
// unauthenticated endpoint unlimited a visible choice in the contract
// (ADR 0008).
func TestEveryPublicOperationDeclaresARateLimit(t *testing.T) {
	t.Parallel()

	classes, err := api.RateLimits()
	if err != nil {
		t.Fatalf("RateLimits() error = %v", err)
	}

	perms, err := api.Permissions()
	if err != nil {
		t.Fatal(err)
	}

	for op, perm := range perms {
		if perm == api.PermissionPublic && classes[op] == "" {
			t.Errorf("public operation %s has no rate-limit class", op)
		}
	}
}

// TestSignInOperationsAreRateLimited pins the operations that write rows or
// call the identity provider for unauthenticated clients, so none is set to
// none by accident.
func TestSignInOperationsAreRateLimited(t *testing.T) {
	t.Parallel()

	classes, err := api.RateLimits()
	if err != nil {
		t.Fatal(err)
	}

	for _, op := range []string{
		"GetAuthLogin", "GetAuthCallback",
		"PostBreakGlassEnrolOptions", "PostBreakGlassEnrolFinish",
		"PostBreakGlassLoginOptions", "PostBreakGlassLoginFinish",
	} {
		if c := classes[op]; c == "" || c == api.RateLimitNone {
			t.Errorf("%s rate-limit class = %q, want a limit", op, c)
		}
	}
}
