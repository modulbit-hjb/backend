package plan

import "slices"

// Stejne reports whether two plans say the same thing. Compare generated text
// (text_puvodni), not nurse edits, so an edited approved plan is not "changed".
func Stejne(a, b []Veta) bool {
	a, b = bezZmen(a), bezZmen(b)
	return slices.EqualFunc(a, b, func(x, y Veta) bool {
		return x.Klic == y.Klic && x.Stav == y.Stav && x.Text == y.Text && slices.Equal(x.Zdroje, y.Zdroje)
	})
}

// Oblasti whose sentences come from ordinances. Their disappearance means an
// order ended (fasting lifted, medicine stopped) and is worth telling. Event
// sentences only disappear when a finished event drops off at the day boundary.
var hlasitKonec = map[Oblast]bool{JidloPiti: true, Dieta: true, Mobilita: true, Leky: true}

// Porovnej returns "what changed" sentences (oblast zmena) between the last
// approved plan and a new one, food and drink first. It only restates
// template text with its sources: no reasons are invented.
func Porovnej(stary, novy []Veta) []Veta {
	stary, novy = bezZmen(stary), bezZmen(novy)
	old := map[string]Veta{}
	for _, v := range stary {
		old[v.Klic] = v
	}
	seen := map[string]bool{}
	byOblast := map[Oblast][]Veta{}
	zmena := func(o Oblast, klic, prefix string, v Veta) {
		byOblast[o] = append(byOblast[o], Veta{
			Oblast: Zmena, Text: prefix + v.Text, Jednodussi: []string{},
			Zdroje: slices.Clone(v.Zdroje), Klic: string(Zmena) + ":" + klic, Nazev: v.Nazev,
		})
	}
	for _, v := range novy {
		seen[v.Klic] = true
		o, ok := old[v.Klic]
		switch {
		case !ok:
			zmena(v.Oblast, v.Klic, "Nově: ", v)
		case o.Text != v.Text || o.Stav != v.Stav:
			zmena(v.Oblast, v.Klic, "Změna: ", v)
		}
	}
	for _, v := range stary {
		if !seen[v.Klic] && hlasitKonec[v.Oblast] {
			zmena(v.Oblast, v.Klic, "Už neplatí: ", v)
		}
	}
	var out []Veta
	for _, o := range PoradiOblasti {
		out = append(out, byOblast[o]...)
	}
	return out
}

func bezZmen(vs []Veta) []Veta {
	return slices.DeleteFunc(slices.Clone(vs), func(v Veta) bool { return v.Oblast == Zmena })
}
