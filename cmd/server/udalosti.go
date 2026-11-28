package main

import (
	"net/http"

	"github.com/modulbit-hjb/backend/internal/udalosti"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// Events say what changed and for whom; clients re-fetch the data.
//
// Nurse channel: pacient (list changed), plan (koncept / schváleno / beze změny /
// detske_texty: child texts of the concept are ready / profil_ditete),
// upozorneni, upozorneni_prijato, upozorneni_vyrizeno, reakce, vzato (medication ticked off).
// Patient channel: plan (re-fetch /api/pacient/plan), odparovano (show the pairing screen),
// upozorneni_prijato (the nurse is on the way), upozorneni_vyrizeno (the nurse handled
// or the patient withdrew an alert),
// vzato (the nurse ticked a medication off: re-fetch the plan).

func (s *server) sestre(typ string, data map[string]any) {
	s.hub.Posli(udalosti.KanalSestra, udalosti.Udalost{Typ: typ, Data: data})
}

func (s *server) pacientovi(pacientID, typ string, data map[string]any) {
	s.hub.Posli(udalosti.KanalPacienta(pacientID), udalosti.Udalost{Typ: typ, Data: data})
}

// poPrepoctu announces a recomputation. The patient re-fetches on any result:
// a new concept turns on "plán se mění", a discarded one turns it off.
func (s *server) poPrepoctu(pacientID string, p uloziste.Prepocet) {
	s.sestre("plan", map[string]any{"pacient_id": pacientID, "vysledek": p.Vysledek, "plan_id": p.PlanID})
	s.pacientovi(pacientID, "plan", map[string]any{"meni_se": p.Vysledek == "novy_koncept"})
	if p.Vysledek == "novy_koncept" {
		s.pripravDetske(pacientID) // no-op for adults
	}
}

func (s *server) getUdalostiSestra() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.hub.Stream(w, r, udalosti.KanalSestra, s.done, nil)
	}
}

// getUdalostiPacient streams the paired patient's events. The session is
// re-checked on every heartbeat, so an unpaired tablet is cut off.
func (s *server) getUdalostiPacient() http.HandlerFunc {
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		c, _ := r.Cookie(sessionCookie)
		check := func() bool {
			sess, err := s.u.PacientZTokenu(r.Context(), c.Value)
			return err == nil && sess.PacientID == pacientID
		}
		s.hub.Stream(w, r, udalosti.KanalPacienta(pacientID), s.done, check)
	})
}

func (s *server) postReakce() http.HandlerFunc {
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		var req struct {
			Typ string `json:"typ"`
		}
		if !decode(w, r, &req) {
			return
		}
		res, err := s.u.Reaguj(r.Context(), pacientID, r.PathValue("id"), req.Typ)
		if err != nil {
			handleErr(w, "reaction", err)
			return
		}
		s.sestre("reakce", map[string]any{"pacient_id": pacientID, "veta_id": res.VetaID, "typ": res.Typ, "pokus": res.Pokus})
		s.poZmene(pacientID, "")
		writeJSON(w, http.StatusOK, res)
	})
}

func (s *server) postUpozorneni() http.HandlerFunc {
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		var req struct {
			Typ    string  `json:"typ"`
			VetaID *string `json:"veta_id"`
		}
		if !decode(w, r, &req) {
			return
		}
		a, novy, err := s.u.NoveUpozorneni(r.Context(), pacientID, req.Typ, req.VetaID)
		if err != nil {
			handleErr(w, "alert", err)
			return
		}
		if novy {
			s.sestre("upozorneni", map[string]any{"upozorneni": a})
		}
		status := http.StatusCreated
		if !novy {
			status = http.StatusOK
		}
		s.poZmene(pacientID, "")
		writeJSON(w, status, map[string]any{"upozorneni": a, "novy": novy})
	})
}

// putVzato: the nurse ticks a medication off (the patient took it today) or
// un-ticks it. The tablet only shows it; it re-fetches its plan on "vzato".
func (s *server) putVzato() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Vzato *bool  `json:"vzato"`
			Kdo   string `json:"kdo"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Vzato == nil {
			writeErr(w, http.StatusBadRequest, "vzato (true or false) is required")
			return
		}
		res, err := s.u.NastavVzato(r.Context(), r.PathValue("id"), *req.Vzato, req.Kdo)
		if err != nil {
			handleErr(w, "medication taken", err)
			return
		}
		if res.Zmeneno {
			data := map[string]any{"pacient_id": res.PacientID, "veta_id": res.VetaID,
				"ordinace_id": res.OrdinaceID, "vzato": res.Vzato, "den": res.Den}
			s.sestre("vzato", data)
			s.pacientovi(res.PacientID, "vzato", data)
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// getMojeUpozorneni: the patient's open alerts, to restore "Sestra o vás ví" after a reload.
func (s *server) getMojeUpozorneni() http.HandlerFunc {
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		list, err := s.u.UpozorneniPacienta(r.Context(), pacientID)
		if err != nil {
			handleErr(w, "patient alerts", err)
			return
		}
		if list == nil {
			list = []uloziste.UpozorneniDetail{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"upozorneni": list})
	})
}

// postOdvolat: the patient withdraws their own open alert ("byl to omyl").
// The nurse's popup closes the same way as when a nurse handles it.
func (s *server) postOdvolat() http.HandlerFunc {
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		id := r.PathValue("id")
		typ, err := s.u.Odvolej(r.Context(), pacientID, id)
		if err != nil {
			handleErr(w, "withdraw alert "+id, err)
			return
		}
		s.sestre("upozorneni_vyrizeno", map[string]any{"upozorneni_id": id, "pacient_id": pacientID,
			"vyridil": uloziste.OdvolanoPacientem, "odvolano": true})
		s.pacientovi(pacientID, "upozorneni_vyrizeno", map[string]any{"upozorneni_id": id, "typ": typ, "odvolano": true})
		s.poZmene(pacientID, "")
		writeJSON(w, http.StatusOK, map[string]any{"upozorneni_id": id, "typ": typ, "odvolano": true})
	})
}

func (s *server) getUpozorneni() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		list, err := s.u.Upozorneni(r.Context(), r.URL.Query().Get("vse") == "1")
		if err != nil {
			handleErr(w, "alerts", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"upozorneni": list})
	}
}

// postPrijmout: the nurse clicked "Jdu tam". The full-screen alarm closes and
// the tablet shows "Sestra už jde", but the alert stays open until vyridit.
func (s *server) postPrijmout() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Kdo string `json:"kdo"`
		}
		if !decode(w, r, &req) {
			return
		}
		pacientID, typ, err := s.u.Prijmi(r.Context(), id, req.Kdo)
		if err != nil {
			handleErr(w, "accept alert "+id, err)
			return
		}
		s.sestre("upozorneni_prijato", map[string]any{"upozorneni_id": id, "pacient_id": pacientID, "kdo": req.Kdo})
		s.pacientovi(pacientID, "upozorneni_prijato", map[string]any{"upozorneni_id": id, "typ": typ})
		writeJSON(w, http.StatusOK, map[string]any{"upozorneni_id": id})
	}
}

func (s *server) postVyridit() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Vyridil string `json:"vyridil"`
		}
		if !decode(w, r, &req) {
			return
		}
		pacientID, typ, err := s.u.Vyrid(r.Context(), id, req.Vyridil)
		if err != nil {
			handleErr(w, "handle alert "+id, err)
			return
		}
		s.sestre("upozorneni_vyrizeno", map[string]any{"upozorneni_id": id, "pacient_id": pacientID, "vyridil": req.Vyridil})
		s.pacientovi(pacientID, "upozorneni_vyrizeno", map[string]any{"upozorneni_id": id, "typ": typ, "odvolano": false})
		s.poZmene(pacientID, req.Vyridil)
		writeJSON(w, http.StatusOK, map[string]any{"upozorneni_id": id})
	}
}
