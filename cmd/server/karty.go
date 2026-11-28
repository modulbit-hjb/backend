package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

const maxCardBytes = 5 << 20

// uploadCard stores every upload as a new card version and recomputes the plan.
// The body is a card, or a FHIR R4 Bundle that is converted to one first.
func (s *server) uploadCard() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCardBytes))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "card too large or unreadable")
			return
		}
		body, k, varovani, err := nactiKartu(body, r.Header.Get("Content-Type"))
		if err != nil {
			chybaKarty(w, http.StatusBadRequest, err)
			return
		}
		s.ulozKartu(w, r, body, k, varovani)
	}
}

// chybaKarty answers a card that does not parse, with the list of problems.
func chybaKarty(w http.ResponseWriter, status int, err error) {
	var ve *karta.ChybaValidace
	if errors.As(err, &ve) {
		writeErr(w, status, "invalid card", ve.Chyby...)
	} else {
		writeErr(w, status, err.Error())
	}
}

// ulozKartu stores a parsed card as a new version, recomputes the plan and
// answers 201 with what POST /api/karty returns.
func (s *server) ulozKartu(w http.ResponseWriter, r *http.Request, body []byte, k *karta.Karta, varovani []string) {
	u := s.u
	pacientID, verze, vynechane, err := u.UlozKartu(r.Context(), k, body)
	if err != nil {
		handleErr(w, "upload "+k.Pacient.ID, err)
		return
	}
	prepocet, err := u.Prepocitej(r.Context(), pacientID, "")
	if err != nil {
		handleErr(w, "recompute "+pacientID, err)
		return
	}
	s.sestre("pacient", map[string]any{"pacient_id": pacientID, "verze": verze})
	s.poPrepoctu(pacientID, prepocet)
	s.poZmene(pacientID, "")
	writeJSON(w, http.StatusCreated, map[string]any{
		"pacient_id": pacientID, "karta_id": k.Pacient.ID, "verze": verze,
		"varovani": append(varovani, vynechane...), "prepocet": prepocet,
	})
}

// nactiKartu parses an upload. A FHIR Bundle becomes a card first, and that
// card (not the Bundle) is what gets stored: everything that rereads
// karta_verze.data — the plan, the edit form, sentence sources — expects one.
func nactiKartu(body []byte, contentType string) ([]byte, *karta.Karta, []string, error) {
	var zFhir []string
	if strings.HasPrefix(contentType, "application/fhir+json") || fhir.IsFHIR(body) {
		k, varovani, err := fhir.Import(body)
		if err != nil {
			return nil, nil, varovani, err
		}
		if body, err = json.Marshal(k); err != nil {
			return nil, nil, nil, err
		}
		zFhir = varovani
	}
	k, varovani, err := karta.Parse(body)
	return body, k, append(zFhir, varovani...), err
}

// getFhir returns the latest card version as a FHIR R4 Bundle. Records the
// nurse added on top (S01…) are not part of the card and not included.
func (s *server) getFhir() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		data, _, err := u.Karta(r.Context(), id)
		if err != nil {
			handleErr(w, "card "+id, err)
			return
		}
		k, _, err := karta.Parse(data)
		if err != nil {
			handleErr(w, "card "+id, err)
			return
		}
		b, err := fhir.Export(k)
		if err != nil {
			handleErr(w, "fhir export "+id, err)
			return
		}
		b.Timestamp = time.Now().Format(time.RFC3339)
		w.Header().Set("Content-Type", "application/fhir+json")
		json.NewEncoder(w).Encode(b)
	}
}
