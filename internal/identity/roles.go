package identity

import (
	"maps"
	"slices"
)

// Role names. Roles are assigned to users inside the SMS (ADR 0004); what
// each role may do is defined here, in code, so it is reviewed like code.
const (
	RoleAdministrator = "administrator"
)

// Permissions. Operations require them through x-permission in the OpenAPI
// contract.
const (
	PermUsersRead   = "identity:users:read"
	PermRolesManage = "identity:roles:manage"
)

var rolePermissions = map[string][]string{
	RoleAdministrator: {PermUsersRead, PermRolesManage},
}

// Roles lists the roles that can be assigned, sorted.
func Roles() []string {
	return slices.Sorted(maps.Keys(rolePermissions))
}

// RoleExists reports whether role can be assigned.
func RoleExists(role string) bool {
	_, ok := rolePermissions[role]

	return ok
}

// permissionsFor returns the permissions granted by roles. Unknown roles
// (for example one removed from the code but still assigned) grant nothing.
func permissionsFor(roles []string) map[string]bool {
	perms := map[string]bool{}

	for _, r := range roles {
		for _, p := range rolePermissions[r] {
			perms[p] = true
		}
	}

	return perms
}
