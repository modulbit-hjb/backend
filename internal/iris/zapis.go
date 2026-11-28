package iris

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"time"

	"github.com/modulbit-hjb/backend/internal/fhir"
)

// Souhrn says what a write-back did.
type Souhrn struct {
	// Odeslano is false when the server already had everything (nothing sent).
	Odeslano  bool      `json:"odeslano"`
	Zapsano   []string  `json:"zapsano"` // PUT, new or changed ("Type/id")
	Smazano   []string  `json:"smazano"` // DELETE, ours and no longer in the card
	BezeZmeny int       `json:"beze_zmeny"`
	Cas       time.Time `json:"cas"`
}

// SestavZapis builds the transaction that makes the server hold nove (a
// collection of resources with ids): PUT for what is new or changed, DELETE
// for our resources (fhir.TagPlanno) the server has but nove no longer does,
// and a Provenance by kdo. Resources without our tag are never deleted, and
// earlier Provenances stay as history. tx is nil when there is nothing to do.
func SestavZapis(nove *fhir.Bundle, stavajici []Ulozeny, base, pacient, kdo string, kdy time.Time) (*fhir.Bundle, Souhrn, error) {
	s := Souhrn{Zapsano: []string{}, Smazano: []string{}, Cas: kdy}
	tx, err := fhir.Transakce(nove, base)
	if err != nil {
		return nil, s, err
	}
	na := map[string]json.RawMessage{}
	for _, u := range stavajici {
		na[u.URL()] = u.Raw
	}

	chci := map[string]bool{}
	var entries []fhir.Entry
	for _, e := range tx.Entry {
		url := e.Request.URL
		chci[url] = true
		if stary, ok := na[url]; ok && stejne(stary, e.Resource) {
			s.BezeZmeny++
			continue
		}
		entries = append(entries, e)
		s.Zapsano = append(s.Zapsano, url)
	}
	for _, u := range stavajici {
		if chci[u.URL()] || u.Typ == "Provenance" || !fhir.JePlanno(u.Raw) {
			continue
		}
		entries = append(entries, fhir.Entry{Request: &fhir.EntryRequest{Method: "DELETE", URL: u.URL()}})
		s.Smazano = append(s.Smazano, u.URL())
	}
	if len(entries) == 0 {
		return nil, s, nil
	}

	cile := s.Zapsano
	if len(cile) == 0 {
		cile = []string{"Patient/" + pacient}
	}
	prov, err := fhir.Provenance(cile, kdo, kdy)
	if err != nil {
		return nil, s, err
	}
	entries = append(entries, fhir.Entry{Resource: prov, Request: &fhir.EntryRequest{Method: "POST", URL: "Provenance"}})
	tx.Entry = entries
	s.Odeslano = true
	return tx, s, nil
}

// stejne compares a resource as the server keeps it with one we would send,
// ignoring what the server sets itself (meta.versionId, meta.lastUpdated).
func stejne(a, b json.RawMessage) bool {
	var x, y map[string]any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	for _, m := range []map[string]any{x, y} {
		if meta, ok := m["meta"].(map[string]any); ok {
			delete(meta, "versionId")
			delete(meta, "lastUpdated")
			if len(meta) == 0 {
				delete(m, "meta")
			}
		}
	}
	return reflect.DeepEqual(x, y)
}

// Odesli posts a transaction and checks every entry succeeded.
func (k *Klient) Odesli(ctx context.Context, tx *fhir.Bundle) (*fhir.Bundle, error) {
	body, err := json.Marshal(tx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.Base()+"/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/fhir+json")
	req.Header.Set("Accept", "application/fhir+json")
	if k.user != "" {
		req.SetBasicAuth(k.user, k.heslo)
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("iris: %w", err)
	}
	defer resp.Body.Close()
	odp, err := io.ReadAll(io.LimitReader(resp.Body, maxOdpoved))
	if err != nil {
		return nil, fmt.Errorf("iris: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, &Chyba{Status: resp.StatusCode, Zprava: diagnostika(odp)}
	}
	var out fhir.Bundle
	if err := json.Unmarshal(odp, &out); err != nil {
		return nil, fmt.Errorf("iris: transaction response: %w", err)
	}
	for i, e := range out.Entry {
		if e.Response == nil || len(e.Response.Status) == 0 || e.Response.Status[0] != '2' {
			return &out, fmt.Errorf("iris: transaction entry %d: %+v", i, e.Response)
		}
	}
	return &out, nil
}

// Oznacene lists the resources of a type that carry fhir.TagPlanno.
func (k *Klient) Oznacene(ctx context.Context, typ string) ([]Ulozeny, error) {
	b, err := k.hledej(ctx, typ, url.Values{"_tag": {fhir.TagPlanno.System + "|" + fhir.TagPlanno.Code}, "_count": {"1000"}})
	if err != nil {
		return nil, err
	}
	zz, err := zdroje(b)
	if err != nil {
		return nil, err
	}
	out := make([]Ulozeny, len(zz))
	for i, z := range zz {
		out[i] = Ulozeny{Typ: z.typ, ID: z.id, Raw: z.raw}
	}
	return out, nil
}
