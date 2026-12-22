// Package platform provides shared infrastructure for all modules: configuration, logging, database access, migrations, health checks, HTTP serving, the page layout, the outbox and test helpers (dbtest, oidctest, passkeytest). It holds no business rules.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package platform
