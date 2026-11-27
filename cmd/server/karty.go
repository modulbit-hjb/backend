package main

import (
	"errors"
	"io"
	"net/http"

	"github.com/modulbit-hjb/backend/internal/karta"
)

const maxCardBytes = 5 << 20

// uploadCard stores every upload as a new card version and recomputes the plan.
func (s *server) uploadCard() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCardBytes))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "card too large or unreadable")
			return
		}
		k, varovani, err := karta.Parse(body)
		if err != nil {
			var ve *karta.ChybaValidace
			if errors.As(err, &ve) {
				writeErr(w, http.StatusBadRequest, "invalid card", ve.Chyby...)
			} else {
				writeErr(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		pacientID, verze, err := u.UlozKartu(r.Context(), k, body)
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
		writeJSON(w, http.StatusCreated, map[string]any{
			"pacient_id": pacientID, "karta_id": k.Pacient.ID, "verze": verze,
			"varovani": varovani, "prepocet": prepocet,
		})
	}
}
