package plan

import (
	"strings"

	"github.com/modulbit-hjb/backend/internal/stav"
)

// Event types → area. The organisers' nine areas have no place for transfers,
// discharge, ward rounds or checks; they go to the closest area.
var oblastUdalosti = map[string]Oblast{
	"operace":    Operace,
	"presun":     Operace,
	"propusteni": Operace,
	"priprava":   Priprava,
	"cennosti":   Priprava,
	"souhlas":    Priprava,
	"konzilium":  Konzilia,
	"edukace":    Konzilia,
	"vizita":     Konzilia,
	"prijem":     Konzilia,
	"odber":      Odbery,
	"kontrola":   Odbery,
	"vysetreni":  CtUzv,
	"mobilizace": Mobilita,
	"strava":     Dieta,
	// "sdeleni" is rendered in vysledky(); unknown types fall back to Operace.
}

var mobilitaKody = map[string]struct {
	stav StavVety
	text string
}{
	"volny":                   {Ano, "Můžete se volně pohybovat."},
	"chuze_s_dohledem":        {Ano, "Můžete chodit, ale jen s dohledem."},
	"informovat_pred_pohybem": {ZeptatSe, "Před každým vstáním z lůžka zavolejte sestru."},
	"jen_lezeni":              {Ne, "Zůstaňte ležet na lůžku. Sami nevstávejte."},
}

// ordinace renders diet, mobility, monitoring and other ordinances.
// Fasting is in jidloPiti, medicines and infusions in leky.
func (b *builder) ordinace() {
	for _, o := range b.s.Ordinace {
		if o.Faze == stav.Skoncila {
			continue
		}
		pre := b.predpona(o)
		switch o.Typ {
		case "dieta":
			if o.Kod == nil {
				b.add(Dieta, o.ID, Nevime, []string{o.ID}, p(pre+"Dietu Vám lékař zatím neurčil."), p(o.Detail))
				continue
			}
			info, ok := Diety[*o.Kod]
			if !ok {
				b.add(Dieta, o.ID, ZeptatSe, []string{o.ID}, p(pre+"Zeptejte se sestry, jakou máte dietu."), p(o.Detail))
				continue
			}
			b.add(Dieta, o.ID, Ano, []string{o.ID},
				p(pre+"Máte dietu č. "+info.Kod+": "+info.Nazev+"."), p(o.Detail), d(info.TextPacient))

		case "mobilita":
			m, ok := "", false
			var st StavVety
			if o.Kod != nil {
				if k, found := mobilitaKody[*o.Kod]; found {
					m, st, ok = k.text, k.stav, true
				}
			}
			if !ok {
				m, st = "Zeptejte se sestry, jestli a jak můžete vstávat.", ZeptatSe
			}
			b.add(Mobilita, o.ID, st, []string{o.ID}, p(pre+m), p(o.Detail))

		case "sledovani":
			b.add(Odbery, o.ID, Ano, []string{o.ID}, p(pre+o.Nazev), p(o.Detail), d(duvod(o.Duvod)))

		case "jine":
			// Free-form ordinances: place by name, skip when nothing fits.
			n := strings.ToLower(o.Nazev)
			var obl Oblast
			switch {
			case strings.Contains(n, "odběr"):
				obl = Odbery
			case strings.Contains(n, "mobiliz"), strings.Contains(n, "chůze"), strings.Contains(n, "rehabilit"):
				obl = Mobilita
			case strings.Contains(n, "překlad"):
				obl = Operace
			default:
				continue
			}
			b.add(obl, o.ID, Ano, []string{o.ID}, p(pre+o.Nazev), p(o.Detail), d(duvod(o.Duvod)))
		}
	}
}

var hotovo = map[string]bool{"dokonceno": true, "zruseno": true, "snimky_dostupne": true, "vysledek_dostupny": true}

func (b *builder) udalosti() {
	for _, u := range b.s.Udalosti {
		if u.Typ == "sdeleni" {
			continue
		}
		posledni := u.Historie[len(u.Historie)-1]
		if hotovo[u.Stav] && (u.Typ == "prijem" || !stejnyDen(posledni.Cas.In(prague), b.ref)) {
			continue // a finished event from an earlier day is not part of today's plan
		}
		obl, ok := oblastUdalosti[u.Typ]
		if !ok {
			obl = Operace
		}
		st, parts := b.udalostVeta(u, posledni.Duvod)
		b.add(obl, u.ID, st, u.Zdroje, parts...)
		if obl == CtUzv && strings.Contains(u.Nazev, "CT") {
			b.ct(u)
		}
	}
}

func (b *builder) udalostVeta(u stav.Udalost, duv string) (StavVety, []cast) {
	n := u.Nazev
	operace := u.Typ == "operace"
	cas := func() cast {
		switch {
		case u.PotvrzenyCas == nil:
			return p("Přesný čas zatím nevíme.")
		case operace:
			return p("Odvoz na sál: " + b.v(*u.PotvrzenyCas) + ".")
		default:
			return p("Čas: " + b.v(*u.PotvrzenyCas) + ".")
		}
	}
	switch u.Stav {
	case "zvazovano":
		if operace {
			return Nevime, []cast{p(n + ": ještě nevíme, jestli bude.")}
		}
		return Nevime, []cast{p(n + ": zatím se rozhoduje.")}
	case "indikovano":
		return Ano, []cast{p(n + ": naplánováno."), cas()}
	case "objednano":
		return Ano, []cast{p(n + ": objednáno."), cas()}
	case "pripravuje_se":
		return Ano, []cast{p(n + ": připravuje se."), cas()}
	case "transport":
		return Ano, []cast{p(n + ": právě Vás tam vezou.")}
	case "probiha":
		return Ano, []cast{p(n + ": právě probíhá.")}
	case "dokonceno":
		return Ano, []cast{p(n + ": hotovo.")}
	case "snimky_dostupne":
		return Ano, []cast{p(n + ": hotovo."), d("Snímky jsou pořízené.")}
	case "vysledek_dostupny":
		return Ano, []cast{p(n + ": hotovo. Výsledek Vám vysvětlí lékař.")}
	case "zruseno":
		if operace {
			return Ne, []cast{p(n + ": nebude."), d(duvod(duv))}
		}
		return Ne, []cast{p(n + ": zrušeno."), d(duvod(duv))}
	case "odlozeno":
		return Nevime, []cast{p(n + ": odloženo. Nový čas zatím nevíme."), d(duvod(duv))}
	case "povoleno":
		return Ano, []cast{p(n + ": povoleno.")}
	default:
		return ZeptatSe, []cast{p(n + ": zeptejte se sestry, jak to vypadá.")}
	}
}

// ct adds the clinic's phase texts for CT. Contrast is described as possible,
// never certain, and only before the scan is done.
func (b *builder) ct(u stav.Udalost) {
	var text string
	switch u.Stav {
	case "indikovano", "objednano":
		text = ctIndikace
	case "pripravuje_se":
		text = ctPriprava
	case "transport":
		text = ctTransport
	case "probiha":
		text = ctPrubeh
	case "dokonceno", "snimky_dostupne", "vysledek_dostupny":
		text = ctPo
	}
	if text != "" {
		b.add(CtUzv, u.ID+":info", Ano, u.Zdroje, p(text))
	}
	switch u.Stav {
	case "indikovano", "objednano", "pripravuje_se", "transport":
		if u.Kontrast == "ano" {
			b.add(CtUzv, u.ID+":kontrast", Ano, u.Zdroje, p(ctKontrast))
		}
	}
}

// vysledky shows released results (doctor's conclusion only) and what a
// doctor told the patient in person.
func (b *builder) vysledky() {
	for _, r := range b.s.Vysledky {
		if r.ZaverLekare != "" {
			b.add(Vysledky, r.ID, Ano, []string{r.ID}, p(r.Nazev+": "+r.ZaverLekare))
		} else {
			// Released reports are written for doctors; the patient hears them from one.
			b.add(Vysledky, r.ID, Ano, []string{r.ID}, p(r.Nazev+": výsledek je hotový. Vysvětlí Vám ho lékař."))
		}
	}
	for _, u := range b.s.Udalosti {
		if u.Typ != "sdeleni" || len(u.SdelenoPacientovi) == 0 {
			continue
		}
		when := u.Historie[len(u.Historie)-1].Cas
		b.add(Vysledky, u.ID, Ano, u.Zdroje,
			p("Lékař Vám "+b.v(when)+" vysvětlil: "+strings.Join(u.SdelenoPacientovi, "; ")+"."))
	}
}

func (b *builder) leky() {
	var plati, nove, pozastavene, budouci []stav.Ordinace
	for _, o := range b.s.Ordinace {
		if (o.Typ != "lek" && o.Typ != "infuze") || o.Faze == stav.Skoncila {
			continue
		}
		switch {
		case o.Faze == stav.Nadchazejici:
			budouci = append(budouci, o)
		case o.Typ == "lek" && o.Stav == "pozastaveno":
			pozastavene = append(pozastavene, o)
		case o.Zarazeni == "novy":
			nove = append(nove, o)
		default:
			plati = append(plati, o)
		}
	}
	for _, group := range [][]stav.Ordinace{nove, plati, pozastavene, budouci} {
		for _, o := range group {
			obl := Leky
			if strings.Contains(strings.ToLower(o.Nazev), "premedikace") {
				obl = Priprava
			}
			st, parts := b.lekVeta(o)
			b.add(obl, o.ID, st, []string{o.ID}, parts...)
		}
	}
	if len(b.oblasti[Leky]) == 0 {
		b.add(Leky, "zadne", ZeptatSe, []string{b.s.Pacient.ID}, p("Na své léky se zeptejte sestry."))
	}
}

func (b *builder) lekVeta(o stav.Ordinace) (StavVety, []cast) {
	pre := ""
	if o.Faze == stav.Nadchazejici {
		pre = velke(b.od(o.PlatnostOd)) + " "
	}
	if o.Typ == "infuze" {
		lead := "Infuze: "
		if pre != "" {
			lead = pre + "infuze: "
		}
		return Ano, []cast{p(lead + o.Nazev), p(o.Detail)}
	}

	nazev := o.Nazev
	if o.Cesta != "" {
		nazev += " (" + o.Cesta + ")"
	}
	var ucel, posledni cast
	if o.Ucel != "" {
		ucel = d("Je na: " + o.Ucel)
	}
	if o.PosledniDavka != "" {
		posledni = d("Naposledy: " + b.casVTextu(o.PosledniDavka))
	}

	switch o.Stav {
	case "plati":
		lead := "Lék"
		if o.Zarazeni == "novy" {
			lead = "Nový lék"
		}
		if pre != "" {
			lead = pre + male(lead)
		}
		core := lead + " " + nazev
		if o.Davkovani != "" {
			core += ": " + o.Davkovani
		}
		return Ano, []cast{p(core), p(o.DuvodStavu), ucel}
	case "pozastaveno":
		core := "Lék " + nazev + " je teď pozastavený."
		if pre != "" {
			core = pre + "bude lék " + nazev + " pozastavený."
		}
		return Ne, []cast{p(core), p(o.DuvodStavu), posledni, ucel}
	default:
		return ZeptatSe, []cast{p(pre + "Lék " + nazev + ": zeptejte se sestry, jestli ho máte brát."), p(o.DuvodStavu)}
	}
}
