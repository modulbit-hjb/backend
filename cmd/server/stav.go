package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/stav"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

const maxJSONBytes = 64 << 10

func handleErr(w http.ResponseWriter, what string, err error) {
	var ve *uloziste.ChybaVstupu
	switch {
	case errors.Is(err, uloziste.ErrNenalezen):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, uloziste.ErrKonflikt):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, stav.ErrPredPrijetim):
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.As(err, &ve):
		writeErr(w, http.StatusBadRequest, ve.Zprava)
	default:
		log.Printf("%s: %v", what, err)
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBytes)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// stavZDotazu computes the state at ?t= (RFC 3339), or at the patient's sim_cas.
// It writes the error response itself and returns nil on failure.
func stavZDotazu(w http.ResponseWriter, r *http.Request, u *uloziste.Uloziste) *stav.Stav {
	id := r.PathValue("id")
	k, simCas, err := u.NactiPacienta(r.Context(), id)
	if err != nil {
		handleErr(w, "load "+id, err)
		return nil
	}
	t := simCas
	if q := r.URL.Query().Get("t"); q != "" {
		if t, err = time.Parse(time.RFC3339, q); err != nil {
			writeErr(w, http.StatusBadRequest, "t must be an RFC 3339 timestamp")
			return nil
		}
	}
	s, err := stav.Spocitej(k, t)
	if err != nil {
		handleErr(w, "state "+id, err)
		return nil
	}
	return s
}

// getStav is the input for plan templates, not text for the patient.
func (s *server) getStav() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		if s := stavZDotazu(w, r, u); s != nil {
			writeJSON(w, http.StatusOK, s)
		}
	}
}

// getNahled previews the plan at any moment without storing it.
func (s *server) getNahled() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		if s := stavZDotazu(w, r, u); s != nil {
			writeJSON(w, http.StatusOK, plan.Sestav(s))
		}
	}
}

func (s *server) getOkamziky() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		k, _, err := u.NactiPacienta(r.Context(), id)
		if err != nil {
			handleErr(w, "load "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"okamziky": stav.Okamziky(k)})
	}
}

func (s *server) putSimCas() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			SimCas time.Time `json:"sim_cas"`
			Kdo    string    `json:"kdo"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.SimCas.IsZero() {
			writeErr(w, http.StatusBadRequest, `body must be {"sim_cas": "<RFC 3339>"}`)
			return
		}
		if err := u.NastavSimCas(r.Context(), id, req.SimCas, req.Kdo); err != nil {
			handleErr(w, "sim-cas "+id, err)
			return
		}
		s.prepocitejAOdpovez(w, r, id, req.Kdo, map[string]any{"sim_cas": req.SimCas})
	}
}

func (s *server) postDoplneny() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var in uloziste.DoplnenyVstup
		if !decode(w, r, &in) {
			return
		}
		sid, err := u.PridejDoplneny(r.Context(), id, in)
		if err != nil {
			handleErr(w, "doplneny "+id, err)
			return
		}
		s.prepocitejAOdpovez(w, r, id, in.Zadal, map[string]any{"id": sid})
		s.poZmene(id, in.Zadal)
	}
}

func (s *server) postPrepocitat() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.prepocitejAOdpovez(w, r, r.PathValue("id"), "", map[string]any{})
	}
}

func (s *server) prepocitejAOdpovez(w http.ResponseWriter, r *http.Request, id, kdo string, body map[string]any) {
	res, err := s.u.Prepocitej(r.Context(), id, kdo)
	if err != nil {
		handleErr(w, "recompute "+id, err)
		return
	}
	s.poPrepoctu(id, res)
	body["prepocet"] = res
	writeJSON(w, http.StatusOK, body)
}

func (s *server) getPlany() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		koncept, schvaleny, err := u.Plany(r.Context(), id)
		if err != nil {
			handleErr(w, "plans "+id, err)
			return
		}
		d, err := u.Dite(r.Context(), id)
		if err != nil {
			handleErr(w, "plans dite "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"koncept": koncept, "schvaleny": schvaleny, "dite": d, "ai": s.parafraze != nil})
	}
}

// getPlanPacienta is exactly what the patient sees. Until pairing (#21) it is
// addressed by patient id, for the nurse's "as the patient sees it" preview.
func (s *server) getPlanPacienta() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		p, err := u.PlanProPacienta(r.Context(), id)
		if err != nil {
			handleErr(w, "patient plan "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, p)
	}
}

func (s *server) postSchvalit() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Schvalil string `json:"schvalil"`
		}
		if !decode(w, r, &req) {
			return
		}
		pacientID, err := u.Schval(r.Context(), id, req.Schvalil)
		if err != nil {
			handleErr(w, "approve "+id, err)
			return
		}
		s.sestre("plan", map[string]any{"pacient_id": pacientID, "vysledek": "schvaleno", "plan_id": id})
		s.pacientovi(pacientID, "plan", map[string]any{"meni_se": false, "schvaleno": true})
		s.pripravHlas(r, pacientID)
		s.poZmene(pacientID, req.Schvalil)
		writeJSON(w, http.StatusOK, map[string]any{"plan_id": id, "stav": "schvaleny"})
	}
}

func (s *server) patchVeta() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Text string `json:"text"`
			// TextDetsky edits only the child text ("" = the child sees the original).
			TextDetsky *string `json:"text_detsky"`
			Kdo        string  `json:"kdo"`
		}
		if !decode(w, r, &req) {
			return
		}
		var pacientID string
		var err error
		if req.TextDetsky != nil {
			pacientID, err = u.UpravDetskouVetu(r.Context(), id, *req.TextDetsky, req.Kdo)
		} else {
			pacientID, err = u.UpravVetu(r.Context(), id, req.Text, req.Kdo)
		}
		if err != nil {
			handleErr(w, "edit "+id, err)
			return
		}
		if req.TextDetsky == nil {
			s.pripravDetske(pacientID) // the child text follows the edited text
		}
		s.sestre("plan", map[string]any{"pacient_id": pacientID, "vysledek": "uprava_vety", "veta_id": id})
		s.poZmene(pacientID, req.Kdo)
		writeJSON(w, http.StatusOK, map[string]any{"veta_id": id})
	}
}
