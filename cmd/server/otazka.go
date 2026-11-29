package main

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modulbit-hjb/backend/internal/iris"
	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// maxOdpovedi caps the sentences one answer shows (an area can have many).
const maxOdpovedi = 4

// klicVety identifies a sentence towards IRIS. The backend's own safety
// sentence has no id, its area is unique in the plan.
func klicVety(v uloziste.PacientskaVeta) string {
	if v.ID != "" {
		return v.ID
	}
	return "bez-id-" + string(v.Oblast)
}

// vetyOblasti picks the plan's sentences for an answer about area o: what is
// still ahead before what already happened (Kdy before ted), then closest to
// the question first (poradi from IRIS). A question about food gets the
// fasting sentences in plan order and first: "co můžu jíst" must never show
// the diet without "nic nejezte" above it.
func vetyOblasti(vety []uloziste.PacientskaVeta, o plan.Oblast, poradi []string, ted time.Time) []uloziste.PacientskaVeta {
	out := []uloziste.PacientskaVeta{}
	if o == plan.JidloPiti || o == plan.Dieta {
		for _, ob := range []plan.Oblast{plan.JidloPiti, plan.Dieta} {
			for _, v := range vety {
				if v.Oblast == ob && len(out) < maxOdpovedi {
					out = append(out, v)
				}
			}
		}
		return out
	}
	for _, v := range vety {
		if v.Oblast == o {
			out = append(out, v)
		}
	}
	misto := make(map[string]int, len(poradi))
	for i, id := range poradi {
		misto[id] = i + 1
	}
	poz := func(v uloziste.PacientskaVeta) int {
		m := misto[klicVety(v)]
		if m == 0 {
			m = len(poradi) + 1
		}
		if v.Kdy != nil && v.Kdy.Before(ted) {
			m += 1000 // already happened
		}
		return m
	}
	slices.SortStableFunc(out, func(a, b uloziste.PacientskaVeta) int { return poz(a) - poz(b) })
	if len(out) > maxOdpovedi {
		out = out[:maxOdpovedi]
	}
	return out
}

// postOtazka answers a question typed on the tablet with sentences of the
// approved plan the patient already sees (IRIS Vector Search, see
// iris/Planno.Otazky.cls), never new text. Without IRIS 503: GET /api/pacient
// then says otazky: false and the tablet hides "Zeptejte se".
//
//	POST /api/pacient/otazka {"dotaz": "kdy můžu jíst"}
//	→ {"odpoved": "veta", "vety": [{…as in GET /api/pacient/plan…}]}
//	→ {"odpoved": "spatne", "vety": []}   offer "Je mi špatně"
//	→ {"odpoved": "nevim", "vety": []}    "zeptejte se sestry"
func (s *server) postOtazka() http.HandlerFunc {
	return s.sPacientem(func(w http.ResponseWriter, r *http.Request, pacientID string) {
		if s.bezIris(w) {
			return
		}
		var req struct {
			Dotaz string `json:"dotaz"`
		}
		if !decode(w, r, &req) {
			return
		}
		dotaz := strings.TrimSpace(req.Dotaz)
		if dotaz == "" || utf8.RuneCountInString(dotaz) > 300 {
			writeErr(w, http.StatusBadRequest, "dotaz: 1 to 300 characters")
			return
		}
		p, err := s.u.PlanProPacienta(r.Context(), pacientID)
		if err != nil {
			handleErr(w, "question plan", err)
			return
		}
		vety := make([]iris.VetaKOtazce, 0, len(p.Vety))
		for _, v := range p.Vety {
			vety = append(vety, iris.VetaKOtazce{ID: klicVety(v), Oblast: string(v.Oblast), Text: v.Text})
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		o, err := s.iris.Otazka(ctx, pacientID, dotaz, vety)
		if err != nil {
			// The tablet gets no IRIS details, only that it should ask the nurse.
			log.Printf("question %s: %v", pacientID, err)
			writeErr(w, http.StatusBadGateway, "IRIS unavailable")
			return
		}
		writeJSON(w, http.StatusOK, odpovedTabletu(p.Vety, o, p.SimCas))
	})
}

func odpovedTabletu(vety []uloziste.PacientskaVeta, o *iris.OdpovedNaOtazku, ted time.Time) map[string]any {
	nalezene := []uloziste.PacientskaVeta{}
	switch o.Odpoved {
	case iris.OdpovedOblast:
		nalezene = vetyOblasti(vety, plan.Oblast(o.Oblast), o.Poradi, ted)
	case iris.OdpovedVeta:
		for _, v := range vety {
			if klicVety(v) == o.ID {
				// the matched sentence first, then the rest of its area
				nalezene = vetyOblasti(vety, v.Oblast, append([]string{o.ID}, o.Poradi...), ted)
			}
		}
	case iris.OdpovedSpatne:
		return map[string]any{"odpoved": iris.OdpovedSpatne, "vety": nalezene}
	}
	if len(nalezene) == 0 { // nothing in the plan about it (or the plan changed meanwhile)
		return map[string]any{"odpoved": iris.OdpovedNevim, "vety": nalezene}
	}
	return map[string]any{"odpoved": iris.OdpovedVeta, "vety": nalezene}
}
