package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/nvims/sms/api"
	"github.com/nvims/sms/internal/audit"
	"github.com/nvims/sms/internal/identity/internal/identitydb"
	"github.com/nvims/sms/internal/platform/outbox"
)

// The break-glass administrator (ADR 0006) is the one local account: for
// when the identity provider is down or misconfigured. It signs in only with
// a passkey, which requires user verification (PIN or biometric) on the
// authenticator, so it is multi-factor by itself.
const (
	// BreakGlassIssuer and BreakGlassSubject identify the break-glass
	// administrator in identity.users. An identity provider cannot produce
	// this issuer: OIDC issuers are verified https URLs.
	BreakGlassIssuer  = "urn:nvims:sms:break-glass"
	BreakGlassSubject = "administrator"

	breakGlassDisplayName = "Break-glass administrator"
	rpDisplayName         = "NVIMS SMS"

	// BreakGlassSessionTTL is deliberately short: break-glass is for fixing
	// sign-in, not for everyday work.
	BreakGlassSessionTTL = time.Hour
	// EnrolmentTTL is how long an enrolment link printed by
	// `sms breakglass enrol` stays usable.
	EnrolmentTTL = 15 * time.Minute
	ceremonyTTL  = 5 * time.Minute

	ceremonyRegister = "register"
	ceremonyLogin    = "login"
)

// Reason codes for break-glass audit events.
const (
	ReasonBreakGlass          = "break_glass"
	ReasonBreakGlassEnrolment = "break_glass_enrolment"
	ReasonBreakGlassReset     = "break_glass_reset"
	ReasonEnrolmentInvalid    = "enrolment_link_invalid"
	ReasonCeremonyInvalid     = "passkey_ceremony_invalid"
	ReasonRegistrationFailed  = "passkey_registration_failed"
	ReasonNoPasskey           = "no_passkey_enrolled" //nolint:gosec // an audit reason code, not a credential
	ReasonPasskeyInvalid      = "passkey_invalid"
	ReasonPasskeyCloned       = "passkey_clone_warning"
)

var (
	errBreakGlassNotConfigured = errors.New("the break-glass administrator needs SMS_PUBLIC_URL")
	breakGlassUnavailable      = api.Error{Error: "the break-glass administrator is not configured"}
	breakGlassSignInFailed     = api.Error{Error: "sign-in failed"}
	enrolmentFailed            = api.Error{Error: "enrolment failed"}
)

// newWebAuthn configures the WebAuthn relying party from the public URL: its
// host is the relying party ID, and it is the only accepted origin.
func newWebAuthn(publicURL string) (*webauthn.WebAuthn, string, error) {
	if publicURL == "" {
		return nil, "", errBreakGlassNotConfigured
	}

	u, err := url.Parse(publicURL)
	if err != nil {
		return nil, "", fmt.Errorf("break-glass administrator: parse public URL: %w", err)
	}

	timeout := webauthn.TimeoutConfig{Enforce: true, Timeout: ceremonyTTL, TimeoutUVD: ceremonyTTL}

	wa, err := webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: rpDisplayName,
		RPOrigins:     []string{publicURL},
		// No attestation: we do not restrict authenticator makes, and it
		// avoids collecting device information.
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementPreferred,
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		// For example an IP address: WebAuthn needs a host name.
		return nil, "", fmt.Errorf("break-glass administrator: SMS_PUBLIC_URL %q cannot be a passkey relying party: %w", publicURL, err)
	}

	return wa, u.Hostname(), nil
}

// passkeyUser adapts the break-glass administrator to go-webauthn. The user
// handle is the user's UUID: stable, and not personal information.
type passkeyUser struct {
	id    uuid.UUID
	creds []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.id[:] }
func (u passkeyUser) WebAuthnName() string                       { return "break-glass-administrator" }
func (u passkeyUser) WebAuthnDisplayName() string                { return breakGlassDisplayName }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (s *Service) loadPasskeyUser(ctx context.Context, q *identitydb.Queries, userID uuid.UUID) (passkeyUser, error) {
	rows, err := q.ListPasskeys(ctx, identitydb.ListPasskeysParams{RpID: s.rpID, UserID: userID})
	if err != nil {
		return passkeyUser{}, fmt.Errorf("load passkeys: %w", err)
	}

	creds := make([]webauthn.Credential, len(rows))

	for i, r := range rows {
		transports := make([]protocol.AuthenticatorTransport, len(r.Transports))
		for j, t := range r.Transports {
			transports[j] = protocol.AuthenticatorTransport(t)
		}

		creds[i] = webauthn.Credential{
			ID:                r.CredentialID,
			PublicKey:         r.PublicKey,
			AttestationType:   r.AttestationType,
			AttestationFormat: r.AttestationFormat,
			Transport:         transports,
			Flags:             webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(r.Flags)), //nolint:gosec // CHECK keeps it in 0..255
			Authenticator: webauthn.Authenticator{
				AAGUID:       r.Aaguid,
				SignCount:    uint32(r.SignCount), //nolint:gosec // CHECK keeps it in uint32 range
				CloneWarning: r.CloneWarning,
				Attachment:   protocol.AuthenticatorAttachment(r.Attachment),
			},
		}
	}

	return passkeyUser{id: userID, creds: creds}, nil
}

func descriptors(creds []webauthn.Credential) []protocol.CredentialDescriptor {
	out := make([]protocol.CredentialDescriptor, len(creds))
	for i, c := range creds {
		out[i] = c.Descriptor()
	}

	return out
}

// beginCeremony stores the WebAuthn session data server-side, keyed by a
// hash of a random value that goes to the browser in the passkey cookie.
func (s *Service) beginCeremony(ctx context.Context, kind string, userID uuid.UUID, enrolmentHash []byte, session *webauthn.SessionData) (*http.Cookie, error) {
	data, err := json.Marshal(session)
	if err != nil {
		return nil, fmt.Errorf("encode passkey session: %w", err)
	}

	if err := s.q.DeleteExpiredPasskeyCeremonies(ctx); err != nil {
		return nil, fmt.Errorf("delete expired passkey ceremonies: %w", err)
	}

	state, stateHash := newToken()

	err = s.q.InsertPasskeyCeremony(ctx, identitydb.InsertPasskeyCeremonyParams{
		StateHash:     stateHash,
		Kind:          kind,
		UserID:        userID,
		EnrolmentHash: enrolmentHash,
		SessionData:   data,
		ExpiresAt:     time.Now().Add(ceremonyTTL),
	})
	if err != nil {
		return nil, fmt.Errorf("store passkey ceremony: %w", err)
	}

	return cookie(PasskeyCookie, state, int(ceremonyTTL.Seconds())), nil
}

// takeCeremony uses up the ceremony named by the passkey cookie. It is
// single use whether or not the ceremony then succeeds.
func (s *Service) takeCeremony(ctx context.Context, kind string, state *string) (identitydb.TakePasskeyCeremonyRow, webauthn.SessionData, error) {
	var session webauthn.SessionData

	if deref(state) == "" {
		return identitydb.TakePasskeyCeremonyRow{}, session, pgx.ErrNoRows
	}

	row, err := s.q.TakePasskeyCeremony(ctx, identitydb.TakePasskeyCeremonyParams{
		StateHash: hashToken(*state), Kind: kind,
	})
	if err != nil {
		return row, session, err //nolint:wrapcheck // callers check for pgx.ErrNoRows
	}

	if err := json.Unmarshal(row.SessionData, &session); err != nil {
		return row, session, fmt.Errorf("decode passkey session: %w", err)
	}

	return row, session, nil
}

// PostBreakGlassEnrolOptions checks an enrolment link and starts registering
// a passkey.
func (s *Service) PostBreakGlassEnrolOptions(ctx context.Context, req api.PostBreakGlassEnrolOptionsRequestObject) (api.PostBreakGlassEnrolOptionsResponseObject, error) {
	if s.webauthn == nil {
		return api.PostBreakGlassEnrolOptions503JSONResponse(breakGlassUnavailable), nil
	}

	const op = "PostBreakGlassEnrolOptions"

	enrolmentHash := hashToken(req.Body.Token)

	userID, err := s.q.PeekPasskeyEnrolment(ctx, enrolmentHash)
	if errors.Is(err, pgx.ErrNoRows) {
		s.enrolmentFailed(ctx, op, ReasonEnrolmentInvalid, uuid.Nil, nil)

		return api.PostBreakGlassEnrolOptions401JSONResponse(enrolmentFailed), nil
	}

	if err != nil {
		return nil, fmt.Errorf("check enrolment link: %w", err)
	}

	user, err := s.loadPasskeyUser(ctx, s.q, userID)
	if err != nil {
		return nil, err
	}

	// Excluding existing passkeys stops the same authenticator being
	// registered twice.
	creation, session, err := s.webauthn.BeginRegistration(user, webauthn.WithExclusions(descriptors(user.creds)))
	if err != nil {
		return nil, fmt.Errorf("begin passkey registration: %w", err)
	}

	c, err := s.beginCeremony(ctx, ceremonyRegister, userID, enrolmentHash, session)
	if err != nil {
		return nil, err
	}

	return passkeyOptions{cookie: c, body: creation}, nil
}

// PostBreakGlassEnrolFinish verifies the new passkey and saves it, using up
// the enrolment link.
func (s *Service) PostBreakGlassEnrolFinish(ctx context.Context, req api.PostBreakGlassEnrolFinishRequestObject) (api.PostBreakGlassEnrolFinishResponseObject, error) {
	if s.webauthn == nil {
		return api.PostBreakGlassEnrolFinish503JSONResponse(breakGlassUnavailable), nil
	}

	const op = "PostBreakGlassEnrolFinish"

	fail := func(reason string, actor uuid.UUID, detail error) (api.PostBreakGlassEnrolFinishResponseObject, error) {
		s.enrolmentFailed(ctx, op, reason, actor, detail)

		return api.PostBreakGlassEnrolFinish401JSONResponse(enrolmentFailed), nil
	}

	ceremony, session, err := s.takeCeremony(ctx, ceremonyRegister, req.Params.UnderscoreUnderscoreHostSmsPasskey)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(ReasonCeremonyInvalid, uuid.Nil, nil)
	}

	if err != nil {
		return nil, err
	}

	raw, err := json.Marshal(req.Body)
	if err != nil {
		return nil, fmt.Errorf("re-encode credential: %w", err)
	}

	parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
	if err != nil {
		return fail(ReasonRegistrationFailed, ceremony.UserID, err)
	}

	user, err := s.loadPasskeyUser(ctx, s.q, ceremony.UserID)
	if err != nil {
		return nil, err
	}

	// Checks the challenge, origin, relying party ID, user presence and
	// verification, and the credential's public key and algorithm.
	cred, err := s.webauthn.CreateCredential(user, session, parsed)
	if err != nil {
		return fail(ReasonRegistrationFailed, ceremony.UserID, err)
	}

	passkeyID := uuid.Must(uuid.NewV7())

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := identitydb.New(tx)

		// The link is used up only now, so a cancelled or failed attempt
		// can be retried with the same link until it expires.
		enrolment, err := q.TakePasskeyEnrolment(ctx, ceremony.EnrolmentHash)
		if err != nil {
			return err //nolint:wrapcheck // checked for pgx.ErrNoRows below
		}

		transports := make([]string, len(cred.Transport))
		for i, t := range cred.Transport {
			transports[i] = string(t)
		}

		err = q.InsertPasskey(ctx, identitydb.InsertPasskeyParams{
			ID:                passkeyID,
			UserID:            enrolment.UserID,
			RpID:              s.rpID,
			CredentialID:      cred.ID,
			PublicKey:         cred.PublicKey,
			AttestationType:   cred.AttestationType,
			AttestationFormat: cred.AttestationFormat,
			Transports:        transports,
			Aaguid:            orEmpty(cred.Authenticator.AAGUID),
			SignCount:         int64(cred.Authenticator.SignCount),
			Attachment:        string(cred.Authenticator.Attachment),
			Flags:             int16(cred.Flags.ProtocolValue()),
		})
		if err != nil {
			return fmt.Errorf("save passkey: %w", err)
		}

		return writeAudit(ctx, tx, audit.Event{
			Type:       audit.RecordCreated,
			Outcome:    audit.Success,
			ActorID:    enrolment.UserID,
			RecordType: "passkey",
			RecordID:   passkeyID,
			Operation:  op,
			Reason:     ReasonBreakGlassEnrolment,
			Source:     source,
		})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(ReasonEnrolmentInvalid, ceremony.UserID, nil)
	}

	if err != nil {
		return nil, err //nolint:wrapcheck // wrapped inside
	}

	s.log.WarnContext(ctx, "break-glass passkey enrolled", slog.String("passkey_id", passkeyID.String()))

	return passkeyDone{cookies: []*http.Cookie{clearCookie(PasskeyCookie)}}, nil
}

func (s *Service) enrolmentFailed(ctx context.Context, op, reason string, actor uuid.UUID, detail error) {
	attrs := []any{slog.String("reason", reason)}
	if detail != nil {
		attrs = append(attrs, slog.Any("error", detail))
	}

	s.log.WarnContext(ctx, "break-glass passkey enrolment failed", attrs...)

	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.RecordCreated, Outcome: audit.Failure, ActorID: actor,
		Operation: op, Reason: reason, Source: source,
	})
}

// PostBreakGlassLoginOptions starts a break-glass sign-in.
func (s *Service) PostBreakGlassLoginOptions(ctx context.Context, _ api.PostBreakGlassLoginOptionsRequestObject) (api.PostBreakGlassLoginOptionsResponseObject, error) {
	if s.webauthn == nil {
		return api.PostBreakGlassLoginOptions503JSONResponse(breakGlassUnavailable), nil
	}

	userID, err := s.q.FindUser(ctx, identitydb.FindUserParams{Issuer: BreakGlassIssuer, Subject: BreakGlassSubject})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("find break-glass administrator: %w", err)
	}

	var user passkeyUser
	if err == nil {
		if user, err = s.loadPasskeyUser(ctx, s.q, userID); err != nil {
			return nil, err
		}
	}

	if len(user.creds) == 0 {
		s.breakGlassFailed(ctx, ReasonNoPasskey, nil)

		return api.PostBreakGlassLoginOptions401JSONResponse(breakGlassSignInFailed), nil
	}

	assertion, session, err := s.webauthn.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, fmt.Errorf("begin passkey sign-in: %w", err)
	}

	c, err := s.beginCeremony(ctx, ceremonyLogin, userID, nil, session)
	if err != nil {
		return nil, err
	}

	return passkeyOptions{cookie: c, body: assertion}, nil
}

// PostBreakGlassLoginFinish verifies the passkey's signature and starts a
// short session for the break-glass administrator.
func (s *Service) PostBreakGlassLoginFinish(ctx context.Context, req api.PostBreakGlassLoginFinishRequestObject) (api.PostBreakGlassLoginFinishResponseObject, error) {
	if s.webauthn == nil {
		return api.PostBreakGlassLoginFinish503JSONResponse(breakGlassUnavailable), nil
	}

	fail := func(reason string, detail error) (api.PostBreakGlassLoginFinishResponseObject, error) {
		s.breakGlassFailed(ctx, reason, detail)

		return api.PostBreakGlassLoginFinish401JSONResponse(breakGlassSignInFailed), nil
	}

	ceremony, session, err := s.takeCeremony(ctx, ceremonyLogin, req.Params.UnderscoreUnderscoreHostSmsPasskey)
	if errors.Is(err, pgx.ErrNoRows) {
		return fail(ReasonCeremonyInvalid, nil)
	}

	if err != nil {
		return nil, err
	}

	raw, err := json.Marshal(req.Body)
	if err != nil {
		return nil, fmt.Errorf("re-encode credential: %w", err)
	}

	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return fail(ReasonPasskeyInvalid, err)
	}

	user, err := s.loadPasskeyUser(ctx, s.q, ceremony.UserID)
	if err != nil {
		return nil, err
	}

	// Checks the challenge, origin, relying party ID, user presence and
	// verification, that the credential is one of this user's, and the
	// signature against its stored public key.
	cred, err := s.webauthn.ValidateLogin(user, session, parsed)
	if err != nil {
		return fail(ReasonPasskeyInvalid, err)
	}

	used := !cred.Authenticator.CloneWarning

	err = s.q.UpdatePasskeyAfterUse(ctx, identitydb.UpdatePasskeyAfterUseParams{
		SignCount:    int64(cred.Authenticator.SignCount),
		CloneWarning: cred.Authenticator.CloneWarning,
		Flags:        int16(cred.Flags.ProtocolValue()),
		Used:         used,
		RpID:         s.rpID,
		CredentialID: cred.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("update passkey: %w", err)
	}

	// A signature counter that went backwards means the private key may
	// have been copied. Refuse; `sms breakglass reset` then re-enrol.
	if !used {
		return fail(ReasonPasskeyCloned, nil)
	}

	userID, err := s.q.UpsertUserOnSignIn(ctx, identitydb.UpsertUserOnSignInParams{
		ID:          uuid.Must(uuid.NewV7()),
		Issuer:      BreakGlassIssuer,
		Subject:     BreakGlassSubject,
		DisplayName: breakGlassDisplayName,
	})
	if err != nil {
		return nil, fmt.Errorf("record sign-in: %w", err)
	}

	sessionCookie, err := s.startSession(ctx, userID, BreakGlassSessionTTL)
	if err != nil {
		return nil, err
	}

	s.log.WarnContext(ctx, "break-glass administrator signed in", slog.String("user_id", userID.String()))

	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.SignIn, Outcome: audit.Success, ActorID: userID, Reason: ReasonBreakGlass, Source: source,
	})

	return passkeyDone{cookies: []*http.Cookie{sessionCookie, clearCookie(PasskeyCookie)}}, nil
}

func (s *Service) breakGlassFailed(ctx context.Context, reason string, detail error) {
	attrs := []any{slog.String("reason", reason)}
	if detail != nil {
		attrs = append(attrs, slog.Any("error", detail))
	}

	s.log.WarnContext(ctx, "break-glass sign-in failed", attrs...)

	_ = s.auditor.Record(ctx, audit.Event{
		Type: audit.SignIn, Outcome: audit.Failure, Reason: reason, Source: source,
	})
}

// EnrolBreakGlass creates the break-glass administrator if needed, makes
// sure it has the administrator role, and returns a one-time link for
// registering a passkey. For `sms breakglass enrol`: whoever can run it
// already controls the server.
func (s *Service) EnrolBreakGlass(ctx context.Context) (string, time.Time, error) {
	if s.webauthn == nil {
		return "", time.Time{}, s.passkeyErr
	}

	token, tokenHash := newToken()
	expires := time.Now().Add(EnrolmentTTL)

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := identitydb.New(tx)

		userID, err := q.EnsureUser(ctx, identitydb.EnsureUserParams{
			ID: uuid.Must(uuid.NewV7()), Issuer: BreakGlassIssuer, Subject: BreakGlassSubject,
		})
		if err != nil {
			return fmt.Errorf("create break-glass administrator: %w", err)
		}

		granted, err := q.GrantRole(ctx, identitydb.GrantRoleParams{UserID: userID, Role: RoleAdministrator})
		if err != nil {
			return fmt.Errorf("grant administrator role: %w", err)
		}

		if granted > 0 {
			err = writeAudit(ctx, tx, audit.Event{
				Type: audit.PermissionChanged, Outcome: audit.Success, ActorID: actor(ctx),
				RecordType: "user", RecordID: userID, Permission: RoleAdministrator,
				Reason: "role_granted", Source: source,
			})
			if err != nil {
				return err
			}
		}

		if err := q.DeleteExpiredPasskeyEnrolments(ctx); err != nil {
			return fmt.Errorf("delete expired enrolment links: %w", err)
		}

		enrolmentID := uuid.Must(uuid.NewV7())

		err = q.InsertPasskeyEnrolment(ctx, identitydb.InsertPasskeyEnrolmentParams{
			TokenHash: tokenHash, ID: enrolmentID, UserID: userID, ExpiresAt: expires,
		})
		if err != nil {
			return fmt.Errorf("store enrolment link: %w", err)
		}

		return writeAudit(ctx, tx, audit.Event{
			Type: audit.RecordCreated, Outcome: audit.Success, ActorID: actor(ctx),
			RecordType: "passkey_enrolment", RecordID: enrolmentID,
			Reason: ReasonBreakGlassEnrolment, Source: source,
		})
	})
	if err != nil {
		return "", time.Time{}, err //nolint:wrapcheck // wrapped inside
	}

	// The token is in the fragment, which browsers never send to the
	// server, so it stays out of access logs and Referer headers.
	return s.opts.PublicURL + "/break-glass/enrol#token=" + token, expires, nil
}

// ResetBreakGlass removes every passkey and pending enrolment link of the
// break-glass administrator and ends its sessions. It returns how many
// passkeys were removed.
func (s *Service) ResetBreakGlass(ctx context.Context) (int, error) {
	removed := 0

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := identitydb.New(tx)

		userID, err := q.FindUser(ctx, identitydb.FindUserParams{Issuer: BreakGlassIssuer, Subject: BreakGlassSubject})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("find break-glass administrator: %w", err)
		}

		ids, err := q.DeleteUserPasskeys(ctx, userID)
		if err != nil {
			return fmt.Errorf("delete passkeys: %w", err)
		}

		removed = len(ids)

		if _, err := q.DeleteUserPasskeyEnrolments(ctx, userID); err != nil {
			return fmt.Errorf("delete enrolment links: %w", err)
		}

		if err := q.DeleteUserPasskeyCeremonies(ctx, userID); err != nil {
			return fmt.Errorf("delete passkey ceremonies: %w", err)
		}

		sessions, err := q.DeleteUserSessions(ctx, userID)
		if err != nil {
			return fmt.Errorf("end sessions: %w", err)
		}

		for _, id := range ids {
			err := writeAudit(ctx, tx, audit.Event{
				Type: audit.RecordDeleted, Outcome: audit.Success, ActorID: actor(ctx),
				RecordType: "passkey", RecordID: id, Reason: ReasonBreakGlassReset, Source: source,
			})
			if err != nil {
				return err
			}
		}

		if sessions > 0 {
			return writeAudit(ctx, tx, audit.Event{
				Type: audit.SignOut, Outcome: audit.Success, ActorID: actor(ctx),
				RecordType: "user", RecordID: userID, Reason: ReasonBreakGlassReset, Source: source,
			})
		}

		return nil
	})
	if err != nil {
		return 0, err //nolint:wrapcheck // wrapped inside
	}

	return removed, nil
}

// writeAudit writes an audit event to the outbox in tx, so it commits with
// the change it describes.
func writeAudit(ctx context.Context, tx pgx.Tx, e audit.Event) error {
	msg, err := audit.OutboxMessage(ctx, e)
	if err != nil {
		return err //nolint:wrapcheck // describes itself
	}

	_, err = outbox.Write(ctx, tx, msg)

	return err //nolint:wrapcheck // describes itself
}

func orEmpty(b []byte) []byte {
	if b == nil {
		return []byte{}
	}

	return b
}

// passkeyOptions answers the options requests: the WebAuthn options as JSON,
// and the cookie that ties the ceremony to this browser.
type passkeyOptions struct {
	cookie *http.Cookie
	body   any
}

func (o passkeyOptions) visit(w http.ResponseWriter) error {
	http.SetCookie(w, o.cookie)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	return json.NewEncoder(w).Encode(o.body) //nolint:wrapcheck // response already started
}

// VisitPostBreakGlassEnrolOptionsResponse implements the generated interface.
func (o passkeyOptions) VisitPostBreakGlassEnrolOptionsResponse(w http.ResponseWriter) error {
	return o.visit(w)
}

// VisitPostBreakGlassLoginOptionsResponse implements the generated interface.
func (o passkeyOptions) VisitPostBreakGlassLoginOptionsResponse(w http.ResponseWriter) error {
	return o.visit(w)
}

// passkeyDone is the 204 that ends a ceremony, setting any number of
// cookies (the generated type can set only one).
type passkeyDone struct {
	cookies []*http.Cookie
}

func (d passkeyDone) visit(w http.ResponseWriter) error {
	for _, c := range d.cookies {
		http.SetCookie(w, c)
	}

	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)

	return nil
}

// VisitPostBreakGlassEnrolFinishResponse implements the generated interface.
func (d passkeyDone) VisitPostBreakGlassEnrolFinishResponse(w http.ResponseWriter) error {
	return d.visit(w)
}

// VisitPostBreakGlassLoginFinishResponse implements the generated interface.
func (d passkeyDone) VisitPostBreakGlassLoginFinishResponse(w http.ResponseWriter) error {
	return d.visit(w)
}
