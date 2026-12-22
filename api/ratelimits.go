package api

import (
	"errors"
	"fmt"
	"strings"
)

// ExtensionRateLimit is the OpenAPI extension in which an operation names
// its rate-limit class (ADR 0008). Every public operation must declare one,
// even if it is RateLimitNone, so leaving an unauthenticated endpoint
// unlimited is always a visible choice.
const ExtensionRateLimit = "x-rate-limit"

// RateLimitNone marks an operation that is deliberately not rate limited.
const RateLimitNone = "none"

// RateLimits reads the embedded contract and returns the rate-limit class of
// every operation that declares one, keyed like Permissions. It fails if a
// public operation does not declare a class.
func RateLimits() (map[string]string, error) {
	spec, err := GetSwagger()
	if err != nil {
		return nil, fmt.Errorf("load embedded OpenAPI spec: %w", err)
	}

	classes := map[string]string{}

	var errs []error

	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			raw, present := op.Extensions[ExtensionRateLimit]
			class, _ := raw.(string)
			class = strings.TrimSpace(class)

			if present && class == "" {
				errs = append(errs, fmt.Errorf("%s %s (%s): %s must be a class name or %q", method, path, op.OperationID, ExtensionRateLimit, RateLimitNone))

				continue
			}

			if class == "" {
				if perm, _ := op.Extensions[ExtensionPermission].(string); perm == PermissionPublic {
					errs = append(errs, fmt.Errorf("%s %s (%s): public operations must declare %s", method, path, op.OperationID, ExtensionRateLimit))
				}

				continue
			}

			classes[OperationName(op.OperationID)] = class
		}
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return classes, nil
}
