// Package identity handles sign-in through OpenID Connect, the break-glass administrator account, and role-based access control.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package identity
