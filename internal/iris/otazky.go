package iris

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// Odpovedi of Planno.Otazky (iris/Planno.Otazky.cls).
const (
	OdpovedOblast = "oblast" // the question is about Oblast (typical questions of the area)
	OdpovedVeta   = "veta"   // ID is the closest approved sentence
	OdpovedSpatne = "spatne" // the question is about feeling unwell
	OdpovedNevim  = "nevim"  // nothing in the plan is close enough
)

// VetaKOtazce is one sentence the tablet shows; Text is what gets embedded.
type VetaKOtazce struct {
	ID     string `json:"id"`
	Oblast string `json:"oblast"`
	Text   string `json:"text"`
}

type Kandidat struct {
	ID     string  `json:"id"`
	Oblast string  `json:"oblast"`
	Skore  float64 `json:"skore"`
}

type OdpovedNaOtazku struct {
	Odpoved   string     `json:"odpoved"`
	Oblast    string     `json:"oblast"`
	ID        string     `json:"id"`
	Skore     float64    `json:"skore"`
	Kandidati []Kandidat `json:"kandidati"`
	// Poradi: ids of the area's sentences, closest to the question first.
	Poradi []string `json:"poradi"`
}

// plannoURL is the /planno web application on the same IRIS as the FHIR
// endpoint.
func (k *Klient) plannoURL(cesta string) string {
	u := *k.base
	u.Path, u.RawQuery = "/planno/"+cesta, ""
	return u.String()
}

// Otazka asks IRIS Vector Search which of vety answers dotaz. IRIS keeps the
// patient's sentences (with embeddings) equal to vety, so vety must be the
// whole plan the tablet shows now.
func (k *Klient) Otazka(ctx context.Context, pacient, dotaz string, vety []VetaKOtazce) (*OdpovedNaOtazku, error) {
	body, err := json.Marshal(map[string]any{"pacient": pacient, "dotaz": dotaz, "vety": vety})
	if err != nil {
		return nil, err
	}
	var out OdpovedNaOtazku
	if err := k.planno(ctx, http.MethodPost, "otazka", body, &out); err != nil {
		return nil, err
	}
	switch out.Odpoved {
	case OdpovedOblast, OdpovedVeta, OdpovedSpatne, OdpovedNevim:
	default:
		return nil, fmt.Errorf("iris: planno: unexpected answer %q", out.Odpoved)
	}
	return &out, nil
}

// PlannoStav loads the embedding model in IRIS and says what is indexed.
func (k *Klient) PlannoStav(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	return out, k.planno(ctx, http.MethodGet, "stav", nil, &out)
}

func (k *Klient) planno(ctx context.Context, metoda, cesta string, body []byte, out any) error {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, metoda, k.plannoURL(cesta), r)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if k.user != "" {
		req.SetBasicAuth(k.user, k.heslo)
	}
	resp, err := k.http.Do(req)
	if err != nil {
		return fmt.Errorf("iris: planno: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("iris: planno: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return &Chyba{Status: resp.StatusCode, Zprava: "planno: " + diagnostika(data)}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("iris: planno: %w", err)
	}
	return nil
}
