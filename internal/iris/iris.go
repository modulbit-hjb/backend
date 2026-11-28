// Package iris reads patients from the hospital's FHIR R4 server
// (InterSystems IRIS for Health, see docker-compose profile "iris").
package iris

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

var ErrNenalezen = errors.New("iris: not found")

// platneID is the FHIR id datatype.
var platneID = regexp.MustCompile(`^[A-Za-z0-9\-.]{1,64}$`)

// Chyba is an answer other than 2xx, with the server's diagnostics if any.
type Chyba struct {
	Status int
	Zprava string
}

func (e *Chyba) Error() string { return fmt.Sprintf("iris: HTTP %d: %s", e.Status, e.Zprava) }

const (
	maxOdpoved = 50 << 20
	// maxZaznamu caps one search across all its pages, so a patient with a
	// lifetime of history cannot pull the whole server.
	maxZaznamu = 5000
)

type Klient struct {
	base        *url.URL
	user, heslo string
	http        *http.Client
}

// New takes the base URL of the FHIR endpoint ("http://iris:52773/fhir/r4").
func New(base, user, heslo string) (*Klient, error) {
	u, err := url.Parse(strings.TrimRight(base, "/") + "/")
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("iris: invalid base URL %q", base)
	}
	return &Klient{base: u, user: user, heslo: heslo, http: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (k *Klient) Base() string { return strings.TrimRight(k.base.String(), "/") }

// get fetches a path relative to the base, or an absolute URL of the same
// server (a "next" link).
func (k *Klient) get(ctx context.Context, cesta string, q url.Values) ([]byte, error) {
	u, err := k.base.Parse(cesta)
	if err != nil {
		return nil, err
	}
	// The server builds paging links from its own idea of its host, which
	// need not be the address we reach it at.
	u.Scheme, u.Host = k.base.Scheme, k.base.Host
	if q != nil {
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/fhir+json")
	if k.user != "" {
		req.SetBasicAuth(k.user, k.heslo)
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("iris: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOdpoved))
	if err != nil {
		return nil, fmt.Errorf("iris: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, ErrNenalezen
	case resp.StatusCode/100 != 2:
		return nil, &Chyba{Status: resp.StatusCode, Zprava: diagnostika(body)}
	}
	return body, nil
}

// diagnostika pulls the text out of an OperationOutcome.
func diagnostika(body []byte) string {
	var oo struct {
		Issue []struct {
			Diagnostics string `json:"diagnostics"`
			Details     struct {
				Text string `json:"text"`
			} `json:"details"`
		} `json:"issue"`
	}
	if json.Unmarshal(body, &oo) == nil {
		var out []string
		for _, i := range oo.Issue {
			if s := i.Diagnostics + i.Details.Text; s != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return strings.Join(out, "; ")
		}
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// hledej runs a search and follows "next" links, returning all entries in one Bundle.
func (k *Klient) hledej(ctx context.Context, cesta string, q url.Values) (*fhir.Bundle, error) {
	var out *fhir.Bundle
	for stran := 0; ; stran++ {
		body, err := k.get(ctx, cesta, q)
		if err != nil {
			return nil, err
		}
		var b fhir.Bundle
		if err := json.Unmarshal(body, &b); err != nil {
			return nil, fmt.Errorf("iris: %s: %w", cesta, err)
		}
		if b.ResourceType != "Bundle" {
			return nil, fmt.Errorf("iris: %s: expected a Bundle, got %q", cesta, b.ResourceType)
		}
		if out == nil {
			out = &b
		} else {
			out.Entry = append(out.Entry, b.Entry...)
		}
		next := ""
		for _, l := range b.Link {
			if l.Relation == "next" {
				next = l.URL
			}
		}
		if next == "" || len(b.Entry) == 0 {
			break
		}
		if len(out.Entry) >= maxZaznamu {
			return nil, fmt.Errorf("iris: %s: more than %d results", cesta, maxZaznamu)
		}
		cesta, q = next, nil
	}
	out.Link = nil
	return out, nil
}

type zdroj struct {
	typ, id string
	r       *fhir.Resource
	raw     json.RawMessage
}

// zdroje decodes a searchset's resources, dropping OperationOutcome.
func zdroje(b *fhir.Bundle) ([]zdroj, error) {
	var out []zdroj
	for _, e := range b.Entry {
		r := &fhir.Resource{}
		if err := json.Unmarshal(e.Resource, r); err != nil {
			return nil, fmt.Errorf("iris: %w", err)
		}
		if r.ResourceType == "" || r.ResourceType == "OperationOutcome" {
			continue
		}
		out = append(out, zdroj{r.ResourceType, r.ID, r, e.Resource})
	}
	return out, nil
}

// Ulozeny is a resource as the server has it.
type Ulozeny struct {
	Typ, ID string
	Raw     json.RawMessage
}

func (u Ulozeny) URL() string { return u.Typ + "/" + u.ID }

// Zdroje reads everything the server has for the patient: $everything plus
// the patient's Tasks ($everything leaves out Task, it is not in the Patient
// compartment). ErrNenalezen when there is no such Patient.
func (k *Klient) Zdroje(ctx context.Context, fhirID string) ([]Ulozeny, error) {
	if !platneID.MatchString(fhirID) {
		return nil, ErrNenalezen
	}
	var vse, ukoly *fhir.Bundle
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		vse, err = k.hledej(gctx, "Patient/"+fhirID+"/$everything", url.Values{"_count": {"1000"}})
		return err
	})
	g.Go(func() (err error) {
		ukoly, err = k.hledej(gctx, "Task", url.Values{"patient": {"Patient/" + fhirID}, "_count": {"1000"}})
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	var out []Ulozeny
	videno := map[string]bool{}
	pacient := false
	for _, b := range []*fhir.Bundle{vse, ukoly} {
		for _, e := range b.Entry {
			var h struct{ ResourceType, ID string }
			if json.Unmarshal(e.Resource, &h) != nil || h.ResourceType == "" || h.ResourceType == "OperationOutcome" {
				continue
			}
			z := Ulozeny{Typ: h.ResourceType, ID: h.ID, Raw: e.Resource}
			if h.ID != "" && videno[z.URL()] {
				continue
			}
			videno[z.URL()] = true
			pacient = pacient || (h.ResourceType == "Patient" && h.ID == fhirID)
			out = append(out, z)
		}
	}
	if !pacient {
		return nil, ErrNenalezen
	}
	return out, nil
}

// PacientBundle returns everything an import of the patient needs, as a
// collection Bundle for fhir.Import.
func (k *Klient) PacientBundle(ctx context.Context, fhirID string) ([]byte, error) {
	zz, err := k.Zdroje(ctx, fhirID)
	if err != nil {
		return nil, err
	}
	out := fhir.Bundle{ResourceType: "Bundle", Type: "collection"}
	for _, z := range zz {
		// What the app wrote about the card (the plan, its provenance) is
		// not part of the card; leave it out rather than warn about it.
		if (z.Typ == "CarePlan" || z.Typ == "Provenance") && fhir.JePlanno(z.Raw) {
			continue
		}
		out.Entry = append(out.Entry, fhir.Entry{Resource: z.Raw})
	}
	return json.Marshal(out)
}

// Pacient is one row of the list a nurse picks from.
type Pacient struct {
	FhirID string `json:"fhir_id"`
	fhir.ShrnutiPacienta
	// Hospitalizace is the in-progress Encounter; nil = not in hospital now.
	Hospitalizace *Hospitalizace `json:"hospitalizace"`
}

type Hospitalizace struct {
	EncounterID string `json:"encounter_id"`
	Oddeleni    string `json:"oddeleni,omitempty"`
	Pokoj       string `json:"pokoj,omitempty"`
	Od          string `json:"od,omitempty"`
}

func hospitalizace(e *fhir.Resource) *Hospitalizace {
	h := &Hospitalizace{EncounterID: e.ID}
	if len(e.Location) > 0 {
		h.Oddeleni = e.Location[0].Location.Display
		h.Pokoj = karta.Pokoj(h.Oddeleni)
	}
	if e.Period != nil {
		h.Od = e.Period.Start
	}
	return h
}

func subjektID(e *fhir.Resource) string {
	if e.Subject == nil {
		return ""
	}
	id, ok := strings.CutPrefix(e.Subject.Reference, "Patient/")
	if !ok {
		return ""
	}
	return id
}

// prirad attaches each patient's in-progress Encounter (the latest one if
// there are more).
func prirad(pacienti []Pacient, encountery []zdroj) {
	idx := map[string]int{}
	for i, p := range pacienti {
		idx[p.FhirID] = i
	}
	for _, z := range encountery {
		if z.typ != "Encounter" {
			continue
		}
		i, ok := idx[subjektID(z.r)]
		if !ok {
			continue
		}
		h := hospitalizace(z.r)
		if cur := pacienti[i].Hospitalizace; cur == nil || h.Od > cur.Od {
			pacienti[i].Hospitalizace = h
		}
	}
}

func seradit(ps []Pacient) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if (a.Hospitalizace == nil) != (b.Hospitalizace == nil) {
			return a.Hospitalizace != nil
		}
		return a.Jmeno < b.Jmeno
	})
}

// Hospitalizovani lists patients with an in-progress Encounter.
func (k *Klient) Hospitalizovani(ctx context.Context) ([]Pacient, error) {
	b, err := k.hledej(ctx, "Encounter", url.Values{
		"status": {"in-progress"}, "_include": {"Encounter:subject"}, "_count": {"200"},
	})
	if err != nil {
		return nil, err
	}
	zz, err := zdroje(b)
	if err != nil {
		return nil, err
	}
	out := []Pacient{}
	for _, z := range zz {
		if z.typ == "Patient" {
			out = append(out, Pacient{FhirID: z.id, ShrnutiPacienta: fhir.Shrnuti(z.r)})
		}
	}
	prirad(out, zz)
	n := 0
	for _, p := range out {
		if p.Hospitalizace != nil {
			out[n] = p
			n++
		}
	}
	out = out[:n]
	seradit(out)
	return out, nil
}

// Hledej finds patients by name or identifier, in hospital or not.
func (k *Klient) Hledej(ctx context.Context, dotaz string) ([]Pacient, error) {
	dotaz = strings.TrimSpace(dotaz)
	if dotaz == "" {
		return k.Hospitalizovani(ctx)
	}
	var podleJmena, podleID *fhir.Bundle
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		podleJmena, err = k.hledej(gctx, "Patient", url.Values{"name": {dotaz}, "_count": {"50"}})
		return err
	})
	g.Go(func() (err error) {
		podleID, err = k.hledej(gctx, "Patient", url.Values{"identifier": {dotaz}, "_count": {"50"}})
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	out := []Pacient{}
	videno := map[string]bool{}
	var refs []string
	for _, b := range []*fhir.Bundle{podleID, podleJmena} {
		zz, err := zdroje(b)
		if err != nil {
			return nil, err
		}
		for _, z := range zz {
			if z.typ != "Patient" || videno[z.id] {
				continue
			}
			videno[z.id] = true
			out = append(out, Pacient{FhirID: z.id, ShrnutiPacienta: fhir.Shrnuti(z.r)})
			refs = append(refs, "Patient/"+z.id)
		}
	}
	if len(refs) > 0 {
		b, err := k.hledej(ctx, "Encounter", url.Values{
			"status": {"in-progress"}, "subject": {strings.Join(refs, ",")}, "_count": {"200"},
		})
		if err != nil {
			return nil, err
		}
		zz, err := zdroje(b)
		if err != nil {
			return nil, err
		}
		prirad(out, zz)
	}
	seradit(out)
	return out, nil
}

// NajdiPacienta finds the Patient a card came from: by identifier first
// (our karta-id, or the identifier an import took as the card id), then by
// resource id.
func (k *Klient) NajdiPacienta(ctx context.Context, kartaID string) (string, error) {
	b, err := k.hledej(ctx, "Patient", url.Values{"identifier": {kartaID}})
	if err != nil {
		return "", err
	}
	zz, err := zdroje(b)
	if err != nil {
		return "", err
	}
	for _, z := range zz {
		if z.typ == "Patient" && fhir.Shrnuti(z.r).KartaID == kartaID {
			return z.id, nil
		}
	}
	if !platneID.MatchString(kartaID) {
		return "", ErrNenalezen
	}
	body, err := k.get(ctx, "Patient/"+kartaID, nil)
	if err != nil {
		return "", err
	}
	var r fhir.Resource
	if err := json.Unmarshal(body, &r); err != nil || r.ResourceType != "Patient" {
		return "", ErrNenalezen
	}
	if fhir.Shrnuti(&r).KartaID != kartaID {
		return "", ErrNenalezen
	}
	return r.ID, nil
}

// Dostupny checks the server answers (GET metadata).
func (k *Klient) Dostupny(ctx context.Context) error {
	body, err := k.get(ctx, "metadata", nil)
	if err != nil {
		return err
	}
	if !bytes.Contains(body, []byte(`"CapabilityStatement"`)) {
		return errors.New("iris: metadata is not a CapabilityStatement")
	}
	return nil
}
