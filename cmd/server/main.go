package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/uloziste"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, mustEnv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer pool.Close()

	u := uloziste.New(pool)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := u.Ping(r.Context()); err != nil {
			http.Error(w, "db unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /api/karty", uploadCard(u))
	mux.HandleFunc("GET /api/pacienti", getPacienti(u))
	mux.HandleFunc("POST /api/pacienti/{id}/archivovat", postArchivovat(u, false))
	mux.HandleFunc("POST /api/pacienti/{id}/obnovit", postArchivovat(u, true))
	mux.HandleFunc("GET /api/pacienti/{id}/zdroje/{zdroj}", getZdroj(u))
	mux.HandleFunc("POST /api/pacienti/{id}/parovaci-kod", postParovaciKod(u))
	mux.HandleFunc("DELETE /api/pacienti/{id}/parovani", deleteParovani(u))

	// Tablet at the bed: everything below needs the session cookie from pairing.
	mux.HandleFunc("POST /api/pacient/parovani", postSparovat(u, novyOmezovac(10, 100)))
	mux.HandleFunc("GET /api/pacient", getJa(u))
	mux.HandleFunc("GET /api/pacient/plan", getMujPlan(u))
	mux.HandleFunc("GET /api/pacienti/{id}/stav", getStav(u))
	mux.HandleFunc("GET /api/pacienti/{id}/okamziky", getOkamziky(u))
	mux.HandleFunc("GET /api/pacienti/{id}/nahled", getNahled(u))
	mux.HandleFunc("PUT /api/pacienti/{id}/sim-cas", putSimCas(u))
	mux.HandleFunc("POST /api/pacienti/{id}/doplneny", postDoplneny(u))
	mux.HandleFunc("POST /api/pacienti/{id}/prepocitat", postPrepocitat(u))
	mux.HandleFunc("GET /api/pacienti/{id}/plany", getPlany(u))
	mux.HandleFunc("GET /api/pacienti/{id}/plan-pacienta", getPlanPacienta(u))
	mux.HandleFunc("POST /api/plany/{id}/schvalit", postSchvalit(u))
	mux.HandleFunc("PATCH /api/vety/{id}", patchVeta(u))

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

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string, chyby ...string) {
	body := map[string]any{"error": msg}
	if len(chyby) > 0 {
		body["chyby"] = chyby
	}
	writeJSON(w, status, body)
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
