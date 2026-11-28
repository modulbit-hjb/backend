package plan

import "github.com/modulbit-hjb/backend/internal/stav"

// jidloPiti always produces the summary sentence "jidlo_piti:stav" (the fasting
// state is a safety item and must never be missing), then one sentence per
// fasting ordinance that is in effect or announced.
//
// The only path to Ano is an active diet ordinance with a known code that
// allows food. When unsure, the answer is "zeptejte se sestry", never "you may eat".
func (b *builder) jidloPiti() {
	var lacneni, budouci, diety []stav.Ordinace
	for _, o := range b.s.Ordinace {
		switch {
		case o.Typ == "lacneni" && o.Faze == stav.Plati:
			lacneni = append(lacneni, o)
		case o.Typ == "lacneni" && o.Faze == stav.Nadchazejici:
			budouci = append(budouci, o)
		case o.Typ == "dieta" && o.Faze == stav.Plati:
			diety = append(diety, o)
		}
	}
	var zvazovane []string
	for _, u := range b.s.Udalosti {
		// "jine" counts too: an event of unknown kind may be a procedure, so stay careful.
		if u.Stav == "zvazovano" && (u.Typ == "operace" || u.Typ == "vysetreni" || u.Typ == "jine") {
			zvazovane = append(zvazovane, u.ID)
		}
	}

	switch {
	case len(lacneni) > 0:
		parts := []cast{p("Teď nesmíte jíst.")}
		varianty := []string{"Teď nic nejezte.", "Nejezte."}
		if len(lacneni) > 1 {
			parts = append(parts, p("Platí víc pokynů najednou. Když si nejste jistí, zeptejte se sestry."))
			varianty = []string{"Teď nic nejezte. Pokynů je víc, zeptejte se sestry.", "Nejezte. Zeptejte se sestry."}
		}
		b.addV(JidloPiti, "stav", Ne, ids(lacneni), varianty, parts...)

	// Ordinances win: a "considered" operation only means fasting when no
	// doctor's diet or fasting order says otherwise.
	case len(diety) == 0 && len(zvazovane) > 0:
		b.addV(JidloPiti, "stav", Nevime, zvazovane, []string{
			"Nejezte a nepijte, dokud Vám to sestra nedovolí. Možná budete mít výkon.",
			"Nejezte a nepijte, dokud Vám to sestra nedovolí.",
			"Nic nejezte a nepijte.",
		},
			p("Zůstaňte nalačno: nejezte a nepijte, dokud Vám sestra neřekne jinak."),
			p("Ještě nevíme, jestli budete mít výkon."))

	case len(diety) == 1 && diety[0].Kod != nil:
		o := diety[0]
		info, ok := Diety[*o.Kod]
		switch {
		case !ok:
			b.addV(JidloPiti, "stav", ZeptatSe, []string{o.ID}, zeptatSeNaJidlo, p("Zeptejte se sestry, co smíte jíst a pít."))
		case info.SmiJist:
			b.addV(JidloPiti, "stav", Ano, []string{o.ID},
				[]string{"Smíte jíst. Máte " + info.Jednoduse + ".", "Smíte jíst " + info.Jednoduse + "."},
				p("Smíte jíst podle své diety: "+info.Nazev+"."))
		default:
			b.addV(JidloPiti, "stav", Ne, []string{o.ID},
				[]string{"Nic nejezte. Smíte jen " + info.Kratce + ".", velke(info.Jednoduse) + ", nic jiného."},
				p("Jíst zatím nesmíte. Smíte jen "+info.Kratce+"."))
		}

	case len(diety) > 0:
		// No code ("Dieta neordinována") or several diets at once.
		b.addV(JidloPiti, "stav", ZeptatSe, ids(diety), zeptatSeNaJidlo, p("Zeptejte se sestry, co smíte jíst a pít."))

	default:
		b.addV(JidloPiti, "stav", ZeptatSe, []string{b.s.Pacient.ID},
			[]string{"Než budete jíst nebo pít, zeptejte se sestry.", "Zeptejte se sestry, než se najíte."},
			p("Zeptejte se sestry, jestli smíte jíst a pít."))
	}

	for _, o := range lacneni {
		b.add(JidloPiti, o.ID, Ne, []string{o.ID}, p(o.Nazev), p(o.Detail), d(duvod(o.Duvod))).zOrdinace(o)
	}
	for _, o := range budouci {
		b.add(JidloPiti, o.ID, Ne, []string{o.ID}, p(b.predpona(o)+o.Nazev), p(o.Detail), d(duvod(o.Duvod))).zOrdinace(o)
	}
}

var zeptatSeNaJidlo = []string{"Na jídlo a pití se zeptejte sestry.", "Než se najíte nebo napijete, zeptejte se sestry."}

func ids(os []stav.Ordinace) []string {
	out := make([]string, len(os))
	for i, o := range os {
		out[i] = o.ID
	}
	return out
}

func duvod(s string) string {
	if s == "" {
		return ""
	}
	return "Důvod: " + s
}

// predpona is "Od 14:00: " for an ordinance that is known but not yet in effect.
func (b *builder) predpona(o stav.Ordinace) string {
	if o.Faze != stav.Nadchazejici {
		return ""
	}
	return velke(b.od(o.PlatnostOd)) + ": "
}
