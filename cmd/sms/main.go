// Command sms runs the NVIMS Student Management System.
//
// Usage:
//
//	sms serve                                   run the HTTP server
//	sms migrate                                 apply pending database migrations, then exit
//	sms healthcheck                             exit 0 if the local server answers /healthz
//	sms users                                   list users and their roles
//	sms roles grant <issuer> <subject> <role>   give a user a role
//	sms roles revoke <issuer> <subject> <role>  take a role away
//	sms breakglass enrol                        print a one-time link to register a break-glass passkey
//	sms breakglass reset                        remove every break-glass passkey and end its sessions
//
// Configuration comes only from environment variables; see
// internal/platform/config.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/catalogue"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/database"
	"github.com/nvims/sms/internal/platform/health"
	"github.com/nvims/sms/internal/platform/httpserver"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/migrate"
	"github.com/nvims/sms/internal/platform/outbox"
	"github.com/nvims/sms/internal/platform/ratelimit"
	"github.com/nvims/sms/internal/platform/web"
	"github.com/nvims/sms/internal/students"
)

const usage = `usage: sms <command>

commands:
  serve                                   run the HTTP server
  migrate                                 apply pending database migrations, then exit
  healthcheck                             exit 0 if the local server answers /healthz (for containers)
  users                                   list users and their roles
  roles grant <issuer> <subject> <role>   give a user a role (they need not have signed in yet)
  roles revoke <issuer> <subject> <role>  take a role away
  breakglass enrol                        print a one-time link (15 minutes) to register a break-glass passkey
  breakglass reset                        remove every break-glass passkey and end its sessions
`

// maxRequestBody caps every request body. The largest legitimate one is a
// passkey registration, a few kilobytes.
const maxRequestBody = 64 << 10

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)

	stop()
	os.Exit(code)
}

// validArgs reports whether args form a known command line.
func validArgs(args []string) bool {
	switch {
	case len(args) == 1:
		switch args[0] {
		case "serve", "migrate", "healthcheck", "users":
			return true
		}
	case len(args) == 5 && args[0] == "roles":
		return args[1] == "grant" || args[1] == "revoke"
	case len(args) == 2 && args[0] == "breakglass":
		return args[1] == "enrol" || args[1] == "reset"
	}

	return false
}

// run is the testable body of main. It returns the process exit code.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		_, _ = fmt.Fprint(stdout, usage)

		return 0
	}

	if !validArgs(args) {
		if len(args) > 0 {
			_, _ = fmt.Fprintf(stderr, "sms: unknown command %q\n\n", strings.Join(args, " "))
		}

		_, _ = fmt.Fprint(stderr, usage)

		return 2
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		// The logger is not configured yet; write plainly and clearly.
		_, _ = fmt.Fprintf(stderr, "sms: %v\n", err)

		return 1
	}

	cmd := args[0]

	if cmd == "healthcheck" {
		// Plain output: this runs every few seconds as a container probe.
		if err := runHealthcheck(ctx, cfg.HTTPAddr); err != nil {
			_, _ = fmt.Fprintf(stderr, "sms: healthcheck: %v\n", err)

			return 1
		}

		return 0
	}

	// Administration commands print a table on stdout, so logs go to stderr.
	logOut := stdout
	if cmd == "users" || cmd == "roles" || cmd == "breakglass" {
		logOut = stderr
	}

	log := logging.New(logOut, cfg.LogLevel)

	switch cmd {
	case "migrate":
		err = runMigrate(ctx, cfg, log)
	case "serve":
		err = runServe(ctx, cfg, log)
	case "users":
		err = runUsers(ctx, cfg, log, stdout)
	case "roles":
		err = runRoles(ctx, cfg, log, stdout, args[1] == "grant", args[2], args[3], args[4]) //nolint:gosec // validArgs guarantees five arguments
	case "breakglass":
		err = runBreakGlass(ctx, cfg, log, stdout, args[1]) //nolint:gosec // validArgs guarantees two arguments
	}

	if err != nil {
		log.ErrorContext(ctx, "command failed", slog.String("command", cmd), slog.Any("error", err))

		return 1
	}

	return 0
}

func runMigrate(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err //nolint:wrapcheck // already describes itself
	}
	defer pool.Close()

	return migrate.Up(ctx, pool, log) //nolint:wrapcheck // already wrapped
}

// siteNav is the main navigation shown in every page's header. Each link
// names the permission its page's route declares, so people see only what
// they can open (ADR 0007).
var siteNav = []web.NavItem{
	{Label: "Home", Href: "/", Permission: api.PermissionPublic},
	{Label: "Students", Href: "/students", Permission: students.PermRead},
	{Label: "Catalogue", Href: "/catalogue", Permission: catalogue.PermRead},
}

// newRenderer builds the shared page layout.
func newRenderer(cfg config.Config) *web.Renderer {
	opts := web.Options{SignOutURL: "/auth/logout", Nav: siteNav}
	if cfg.OIDC != nil {
		opts.SignInURL = "/auth/login"
	}

	return web.MustNew(opts)
}

// modules are the business modules whose operations the server exposes.
type modules struct {
	identity  *identity.Service
	catalogue *catalogue.Service
	students  *students.Service
}

// newModules builds the modules that sit behind identity. Who is signed in
// comes from the identity module's public interface, passed in so they do
// not import identity.
func newModules(pool *pgxpool.Pool, ids *identity.Service, auditor catalogue.Auditor, log *slog.Logger, pages *web.Renderer) modules {
	return modules{
		identity:  ids,
		catalogue: catalogue.New(pool, auditor, log, catalogue.Options{Pages: pages, Viewer: identity.Viewer, Actor: actorID}),
		students:  students.New(pool, auditor, log, students.Options{Pages: pages, Viewer: identity.Viewer, Actor: actorID}),
	}
}

// actorID is the signed-in user's ID, or uuid.Nil.
func actorID(ctx context.Context) uuid.UUID {
	if p, ok := identity.PrincipalFrom(ctx); ok {
		return p.UserID
	}

	return uuid.Nil
}

// identityOptions maps the configuration onto the identity service.
func identityOptions(cfg config.Config) identity.Options {
	opts := identity.Options{PublicURL: cfg.PublicURL, Pages: newRenderer(cfg)}

	if o := cfg.OIDC; o != nil {
		opts.OIDC = &identity.OIDCOptions{
			Issuer:       o.Issuer,
			ClientID:     o.ClientID,
			ClientSecret: o.ClientSecret,
			RedirectURL:  o.RedirectURL(),
			HostedDomain: o.HostedDomain,
		}
	}

	return opts
}

func runServe(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err //nolint:wrapcheck // already describes itself
	}
	defer pool.Close()

	switch {
	case cfg.OIDC == nil:
		log.WarnContext(ctx, "sign-in is not configured: set SMS_PUBLIC_URL and SMS_OIDC_* to enable it")
	case cfg.OIDC.AllowAnyGoogleAccount:
		log.WarnContext(ctx, "DEVELOPMENT ONLY: any Google account can sign in (hosted-domain check is off). "+
			"Such users get no roles unless granted, but never run like this in production.")
	}

	auditor := audit.New(pool, log)
	iopts := identityOptions(cfg)
	ids := identity.New(pool, auditor, log, iopts)

	if err := ids.BreakGlassAvailable(); err != nil {
		log.WarnContext(ctx, "break-glass administrator unavailable", slog.Any("reason", err))
	}

	// The outbox relay delivers events between modules (ADR 0003).
	relay := outbox.NewRelay(pool, log, outbox.Options{})
	relay.Subscribe(audit.OutboxType, auditor.HandleOutbox)

	if len(cfg.TrustedProxies) == 0 && behindProxy(cfg.PublicURL) {
		log.WarnContext(ctx, "SMS_TRUSTED_PROXIES is not set: sign-in rate limits apply per connecting address, "+
			"so every client behind the reverse proxy shares one limit")
	}

	handler, err := newHandler(pool, newModules(pool, ids, auditor, log, iopts.Pages), iopts.Pages, auditor,
		newLimits(cfg.TrustedProxies), log)
	if err != nil {
		return err
	}

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HTTPAddr, err)
	}

	relayDone := make(chan struct{})

	go func() {
		defer close(relayDone)
		relay.Run(ctx)
	}()

	srv := httpserver.New(cfg.HTTPAddr, handler, log)
	err = httpserver.Serve(ctx, srv, ln, log, httpserver.ShutdownTimeout)

	// Serve returns after ctx is cancelled (or on a server error); the relay
	// stops on the same signal and finishes its current batch first.
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	<-relayDone

	return nil
}

func runUsers(ctx context.Context, cfg config.Config, log *slog.Logger, out io.Writer) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err //nolint:wrapcheck // already describes itself
	}
	defer pool.Close()

	users, err := identity.New(pool, audit.New(pool, log), log, identity.Options{}).ListUsers(ctx)
	if err != nil {
		return err //nolint:wrapcheck // already wrapped
	}

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ISSUER\tSUBJECT\tEMAIL\tNAME\tLAST SIGN-IN\tROLES")

	for _, u := range users {
		last := "never"
		if u.LastSignInAt != nil {
			last = u.LastSignInAt.UTC().Format(time.RFC3339)
		}

		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			u.Issuer, u.Subject, dash(u.Email), dash(u.DisplayName), last, dash(strings.Join(u.Roles, ",")))
	}

	return tw.Flush() //nolint:wrapcheck // writing to stdout
}

func runRoles(ctx context.Context, cfg config.Config, log *slog.Logger, out io.Writer, grant bool, issuer, subject, role string) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err //nolint:wrapcheck // already describes itself
	}
	defer pool.Close()

	ids := identity.New(pool, audit.New(pool, log), log, identity.Options{})

	change, verb := ids.RevokeRole, "revoked"
	if grant {
		change, verb = ids.GrantRole, "granted"
	}

	changed, err := change(ctx, issuer, subject, role)
	if err != nil {
		return err //nolint:wrapcheck // describes itself
	}

	if !changed {
		_, _ = fmt.Fprintf(out, "no change: role %q was already %s\n", role, verb)

		return nil
	}

	_, _ = fmt.Fprintf(out, "role %q %s; the audit event is recorded when `sms serve` next runs its outbox relay\n", role, verb)

	return nil
}

func runBreakGlass(ctx context.Context, cfg config.Config, log *slog.Logger, out io.Writer, action string) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err //nolint:wrapcheck // already describes itself
	}
	defer pool.Close()

	ids := identity.New(pool, audit.New(pool, log), log, identityOptions(cfg))

	if action == "reset" {
		n, err := ids.ResetBreakGlass(ctx)
		if err != nil {
			return err //nolint:wrapcheck // describes itself
		}

		_, _ = fmt.Fprintf(out, "removed %d break-glass passkey(s), pending enrolment links and sessions\n", n)

		return nil
	}

	link, expires, err := ids.EnrolBreakGlass(ctx)
	if err != nil {
		return err //nolint:wrapcheck // describes itself
	}

	_, _ = fmt.Fprintf(out, `Open this link in a browser to register a break-glass passkey.
It works once and expires at %s (15 minutes). Treat it like a password.

%s

Then sign in at %s/break-glass when the identity provider is unavailable.
`, expires.UTC().Format(time.RFC3339), link, cfg.PublicURL)

	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

// rateLimitRules are the limits for the classes operations declare in the
// contract with x-rate-limit (ADR 0008). Each applies per client address
// (IPv6: per /64). Every class the contract uses must have a rule here, or
// the server refuses to start.
var rateLimitRules = map[string]ratelimit.Rule{
	// /auth/login and /auth/callback: two requests per sign-in. Generous,
	// because a campus can put all its staff behind one address at 9am; the
	// identity provider does the real checking.
	"sign-in": {Burst: 60, Every: time.Second},
	// The break-glass JSON endpoints: two requests per sign-in or enrolment,
	// by one administrator. Tight, because each writes a database row and
	// the sign-in is the one local account.
	"break-glass": {Burst: 10, Every: 6 * time.Second},
}

// limits bundles the rate limiter with the proxies whose X-Forwarded-For
// header it believes.
type limits struct {
	limiter *ratelimit.Limiter
	trusted []netip.Prefix
}

func newLimits(trusted []netip.Prefix) limits {
	return limits{limiter: ratelimit.New(rateLimitRules), trusted: trusted}
}

// behindProxy reports whether publicURL is served from somewhere other than
// this machine, so a reverse proxy is expected in front.
func behindProxy(publicURL string) bool {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" {
		return false
	}

	h := u.Hostname()
	if h == "localhost" {
		return false
	}

	a, err := netip.ParseAddr(h)

	return err != nil || !a.IsLoopback()
}

// server composes the handlers of every module into the generated server
// interface. Each module contributes its operations by embedding.
type server struct {
	*health.Handler
	*identity.Service
	*catalogueService
	*studentsService
	*web.Renderer // the shared page assets
}

// catalogueService and studentsService name the embedded module fields,
// which would otherwise clash with identity's (every type is called
// Service).
type (
	catalogueService = catalogue.Service
	studentsService  = students.Service
)

var _ api.StrictServerInterface = server{}

// newHandler builds the HTTP handler. From the outside in: request ID,
// access log, panic recovery, cross-origin (CSRF) protection, request body
// cap, session lookup, then the routes generated from the OpenAPI contract
// with the rate limit and the permission check on every operation.
func newHandler(db health.Pinger, mods modules, pages *web.Renderer, auditor identity.Auditor, lim limits, log *slog.Logger) (http.Handler, error) {
	perms, err := api.Permissions()
	if err != nil {
		return nil, fmt.Errorf("read permissions from the OpenAPI contract: %w", err)
	}

	classes, err := api.RateLimits()
	if err != nil {
		return nil, fmt.Errorf("read rate limits from the OpenAPI contract: %w", err)
	}

	for op, class := range classes {
		if class != api.RateLimitNone && !lim.limiter.Has(class) {
			return nil, fmt.Errorf("operation %s: rate-limit class %q has no rule", op, class)
		}
	}

	strict := api.NewStrictHandlerWithOptions(
		server{
			Handler: health.New(db, log), Service: mods.identity, catalogueService: mods.catalogue,
			studentsService: mods.students, Renderer: pages,
		},
		// The last runs first: the rate limit, then the permission check.
		[]api.StrictMiddlewareFunc{
			identity.Authorize(perms, auditor),
			ratelimit.Middleware(classes, lim.limiter, lim.trusted, log),
		},
		api.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  httpserver.RequestErrorHandler(log),
			ResponseErrorHandlerFunc: httpserver.ResponseErrorHandler(log),
		},
	)

	routes := api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		ErrorHandlerFunc: httpserver.RequestErrorHandler(log),
	})

	h := mods.identity.SessionMiddleware(routes)
	h = http.MaxBytesHandler(h, maxRequestBody)
	// Refuses unsafe (POST, PUT, DELETE...) cross-origin browser requests,
	// using Sec-Fetch-Site or Origin. Go's standard library implementation.
	h = http.NewCrossOriginProtection().Handler(h)
	h = httpserver.NoStore(h)
	h = httpserver.Recover(log)(h)
	h = httpserver.AccessLog(log)(h)
	h = httpserver.RequestID(h)

	return h, nil
}
