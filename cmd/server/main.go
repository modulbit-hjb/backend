package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxCardBytes = 5 << 20

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, mustEnv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer pool.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "db unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /api/karty", uploadCard(pool))

	addr := envOr("LISTEN_ADDR", ":8080")
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		log.Printf("listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
}

// Only the fields needed for the pacient row; the card itself is stored verbatim.
type cardHeader struct {
	Pacient struct {
		ID      string `json:"id"`
		Jmeno   string `json:"jmeno"`
		ZnamoOd string `json:"znamo_od"`
	} `json:"pacient"`
	Hospitalizace struct {
		Oddeleni string `json:"oddeleni"`
	} `json:"hospitalizace"`
}

var pokojRe = regexp.MustCompile(`pokoj\s+(\S+)`)

// uploadCard stores every upload as a new karta_verze. The first upload of a
// karta_id creates the patient with sim_cas = pacient.znamo_od (hospitalizace.prijeti
// is free text in some cards, e.g. FIKT-005).
func uploadCard(pool *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCardBytes))
		if err != nil {
			http.Error(w, "card too large or unreadable", http.StatusBadRequest)
			return
		}
		var h cardHeader
		if err := json.Unmarshal(body, &h); err != nil {
			http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if h.Pacient.ID == "" || h.Pacient.Jmeno == "" {
			http.Error(w, "pacient.id and pacient.jmeno are required", http.StatusBadRequest)
			return
		}
		simCas, err := time.Parse(time.RFC3339, h.Pacient.ZnamoOd)
		if err != nil {
			http.Error(w, "pacient.znamo_od must be an RFC 3339 timestamp", http.StatusBadRequest)
			return
		}
		var pokoj *string
		if m := pokojRe.FindStringSubmatch(h.Hospitalizace.Oddeleni); m != nil {
			pokoj = &m[1]
		}

		var res struct {
			PacientID string `json:"pacient_id"`
			KartaID   string `json:"karta_id"`
			Verze     int    `json:"verze"`
		}
		res.KartaID = h.Pacient.ID
		err = pgx.BeginFunc(r.Context(), pool, func(tx pgx.Tx) error {
			// The upsert also locks the patient row, so concurrent uploads get distinct versions.
			if err := tx.QueryRow(r.Context(), `
				insert into pacient (karta_id, jmeno, pokoj, sim_cas) values ($1, $2, $3, $4)
				on conflict (karta_id) do update set jmeno = excluded.jmeno, pokoj = excluded.pokoj
				returning id::text`,
				h.Pacient.ID, h.Pacient.Jmeno, pokoj, simCas).Scan(&res.PacientID); err != nil {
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
			log.Printf("upload %s: %v", h.Pacient.ID, err)
			http.Error(w, "could not store card", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(res)
	}
}

func mustEnv(k string) string {
	v := os.Getenv(k)
	if v == "" {
		log.Fatalf("%s is not set", k)
	}
	return v
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
