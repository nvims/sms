package api

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// PermissionPublic marks an operation that needs no sign-in. Reserve it for
// health probes and the sign-in flow itself.
const PermissionPublic = "public"

// PermissionSignedIn marks an operation open to any signed-in user,
// whatever their roles.
const PermissionSignedIn = "signed_in"

// ExtensionPermission is the OpenAPI extension in which every operation
// declares the permission it requires.
const ExtensionPermission = "x-permission"

// Permissions reads the embedded contract and returns the permission each
// operation requires, keyed by the operation name that the generated strict
// server passes to middleware (the operationId with its first letter
// upper-cased, e.g. getHealthz -> GetHealthz). It fails if any operation does
// not declare a permission.
func Permissions() (map[string]string, error) {
	spec, err := GetSwagger()
	if err != nil {
		return nil, fmt.Errorf("load embedded OpenAPI spec: %w", err)
	}

	perms := map[string]string{}

	var errs []error

	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			if op.OperationID == "" {
				errs = append(errs, fmt.Errorf("%s %s: missing operationId", method, path))

				continue
			}

			perm, _ := op.Extensions[ExtensionPermission].(string)
			if strings.TrimSpace(perm) == "" {
				errs = append(errs, fmt.Errorf("%s %s (%s): missing %s", method, path, op.OperationID, ExtensionPermission))

				continue
			}

			perms[OperationName(op.OperationID)] = perm
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return perms, nil
}

// OperationName converts an OpenAPI operationId to the name the generated
// strict server uses for it.
func OperationName(operationID string) string {
	r, size := utf8.DecodeRuneInString(operationID)

	return string(unicode.ToUpper(r)) + operationID[size:]
}
