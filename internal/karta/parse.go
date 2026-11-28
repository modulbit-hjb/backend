package karta

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Known enum values. Unknown typ/stav only produce warnings, because a new card
// version handed over during the competition may add some; an unknown sdeleni
// is an error, since the disclosure filter could not decide what to do with it.
var (
	znameSdeleni  = set(LzeSdelit, PoUvolneniLekarem, AzPoOsobnimSdeleni)
	typyOrdinaci  = set("lek", "dieta", "mobilita", "lacneni", "infuze", "sledovani", "jine")
	typyUdalosti  = set("odber", "vysetreni", "presun", "sdeleni", "prijem", "operace", "vizita", "kontrola", "konzilium", "souhlas", "mobilizace", "cennosti", "edukace", "propusteni", "strava", "priprava", "jine")
	stavyUdalosti = set("zvazovano", "indikovano", "objednano", "pripravuje_se", "transport", "probiha", "dokonceno", "zruseno", "odlozeno", "vysledek_dostupny", "snimky_dostupne", "povoleno")
	typyVysledku  = set("laborator", "ekg", "rtg", "ct", "uzv", "operacni_protokol", "protokol")
)

func set(v ...string) map[string]bool {
	m := make(map[string]bool, len(v))
	for _, s := range v {
		m[s] = true
	}
	return m
}

// ChybaValidace lists every problem found in a card, with JSON paths.
type ChybaValidace struct{ Chyby []string }

func (e *ChybaValidace) Error() string {
	return "invalid card: " + strings.Join(e.Chyby, "; ")
}

// Parse decodes and validates a card. Warnings do not block the upload.
func Parse(data []byte) (k *Karta, varovani []string, err error) {
	k = &Karta{}
	if err := json.Unmarshal(data, k); err != nil {
		return nil, nil, &ChybaValidace{Chyby: []string{err.Error()}}
	}
	v := validator{}
	v.karta(k)
	if len(v.chyby) > 0 {
		return nil, v.varovani, &ChybaValidace{Chyby: v.chyby}
	}
	return k, v.varovani, nil
}

type validator struct{ chyby, varovani []string }

func (v *validator) chyba(path, format string, a ...any) {
	v.chyby = append(v.chyby, path+": "+fmt.Sprintf(format, a...))
}

func (v *validator) varuj(path, format string, a ...any) {
	v.varovani = append(v.varovani, path+": "+fmt.Sprintf(format, a...))
}

func (v *validator) povinne(path, val string) {
	if strings.TrimSpace(val) == "" {
		v.chyba(path, "required")
	}
}

func (v *validator) cas(path string, c Cas, povinny bool) {
	switch {
	case c.err != nil:
		v.chyba(path, "%v", c.err)
	case povinny && c.IsZero():
		v.chyba(path, "required")
	}
}

func (v *validator) casOpt(path string, c *Cas) {
	if c != nil {
		v.cas(path, *c, false)
	}
}

func (v *validator) sdeleni(path, val string, povinne bool) {
	switch {
	case val == "" && povinne:
		v.chyba(path, "required")
	case val != "" && !znameSdeleni[val]:
		v.chyba(path, "unknown value %q", val)
	}
}

func (v *validator) enum(path, val string, known map[string]bool) {
	if val == "" {
		v.chyba(path, "required")
	} else if !known[val] {
		v.varuj(path, "unknown value %q", val)
	}
}

func (v *validator) karta(k *Karta) {
	v.povinne("pacient.id", k.Pacient.ID)
	v.povinne("pacient.jmeno", k.Pacient.Jmeno)
	v.cas("pacient.znamo_od", k.Pacient.ZnamoOd, true)
	if d := k.Hospitalizace.PracovniDiagnoza; d != nil {
		v.sdeleni("hospitalizace.pracovni_diagnoza.sdeleni", d.Sdeleni, true)
		v.cas("hospitalizace.pracovni_diagnoza.znamo_od", d.ZnamoOd, true)
	}

	// Plan sentences cite these ids as sources, so they must be unique across the card.
	ids := map[string]string{}
	id := func(path, val string) {
		if val == "" {
			v.chyba(path, "required")
			return
		}
		if strings.HasPrefix(val, "S") {
			v.chyba(path, "id %q collides with nurse-entered records (S01…)", val)
		}
		if prev, ok := ids[val]; ok {
			v.chyba(path, "duplicate id %q (also %s)", val, prev)
		}
		ids[val] = path
	}

	for i, o := range k.Ordinace {
		p := fmt.Sprintf("ordinace[%d]", i)
		id(p+".id", o.ID)
		v.enum(p+".typ", o.Typ, typyOrdinaci)
		v.cas(p+".platnost_od", o.PlatnostOd, true)
		v.casOpt(p+".platnost_do", o.PlatnostDo)
		v.cas(p+".znamo_od", o.ZnamoOd, true)
		v.sdeleni(p+".sdeleni", o.Sdeleni, false)
		v.casOpt(p+".uvolneno_od", o.UvolnenoOd)
	}
	for i, u := range k.Udalosti {
		p := fmt.Sprintf("udalosti[%d]", i)
		id(p+".id", u.ID)
		v.enum(p+".typ", u.Typ, typyUdalosti)
		v.sdeleni(p+".sdeleni", u.Sdeleni, true)
		v.casOpt(p+".uvolneno_od", u.UvolnenoOd)
		if len(u.Historie) == 0 {
			v.varuj(p+".historie", "empty, event will never be visible")
		}
		for j, h := range u.Historie {
			hp := fmt.Sprintf("%s.historie[%d]", p, j)
			v.enum(hp+".stav", h.Stav, stavyUdalosti)
			v.cas(hp+".cas", h.Cas, true)
			v.casOpt(hp+".cas_vysetreni", h.CasVysetreni.Cas)
		}
	}
	for i, r := range k.Vysledky {
		p := fmt.Sprintf("vysledky[%d]", i)
		id(p+".id", r.ID)
		v.enum(p+".typ", r.Typ, typyVysledku)
		v.cas(p+".znamo_od", r.ZnamoOd, true)
		v.casOpt(p+".odber", r.Odber)
		v.casOpt(p+".vyhodnoceno_lekarem", r.VyhodnocenoLekarem)
		v.sdeleni(p+".sdeleni", r.Sdeleni, true)
		v.casOpt(p+".uvolneno_od", r.UvolnenoOd)
		if r.Sdeleni == PoUvolneniLekarem && r.UvolnenoOd == nil {
			v.varuj(p+".uvolneno_od", "null, result stays hidden until a new card version releases it")
		}
	}
	for i, m := range k.Pomucky {
		p := fmt.Sprintf("pomucky[%d]", i)
		id(p+".id", m.ID)
		v.cas(p+".znamo_od", m.ZnamoOd, true)
		v.casOpt(p+".zavedeno", m.Zavedeno)
		v.casOpt(p+".odstraneno", m.Odstraneno)
		v.casOpt(p+".overeno_sestrou", m.OverenoSestrou)
	}
}
