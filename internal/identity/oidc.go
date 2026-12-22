package identity

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity/internal/identitydb"
)

// Reason codes recorded with failed auth.sign_in events. The caller only
// ever sees "sign-in failed": the reason goes to the audit trail.
const (
	ReasonProviderError    = "provider_error"
	ReasonStateMismatch    = "state_mismatch"
	ReasonUnknownState     = "unknown_or_expired_state"
	ReasonCodeExchange     = "code_exchange_failed"
	ReasonIDTokenMissing   = "id_token_missing"
	ReasonIDTokenInvalid   = "id_token_invalid"
	ReasonNonceMismatch    = "nonce_mismatch"
	ReasonDomainNotAllowed = "domain_not_allowed"
)

var (
	errSignInNotConfigured = errors.New("sign-in is not configured")
	signInFailed           = api.GetAuthCallback401JSONResponse{Error: "sign-in failed"}
)

// discover fetches the provider's OpenID configuration on first use and keeps
// it. Done lazily so the SMS starts even while the provider is unreachable.
func (s *Service) discover(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	o := s.opts.OIDC
	if o == nil {
		return nil, nil, errSignInNotConfigured
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.verifier != nil {
		return s.oauth, s.verifier, nil
	}

	pctx := oidc.ClientContext(context.WithoutCancel(ctx), s.opts.HTTPClient)

	provider, err := oidc.NewProvider(pctx, o.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("discover identity provider %s: %w", o.Issuer, err)
	}

	s.oauth = &oauth2.Config{
		ClientID:     o.ClientID,
		ClientSecret: o.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  o.RedirectURL,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}
	// Checks signature (with the provider's published keys), issuer,
	// audience (our client ID) and expiry.
	s.verifier = provider.Verifier(&oidc.Config{ClientID: o.ClientID})

	return s.oauth, s.verifier, nil
}

func (s *Service) unavailable(ctx context.Context, err error) api.GetAuthLogin503JSONResponse {
	if errors.Is(err, errSignInNotConfigured) {
		return api.GetAuthLogin503JSONResponse{Error: "sign-in is not configured"}
	}

	s.log.ErrorContext(ctx, "identity provider unavailable", slog.Any("error", err))

	return api.GetAuthLogin503JSONResponse{Error: "sign-in is unavailable"}
}

// GetAuthLogin starts the authorization code flow with PKCE, state and nonce.
func (s *Service) GetAuthLogin(ctx context.Context, _ api.GetAuthLoginRequestObject) (api.GetAuthLoginResponseObject, error) {
	cfg, _, err := s.discover(ctx)
	if err != nil {
		return s.unavailable(ctx, err), nil
	}

	state, stateHash := newToken()
	nonce, _ := newToken()
	verifier := oauth2.GenerateVerifier()

	if err := s.q.DeleteExpiredLoginAttempts(ctx); err != nil {
		return nil, fmt.Errorf("delete expired login attempts: %w", err)
	}

	err = s.q.InsertLoginAttempt(ctx, identitydb.InsertLoginAttemptParams{
		StateHash:    stateHash,
		Nonce:        nonce,
		PkceVerifier: verifier,
		ExpiresAt:    time.Now().Add(loginAttemptTTL),
	})
	if err != nil {
		return nil, fmt.Errorf("store login attempt: %w", err)
	}

	authURL := cfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))

	return redirect{
		location: authURL,
		cookies:  []*http.Cookie{cookie(LoginCookie, state, int(loginAttemptTTL.Seconds()))},
	}, nil
}

type idClaims struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	// HD is Google's hosted-domain claim: the Workspace domain of the account.
	HD string `json:"hd"`
}

// GetAuthCallback finishes sign-in: it checks the state against the login
// cookie, exchanges the code (with the PKCE verifier), verifies the ID token
// and its nonce, checks the hosted domain, then starts a session.
func (s *Service) GetAuthCallback(ctx context.Context, req api.GetAuthCallbackRequestObject) (api.GetAuthCallbackResponseObject, error) {
	cfg, verifier, err := s.discover(ctx)
	if err != nil {
		u := s.unavailable(ctx, err)

		return api.GetAuthCallback503JSONResponse(u), nil
	}

	p := req.Params
	if p.Error != nil {
		return s.signInFailed(ctx, ReasonProviderError, fmt.Errorf("provider returned error %q", *p.Error)), nil
	}

	state, code, bound := deref(p.State), deref(p.Code), deref(p.UnderscoreUnderscoreHostSmsLogin)

	// The state must come back to the same browser that started sign-in:
	// this stops an attacker signing a victim into the attacker's account.
	if state == "" || code == "" || subtle.ConstantTimeCompare([]byte(state), []byte(bound)) != 1 {
		return s.signInFailed(ctx, ReasonStateMismatch, nil), nil
	}

	attempt, err := s.q.TakeLoginAttempt(ctx, hashToken(state))
	if errors.Is(err, pgx.ErrNoRows) {
		return s.signInFailed(ctx, ReasonUnknownState, nil), nil
	}

	if err != nil {
		return nil, fmt.Errorf("load login attempt: %w", err)
	}

	tok, err := cfg.Exchange(oidc.ClientContext(ctx, s.opts.HTTPClient), code, oauth2.VerifierOption(attempt.PkceVerifier))
	if err != nil {
		return s.signInFailed(ctx, ReasonCodeExchange, err), nil
	}

	rawID, ok := tok.Extra("id_token").(string)
	if !ok || rawID == "" {
		return s.signInFailed(ctx, ReasonIDTokenMissing, nil), nil
	}

	idt, err := verifier.Verify(oidc.ClientContext(ctx, s.opts.HTTPClient), rawID)
	if err != nil {
		return s.signInFailed(ctx, ReasonIDTokenInvalid, err), nil
	}

	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(attempt.Nonce)) != 1 {
		return s.signInFailed(ctx, ReasonNonceMismatch, nil), nil
	}

	var claims idClaims
	if err := idt.Claims(&claims); err != nil {
		return s.signInFailed(ctx, ReasonIDTokenInvalid, err), nil
	}

	if d := s.opts.OIDC.HostedDomain; d != "" && !strings.EqualFold(claims.HD, d) {
		return s.signInFailed(ctx, ReasonDomainNotAllowed, nil), nil
	}

	userID, err := s.q.UpsertUserOnSignIn(ctx, identitydb.UpsertUserOnSignInParams{
		ID:          uuid.Must(uuid.NewV7()),
		Issuer:      idt.Issuer,
		Subject:     idt.Subject,
		Email:       claims.Email,
		DisplayName: claims.Name,
	})
	if err != nil {
		return nil, fmt.Errorf("record user: %w", err)
	}

	session, err := s.startSession(ctx, userID, s.opts.SessionTTL)
	if err != nil {
		return nil, err
	}

	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.SignIn, Outcome: audit.Success, ActorID: userID, Source: source,
	})

	return redirect{
		location: s.opts.AfterSignIn,
		cookies:  []*http.Cookie{session, clearCookie(LoginCookie)},
	}, nil
}

// signInFailed records the failure with its reason and gives the caller a
// generic answer. detail goes to the log only; it never holds tokens.
func (s *Service) signInFailed(ctx context.Context, reason string, detail error) api.GetAuthCallbackResponseObject {
	attrs := []any{slog.String("reason", reason)}
	if detail != nil {
		attrs = append(attrs, slog.Any("error", detail))
	}

	s.log.WarnContext(ctx, "sign-in failed", attrs...)

	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.SignIn, Outcome: audit.Failure, Reason: reason, Source: source,
	})

	return signInFailed
}

// PostAuthLogout ends the session in the cookie, if any, and clears it.
func (s *Service) PostAuthLogout(ctx context.Context, req api.PostAuthLogoutRequestObject) (api.PostAuthLogoutResponseObject, error) {
	if token := deref(req.Params.UnderscoreUnderscoreHostSmsSession); token != "" {
		n, err := s.q.DeleteSession(ctx, hashToken(token))
		if err != nil {
			return nil, fmt.Errorf("delete session: %w", err)
		}

		if p, ok := PrincipalFrom(ctx); ok && n == 1 {
			_ = s.auditor.Record(ctx, audit.Event{
				Type: audit.SignOut, Outcome: audit.Success, ActorID: p.UserID, Source: source,
			})
		}
	}

	return signedOut{}, nil
}

// GetMe describes the signed-in user. Authorize guarantees there is one.
func (s *Service) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return nil, errors.New("GetMe reached without a signed-in user")
	}

	roles := p.Roles
	if roles == nil {
		roles = []string{}
	}

	return api.GetMe200JSONResponse{
		UserId:      p.UserID,
		Email:       p.Email,
		DisplayName: p.DisplayName,
		Roles:       roles,
		Permissions: p.Permissions(),
	}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// redirect is a 302 that sets any number of cookies. The generated response
// type can set only one Set-Cookie header.
type redirect struct {
	location string
	cookies  []*http.Cookie
}

func (r redirect) visit(w http.ResponseWriter) error {
	for _, c := range r.cookies {
		http.SetCookie(w, c)
	}

	w.Header().Set("Location", r.location)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)

	return nil
}

// VisitGetAuthLoginResponse implements api.GetAuthLoginResponseObject.
func (r redirect) VisitGetAuthLoginResponse(w http.ResponseWriter) error { return r.visit(w) }

// VisitGetAuthCallbackResponse implements api.GetAuthCallbackResponseObject.
func (r redirect) VisitGetAuthCallbackResponse(w http.ResponseWriter) error { return r.visit(w) }

// signedOut answers sign-out: it clears the session cookie and sends the
// browser to the home page. 303 makes the browser follow with a GET after
// the sign-out form's POST.
type signedOut struct{}

// VisitPostAuthLogoutResponse implements api.PostAuthLogoutResponseObject.
func (signedOut) VisitPostAuthLogoutResponse(w http.ResponseWriter) error {
	http.SetCookie(w, clearCookie(SessionCookie))
	w.Header().Set("Location", "/")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusSeeOther)

	return nil
}
