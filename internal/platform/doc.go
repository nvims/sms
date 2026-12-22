// Package platform provides shared infrastructure for all modules: configuration, logging, database access, HTTP serving and the outbox. It holds no business rules.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package platform
