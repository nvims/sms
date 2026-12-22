// Package audit records security events (sign-in, access denied, permission changes, record views and changes, STARS submissions) as structured logs.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package audit
