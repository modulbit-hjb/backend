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
	// "sdeleni" is rendered in vysledky(), "jine" by name (oblastJine);
	// unknown types fall back to Operace.
}

// oblastJine places an event of type "jine" (e.g. a FHIR Task from NIS without
// our type code) by its name. When nothing fits it goes to Operace, like any
// unknown type.
func oblastJine(nazev string) Oblast {
	n := strings.ToLower(nazev)
	obsahuje := func(slova ...string) bool {
		for _, s := range slova {
			if strings.Contains(n, s) {
				return true
			}
		}
		return false
	}
	switch {
	case obsahuje("konzil"):
		return Konzilia
	case strings.Contains(nazev, "CT"), obsahuje("uzv", "sono", "ultrazv", "rtg", "rentgen", "magnetick", "endoskop", "gastroskop", "kolonoskop", "vyšetř"):
		return CtUzv
	case obsahuje("odběr", "krev"):
		return Odbery
	}
	return Operace
}

var mobilitaKody = map[string]struct {
	stav     StavVety
	text     string
	varianty []string
}{
	"volny":                   {Ano, "Můžete se volně pohybovat.", []string{"Můžete chodit."}},
	"chuze_s_dohledem":        {Ano, "Můžete chodit, ale jen s dohledem.", []string{"Choďte jen s doprovodem."}},
	"informovat_pred_pohybem": {ZeptatSe, "Před každým vstáním z lůžka zavolejte sestru.", []string{"Než vstanete, zavolejte sestru.", "Sami nevstávejte. Zavolejte sestru."}},
	"jen_lezeni":              {Ne, "Zůstaňte ležet na lůžku. Sami nevstávejte.", []string{"Zůstaňte v posteli. Nevstávejte.", "Ležte. Nevstávejte."}},
}

// Plain names for event types, for the simplest variant of an event sentence.
var typLabel = map[string]string{
	"operace":    "Operace",
	"vysetreni":  "Vyšetření",
	"odber":      "Odběr",
	"konzilium":  "Vyšetření u dalšího lékaře",
	"presun":     "Přesun",
	"propusteni": "Odchod domů",
	"priprava":   "Příprava",
	"cennosti":   "Cennosti",
	"souhlas":    "Souhlas",
	"edukace":    "Poučení",
	"vizita":     "Vizita",
	"kontrola":   "Kontrola",
	"mobilizace": "Vstávání",
	"strava":     "Jídlo",
	"prijem":     "Příjem",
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
				b.addV(Dieta, o.ID, Nevime, []string{o.ID},
					[]string{spoj(pre+"Lékař Vám zatím neřekl, co smíte jíst.", o.Detail)},
					p(pre+"Dietu Vám lékař zatím neurčil."), p(o.Detail)).zOrdinace(o)
				continue
			}
			info, ok := Diety[*o.Kod]
			if !ok {
				b.addV(Dieta, o.ID, ZeptatSe, []string{o.ID},
					[]string{spoj(pre+"Na dietu se zeptejte sestry.", o.Detail)},
					p(pre+"Zeptejte se sestry, jakou máte dietu."), p(o.Detail)).zOrdinace(o)
				continue
			}
			mate := "Máte"
			if pre != "" {
				mate = "Budete mít"
			}
			b.addV(Dieta, o.ID, Ano, []string{o.ID},
				[]string{spoj(pre+mate+" "+info.Jednoduse+".", o.Detail)},
				p(pre+mate+" dietu č. "+info.Kod+": "+info.Nazev+"."), p(o.Detail), d(info.TextPacient)).zOrdinace(o)

		case "mobilita":
			m, ok := "", false
			var st StavVety
			var vs []string
			if o.Kod != nil {
				if k, found := mobilitaKody[*o.Kod]; found {
					m, st, vs, ok = k.text, k.stav, k.varianty, true
				}
			}
			if !ok {
				m, st, vs = "Zeptejte se sestry, jestli a jak můžete vstávat.", ZeptatSe, []string{"Na vstávání se zeptejte sestry."}
			}
			var varianty []string
			for _, v := range vs {
				varianty = append(varianty, spoj(pre+v, o.Detail))
			}
			b.addV(Mobilita, o.ID, st, []string{o.ID}, varianty, p(pre+m), p(o.Detail)).zOrdinace(o)

		case "sledovani":
			b.add(Odbery, o.ID, Ano, []string{o.ID}, p(pre+o.Nazev), p(o.Detail), d(duvod(o.Duvod))).zOrdinace(o)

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
			b.add(obl, o.ID, Ano, []string{o.ID}, p(pre+o.Nazev), p(o.Detail), d(duvod(o.Duvod))).zOrdinace(o)
		}
	}
}

// States in which the event is still ahead and its confirmed time is stated.
var ceka = map[string]bool{"indikovano": true, "objednano": true, "pripravuje_se": true}

var hotovo = map[string]bool{"dokonceno": true, "zruseno": true, "snimky_dostupne": true, "vysledek_dostupny": true}

func (b *builder) udalosti() {
	// The plain type name replaces the event's name only when no other
	// event of the same type could be meant.
	typu := map[string]int{}
	for _, u := range b.s.Udalosti {
		typu[u.Typ]++
	}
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
		if u.Typ == "jine" {
			obl = oblastJine(u.Nazev)
		}
		st, parts := b.udalostVeta(u, posledni.Duvod)
		jedn := b.udalostJednoduse(u)
		var varianty []string
		if u.Stav != "dokonceno" { // "hotovo" is already as plain as it gets
			varianty = append(varianty, u.Nazev+": "+jedn)
		}
		if l, ok := typLabel[u.Typ]; ok && typu[u.Typ] == 1 && l != u.Nazev {
			varianty = append(varianty, l+": "+jedn)
		}
		if v := b.addV(obl, u.ID, st, u.Zdroje, varianty, parts...); v != nil {
			v.Nazev, v.Duvod = kartou(u.Nazev), kartou(posledni.Duvod)
			if ceka[u.Stav] {
				v.Cas = u.PotvrzenyCas // only while ahead; the text states it then (udalostVeta)
			}
		}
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

// udalostJednoduse says the event's state in the plainest words. Times only
// when confirmed, as in udalostVeta.
func (b *builder) udalostJednoduse(u stav.Udalost) string {
	switch u.Stav {
	case "zvazovano":
		return "ještě nevíme, jestli bude"
	case "indikovano", "objednano", "pripravuje_se":
		switch {
		case u.PotvrzenyCas == nil:
			return "bude, čas ještě nevíme"
		case u.Typ == "operace":
			return "na sál pojedete " + b.v(*u.PotvrzenyCas)
		default:
			return "bude " + b.v(*u.PotvrzenyCas)
		}
	case "transport":
		return "teď Vás tam vezou"
	case "probiha":
		return "teď to probíhá"
	case "dokonceno", "snimky_dostupne":
		return "je hotovo"
	case "vysledek_dostupny":
		return "je hotovo, výsledek Vám řekne lékař"
	case "zruseno":
		return "nebude"
	case "odlozeno":
		return "bude později, čas ještě nevíme"
	case "povoleno":
		return "je povoleno"
	default:
		return "zeptejte se sestry"
	}
}

// ct adds the clinic's phase texts for CT. Contrast is described as possible,
// never certain, and only before the scan is done.
func (b *builder) ct(u stav.Udalost) {
	var text string
	var varianty []string
	switch u.Stav {
	case "indikovano", "objednano":
		text, varianty = ctIndikace, ctIndikaceJednoduse
	case "pripravuje_se":
		text, varianty = ctPriprava, ctPripravaJednoduse
	case "transport":
		text, varianty = ctTransport, ctTransportJednoduse
	case "probiha":
		text, varianty = ctPrubeh, ctPrubehJednoduse
	case "dokonceno", "snimky_dostupne", "vysledek_dostupny":
		text, varianty = ctPo, ctPoJednoduse
	}
	if text != "" {
		b.addV(CtUzv, u.ID+":info", Ano, u.Zdroje, varianty, p(text))
	}
	switch u.Stav {
	case "indikovano", "objednano", "pripravuje_se", "transport":
		if u.Kontrast == "ano" {
			b.addV(CtUzv, u.ID+":kontrast", Ano, u.Zdroje, ctKontrastJednoduse, p(ctKontrast))
		}
	}
}

// vysledky shows released results (doctor's conclusion only) and what a
// doctor told the patient in person.
func (b *builder) vysledky() {
	for _, r := range b.s.Vysledky {
		var v *Veta
		if r.ZaverLekare != "" {
			v = b.add(Vysledky, r.ID, Ano, []string{r.ID}, p(r.Nazev+": "+r.ZaverLekare))
		} else {
			// Released reports are written for doctors; the patient hears them from one.
			v = b.addV(Vysledky, r.ID, Ano, []string{r.ID}, []string{r.Nazev + ": výsledek Vám řekne lékař."},
				p(r.Nazev+": výsledek je hotový. Vysvětlí Vám ho lékař."))
		}
		if v != nil {
			v.Nazev = kartou(r.Nazev)
		}
	}
	for _, u := range b.s.Udalosti {
		if u.Typ != "sdeleni" || len(u.SdelenoPacientovi) == 0 {
			continue
		}
		when := u.Historie[len(u.Historie)-1].Cas
		co := strings.Join(u.SdelenoPacientovi, "; ")
		b.addV(Vysledky, u.ID, Ano, u.Zdroje, []string{"Lékař Vám řekl: " + co + "."},
			p("Lékař Vám "+b.v(when)+" vysvětlil: "+co+"."))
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
			b.addV(obl, o.ID, st, []string{o.ID}, b.lekJednoduse(o), parts...).zOrdinace(o)
		}
	}
	if len(b.oblasti[Leky]) == 0 {
		b.addV(Leky, "zadne", ZeptatSe, []string{b.s.Pacient.ID}, []string{"Na léky se zeptejte sestry."}, p("Na své léky se zeptejte sestry."))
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
	switch {
	case strings.Contains(o.Cesta, "("):
		nazev += ", " + o.Cesta // no nested brackets: "Analgetika, do žíly (CŽK)"
	case o.Cesta != "":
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

// lekJednoduse leaves out the route and purpose; dosage and the card's reason
// stay word for word.
func (b *builder) lekJednoduse(o stav.Ordinace) []string {
	pre := ""
	if o.Faze == stav.Nadchazejici {
		pre = velke(b.od(o.PlatnostOd)) + " "
	}
	switch {
	case o.Typ == "infuze":
		lead := "Kapačka: "
		if pre != "" {
			lead = pre + "kapačka: "
		}
		return []string{spoj(lead+o.Nazev, o.Detail)}
	case o.Stav == "plati":
		core := o.Nazev
		if o.Zarazeni == "novy" {
			core = "Nový lék " + o.Nazev
		}
		if pre != "" {
			core = pre + male(core)
		}
		if o.Davkovani != "" {
			core += ": " + o.Davkovani
		}
		return []string{spoj(core, o.DuvodStavu)}
	case o.Stav == "pozastaveno" && pre == "":
		return []string{spoj("Lék "+o.Nazev+" teď nedostáváte.", o.DuvodStavu)}
	}
	return nil
}
