package main

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modulbit-hjb/backend/internal/hlas"
	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// Section names as the tablet shows them (frontend i18n oblast.*), read
// before each section of the whole plan.
var nazvyOblasti = map[plan.Oblast]string{
	plan.Zmena:     "Co se změnilo.",
	plan.JidloPiti: "Jídlo a pití.",
	plan.Dieta:     "Dieta.",
	plan.Mobilita:  "Pohyb.",
	plan.Operace:   "Operace.",
	plan.Priprava:  "Příprava k operaci.",
	plan.Konzilia:  "Kdo za vámi přijde.",
	plan.Odbery:    "Odběry krve.",
	plan.CtUzv:     "CT, ultrazvuk a vyšetření.",
	plan.Leky:      "Léky.",
	plan.Vysledky:  "Výsledky.",
}

// For a child (tykání, no „krve“ for a child afraid of blood).
var nazvyOblastiDite = map[plan.Oblast]string{
	plan.Konzilia: "Kdo za tebou přijde.",
	plan.Odbery:   "Odběry.",
}

func nazevOblasti(p *uloziste.PacientskyPlan, o plan.Oblast) string {
	if n, ok := nazvyOblastiDite[o]; ok && p.Dite != nil {
		return n
	}
	return nazvyOblasti[o]
}

const (
	pauzaVeta   = 600 * time.Millisecond
	pauzaOblast = 1200 * time.Millisecond
)

// castiHlasu picks what to read from the plan the patient sees, never from
// the request, so the voice reads only approved text (#15):
//   - ?veta={id}: one sentence, with &varianta=N its N-th simpler wording
//   - ?oblast=…: the sentences of one section
//   - neither: the whole plan with section names, the notice first
func castiHlasu(p *uloziste.PacientskyPlan, q url.Values) ([]hlas.Cast, error) {
	veta, oblast, varianta := q.Get("veta"), q.Get("oblast"), q.Get("varianta")
	switch {
	case veta != "" && oblast != "":
		return nil, &uloziste.ChybaVstupu{Zprava: "use veta or oblast, not both"}
	case varianta != "" && veta == "":
		return nil, &uloziste.ChybaVstupu{Zprava: "varianta needs veta"}
	}
	if veta != "" {
		i := slices.IndexFunc(p.Vety, func(v uloziste.PacientskaVeta) bool { return v.ID == veta })
		if i < 0 {
			return nil, uloziste.ErrNenalezen
		}
		v := p.Vety[i]
		if varianta == "" {
			return []hlas.Cast{{Text: v.Text, Veta: v.ID}}, nil
		}
		if len(v.Jednodussi) == 0 {
			return nil, &uloziste.ChybaVstupu{Zprava: "this sentence has no simpler wording"}
		}
		n, err := strconv.Atoi(varianta)
		if err != nil || n < 1 || n > len(v.Jednodussi) {
			return nil, &uloziste.ChybaVstupu{Zprava: "varianta must be 1 to " + strconv.Itoa(len(v.Jednodussi))}
		}
		return []hlas.Cast{{Text: v.Jednodussi[n-1]}}, nil
	}
	if oblast != "" {
		if _, ok := nazvyOblasti[plan.Oblast(oblast)]; !ok {
			return nil, &uloziste.ChybaVstupu{Zprava: "unknown oblast " + oblast}
		}
		var out []hlas.Cast
		for _, v := range p.Vety {
			if v.Oblast == plan.Oblast(oblast) {
				out = append(out, hlas.Cast{Text: v.Text, Pauza: pauzaVeta, Veta: v.ID})
			}
		}
		return out, nil
	}
	var out []hlas.Cast
	if p.Upozorneni != "" {
		out = append(out, hlas.Cast{Text: p.Upozorneni, Pauza: pauzaOblast})
	}
	var predchozi plan.Oblast
	for _, v := range p.Vety {
		if v.Oblast != predchozi {
			if n := len(out); n > 0 {
				out[n-1].Pauza = pauzaOblast
			}
			out = append(out, hlas.Cast{Text: nazevOblasti(p, v.Oblast), Pauza: pauzaVeta})
			predchozi = v.Oblast
		}
		out = append(out, hlas.Cast{Text: v.Text, Pauza: pauzaVeta, Veta: v.ID})
	}
	return out, nil
}

// hlasPlanu answers with a WAV of (part of) the patient's plan. Range
// requests work (Safari needs them for <audio>), and an unchanged recording
// is a 304 without touching Piper.
func (s *server) hlasPlanu(w http.ResponseWriter, r *http.Request, pacientID string) {
	if s.hlas == nil {
		writeErr(w, http.StatusServiceUnavailable, hlas.ErrNedostupny.Error())
		return
	}
	q := r.URL.Query()
	rychlost := hlas.Rychlost(q.Get("rychlost"))
	if rychlost == "" {
		rychlost = hlas.Normalni
	}
	if !hlas.PlatnaRychlost(rychlost) {
		writeErr(w, http.StatusBadRequest, "rychlost must be normalni or pomaleji")
		return
	}
	p, err := s.u.PlanProPacienta(r.Context(), pacientID)
	if err != nil {
		handleErr(w, "voice plan "+pacientID, err)
		return
	}
	casti, err := castiHlasu(p, q)
	if err != nil {
		handleErr(w, "voice parts", err)
		return
	}
	if len(casti) == 0 {
		writeErr(w, http.StatusNotFound, hlas.ErrPrazdne.Error())
		return
	}
	etag := `"` + s.hlas.Znacka(casti, rychlost) + `"`
	w.Header().Set("ETag", etag)
	// The plan can change any time, so the browser must always ask.
	w.Header().Set("Cache-Control", "private, no-cache")
	if strings.Contains(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	b, zacatky, err := s.hlas.Nahravka(r.Context(), casti, rychlost)
	switch {
	case errors.Is(err, hlas.ErrPrazdne):
		writeErr(w, http.StatusNotFound, err.Error())
		return
	case errors.Is(err, hlas.ErrNedostupny):
		log.Printf("voice %s: %v", pacientID, err)
		w.Header().Del("ETag")
		writeErr(w, http.StatusServiceUnavailable, hlas.ErrNedostupny.Error())
		return
	case err != nil:
		// The client went away mid-synthesis; nobody reads the answer.
		w.Header().Del("ETag")
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("X-Vety", hlavickaVet(zacatky))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
}

func (s *server) getHlasPacient() http.HandlerFunc {
	return s.sPacientem(s.hlasPlanu)
}

// getHlasSestra: the nurse hears what the patient hears (plan-pacienta).
func (s *server) getHlasSestra() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.hlasPlanu(w, r, r.PathValue("id")) }
}

// pripravHlas synthesizes a newly approved plan in the background, so the
// first play on the tablet does not wait for Piper.
func (s *server) pripravHlas(r *http.Request, pacientID string) {
	if s.hlas == nil {
		return
	}
	p, err := s.u.PlanProPacienta(r.Context(), pacientID)
	if err != nil {
		log.Printf("voice prepare %s: %v", pacientID, err)
		return
	}
	casti, _ := castiHlasu(p, url.Values{})
	texty := make([]string, len(casti))
	for i, c := range casti {
		texty[i] = c.Text
	}
	s.hlas.Priprav(pacientID, texty)
}

// hlavickaVet says where each part of the recording starts, in seconds, as
// a query string ("=0.000&z1=1.520&l1=4.200"): the plan sentence id, or an
// empty one for a section name or the notice. The tablet shows the sentence
// being read from it. A 304 keeps the header the browser has cached.
func hlavickaVet(zacatky []hlas.Zacatek) string {
	var b strings.Builder
	for i, z := range zacatky {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(z.Veta))
		b.WriteByte('=')
		b.WriteString(strconv.FormatFloat(z.Od.Seconds(), 'f', 3, 64))
	}
	return b.String()
}
