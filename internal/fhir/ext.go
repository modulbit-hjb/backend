package fhir

import "github.com/modulbit-hjb/backend/internal/karta"

// Extension names (appended to extBase). Complex extensions use plain names
// for their parts, as FHIR does.
const (
	extZnamoOd       = "znamo-od"
	extSdeleni       = "sdeleni"
	extUvolnenoOd    = "uvolneno-od"
	extVek           = "vek"
	extPohlavi       = "pohlavi"
	extKomunikace    = "komunikace"
	extPrijeti       = "prijeti"
	extOperace       = "predchozi-operace"
	extPrubeh        = "dosavadni-prubeh"
	extVerzeFormatu  = "verze-formatu"
	extVarianta      = "varianta"
	extDen           = "den"
	extTypOrdinace   = "typ-ordinace"
	extStavOrdinace  = "stav-ordinace"
	extKod           = "kod"
	extUcel          = "ucel"
	extZarazeni      = "zarazeni"
	extPosledniDavka = "posledni-davka"
	extDuvod         = "duvod"
	extKontrast      = "kontrast"
	extZadanka       = "zadanka"
	extSdeleno       = "sdeleno-pacientovi"
	extNesdeleno     = "nesdeleno-pacientovi"
	extHistorie      = "historie"
	extVyhodnoceno   = "vyhodnoceno-lekarem"
	extPoznamka      = "poznamka"
	extJednotka      = "jednotka"
	extOvereno       = "overeno-sestrou"
	extStavPomucky   = "stav-pomucky"
	extCasVysetreni  = "cas-vysetreni"
	extCasNepotvrzen = "cas-vysetreni-nepotvrzen"
	extHistorieStav  = "stav"
	extHistorieCas   = "cas"
	extHistorieZapis = "zapis"
	extHistorieDuvod = "duvod"
	extDenDatum      = "datum"
	extDenPopis      = "popis"
	// extDoplneno marks a history entry a nurse added (its doplneny id, S02…).
	extDoplneno = "doplneno-sestrou"
)

// exts collects extensions, skipping empty values, so export code can list
// every candidate without an if per field.
type exts []Extension

func (e *exts) str(name, v string) {
	if v != "" {
		*e = append(*e, Extension{URL: extBase + name, ValueString: strp(v)})
	}
}

func (e *exts) code(name, v string) {
	if v != "" {
		*e = append(*e, Extension{URL: extBase + name, ValueCode: strp(v)})
	}
}

func (e *exts) cas(name string, c *karta.Cas) {
	if c != nil && !c.IsZero() {
		*e = append(*e, Extension{URL: extBase + name, ValueDateTime: strp(c.String())})
	}
}

func (e *exts) strs(name string, vs []string) {
	for _, v := range vs {
		e.str(name, v)
	}
}

// part builds one part of a complex extension (relative url).
func part(name string, x Extension) Extension {
	x.URL = name
	return x
}

func najdi(xs []Extension, url string) *Extension {
	for i := range xs {
		if xs[i].URL == url {
			return &xs[i]
		}
	}
	return nil
}

func najdiVse(xs []Extension, url string) []Extension {
	var out []Extension
	for _, x := range xs {
		if x.URL == url {
			out = append(out, x)
		}
	}
	return out
}

// hodnota returns the extension's value as text, whatever its type.
func (x *Extension) hodnota() string {
	switch {
	case x == nil:
		return ""
	case x.ValueString != nil:
		return *x.ValueString
	case x.ValueCode != nil:
		return *x.ValueCode
	case x.ValueDateTime != nil:
		return *x.ValueDateTime
	case x.ValueDate != nil:
		return *x.ValueDate
	}
	return ""
}

// e reads one of this project's extensions from a resource.
func (r *Resource) e(name string) string { return najdi(r.Extension, extBase+name).hodnota() }

func (r *Resource) eVse(name string) []string {
	var out []string
	for _, x := range najdiVse(r.Extension, extBase+name) {
		if v := x.hodnota(); v != "" {
			out = append(out, v)
		}
	}
	return out
}
