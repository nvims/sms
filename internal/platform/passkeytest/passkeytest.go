// Package passkeytest is a software passkey authenticator for tests. It does
// what a browser plus security key would: it answers WebAuthn creation and
// request options with registration and sign-in responses, signed with a
// P-256 key made for the test. It has switches for the ways a sign-in can go
// wrong. Never use it outside tests.
package passkeytest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// Authenticator flags (WebAuthn §6.1).
const (
	flagUserPresent  = 0x01
	flagUserVerified = 0x04
	flagAttested     = 0x40
)

// Authenticator holds one passkey.
type Authenticator struct {
	// Origin is what the "browser" puts in the client data, e.g.
	// http://localhost:8080. Change it to act as a phishing site.
	Origin string
	// UserVerified is whether the "user" passed the PIN or biometric check.
	UserVerified bool

	key        *ecdsa.PrivateKey
	credID     []byte
	userHandle []byte
	signCount  uint32
	wrongKey   bool
}

// New returns an authenticator that will act for origin.
func New(t testing.TB, origin string) *Authenticator {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	credID := make([]byte, 32)
	_, _ = rand.Read(credID)

	return &Authenticator{Origin: origin, UserVerified: true, key: key, credID: credID}
}

// RewindCounter sets the signature counter back, as a cloned key would.
func (a *Authenticator) RewindCounter() { a.signCount = 0 }

// SignNextWithWrongKey makes the next sign-in signature come from a key
// the relying party has never seen.
func (a *Authenticator) SignNextWithWrongKey() { a.wrongKey = true }

type options struct {
	PublicKey struct {
		Challenge string `json:"challenge"`
		RPID      string `json:"rpId"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	} `json:"publicKey"`
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (a *Authenticator) clientData(typ, challenge string) []byte {
	cd, _ := json.Marshal(map[string]any{
		"type": typ, "challenge": challenge, "origin": a.Origin, "crossOrigin": false,
	})

	return cd
}

func (a *Authenticator) flags() byte {
	f := byte(flagUserPresent)
	if a.UserVerified {
		f |= flagUserVerified
	}

	return f
}

// Create answers creation options (the JSON the server sent) with a
// registration response (the JSON the browser would send back).
func (a *Authenticator) Create(optionsJSON []byte) ([]byte, error) {
	var o options
	if err := json.Unmarshal(optionsJSON, &o); err != nil {
		return nil, fmt.Errorf("creation options: %w", err)
	}

	handle, err := base64.RawURLEncoding.DecodeString(o.PublicKey.User.ID)
	if err != nil {
		return nil, fmt.Errorf("user id: %w", err)
	}

	a.userHandle = handle

	pub, err := a.key.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		return nil, err //nolint:wrapcheck // test helper
	}

	coseKey, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: pub[1:33], -3: pub[33:65]})
	if err != nil {
		return nil, err //nolint:wrapcheck // test helper
	}

	rpHash := sha256.Sum256([]byte(o.PublicKey.RP.ID))
	authData := append([]byte{}, rpHash[:]...)
	authData = append(authData, a.flags()|flagAttested)
	authData = binary.BigEndian.AppendUint32(authData, a.signCount)
	authData = append(authData, make([]byte, 16)...)                          // AAGUID: none
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(a.credID))) //nolint:gosec // 32 bytes
	authData = append(authData, a.credID...)
	authData = append(authData, coseKey...)

	attObj, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": authData})
	if err != nil {
		return nil, err //nolint:wrapcheck // test helper
	}

	return json.Marshal(map[string]any{ //nolint:wrapcheck // test helper
		"id": b64(a.credID), "rawId": b64(a.credID), "type": "public-key",
		"authenticatorAttachment": "cross-platform",
		"response": map[string]any{
			"clientDataJSON":    b64(a.clientData("webauthn.create", o.PublicKey.Challenge)),
			"attestationObject": b64(attObj),
			"transports":        []string{"usb"},
		},
		"clientExtensionResults": map[string]any{},
	})
}

// Get answers request options with a signed sign-in response.
func (a *Authenticator) Get(optionsJSON []byte) ([]byte, error) {
	var o options
	if err := json.Unmarshal(optionsJSON, &o); err != nil {
		return nil, fmt.Errorf("request options: %w", err)
	}

	a.signCount++

	rpHash := sha256.Sum256([]byte(o.PublicKey.RPID))
	authData := append([]byte{}, rpHash[:]...)
	authData = append(authData, a.flags())
	authData = binary.BigEndian.AppendUint32(authData, a.signCount)

	clientData := a.clientData("webauthn.get", o.PublicKey.Challenge)
	cdHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, authData...), cdHash[:]...))

	key := a.key
	if a.wrongKey {
		a.wrongKey = false

		other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err //nolint:wrapcheck // test helper
		}

		key = other
	}

	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err //nolint:wrapcheck // test helper
	}

	return json.Marshal(map[string]any{ //nolint:wrapcheck // test helper
		"id": b64(a.credID), "rawId": b64(a.credID), "type": "public-key",
		"authenticatorAttachment": "cross-platform",
		"response": map[string]any{
			"clientDataJSON":    b64(clientData),
			"authenticatorData": b64(authData),
			"signature":         b64(sig),
			"userHandle":        b64(a.userHandle),
		},
		"clientExtensionResults": map[string]any{},
	})
}
