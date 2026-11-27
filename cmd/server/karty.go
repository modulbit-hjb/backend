package main

import (
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/karta"
)

const maxCardBytes = 5 << 20

var pokojRe = regexp.MustCompile(`pokoj\s+(\S+)`)

// uploadCard stores every upload as a new karta_verze. The first upload of a
// karta_id creates the patient with sim_cas = pacient.znamo_od (hospitalizace.prijeti
// is free text in some cards, e.g. FIKT-005).
func uploadCard(pool *pgxpool.Pool) http.HandlerFunc {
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
		var pokoj *string
		if m := pokojRe.FindStringSubmatch(k.Hospitalizace.Oddeleni); m != nil {
			pokoj = &m[1]
		}

		res := struct {
			PacientID string   `json:"pacient_id"`
			KartaID   string   `json:"karta_id"`
			Verze     int      `json:"verze"`
			Varovani  []string `json:"varovani,omitempty"`
		}{KartaID: k.Pacient.ID, Varovani: varovani}
		err = pgx.BeginFunc(r.Context(), pool, func(tx pgx.Tx) error {
			// The upsert also locks the patient row, so concurrent uploads get distinct versions.
			if err := tx.QueryRow(r.Context(), `
				insert into pacient (karta_id, jmeno, pokoj, sim_cas) values ($1, $2, $3, $4)
				on conflict (karta_id) do update set jmeno = excluded.jmeno, pokoj = excluded.pokoj
				returning id::text`,
				k.Pacient.ID, k.Pacient.Jmeno, pokoj, k.Pacient.ZnamoOd.T()).Scan(&res.PacientID); err != nil {
				return err
			}
			if err := tx.QueryRow(r.Context(), `
				insert into karta_verze (pacient_id, verze, data)
				select $1, coalesce(max(verze), 0) + 1, $2::jsonb from karta_verze where pacient_id = $1
				returning verze`,
				res.PacientID, string(body)).Scan(&res.Verze); err != nil {
				return err
			}
			_, err := tx.Exec(r.Context(), `
				insert into audit_log (pacient_id, akce, data) values ($1, 'nahrani_karty', jsonb_build_object('verze', $2::int))`,
				res.PacientID, res.Verze)
			return err
		})
		if err != nil {
			log.Printf("upload %s: %v", k.Pacient.ID, err)
			writeErr(w, http.StatusInternalServerError, "could not store card")
			return
		}
		writeJSON(w, http.StatusCreated, res)
	}
}
