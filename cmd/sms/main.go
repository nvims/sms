// Command sms runs the NVIMS Student Management System.
//
// Usage:
//
//	sms serve        run the HTTP server
//	sms migrate      apply pending database migrations, then exit
//	sms healthcheck  exit 0 if the local server answers /healthz (for containers)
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
	"os"
	"os/signal"
	"syscall"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity"
	"github.com/nvims/sms/internal/platform/config"
	"github.com/nvims/sms/internal/platform/database"
	"github.com/nvims/sms/internal/platform/health"
	"github.com/nvims/sms/internal/platform/httpserver"
	"github.com/nvims/sms/internal/platform/logging"
	"github.com/nvims/sms/internal/platform/migrate"
	"github.com/nvims/sms/internal/platform/outbox"
)

const usage = `usage: sms <command>

commands:
  serve        run the HTTP server
  migrate      apply pending database migrations, then exit
  healthcheck  exit 0 if the local server answers /healthz (for containers)
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)

	stop()
	os.Exit(code)
}

// run is the testable body of main. It returns the process exit code.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		_, _ = fmt.Fprint(stderr, usage)

		return 2
	}

	cmd := args[0]
	switch cmd {
	case "serve", "migrate", "healthcheck":
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)

		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "sms: unknown command %q\n\n%s", cmd, usage)

		return 2
	}

	cfg, err := config.Load(getenv)
	if err != nil {
		// The logger is not configured yet; write plainly and clearly.
		_, _ = fmt.Fprintf(stderr, "sms: %v\n", err)

		return 1
	}

	if cmd == "healthcheck" {
		// Plain output: this runs every few seconds as a container probe.
		if err := runHealthcheck(ctx, cfg.HTTPAddr); err != nil {
			_, _ = fmt.Fprintf(stderr, "sms: healthcheck: %v\n", err)

			return 1
		}

		return 0
	}

	log := logging.New(stdout, cfg.LogLevel)

	if cmd == "migrate" {
		err = runMigrate(ctx, cfg, log)
	} else {
		err = runServe(ctx, cfg, log)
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

func runServe(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	pool, err := database.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err //nolint:wrapcheck // already describes itself
	}
	defer pool.Close()

	auditor := audit.New(pool, log)

	// The outbox relay delivers events between modules (ADR 0003).
	relay := outbox.NewRelay(pool, log, outbox.Options{})
	relay.Subscribe(audit.OutboxType, auditor.HandleOutbox)

	handler, err := newHandler(pool, auditor, log)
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

// server composes the handlers of every module into the generated server
// interface. Each module contributes its operations by embedding.
type server struct {
	*health.Handler
}

var _ api.StrictServerInterface = server{}

// newHandler builds the HTTP handler: routes generated from the OpenAPI
// contract, the permission check on every operation, and request ID,
// access logging and panic recovery around everything.
func newHandler(db health.Pinger, auditor identity.Auditor, log *slog.Logger) (http.Handler, error) {
	perms, err := api.Permissions()
	if err != nil {
		return nil, fmt.Errorf("read permissions from the OpenAPI contract: %w", err)
	}

	strict := api.NewStrictHandlerWithOptions(
		server{Handler: health.New(db, log)},
		[]api.StrictMiddlewareFunc{identity.Authorize(perms, auditor)},
		api.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  httpserver.RequestErrorHandler(log),
			ResponseErrorHandlerFunc: httpserver.ResponseErrorHandler(log),
		},
	)

	routes := api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		ErrorHandlerFunc: httpserver.RequestErrorHandler(log),
	})

	h := httpserver.Recover(log)(routes)
	h = httpserver.AccessLog(log)(h)
	h = httpserver.RequestID(h)

	return h, nil
}
