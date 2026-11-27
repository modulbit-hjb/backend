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
		writeErr(w, http.StatusConflict, "plan is no longer a concept")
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
func getStav(u *uloziste.Uloziste) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s := stavZDotazu(w, r, u); s != nil {
			writeJSON(w, http.StatusOK, s)
		}
	}
}

// getNahled previews the plan at any moment without storing it.
func getNahled(u *uloziste.Uloziste) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s := stavZDotazu(w, r, u); s != nil {
			writeJSON(w, http.StatusOK, plan.Sestav(s))
		}
	}
}

func getOkamziky(u *uloziste.Uloziste) http.HandlerFunc {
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

func putSimCas(u *uloziste.Uloziste) http.HandlerFunc {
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
		prepocitejAOdpovez(w, r, u, id, req.Kdo, map[string]any{"sim_cas": req.SimCas})
	}
}

func postDoplneny(u *uloziste.Uloziste) http.HandlerFunc {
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
		prepocitejAOdpovez(w, r, u, id, in.Zadal, map[string]any{"id": sid})
	}
}

func postPrepocitat(u *uloziste.Uloziste) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		prepocitejAOdpovez(w, r, u, r.PathValue("id"), "", map[string]any{})
	}
}

func prepocitejAOdpovez(w http.ResponseWriter, r *http.Request, u *uloziste.Uloziste, id, kdo string, body map[string]any) {
	res, err := u.Prepocitej(r.Context(), id, kdo)
	if err != nil {
		handleErr(w, "recompute "+id, err)
		return
	}
	body["prepocet"] = res
	writeJSON(w, http.StatusOK, body)
}

func getPlany(u *uloziste.Uloziste) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		koncept, schvaleny, err := u.Plany(r.Context(), id)
		if err != nil {
			handleErr(w, "plans "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"koncept": koncept, "schvaleny": schvaleny})
	}
}

// getPlanPacienta is exactly what the patient sees. Until pairing (#21) it is
// addressed by patient id, for the nurse's "as the patient sees it" preview.
func getPlanPacienta(u *uloziste.Uloziste) http.HandlerFunc {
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

func postSchvalit(u *uloziste.Uloziste) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Schvalil string `json:"schvalil"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := u.Schval(r.Context(), id, req.Schvalil); err != nil {
			handleErr(w, "approve "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"plan_id": id, "stav": "schvaleny"})
	}
}

func patchVeta(u *uloziste.Uloziste) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Text string `json:"text"`
			Kdo  string `json:"kdo"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := u.UpravVetu(r.Context(), id, req.Text, req.Kdo); err != nil {
			handleErr(w, "edit "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"veta_id": id})
	}
}
