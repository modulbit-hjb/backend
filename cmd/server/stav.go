package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/stav"
)

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

var errNenalezen = errors.New("patient not found")

// nactiPacienta loads the latest card version with nurse records merged in.
func nactiPacienta(ctx context.Context, pool *pgxpool.Pool, id string) (*karta.Karta, time.Time, error) {
	if !uuidRe.MatchString(id) {
		return nil, time.Time{}, errNenalezen
	}
	var data []byte
	var simCas time.Time
	err := pool.QueryRow(ctx, `
		select k.data, p.sim_cas from pacient p
		join lateral (select data from karta_verze where pacient_id = p.id order by verze desc limit 1) k on true
		where p.id = $1`, id).Scan(&data, &simCas)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, errNenalezen
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	k, _, err := karta.Parse(data)
	if err != nil {
		return nil, time.Time{}, err
	}

	rows, err := pool.Query(ctx, `
		select id, druh, coalesce(udalost_id, ''), data, znamo_od, sdeleni
		from doplneny_zaznam where pacient_id = $1 order by vytvoreno_at, id`, id)
	if err != nil {
		return nil, time.Time{}, err
	}
	dopl, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (karta.Doplneny, error) {
		var d karta.Doplneny
		err := row.Scan(&d.ID, &d.Druh, &d.UdalostID, &d.Data, &d.ZnamoOd, &d.Sdeleni)
		return d, err
	})
	if err != nil {
		return nil, time.Time{}, err
	}
	k, err = k.SDoplnenymi(dopl)
	return k, simCas, err
}

func handleLoadErr(w http.ResponseWriter, id string, err error) {
	if errors.Is(err, errNenalezen) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	log.Printf("load %s: %v", id, err)
	writeErr(w, http.StatusInternalServerError, "could not load patient")
}

// stavZDotazu computes the state at ?t= (RFC 3339), or at the patient's sim_cas.
// It writes the error response itself and returns nil on failure.
func stavZDotazu(w http.ResponseWriter, r *http.Request, pool *pgxpool.Pool) *stav.Stav {
	id := r.PathValue("id")
	k, simCas, err := nactiPacienta(r.Context(), pool, id)
	if err != nil {
		handleLoadErr(w, id, err)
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
	if errors.Is(err, stav.ErrPredPrijetim) {
		writeErr(w, http.StatusUnprocessableEntity, err.Error())
		return nil
	}
	if err != nil {
		handleLoadErr(w, id, err)
		return nil
	}
	return s
}

// getStav is the input for plan templates, not text for the patient.
func getStav(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s := stavZDotazu(w, r, pool); s != nil {
			writeJSON(w, http.StatusOK, s)
		}
	}
}

// getPlan previews the plan without storing it.
// TODO(#6, #12): store it as a koncept and run it through approval.
func getPlan(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s := stavZDotazu(w, r, pool); s != nil {
			writeJSON(w, http.StatusOK, plan.Sestav(s))
		}
	}
}

func getOkamziky(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		k, _, err := nactiPacienta(r.Context(), pool, id)
		if err != nil {
			handleLoadErr(w, id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"okamziky": stav.Okamziky(k)})
	}
}

// putSimCas moves the patient's simulated time.
// TODO(#4): rebuild the plan concept once plan generation exists (#6).
func putSimCas(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			SimCas time.Time `json:"sim_cas"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&req); err != nil || req.SimCas.IsZero() {
			writeErr(w, http.StatusBadRequest, `body must be {"sim_cas": "<RFC 3339>"}`)
			return
		}
		k, _, err := nactiPacienta(r.Context(), pool, id)
		if err != nil {
			handleLoadErr(w, id, err)
			return
		}
		if req.SimCas.Before(k.Pacient.ZnamoOd.T()) {
			writeErr(w, http.StatusUnprocessableEntity, stav.ErrPredPrijetim.Error())
			return
		}
		err = pgx.BeginFunc(r.Context(), pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(r.Context(), `update pacient set sim_cas = $2 where id = $1`, id, req.SimCas); err != nil {
				return err
			}
			_, err := tx.Exec(r.Context(), `
				insert into audit_log (pacient_id, akce, data) values ($1, 'zmena_casu', jsonb_build_object('sim_cas', $2::timestamptz))`,
				id, req.SimCas)
			return err
		})
		if err != nil {
			handleLoadErr(w, id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sim_cas": req.SimCas})
	}
}
