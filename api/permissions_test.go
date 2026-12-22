package api_test

import (
	"reflect"
	"testing"

	"github.com/nvims/sms/api"
)

// TestEveryOperationDeclaresAPermission is the RBAC guard required by
// CLAUDE.md: it fails if any route in the contract lacks x-permission.
func TestEveryOperationDeclaresAPermission(t *testing.T) {
	t.Parallel()

	perms, err := api.Permissions()
	if err != nil {
		t.Fatalf("Permissions() error = %v", err)
	}

	if len(perms) == 0 {
		t.Fatal("no operations found in the contract")
	}
}

// TestPermissionKeysMatchGeneratedOperations makes sure the permission table
// is keyed the same way as the generated server, so no operation can slip
// through the authoriser unmatched.
func TestPermissionKeysMatchGeneratedOperations(t *testing.T) {
	t.Parallel()

	perms, err := api.Permissions()
	if err != nil {
		t.Fatalf("Permissions() error = %v", err)
	}

	iface := reflect.TypeFor[api.StrictServerInterface]()
	if iface.NumMethod() != len(perms) {
		t.Errorf("generated server has %d operations, permission table has %d", iface.NumMethod(), len(perms))
	}

	for i := range iface.NumMethod() {
		name := iface.Method(i).Name
		if _, ok := perms[name]; !ok {
			t.Errorf("operation %s has no permission entry", name)
		}
	}
}
