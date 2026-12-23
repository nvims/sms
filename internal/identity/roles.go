package identity

import (
	"maps"
	"slices"
)

// Role names. Roles are assigned to users inside the SMS (ADR 0004); what
// each role may do is defined here, in code, so it is reviewed like code.
const (
	RoleAdministrator = "administrator"
	// RoleCatalogueManager maintains the catalogue of training products.
	RoleCatalogueManager = "catalogue_manager"
	// RoleStudentViewer looks students up, for example a trainer. It never
	// grants sensitive details (ADR 0012).
	RoleStudentViewer = "student_viewer"
	// RoleStudentOfficer adds and changes student records.
	RoleStudentOfficer = "student_officer"
)

// Permissions. Operations require them through x-permission in the OpenAPI
// contract.
//
// The catalogue's and students module's permissions are spelt out here
// rather than imported, so identity does not depend on those modules. A test checks every
// permission in the contract is granted by some role.
const (
	PermUsersRead   = "identity:users:read"
	PermRolesManage = "identity:roles:manage"

	PermCatalogueRead   = "catalogue:read"
	PermCatalogueManage = "catalogue:manage"

	PermStudentsRead   = "students:read"
	PermStudentsManage = "students:manage"
)

var rolePermissions = map[string][]string{
	RoleAdministrator: {
		PermUsersRead, PermRolesManage, PermCatalogueRead, PermCatalogueManage, PermStudentsRead, PermStudentsManage,
	},
	RoleCatalogueManager: {PermCatalogueRead, PermCatalogueManage},
	RoleStudentViewer:    {PermStudentsRead},
	RoleStudentOfficer:   {PermStudentsRead, PermStudentsManage},
}

// GrantedPermissions lists every permission some role grants, sorted.
func GrantedPermissions() []string {
	perms := map[string]bool{}
	for _, ps := range rolePermissions {
		for _, p := range ps {
			perms[p] = true
		}
	}

	return slices.Sorted(maps.Keys(perms))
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
