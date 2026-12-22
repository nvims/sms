package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/nvims/sms/internal/identity/internal/identitydb"
	"github.com/nvims/sms/internal/platform/web"
)

// Cookie names. The __Host- prefix makes the browser insist on Secure,
// Path=/ and no Domain, so no other host can set or read them.
const (
	SessionCookie = "__Host-sms_session"
	LoginCookie   = "__Host-sms_login"
	// PasskeyCookie ties a passkey ceremony to the browser that began it.
	PasskeyCookie = "__Host-sms_passkey" //nolint:gosec // a cookie name, not a credential
)

const (
	defaultSessionTTL  = 12 * time.Hour
	defaultIdleTimeout = time.Hour
	loginAttemptTTL    = 10 * time.Minute
	providerTimeout    = 10 * time.Second
	tokenBytes         = 32 // 256-bit random session tokens and state values
)

// OIDCOptions configure sign-in through the RTO's identity provider.
type OIDCOptions struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	// HostedDomain, when set, must equal the ID token's hd claim (Google
	// Workspace). Empty means any account the provider vouches for.
	HostedDomain string
}

// Options configure the identity service.
type Options struct {
	// OIDC is nil when sign-in is not configured: the sign-in endpoints then
	// answer 503, and existing sessions keep working.
	OIDC *OIDCOptions
	// PublicURL is the URL people use to reach the SMS. The break-glass
	// administrator's passkeys are bound to it (its host is the WebAuthn
	// relying party ID). Empty disables the break-glass endpoints.
	PublicURL string
	// SessionTTL is the absolute session lifetime; IdleTimeout ends a
	// session that has not been used for that long.
	SessionTTL  time.Duration
	IdleTimeout time.Duration
	// AfterSignIn is where the browser goes once signed in.
	AfterSignIn string
	// HTTPClient talks to the identity provider. Defaults to one with a
	// 10-second timeout.
	HTTPClient *http.Client
	// Pages renders the module's HTML pages in the shared layout. Defaults
	// to a layout with no navigation.
	Pages *web.Renderer
}

// Service implements sign-in, sessions and role administration. It
// implements the identity operations of the generated API server.
type Service struct {
	pool    *pgxpool.Pool
	q       *identitydb.Queries
	auditor Auditor
	log     *slog.Logger
	opts    Options

	mu       sync.Mutex
	oauth    *oauth2.Config
	verifier *oidc.IDTokenVerifier

	// webauthn is nil when the break-glass administrator is unavailable;
	// passkeyErr then says why.
	webauthn   *webauthn.WebAuthn
	rpID       string
	passkeyErr error

	pages pages
}

// New returns the identity service.
func New(pool *pgxpool.Pool, auditor Auditor, log *slog.Logger, opts Options) *Service {
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = defaultSessionTTL
	}

	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = defaultIdleTimeout
	}

	if opts.AfterSignIn == "" {
		opts.AfterSignIn = "/"
	}

	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: providerTimeout}
	}

	if opts.Pages == nil {
		opts.Pages = web.MustNew(web.Options{SignOutURL: "/auth/logout"})
	}

	s := &Service{pool: pool, q: identitydb.New(pool), auditor: auditor, log: log, opts: opts, pages: newPages(opts.Pages)}
	s.webauthn, s.rpID, s.passkeyErr = newWebAuthn(opts.PublicURL)

	return s
}

// BreakGlassAvailable reports whether the break-glass administrator can be
// used, and if not, why.
func (s *Service) BreakGlassAvailable() error { return s.passkeyErr }

// newToken returns a random token for a cookie and the SHA-256 hash that is
// stored in its place.
func newToken() (string, []byte) {
	b := make([]byte, tokenBytes)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error

	token := base64.RawURLEncoding.EncodeToString(b)

	return token, hashToken(token)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))

	return h[:]
}

func cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   true,
		HttpOnly: true,
		// Lax, not Strict: the identity provider's redirect back to
		// /auth/callback is a cross-site navigation and must carry the
		// login cookie. Unsafe cross-site requests are blocked separately.
		SameSite: http.SameSiteLaxMode,
	}
}

func clearCookie(name string) *http.Cookie { return cookie(name, "", -1) }
