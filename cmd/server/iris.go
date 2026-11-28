package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"reflect"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/iris"
	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// bezIris answers 503 when IRIS_FHIR_URL is not set; the rest of the app
// works without it.
func (s *server) bezIris(w http.ResponseWriter) bool {
	if s.iris == nil {
		writeErr(w, http.StatusServiceUnavailable, "IRIS is not configured (IRIS_FHIR_URL)")
		return true
	}
	return false
}

func irisErr(w http.ResponseWriter, what string, err error) {
	if errors.Is(err, iris.ErrNenalezen) {
		writeErr(w, http.StatusNotFound, "not found in IRIS")
		return
	}
	log.Printf("%s: %v", what, err)
	writeErr(w, http.StatusBadGateway, "IRIS: "+err.Error())
}

type irisPacient struct {
	iris.Pacient
	// VAplikaci is the patient here with the same card id, or null.
	VAplikaci *uloziste.VAplikaci `json:"v_aplikaci"`
}

// getIrisPacienti lists patients in IRIS for the nurse to pick from: without
// ?q= those in hospital now, with ?q= a search by name or identifier.
func (s *server) getIrisPacienti() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bezIris(w) {
			return
		}
		ps, err := s.iris.Hledej(r.Context(), r.URL.Query().Get("q"))
		if err != nil {
			irisErr(w, "iris list", err)
			return
		}
		ids := make([]string, len(ps))
		for i, p := range ps {
			ids[i] = p.KartaID
		}
		shody, err := s.u.PodleKaret(r.Context(), ids)
		if err != nil {
			handleErr(w, "iris list", err)
			return
		}
		out := make([]irisPacient, len(ps))
		for i, p := range ps {
			out[i].Pacient = p
			if v, ok := shody[p.KartaID]; ok {
				out[i].VAplikaci = &v
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"pacienti": out})
	}
}

// postIrisImport reads a patient from IRIS and stores it like an uploaded
// FHIR Bundle: a new patient, or a new card version of the same card id.
func (s *server) postIrisImport() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bezIris(w) {
			return
		}
		fhirID := r.PathValue("fhir_id")
		body, err := s.iris.PacientBundle(r.Context(), fhirID)
		if err != nil {
			irisErr(w, "iris import "+fhirID, err)
			return
		}
		body, k, varovani, err := nactiKartu(body, "application/fhir+json")
		if err != nil {
			// The data in IRIS is not enough for a card; nothing was stored.
			chybaKarty(w, http.StatusUnprocessableEntity, err)
			return
		}
		s.ulozKartu(w, r, body, k, varovani)
	}
}

// postIrisAktualizovat reads the patient's card again from IRIS. A card that
// says the same as the latest version is not stored again (200, "zmena":
// false); otherwise it becomes a new version (201, as POST /api/karty).
func (s *server) postIrisAktualizovat() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bezIris(w) {
			return
		}
		id := r.PathValue("id")
		data, verze, err := s.u.Karta(r.Context(), id)
		if err != nil {
			handleErr(w, "card "+id, err)
			return
		}
		puvodni, _, err := karta.Parse(data)
		if err != nil {
			handleErr(w, "card "+id, err)
			return
		}
		fhirID, err := s.iris.NajdiPacienta(r.Context(), puvodni.Pacient.ID)
		if err != nil {
			irisErr(w, "iris find "+puvodni.Pacient.ID, err)
			return
		}
		body, err := s.iris.PacientBundle(r.Context(), fhirID)
		if err != nil {
			irisErr(w, "iris import "+fhirID, err)
			return
		}
		body, k, varovani, err := nactiKartu(body, "application/fhir+json")
		if err != nil {
			chybaKarty(w, http.StatusUnprocessableEntity, err)
			return
		}
		stejna, err := stejnaKarta(puvodni, k)
		if err != nil {
			handleErr(w, "compare "+id, err)
			return
		}
		if stejna {
			writeJSON(w, http.StatusOK, map[string]any{
				"pacient_id": id, "karta_id": k.Pacient.ID, "verze": verze,
				"varovani": varovani, "zmena": false,
			})
			return
		}
		s.ulozKartu(w, r, body, k, varovani)
	}
}

// stejnaKarta compares two cards by what FHIR carries, so the organisers'
// format notes in an uploaded card (jak_cist, upozorneni), "" vs a missing
// field and the order of items (a server returns them in its own order) do
// not count as a change.
func stejnaKarta(a, b *karta.Karta) (bool, error) {
	var vs [2]map[string]any
	for i, k := range []*karta.Karta{a, b} {
		x, err := fhir.Export(k)
		if err != nil {
			return false, err
		}
		vs[i] = map[string]any{}
		for _, e := range x.Entry {
			var r map[string]any
			if err := json.Unmarshal(e.Resource, &r); err != nil {
				return false, err
			}
			vs[i][fmt.Sprint(r["resourceType"], "/", r["id"])] = r
		}
	}
	return reflect.DeepEqual(vs[0], vs[1]), nil
}
