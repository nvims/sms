// Package config loads the service configuration from environment variables.
// Environment variables are the only source of configuration.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Environment variable names.
const (
	EnvDatabaseURL = "SMS_DATABASE_URL"
	EnvHTTPAddr    = "SMS_HTTP_ADDR"
	EnvLogLevel    = "SMS_LOG_LEVEL"

	// EnvPublicURL is the URL people use to reach the SMS, e.g.
	// https://sms.example.edu.au. The OIDC redirect URL and the passkey
	// relying party (break-glass administrator) are derived from it.
	EnvPublicURL = "SMS_PUBLIC_URL"

	// EnvTrustedProxies lists the reverse proxies, as addresses or CIDR
	// ranges separated by commas, whose X-Forwarded-For header is believed
	// when working out a client's address for rate limiting.
	EnvTrustedProxies = "SMS_TRUSTED_PROXIES"

	EnvOIDCIssuer       = "SMS_OIDC_ISSUER"
	EnvOIDCClientID     = "SMS_OIDC_CLIENT_ID"
	EnvOIDCClientSecret = "SMS_OIDC_CLIENT_SECRET" //nolint:gosec // the variable name, not a credential
	// EnvOIDCHostedDomain is the Google Workspace domain (hd claim) whose
	// accounts may sign in.
	EnvOIDCHostedDomain = "SMS_OIDC_HOSTED_DOMAIN"
	// EnvOIDCAllowAnyGoogleAccount switches the hosted-domain requirement
	// off, for development with ordinary Google test accounts only.
	EnvOIDCAllowAnyGoogleAccount = "SMS_OIDC_ALLOW_ANY_GOOGLE_ACCOUNT"
)

const (
	defaultHTTPAddr = ":8080"

	// GoogleIssuer is Google's OpenID Connect issuer.
	GoogleIssuer = "https://accounts.google.com"
)

// Config is the validated service configuration.
type Config struct {
	// DatabaseURL is a PostgreSQL connection string. It contains a password:
	// never log it.
	DatabaseURL string
	HTTPAddr    string
	LogLevel    slog.Level
	// PublicURL has no trailing slash. Empty when not set; sign-in and the
	// break-glass administrator both need it.
	PublicURL string
	// TrustedProxies is empty when not set: the connecting address is then
	// the client.
	TrustedProxies []netip.Prefix
	// OIDC is nil when sign-in is not configured.
	OIDC *OIDC
}

// OIDC configures sign-in through the RTO's identity provider.
type OIDC struct {
	// PublicURL is Config.PublicURL, from which the redirect URL is derived.
	PublicURL string
	Issuer    string
	ClientID  string
	// ClientSecret is a secret: never log it.
	ClientSecret string
	// HostedDomain, when set, is required in the ID token's hd claim.
	HostedDomain string
	// AllowAnyGoogleAccount is true only when hosted-domain checking was
	// explicitly switched off for development.
	AllowAnyGoogleAccount bool
}

// RedirectURL is where the identity provider sends people back to.
func (o OIDC) RedirectURL() string { return o.PublicURL + "/auth/callback" }

// String hides the client secret.
func (o OIDC) String() string {
	return fmt.Sprintf("OIDC{PublicURL:%q Issuer:%q ClientID:%q ClientSecret:[redacted] HostedDomain:%q AllowAnyGoogleAccount:%t}",
		o.PublicURL, o.Issuer, o.ClientID, o.HostedDomain, o.AllowAnyGoogleAccount)
}

// LogValue hides the client secret from structured logs.
func (o OIDC) LogValue() slog.Value { return slog.StringValue(o.String()) }

// String hides secrets so a Config can never leak them into logs.
func (c Config) String() string {
	return fmt.Sprintf("Config{DatabaseURL:[redacted] HTTPAddr:%q LogLevel:%s PublicURL:%q TrustedProxies:%v OIDC:%t}",
		c.HTTPAddr, c.LogLevel, c.PublicURL, c.TrustedProxies, c.OIDC != nil)
}

// LogValue implements slog.LogValuer so structured logging also redacts.
func (c Config) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("http_addr", c.HTTPAddr),
		slog.String("log_level", c.LogLevel.String()),
		slog.String("public_url", c.PublicURL),
		slog.Any("trusted_proxies", c.TrustedProxies),
		slog.Bool("sign_in_configured", c.OIDC != nil),
	}

	if c.OIDC != nil {
		attrs = append(attrs,
			slog.String("oidc_issuer", c.OIDC.Issuer),
			slog.String("oidc_hosted_domain", c.OIDC.HostedDomain),
			slog.Bool("oidc_allow_any_google_account", c.OIDC.AllowAnyGoogleAccount))
	}

	return slog.GroupValue(attrs...)
}

// Load reads the configuration using getenv (normally os.Getenv). It reports
// every missing or invalid variable at once, so a misconfigured deployment
// fails at startup with one clear message.
func Load(getenv func(string) string) (Config, error) {
	var (
		cfg  Config
		errs []error
	)

	get := func(k string) string { return strings.TrimSpace(getenv(k)) }

	cfg.DatabaseURL = get(EnvDatabaseURL)
	if cfg.DatabaseURL == "" {
		errs = append(errs, fmt.Errorf("%s is required (a PostgreSQL connection URL)", EnvDatabaseURL))
	}

	cfg.HTTPAddr = get(EnvHTTPAddr)
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = defaultHTTPAddr
	}

	cfg.LogLevel = slog.LevelInfo
	if v := get(EnvLogLevel); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, fmt.Errorf("%s must be one of debug, info, warn, error: got %q", EnvLogLevel, v))
		}
	}

	cfg.PublicURL = strings.TrimRight(get(EnvPublicURL), "/")
	if cfg.PublicURL != "" {
		if err := checkURL(cfg.PublicURL, true); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", EnvPublicURL, err))
		}
	}

	proxies, err := parseProxies(get(EnvTrustedProxies))
	if err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvTrustedProxies, err))
	}

	cfg.TrustedProxies = proxies

	oidc, oidcErrs := loadOIDC(get, cfg.PublicURL)
	cfg.OIDC = oidc
	errs = append(errs, oidcErrs...)

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}

	return cfg, nil
}

// loadOIDC returns nil when none of the SMS_OIDC_* variables is set. Once
// any is set, the required ones, and SMS_PUBLIC_URL, must all be set and
// valid. (publicURL alone is not sign-in: the break-glass administrator
// uses it too.)
func loadOIDC(get func(string) string, publicURL string) (*OIDC, []error) {
	o := OIDC{
		Issuer:       get(EnvOIDCIssuer),
		ClientID:     get(EnvOIDCClientID),
		ClientSecret: get(EnvOIDCClientSecret),
		HostedDomain: strings.ToLower(get(EnvOIDCHostedDomain)),
	}
	allowAny := get(EnvOIDCAllowAnyGoogleAccount)

	if o == (OIDC{}) && allowAny == "" {
		return nil, nil
	}

	o.PublicURL = publicURL

	var errs []error

	required := map[string]string{
		EnvPublicURL: o.PublicURL, EnvOIDCIssuer: o.Issuer,
		EnvOIDCClientID: o.ClientID, EnvOIDCClientSecret: o.ClientSecret,
	}
	for _, k := range []string{EnvPublicURL, EnvOIDCIssuer, EnvOIDCClientID, EnvOIDCClientSecret} {
		if required[k] == "" {
			errs = append(errs, fmt.Errorf("%s is required when sign-in is configured", k))
		}
	}

	if o.Issuer != "" {
		if err := checkURL(o.Issuer, false); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", EnvOIDCIssuer, err))
		}
	}

	if allowAny != "" {
		v, err := strconv.ParseBool(allowAny)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be true or false: got %q", EnvOIDCAllowAnyGoogleAccount, allowAny))
		}

		o.AllowAnyGoogleAccount = v
	}

	switch {
	case o.AllowAnyGoogleAccount && o.HostedDomain != "":
		errs = append(errs, fmt.Errorf("set either %s or %s=true, not both", EnvOIDCHostedDomain, EnvOIDCAllowAnyGoogleAccount))
	case o.AllowAnyGoogleAccount && o.Issuer != GoogleIssuer:
		errs = append(errs, fmt.Errorf("%s applies only to Google (%s)", EnvOIDCAllowAnyGoogleAccount, GoogleIssuer))
	case o.Issuer == GoogleIssuer && o.HostedDomain == "" && !o.AllowAnyGoogleAccount:
		errs = append(errs, fmt.Errorf(
			"%s is required for Google sign-in (the RTO's Workspace domain); for development only, set %s=true instead",
			EnvOIDCHostedDomain, EnvOIDCAllowAnyGoogleAccount))
	}

	if len(errs) > 0 {
		return nil, errs
	}

	return &o, nil
}

// parseProxies reads a comma-separated list of IP addresses and CIDR
// ranges. A bare address is a single-address range.
func parseProxies(raw string) ([]netip.Prefix, error) {
	if raw == "" {
		return nil, nil
	}

	var (
		out  []netip.Prefix
		errs []error
	)

	for item := range strings.SplitSeq(raw, ",") {
		item = strings.TrimSpace(item)

		p, err := parseProxy(item)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q is not an IP address or CIDR range", item))

			continue
		}

		out = append(out, p)
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return out, nil
}

func parseProxy(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, err //nolint:wrapcheck // the caller describes it
		}

		return p.Masked(), nil
	}

	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Prefix{}, errors.New("invalid address")
	}

	a = a.Unmap()

	return netip.PrefixFrom(a, a.BitLen()), nil
}

// checkURL requires an absolute https URL with no query or fragment. Plain
// http is accepted only for a loopback host, for local development and tests.
func checkURL(raw string, noPath bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return fmt.Errorf("must be an absolute URL without credentials, query or fragment: got %q", raw)
	}

	if noPath && u.Path != "" {
		return fmt.Errorf("must not have a path: got %q", raw)
	}

	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}

		return fmt.Errorf("must use https (plain http is allowed only for localhost): got %q", raw)
	default:
		return fmt.Errorf("must use https: got %q", raw)
	}
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}
