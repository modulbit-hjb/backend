// Package karta loads patient cards in the organisers' JSON format
// (sample-patients/*.json) and merges nurse-entered records into them.
package karta

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
)

// Sdeleni values: what the app may show the patient on its own.
const (
	LzeSdelit          = "lze_sdelit"
	PoUvolneniLekarem  = "po_uvolneni_lekarem"
	AzPoOsobnimSdeleni = "az_po_osobnim_sdeleni"
)

type Karta struct {
	VerzeFormatu string `json:"verze_formatu"`
	Varianta     string `json:"varianta,omitempty"`
	FiktivniData *bool  `json:"fiktivni_data,omitempty"`
	// Day labels, e.g. "2026-11-23": "Den 1 — pondělí 23. 11. (přijetí, den před operací)".
	Dny           map[string]string `json:"dny,omitempty"`
	Pacient       Pacient           `json:"pacient"`
	Hospitalizace Hospitalizace     `json:"hospitalizace"`
	Ordinace      []Ordinace        `json:"ordinace"`
	Udalosti      []Udalost         `json:"udalosti"`
	Vysledky      []Vysledek        `json:"vysledky"`
	Pomucky       []Pomucka         `json:"pomucky"`
}

type Pacient struct {
	ID                  string   `json:"id"`
	Jmeno               string   `json:"jmeno"`
	Vek                 int      `json:"vek"`
	Rocnik              *int     `json:"rocnik,omitempty"`
	Pohlavi             string   `json:"pohlavi"`
	Jazyk               string   `json:"jazyk"`
	Komunikace          string   `json:"komunikace,omitempty"`
	ChronickaOnemocneni []string `json:"chronicka_onemocneni,omitempty"`
	PravidelneLeky      string   `json:"pravidelne_leky,omitempty"`
	Alergie             string   `json:"alergie"`
	ZnamoOd             Cas      `json:"znamo_od"`
}

type Hospitalizace struct {
	Pracoviste string `json:"pracoviste"`
	Oddeleni   string `json:"oddeleni"`
	// Free text in some cards ("plánovaný příjem k operaci 20. 11. 2026"), not a timestamp.
	Prijeti       string `json:"prijeti"`
	VstupniObtize string `json:"vstupni_obtize,omitempty"`
	// Surgery done before this card version and the course since, both free text.
	Operace          string    `json:"operace,omitempty"`
	DosavadniPrubeh  string    `json:"dosavadni_prubeh,omitempty"`
	PracovniDiagnoza *Diagnoza `json:"pracovni_diagnoza,omitempty"`
}

type Diagnoza struct {
	Text    string `json:"text"`
	Sdeleni string `json:"sdeleni"`
	ZnamoOd Cas    `json:"znamo_od"`
}

type Ordinace struct {
	ID         string  `json:"id"`
	Typ        string  `json:"typ"`
	Kod        *string `json:"kod,omitempty"`
	Nazev      string  `json:"nazev,omitempty"`
	Detail     string  `json:"detail,omitempty"`
	Duvod      string  `json:"duvod,omitempty"`
	Zarazeni   string  `json:"zarazeni,omitempty"`
	Cesta      string  `json:"cesta,omitempty"`
	Davkovani  string  `json:"davkovani,omitempty"`
	Ucel       string  `json:"ucel,omitempty"`
	Stav       string  `json:"stav,omitempty"`
	DuvodStavu string  `json:"duvod_stavu,omitempty"`
	// Free text, e.g. "2026-11-22T07:00:00+01:00 doma (…)".
	PosledniDavka string `json:"posledni_davka,omitempty"`
	PlatnostOd    Cas    `json:"platnost_od"`
	PlatnostDo    *Cas   `json:"platnost_do"`
	Ordinoval     string `json:"ordinoval,omitempty"`
	ZnamoOd       Cas    `json:"znamo_od"`
	// Cards carry no sdeleni on ordinances; only nurse-entered ones (S01…) do.
	Sdeleni    string `json:"sdeleni,omitempty"`
	UvolnenoOd *Cas   `json:"uvolneno_od,omitempty"`
}

type Udalost struct {
	ID                  string           `json:"id"`
	Typ                 string           `json:"typ"`
	Nazev               string           `json:"nazev"`
	Kontrast            string           `json:"kontrast,omitempty"`
	Zadanka             string           `json:"zadanka,omitempty"`
	Poznamka            string           `json:"poznamka,omitempty"`
	Historie            []HistorieZaznam `json:"historie"`
	SdelenoPacientovi   []string         `json:"sdeleno_pacientovi,omitempty"`
	NesdelenoPacientovi []string         `json:"nesdeleno_pacientovi,omitempty"`
	Sdeleni             string           `json:"sdeleni"`
	UvolnenoOd          *Cas             `json:"uvolneno_od,omitempty"`
}

type HistorieZaznam struct {
	Stav         string       `json:"stav"`
	Cas          Cas          `json:"cas"`
	CasVysetreni VolitelnyCas `json:"cas_vysetreni,omitzero"`
	Zapis        string       `json:"zapis,omitempty"`
	Duvod        string       `json:"duvod,omitempty"`

	// Set only for entries added by a nurse (doplneny_zaznam druh=historie/udalost).
	Zdroj      string `json:"-"`
	ZnamoOd    *Cas   `json:"-"`
	Sdeleni    string `json:"-"`
	UvolnenoOd *Cas   `json:"-"`
}

type Vysledek struct {
	ID                 string          `json:"id"`
	Typ                string          `json:"typ"`
	Nazev              string          `json:"nazev"`
	Odber              *Cas            `json:"odber,omitempty"`
	ZnamoOd            Cas             `json:"znamo_od"`
	VyhodnocenoLekarem *Cas            `json:"vyhodnoceno_lekarem,omitempty"`
	Sdeleni            string          `json:"sdeleni"`
	UvolnenoOd         *Cas            `json:"uvolneno_od"`
	ZaverLekare        string          `json:"zaver_lekare,omitempty"`
	Text               string          `json:"text,omitempty"`
	Poznamka           string          `json:"poznamka,omitempty"`
	Hodnoty            json.RawMessage `json:"hodnoty,omitempty"`
}

type Pomucka struct {
	ID             string `json:"id"`
	Nazev          string `json:"nazev"`
	Umisteni       string `json:"umisteni,omitempty"`
	Zavedeno       *Cas   `json:"zavedeno,omitempty"`
	Stav           string `json:"stav"`
	Odstraneno     *Cas   `json:"odstraneno,omitempty"`
	OverenoSestrou *Cas   `json:"overeno_sestrou,omitempty"`
	ZnamoOd        Cas    `json:"znamo_od"`
}

// Cas is an RFC 3339 timestamp. Parse errors are kept and reported by Validate
// with the field path, instead of failing the whole decode on the first one.
type Cas struct {
	raw string
	t   time.Time
	err error
}

func NewCas(t time.Time) Cas { return Cas{raw: t.Format(time.RFC3339), t: t} }

// CasZ keeps raw exactly as given; a parse error is reported by Parse like any other.
func CasZ(raw string) Cas {
	c := Cas{raw: raw}
	if raw != "" {
		var err error
		if c.t, err = time.Parse(time.RFC3339, raw); err != nil {
			c.err = fmt.Errorf("%q is not an RFC 3339 timestamp", raw)
		}
	}
	return c
}

func (c Cas) T() time.Time   { return c.t }
func (c Cas) IsZero() bool   { return c.raw == "" }
func (c Cas) String() string { return c.raw }

func (c *Cas) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(b, &c.raw); err != nil {
		c.err = fmt.Errorf("expected timestamp string, got %s", b)
		return nil
	}
	c.t, c.err = time.Parse(time.RFC3339, c.raw)
	if c.err != nil {
		c.err = fmt.Errorf("%q is not an RFC 3339 timestamp", c.raw)
	}
	return nil
}

func (c Cas) MarshalJSON() ([]byte, error) {
	if c.raw == "" {
		return []byte("null"), nil
	}
	return json.Marshal(c.raw)
}

// VolitelnyCas distinguishes a missing cas_vysetreni (no change to the confirmed
// time) from an explicit null (time not confirmed / no longer confirmed).
type VolitelnyCas struct {
	Uveden bool
	Cas    *Cas
}

// IsZero makes omitzero leave out a cas_vysetreni the card did not have.
func (v VolitelnyCas) IsZero() bool { return !v.Uveden }

func (v *VolitelnyCas) UnmarshalJSON(b []byte) error {
	v.Uveden = true
	if bytes.Equal(b, []byte("null")) {
		v.Cas = nil
		return nil
	}
	v.Cas = &Cas{}
	return v.Cas.UnmarshalJSON(b)
}

func (v VolitelnyCas) MarshalJSON() ([]byte, error) {
	if v.Cas == nil {
		return []byte("null"), nil
	}
	return v.Cas.MarshalJSON()
}

var pokojRe = regexp.MustCompile(`pokoj\s+(\S+)`)

// Pokoj is the room in hospitalizace.oddeleni ("Chirurgie, pokoj 12" → "12"), or "".
func Pokoj(oddeleni string) string {
	if m := pokojRe.FindStringSubmatch(oddeleni); m != nil {
		return m[1]
	}
	return ""
}
