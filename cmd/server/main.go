package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/hlas"
	"github.com/modulbit-hjb/backend/internal/iris"
	"github.com/modulbit-hjb/backend/internal/rukopis"
	"github.com/modulbit-hjb/backend/internal/udalosti"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

type server struct {
	u   *uloziste.Uloziste
	hub *udalosti.Hub
	lim *omezovac
	// hlas is nil without PIPER_URL; voice endpoints then answer 503 and
	// the tablet falls back to speech in the browser.
	hlas *hlas.Hlas
	// iris is nil without IRIS_FHIR_URL; /api/iris/* then answer 503.
	iris       *iris.Klient
	irisZapisy irisZapisy
	// rukopis is nil without OPENROUTER_API_KEY; POST /api/rukopis then answers 503.
	rukopis *rukopis.Klient
	ulohy   ulohyRukopisu
	// parafraze writes the child texts (same OpenRouter key, PARAFRAZE_MODEL);
	// nil without the key: children then see the original approved texts.
	parafraze *rukopis.Klient
	detske    detske
	// passkey is nil without PASSKEY_RP_ID; tablets then need no passkey or PIN
	// and /api/pacient/passkey* and /api/pacient/pin answer 503.
	passkey *webauthn.WebAuthn
	// done is closed on shutdown so SSE streams end and Shutdown does not hang.
	done chan struct{}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, mustEnv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer pool.Close()

	s := &server{u: uloziste.New(pool), hub: udalosti.NewHub(), lim: novyOmezovac(10, 100), done: make(chan struct{})}
	if err := s.u.Migruj(ctx); err != nil {
		log.Fatalf("db migrate: %v", err)
	}
	if piperURL := os.Getenv("PIPER_URL"); piperURL != "" {
		adresar := envOr("HLAS_CACHE", filepath.Join(os.TempDir(), "hjb-hlas"))
		if s.hlas, err = hlas.New(ctx, hlas.NovyPiper(piperURL), adresar, envOr("PIPER_HLAS", "cs_CZ-jirka-medium")); err != nil {
			log.Fatal(err)
		}
		log.Printf("voice: piper at %s, cache in %s", piperURL, adresar)
	} else {
		log.Print("voice: PIPER_URL not set, voice endpoints answer 503")
	}
	if irisURL := os.Getenv("IRIS_FHIR_URL"); irisURL != "" {
		if s.iris, err = iris.New(irisURL, os.Getenv("IRIS_USER"), os.Getenv("IRIS_PASSWORD")); err != nil {
			log.Fatal(err)
		}
		go func() {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := s.iris.Dostupny(c); err != nil {
				log.Printf("iris: %s not reachable yet: %v", irisURL, err)
				return
			}
			log.Printf("iris: FHIR server at %s", irisURL)
			// Loads the embedding model in IRIS now, not on the first question.
			c2, cancel2 := context.WithTimeout(ctx, time.Minute)
			defer cancel2()
			if st, err := s.iris.PlannoStav(c2); err != nil {
				log.Printf("iris: /planno (Zeptat se) not available: %v", err)
			} else {
				log.Printf("iris: /planno Vector Search ready: %v", st)
			}
		}()
	} else {
		log.Print("iris: IRIS_FHIR_URL not set, /api/iris answers 503")
	}
	if klic := os.Getenv("OPENROUTER_API_KEY"); klic != "" {
		s.rukopis = rukopis.New(klic, os.Getenv("RUKOPIS_MODEL"))
		log.Printf("rukopis: reading handwriting with %s", s.rukopis.Model)
		s.parafraze = rukopis.New(klic, os.Getenv("PARAFRAZE_MODEL"))
		s.parafraze.HTTP.Timeout = 90 * time.Second
		log.Printf("parafraze: child texts with %s", s.parafraze.Model)
	} else {
		log.Print("rukopis: OPENROUTER_API_KEY not set, /api/rukopis answers 503, children see the original texts")
	}
	if rpID := os.Getenv("PASSKEY_RP_ID"); rpID != "" {
		if s.passkey, err = novyPasskey(rpID, os.Getenv("PASSKEY_ORIGINS")); err != nil {
			log.Fatalf("passkey: %v", err)
		}
		log.Printf("passkey: required after pairing, RP ID %s, origins %v", rpID, s.passkey.Config.RPOrigins)
	} else {
		log.Print("passkey: PASSKEY_RP_ID not set, tablets need no passkey")
	}
	srv := &http.Server{Addr: envOr("LISTEN_ADDR", ":8080"), Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	srv.RegisterOnShutdown(func() { close(s.done) })
	go func() {
		log.Printf("listening on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.u.Ping(r.Context()); err != nil {
			http.Error(w, "db unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})

	// Nurse station (no login: out of scope).
	mux.HandleFunc("POST /api/karty", s.uploadCard())
	mux.HandleFunc("POST /api/rukopis", s.postRukopis())
	mux.HandleFunc("GET /api/rukopis/{id}", s.getRukopis())
	mux.HandleFunc("GET /api/rukopis/{id}/foto/{n}", s.getRukopisFoto())
	mux.HandleFunc("GET /api/pacienti", s.getPacienti())
	mux.HandleFunc("POST /api/pacienti/{id}/archivovat", s.postArchivovat(false))
	mux.HandleFunc("POST /api/pacienti/{id}/obnovit", s.postArchivovat(true))
	mux.HandleFunc("PUT /api/pacienti/{id}/dite", s.putDite())
	mux.HandleFunc("GET /api/pacienti/{id}/karta", s.getKarta())
	mux.HandleFunc("GET /api/pacienti/{id}/fhir", s.getFhir())
	mux.HandleFunc("GET /api/pacienti/{id}/zdroje/{zdroj}", s.getZdroj())
	mux.HandleFunc("POST /api/pacienti/{id}/parovaci-kod", s.postParovaciKod())
	mux.HandleFunc("DELETE /api/pacienti/{id}/parovani", s.deleteParovani())
	mux.HandleFunc("POST /api/pacienti/{id}/doplneny", s.postDoplneny())
	mux.HandleFunc("POST /api/pacienti/{id}/prepocitat", s.postPrepocitat())
	mux.HandleFunc("GET /api/pacienti/{id}/plany", s.getPlany())
	mux.HandleFunc("GET /api/pacienti/{id}/plan-pacienta", s.getPlanPacienta())
	mux.HandleFunc("GET /api/pacienti/{id}/hlas", s.getHlasSestra())
	mux.HandleFunc("POST /api/plany/{id}/schvalit", s.postSchvalit())
	mux.HandleFunc("PATCH /api/vety/{id}", s.patchVeta())
	mux.HandleFunc("PUT /api/vety/{id}/vzato", s.putVzato())
	mux.HandleFunc("GET /api/upozorneni", s.getUpozorneni())
	mux.HandleFunc("POST /api/upozorneni/{id}/prijmout", s.postPrijmout())
	mux.HandleFunc("POST /api/upozorneni/{id}/vyridit", s.postVyridit())
	mux.HandleFunc("GET /api/udalosti", s.getUdalostiSestra())
	mux.HandleFunc("GET /api/audit", s.getAudit())
	mux.HandleFunc("GET /api/iris/pacienti", s.getIrisPacienti())
	mux.HandleFunc("POST /api/iris/pacienti/{fhir_id}/import", s.postIrisImport())
	mux.HandleFunc("POST /api/pacienti/{id}/iris/aktualizovat", s.postIrisAktualizovat())
	mux.HandleFunc("POST /api/pacienti/{id}/iris/odeslat", s.postIrisOdeslat())
	mux.HandleFunc("GET /api/pacienti/{id}/iris", s.getIrisStav())

	// Simulation (jury, team).
	mux.HandleFunc("GET /api/pacienti/{id}/stav", s.getStav())
	mux.HandleFunc("GET /api/pacienti/{id}/okamziky", s.getOkamziky())
	mux.HandleFunc("GET /api/pacienti/{id}/nahled", s.getNahled())
	mux.HandleFunc("PUT /api/pacienti/{id}/sim-cas", s.putSimCas())

	// Tablet at the bed: everything except pairing needs the session cookie.
	mux.HandleFunc("POST /api/pacient/parovani", s.postSparovat())
	mux.HandleFunc("GET /api/pacient", s.getJa())
	mux.HandleFunc("POST /api/pacient/passkey/volby", s.postPasskeyVolby())
	mux.HandleFunc("POST /api/pacient/passkey", s.postPasskey())
	mux.HandleFunc("POST /api/pacient/pin", s.postPin())
	mux.HandleFunc("POST /api/pacient/odemknout/volby", s.postOdemknoutVolby())
	mux.HandleFunc("POST /api/pacient/odemknout/klic", s.postOdemknoutKlic())
	mux.HandleFunc("POST /api/pacient/odemknout/pin", s.postOdemknoutPin())
	mux.HandleFunc("GET /api/pacient/plan", s.getMujPlan())
	mux.HandleFunc("GET /api/pacient/hlas", s.getHlasPacient())
	mux.HandleFunc("POST /api/pacient/vety/{id}/reakce", s.postReakce())
	mux.HandleFunc("POST /api/pacient/otazka", s.postOtazka())
	mux.HandleFunc("GET /api/pacient/upozorneni", s.getMojeUpozorneni())
	mux.HandleFunc("POST /api/pacient/upozorneni", s.postUpozorneni())
	mux.HandleFunc("POST /api/pacient/upozorneni/{id}/odvolat", s.postOdvolat())
	mux.HandleFunc("GET /api/pacient/udalosti", s.getUdalostiPacient())
	return mux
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
