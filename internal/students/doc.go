// Package students owns student records: identity and contact details as
// the VET Information Standard defines them, with its business rules (ADR
// 0012). Every view of a student, and every list, is audited; changes are
// audited through the outbox, naming fields but never their values.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package students
