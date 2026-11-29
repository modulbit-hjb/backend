package main

// Passkey of the patient's tablet (frontend #46). Pairing is finished only
// once the tablet registered a passkey here or, when it cannot, set a PIN;
// until then every /api/pacient endpoint except who-am-I answers 403
// "passkey required" (see sSession).
//
//   POST /api/pacient/passkey/volby → {publicKey: {...}} for navigator.credentials.create()
//   POST /api/pacient/passkey       ← PublicKeyCredential.toJSON() → {passkey: true}
//   POST /api/pacient/pin           ← {pin: "2486"} → {pin: true}

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/argon2"

	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// Shown by the OS in its passkey list. The tablet is shared by patients over
// time, so it carries no patient name.
const nazevKlice = "planno – tablet pacienta"

// novyPasskey configures WebAuthn for the tablet's domain. origins is a comma
// separated list; empty means https://<rpID>.
func novyPasskey(rpID, origins string) (*webauthn.WebAuthn, error) {
	var o []string
	for _, x := range strings.Split(origins, ",") {
		if x = strings.TrimSpace(x); x != "" {
			o = append(o, x)
		}
	}
	if len(o) == 0 {
		o = []string{"https://" + rpID}
	}
	return webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: "planno",
		RPOrigins:     o,
		// The tablet's own screen lock (face, fingerprint, device code), like src/zamek.js.
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			AuthenticatorAttachment: protocol.Platform,
			ResidentKey:             protocol.ResidentKeyRequirementPreferred,
			UserVerification:        protocol.VerificationRequired,
		},
		AttestationPreference: protocol.PreferNoAttestation,
		Timeouts: webauthn.TimeoutsConfig{
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: 2 * time.Minute, TimeoutUVD: 2 * time.Minute},
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: 2 * time.Minute, TimeoutUVD: 2 * time.Minute},
		},
	})
}

// tablet is the WebAuthn user: the patient, with the keys of this session.
type tablet struct {
	id    []byte
	klice []webauthn.Credential
}

func (t *tablet) WebAuthnID() []byte                         { return t.id }
func (t *tablet) WebAuthnName() string                       { return nazevKlice }
func (t *tablet) WebAuthnDisplayName() string                { return nazevKlice }
func (t *tablet) WebAuthnCredentials() []webauthn.Credential { return t.klice }

// User handle = the patient's UUID (16 bytes, no personal data). Pairing the
// same tablet to the same patient again then replaces the key on the device
// instead of piling up another one.
func (s *server) tablet(r *http.Request, sess *uloziste.Session) (*tablet, error) {
	id, err := hex.DecodeString(strings.ReplaceAll(sess.PacientID, "-", ""))
	if err != nil {
		return nil, err
	}
	ulozene, err := s.u.Passkeys(r.Context(), sess)
	if err != nil {
		return nil, err
	}
	t := &tablet{id: id}
	for _, b := range ulozene {
		var c webauthn.Credential
		if err := json.Unmarshal(b, &c); err != nil {
			return nil, err
		}
		t.klice = append(t.klice, c)
	}
	return t, nil
}

func (s *server) bezPasskey(w http.ResponseWriter) bool {
	if s.passkey == nil {
		writeErr(w, http.StatusServiceUnavailable, "passkeys are off (PASSKEY_RP_ID not set)")
		return true
	}
	return false
}

func (s *server) postPasskeyVolby() http.HandlerFunc {
	return s.sSession(false, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		if s.bezPasskey(w) {
			return
		}
		t, err := s.tablet(r, sess)
		if err != nil {
			handleErr(w, "passkey user", err)
			return
		}
		volby, data, err := s.passkey.BeginRegistration(t,
			webauthn.WithExclusions(webauthn.Credentials(t.klice).CredentialDescriptors()),
			webauthn.WithPublicKeyCredentialHints([]protocol.PublicKeyCredentialHints{protocol.PublicKeyCredentialHintClientDevice}),
		)
		if err != nil {
			handleErr(w, "passkey options", err)
			return
		}
		b, err := json.Marshal(data)
		if err == nil {
			err = s.u.UlozPasskeyVolby(r.Context(), sess, b)
		}
		if err != nil {
			handleErr(w, "passkey options", err)
			return
		}
		writeJSON(w, http.StatusOK, volby)
	})
}

func (s *server) postPasskey() http.HandlerFunc {
	return s.sSession(false, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		if s.bezPasskey(w) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxJSONBytes)
		b, err := s.u.PouzijPasskeyVolby(r.Context(), sess)
		if errors.Is(err, uloziste.ErrNenalezen) {
			writeErr(w, http.StatusBadRequest, "no passkey registration in progress, ask for options first")
			return
		}
		if err != nil {
			handleErr(w, "passkey session", err)
			return
		}
		var data webauthn.SessionData
		if err := json.Unmarshal(b, &data); err != nil {
			handleErr(w, "passkey session", err)
			return
		}
		t, err := s.tablet(r, sess)
		if err != nil {
			handleErr(w, "passkey user", err)
			return
		}
		klic, err := s.passkey.FinishRegistration(t, data, r)
		if err != nil {
			var pe *protocol.Error
			if errors.As(err, &pe) && pe.DevInfo != "" {
				err = fmt.Errorf("%w (%s)", err, pe.DevInfo)
			}
			log.Printf("passkey %s: %v", sess.PacientID, err)
			writeErr(w, http.StatusBadRequest, "verification failed")
			return
		}
		b, err = json.Marshal(klic)
		if err == nil {
			err = s.u.UlozPasskey(r.Context(), sess, klic.ID, b)
		}
		if err != nil {
			handleErr(w, "passkey save", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"passkey": true})
	})
}

var ctyriCislice = regexp.MustCompile(`^[0-9]{4}$`)

// snadnyPin: 0000, 1111…, 1234, 4321… (same rule as snadnyPin in the
// tablet's src/pages/Pin.jsx).
func snadnyPin(pin string) bool {
	krok := int(pin[1]) - int(pin[0])
	if krok < -1 || krok > 1 {
		return false
	}
	for i := 2; i < len(pin); i++ {
		if int(pin[i])-int(pin[i-1]) != krok {
			return false
		}
	}
	return true
}

// Argon2id parameters from the OWASP password storage cheat sheet.
const (
	pinCas     = 2
	pinPamet   = 19 * 1024 // KiB
	pinVlakna  = 1
	pinDelka   = 32
	pinSulDelk = 16
)

// hashPin returns the PIN as an argon2id hash in PHC string format.
func hashPin(pin string) (string, error) {
	sul := make([]byte, pinSulDelk)
	if _, err := rand.Read(sul); err != nil {
		return "", err
	}
	h := argon2.IDKey([]byte(pin), sul, pinCas, pinPamet, pinVlakna, pinDelka)
	b := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, pinPamet, pinCas, pinVlakna, b.EncodeToString(sul), b.EncodeToString(h)), nil
}

func (s *server) postPin() http.HandlerFunc {
	return s.sSession(false, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		if s.bezPasskey(w) {
			return
		}
		var req struct {
			Pin string `json:"pin"`
		}
		if !decode(w, r, &req) {
			return
		}
		if !ctyriCislice.MatchString(req.Pin) {
			writeErr(w, http.StatusBadRequest, "pin must be exactly 4 digits")
			return
		}
		if snadnyPin(req.Pin) {
			writeErr(w, http.StatusBadRequest, "pin is too easy to guess")
			return
		}
		h, err := hashPin(req.Pin)
		if err == nil {
			err = s.u.NastavPin(r.Context(), sess, h)
		}
		if err != nil {
			handleErr(w, "pin", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"pin": true})
	})
}
