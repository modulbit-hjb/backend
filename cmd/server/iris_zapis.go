package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/iris"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// irisZapisy serialises write-backs per patient and keeps the last result
// (in memory: after a restart the status is empty until the next write).
type irisZapisy struct {
	mu    sync.Mutex
	zamky map[string]*sync.Mutex
	stav  map[string]irisStav
	// cekajici counts background writes started and not finished, per patient.
	cekajici map[string]int
}

type irisStav struct {
	FhirID string       `json:"fhir_id,omitempty"`
	Souhrn *iris.Souhrn `json:"souhrn"`
	Chyba  string       `json:"chyba,omitempty"`
	Cas    time.Time    `json:"cas"`
}

func (z *irisZapisy) zamek(pacientID string) *sync.Mutex {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.init()
	if z.zamky[pacientID] == nil {
		z.zamky[pacientID] = &sync.Mutex{}
	}
	return z.zamky[pacientID]
}

func (z *irisZapisy) init() {
	if z.zamky == nil {
		z.zamky, z.stav, z.cekajici = map[string]*sync.Mutex{}, map[string]irisStav{}, map[string]int{}
	}
}

func (z *irisZapisy) uloz(pacientID string, st irisStav) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.init()
	z.stav[pacientID] = st
}

func (z *irisZapisy) ceka(pacientID string, d int) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.init()
	z.cekajici[pacientID] += d
}

func (z *irisZapisy) posledni(pacientID string) (irisStav, int, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.init()
	st, ok := z.stav[pacientID]
	return st, z.cekajici[pacientID], ok
}

// zapisDoIris makes IRIS hold the patient's current state in one transaction.
//
// For a patient this app wrote to IRIS (the Patient carries fhir.TagPlanno,
// or IRIS does not know the patient yet) that is the whole card with the
// nurse's records, the approved plan as CarePlan, the tablet's alerts as
// Communication and a Provenance; items a
// new card version dropped are deleted. For a patient from another system
// only what the app itself made (CarePlan, Communication, Provenance): the card model does not hold every
// element of the hospital's resources, and a PUT would erase what it lacks.
// Only resources with our tag are ever deleted.
func (s *server) zapisDoIris(ctx context.Context, pacientID, kdo string) (iris.Souhrn, error) {
	z := s.irisZapisy.zamek(pacientID)
	z.Lock()
	defer z.Unlock()

	souhrn, fhirID, err := s.zapis(ctx, pacientID, kdo)
	st := irisStav{FhirID: fhirID, Cas: time.Now()}
	if err != nil {
		st.Chyba = err.Error()
	} else {
		st.Souhrn = &souhrn
	}
	s.irisZapisy.uloz(pacientID, st)
	udalost := map[string]any{"pacient_id": pacientID, "odeslano": err == nil && souhrn.Odeslano}
	if err != nil {
		udalost["chyba"] = err.Error()
	}
	s.sestre("iris", udalost)
	return souhrn, err
}

func (s *server) zapis(ctx context.Context, pacientID, kdo string) (iris.Souhrn, string, error) {
	k, _, err := s.u.NactiPacienta(ctx, pacientID)
	if err != nil {
		return iris.Souhrn{}, "", err
	}
	_, schvaleny, err := s.u.Plany(ctx, pacientID)
	if err != nil {
		return iris.Souhrn{}, "", err
	}
	export, err := fhir.Export(k)
	if err != nil {
		return iris.Souhrn{}, "", err
	}
	pacient, encounter := idPacientaAEncounteru(export)

	var stav []iris.Ulozeny
	vlastni := true
	fhirID, err := s.iris.NajdiPacienta(ctx, k.Pacient.ID)
	switch {
	case errors.Is(err, iris.ErrNenalezen):
		fhirID = pacient // not in IRIS yet: the export creates it
	case err != nil:
		return iris.Souhrn{}, "", err
	default:
		if stav, err = s.iris.Zdroje(ctx, fhirID); err != nil {
			return iris.Souhrn{}, fhirID, err
		}
		for _, u := range stav {
			if u.Typ == "Patient" && u.ID == fhirID {
				vlastni = fhir.JePlanno(u.Raw)
			}
		}
	}

	nove := export
	cil := fhir.CilPlanu{ID: fhir.IDPlanu(k.Pacient.ID), Pacient: pacient, Encounter: encounter, Polozky: fhir.Polozky(export)}
	if !vlastni {
		nove = &fhir.Bundle{ResourceType: "Bundle", Type: "collection"}
		cil = fhir.CilPlanu{ID: fhir.IDPlanu(fhirID), Pacient: fhirID, Encounter: probihajici(stav, fhirID)}
	}
	if schvaleny != nil {
		p := fhir.PlanDne{ID: schvaleny.ID, SimCas: schvaleny.SimCas, FiktivniData: k.FiktivniData != nil && *k.FiktivniData}
		if schvaleny.Schvalil != nil {
			p.Schvalil = *schvaleny.Schvalil
		}
		if schvaleny.SchvalenoAt != nil {
			p.SchvalenoAt = *schvaleny.SchvalenoAt
		}
		for _, v := range schvaleny.Vety {
			p.Vety = append(p.Vety, fhir.VetaPlanu{
				Oblast: string(v.Oblast), Stav: string(v.Stav), Text: v.Text,
				Zdroje: v.Zdroje, Cas: v.Cas, Od: v.Od, Do: v.Do,
			})
		}
		cp, err := fhir.CarePlan(cil, p)
		if err != nil {
			return iris.Souhrn{}, fhirID, err
		}
		nove.Entry = append(nove.Entry, fhir.Entry{Resource: cp})
	}

	upozorneni, err := s.u.VsechnaUpozorneniPacienta(ctx, pacientID)
	if err != nil {
		return iris.Souhrn{}, fhirID, err
	}
	carePlan := ""
	if schvaleny != nil {
		carePlan = cil.ID
	}
	for _, a := range upozorneni {
		u := fhir.Upozorneni{ID: a.ID, Typ: a.Typ, Vytvoreno: a.VytvorenoAt, Vyrizeno: a.VyrizenoAt}
		if a.VetaText != nil {
			u.VetaText = *a.VetaText
		}
		if a.Vyridil != nil {
			u.Vyridil = *a.Vyridil
			u.Odvolano = *a.Vyridil == uloziste.OdvolanoPacientem
		}
		c, err := fhir.ZpravaUpozorneni(cil, carePlan, u, k.FiktivniData != nil && *k.FiktivniData)
		if err != nil {
			return iris.Souhrn{}, fhirID, err
		}
		nove.Entry = append(nove.Entry, fhir.Entry{Resource: c})
	}

	tx, souhrn, err := iris.SestavZapis(nove, stav, s.iris.Base(), fhirID, kdo, time.Now())
	if err != nil || tx == nil {
		return souhrn, fhirID, err
	}
	if _, err := s.iris.Odesli(ctx, tx); err != nil {
		return iris.Souhrn{}, fhirID, err
	}
	return souhrn, fhirID, nil
}

// idPacientaAEncounteru returns the ids an export gave the Patient and the Encounter.
func idPacientaAEncounteru(b *fhir.Bundle) (pacient, encounter string) {
	for _, e := range b.Entry {
		var h struct{ ResourceType, ID string }
		json.Unmarshal(e.Resource, &h)
		switch h.ResourceType {
		case "Patient":
			pacient = h.ID
		case "Encounter":
			encounter = h.ID
		}
	}
	return pacient, encounter
}

// probihajici is the patient's in-progress Encounter in IRIS, or "".
func probihajici(stav []iris.Ulozeny, fhirID string) string {
	for _, u := range stav {
		if u.Typ != "Encounter" {
			continue
		}
		var e fhir.Resource
		if json.Unmarshal(u.Raw, &e) == nil && e.Status == "in-progress" &&
			e.Subject != nil && strings.TrimPrefix(e.Subject.Reference, "Patient/") == fhirID {
			return e.ID
		}
	}
	return ""
}

// poZmene writes the patient to IRIS in the background after a change, so a
// slow or unreachable IRIS never holds up the nurse. The result is in
// GET /api/pacienti/{id}/iris and the "iris" event.
func (s *server) poZmene(pacientID, kdo string) {
	if s.iris == nil {
		return
	}
	s.irisZapisy.ceka(pacientID, 1)
	go func() {
		defer s.irisZapisy.ceka(pacientID, -1)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := s.zapisDoIris(ctx, pacientID, kdo); err != nil {
			log.Printf("iris write %s: %v", pacientID, err)
		}
	}()
}

// postIrisOdeslat writes the patient to IRIS now and answers what was sent.
func (s *server) postIrisOdeslat() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bezIris(w) {
			return
		}
		id := r.PathValue("id")
		var req struct {
			Kdo string `json:"kdo"`
		}
		if r.ContentLength != 0 && !decode(w, r, &req) {
			return
		}
		souhrn, err := s.zapisDoIris(r.Context(), id, req.Kdo)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, souhrn)
		case errors.Is(err, iris.ErrNenalezen):
			irisErr(w, "iris write "+id, err)
		default:
			var ch *iris.Chyba
			if errors.As(err, &ch) || strings.HasPrefix(err.Error(), "iris:") {
				irisErr(w, "iris write "+id, err)
				return
			}
			handleErr(w, "iris write "+id, err)
		}
	}
}

// getIrisStav is the last write-back for the patient ({"souhrn": null} when
// there was none) and how many background writes are still running.
func (s *server) getIrisStav() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.bezIris(w) {
			return
		}
		st, probiha, ok := s.irisZapisy.posledni(r.PathValue("id"))
		out := map[string]any{"souhrn": nil, "probiha": probiha}
		if ok {
			out["fhir_id"], out["souhrn"], out["cas"] = st.FhirID, st.Souhrn, st.Cas
			if st.Chyba != "" {
				out["chyba"] = st.Chyba
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}
