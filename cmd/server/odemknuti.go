package main

// Unlocking the patient's tablet when the app is opened again (after a
// refresh, a restart or a while in the background). The tablet confirms with
// the passkey it registered at pairing, or with the PIN set instead of it.
// The lock itself is the tablet's (src/zamek.js); the backend only checks
// that the key or the PIN is right.
//
//   POST /api/pacient/odemknout/volby → {publicKey: {...}} for navigator.credentials.get()
//   POST /api/pacient/odemknout/klic  ← PublicKeyCredential.toJSON() → {odemceno: true}
//   POST /api/pacient/odemknout/pin   ← {pin: "2486"} → {odemceno: true}
//                                       400 {error: "wrong pin", zbyva: 3}
//                                       401 {error: "too many wrong PINs"}: unpaired, new code from the nurse

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/argon2"

	"github.com/modulbit-hjb/backend/internal/uloziste"
)

func (s *server) postOdemknoutVolby() http.HandlerFunc {
	return s.sSession(true, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		if s.bezPasskey(w) {
			return
		}
		t, err := s.tablet(r, sess)
		if err != nil {
			handleErr(w, "unlock user", err)
			return
		}
		if len(t.klice) == 0 {
			writeErr(w, http.StatusConflict, "this tablet has no passkey")
			return
		}
		volby, data, err := s.passkey.BeginLogin(t,
			webauthn.WithUserVerification(protocol.VerificationRequired),
			webauthn.WithAssertionPublicKeyCredentialHints([]protocol.PublicKeyCredentialHints{protocol.PublicKeyCredentialHintClientDevice}),
		)
		if err != nil {
			handleErr(w, "unlock options", err)
			return
		}
		b, err := json.Marshal(data)
		if err == nil {
			err = s.u.UlozPasskeyVolby(r.Context(), sess, b)
		}
		if err != nil {
			handleErr(w, "unlock options", err)
			return
		}
		writeJSON(w, http.StatusOK, volby)
	})
}

func (s *server) postOdemknoutKlic() http.HandlerFunc {
	return s.sSession(true, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		if s.bezPasskey(w) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxJSONBytes)
		b, err := s.u.PouzijPasskeyVolby(r.Context(), sess)
		if errors.Is(err, uloziste.ErrNenalezen) {
			writeErr(w, http.StatusBadRequest, "no unlock in progress, ask for options first")
			return
		}
		if err != nil {
			handleErr(w, "unlock session", err)
			return
		}
		var data webauthn.SessionData
		if err := json.Unmarshal(b, &data); err != nil {
			handleErr(w, "unlock session", err)
			return
		}
		t, err := s.tablet(r, sess)
		if err != nil {
			handleErr(w, "unlock user", err)
			return
		}
		klic, err := s.passkey.FinishLogin(t, data, r)
		if err != nil {
			var pe *protocol.Error
			if errors.As(err, &pe) && pe.DevInfo != "" {
				err = fmt.Errorf("%w (%s)", err, pe.DevInfo)
			}
			log.Printf("unlock %s: %v", sess.PacientID, err)
			writeErr(w, http.StatusBadRequest, "verification failed")
			return
		}
		if b, err = json.Marshal(klic); err == nil {
			err = s.u.AktualizujPasskey(r.Context(), sess, klic.ID, b)
		}
		if err == nil && sess.Pin {
			err = s.u.PinSedi(r.Context(), sess)
		}
		if err != nil {
			handleErr(w, "unlock save", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"odemceno": true})
	})
}

func (s *server) postOdemknoutPin() http.HandlerFunc {
	return s.sSession(true, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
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
		hash, zbyva, err := s.u.PokusPin(r.Context(), sess)
		if errors.Is(err, uloziste.ErrZablokovano) {
			s.poZablokovani(w, sess)
			return
		}
		if err != nil {
			handleErr(w, "unlock pin", err)
			return
		}
		ok, err := overPin(req.Pin, hash)
		if err == nil && ok {
			err = s.u.PinSedi(r.Context(), sess)
		}
		if err != nil {
			handleErr(w, "unlock pin", err)
			return
		}
		if ok {
			writeJSON(w, http.StatusOK, map[string]bool{"odemceno": true})
			return
		}
		if zbyva == 0 {
			if err := s.u.Zablokuj(r.Context(), sess); err != nil {
				handleErr(w, "unlock pin", err)
				return
			}
			s.poZablokovani(w, sess)
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "wrong pin", "zbyva": zbyva})
	})
}

// poZablokovani: the session is revoked; the nurse sees the tablet unpaired.
func (s *server) poZablokovani(w http.ResponseWriter, sess *uloziste.Session) {
	log.Printf("unlock %s: too many wrong PINs, session revoked", sess.PacientID)
	s.sestre("pacient", map[string]any{"pacient_id": sess.PacientID, "zablokovano": true})
	writeErr(w, http.StatusUnauthorized, "too many wrong PINs")
}

// overPin checks a PIN against a hash from hashPin.
func overPin(pin, hash string) (bool, error) {
	// $argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>
	c := strings.Split(hash, "$")
	if len(c) != 6 || c[1] != "argon2id" {
		return false, fmt.Errorf("unknown PIN hash format")
	}
	var v int
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(c[2], "v=%d", &v); err != nil || v != argon2.Version {
		return false, fmt.Errorf("unknown argon2 version %q", c[2])
	}
	if _, err := fmt.Sscanf(c[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false, fmt.Errorf("bad argon2 parameters %q: %w", c[3], err)
	}
	b := base64.RawStdEncoding
	sul, err := b.DecodeString(c[4])
	if err != nil {
		return false, err
	}
	ulozeny, err := b.DecodeString(c[5])
	if err != nil {
		return false, err
	}
	h := argon2.IDKey([]byte(pin), sul, t, m, p, uint32(len(ulozeny)))
	return subtle.ConstantTimeCompare(h, ulozeny) == 1, nil
}
