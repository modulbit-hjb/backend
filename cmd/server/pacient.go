package main

import (
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/modulbit-hjb/backend/internal/uloziste"
)

const sessionCookie = "hjb_session"

// postParovaciKod: the nurse creates a pairing code; the frontend turns it into a QR URL.
func (s *server) postParovaciKod() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Kdo string `json:"kdo"`
		}
		if r.ContentLength != 0 && !decode(w, r, &req) {
			return
		}
		kod, platiDo, err := u.NovyKod(r.Context(), id, req.Kdo)
		if err != nil {
			handleErr(w, "pairing code "+id, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"kod": kod, "plati_do": platiDo})
	}
}

func (s *server) deleteParovani() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		n, err := u.ZrusParovani(r.Context(), id, r.URL.Query().Get("kdo"))
		if err != nil {
			handleErr(w, "unpair "+id, err)
			return
		}
		s.sestre("pacient", map[string]any{"pacient_id": id, "sparovano": 0})
		s.pacientovi(id, "odparovano", nil)
		writeJSON(w, http.StatusOK, map[string]any{"zruseno_session": n})
	}
}

// postSparovat redeems a code and sets the session cookie on the tablet.
func (s *server) postSparovat() http.HandlerFunc {
	u, lim := s.u, s.lim
	return func(w http.ResponseWriter, r *http.Request) {
		ip := klientIP(r)
		if !lim.smi(ip) {
			writeErr(w, http.StatusTooManyRequests, "too many wrong codes, wait a minute")
			return
		}
		var req struct {
			Kod string `json:"kod"`
		}
		if !decode(w, r, &req) {
			return
		}
		token, pacientID, err := u.Sparuj(r.Context(), req.Kod)
		if errors.Is(err, uloziste.ErrNeplatnyKod) {
			lim.chyba(ip)
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err != nil {
			handleErr(w, "pair", err)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Value: token, Path: "/",
			MaxAge: int((30 * 24 * time.Hour).Seconds()),
			// Browsers accept Secure cookies on http://localhost, so this works in development too.
			HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
		})
		info, err := u.Info(r.Context(), pacientID)
		if err != nil {
			handleErr(w, "pair info", err)
			return
		}
		s.sestre("pacient", map[string]any{"pacient_id": pacientID, "sparovano": true})
		// A new session has neither a passkey nor a PIN yet.
		writeJSON(w, http.StatusOK, s.jaPro(info, &uloziste.Session{PacientID: pacientID}))
	}
}

// sPacientem authenticates /api/pacient requests by session cookie. Without a
// valid session nothing about any patient is returned; with passkeys on, a
// session without a passkey or PIN gets 403 "passkey required" (#46).
func (s *server) sPacientem(h func(w http.ResponseWriter, r *http.Request, pacientID string)) http.HandlerFunc {
	return s.sSession(true, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		h(w, r, sess.PacientID)
	})
}

// sSession authenticates like sPacientem. With zabezpecena=false it also lets
// through a tablet that has not created its passkey yet: only who-am-I and
// the passkey/PIN setup endpoints use that.
func (s *server) sSession(zabezpecena bool, h func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session)) http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "not paired")
			return
		}
		sess, err := u.PacientZTokenu(r.Context(), c.Value)
		if errors.Is(err, uloziste.ErrNenalezen) {
			writeErr(w, http.StatusUnauthorized, "not paired")
			return
		}
		if err != nil {
			handleErr(w, "session", err)
			return
		}
		if zabezpecena && s.passkey != nil && !sess.Zabezpecena() {
			writeErr(w, http.StatusForbidden, "passkey required")
			return
		}
		h(w, r, sess)
	}
}

// ja is GET /api/pacient. passkey and pin are sent only with passkeys on, so
// the tablet keeps its old behaviour against a backend that has them off.
type ja struct {
	*uloziste.InfoPacienta
	Passkey *bool `json:"passkey,omitempty"`
	Pin     *bool `json:"pin,omitempty"`
	// Otazky: "Zeptat se" works (IRIS is configured, POST /api/pacient/otazka).
	Otazky bool `json:"otazky"`
}

func (s *server) jaPro(info *uloziste.InfoPacienta, sess *uloziste.Session) ja {
	o := ja{InfoPacienta: info, Otazky: s.iris != nil}
	if s.passkey != nil {
		o.Passkey, o.Pin = &sess.Passkey, &sess.Pin
	}
	return o
}

func (s *server) getJa() http.HandlerFunc {
	u := s.u
	return s.sSession(false, func(w http.ResponseWriter, r *http.Request, sess *uloziste.Session) {
		info, err := u.Info(r.Context(), sess.PacientID)
		if err != nil {
			handleErr(w, "patient info", err)
			return
		}
		writeJSON(w, http.StatusOK, s.jaPro(info, sess))
	})
}

func (s *server) getMujPlan() http.HandlerFunc {
	u := s.u
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		p, err := u.PlanProPacienta(r.Context(), pacientID)
		if err != nil {
			handleErr(w, "patient plan", err)
			return
		}
		writeJSON(w, http.StatusOK, p)
	})
}

// klientIP prefers Cloudflare's header: the backend port is bound to
// 127.0.0.1, so public traffic only arrives through the tunnel.
func klientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// omezovac caps wrong pairing codes per client and in total per minute, so
// the 10^6 code space cannot be searched within a code's 30 minutes.
type omezovac struct {
	mu      sync.Mutex
	okno    time.Time
	celkem  int
	podleIP map[string]int
	naIP    int
	max     int
}

func novyOmezovac(naIP, celkem int) *omezovac {
	return &omezovac{podleIP: map[string]int{}, naIP: naIP, max: celkem}
}

func (o *omezovac) obnov() {
	if now := time.Now(); now.Sub(o.okno) >= time.Minute {
		o.okno, o.celkem, o.podleIP = now, 0, map[string]int{}
	}
}

func (o *omezovac) smi(ip string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.obnov()
	return o.podleIP[ip] < o.naIP && o.celkem < o.max
}

func (o *omezovac) chyba(ip string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.obnov()
	o.podleIP[ip]++
	o.celkem++
}
