package hlas

import "strings"

// Czech number words for clock times (0–59) and dates (1–31). Hours and
// minutes are feminine (hodina, minuta), which matters for 1 and 2.

var jednotkyNom = []string{"nula", "jedna", "dvě", "tři", "čtyři", "pět", "šest", "sedm", "osm", "devět",
	"deset", "jedenáct", "dvanáct", "třináct", "čtrnáct", "patnáct", "šestnáct", "sedmnáct", "osmnáct", "devatenáct"}

var jednotkyGen = []string{"nula", "jedné", "dvou", "tří", "čtyř", "pěti", "šesti", "sedmi", "osmi", "devíti",
	"deseti", "jedenácti", "dvanácti", "třinácti", "čtrnácti", "patnácti", "šestnácti", "sedmnácti", "osmnácti", "devatenácti"}

var desitkyNom = []string{"", "", "dvacet", "třicet", "čtyřicet", "padesát"}
var desitkyGen = []string{"", "", "dvaceti", "třiceti", "čtyřiceti", "padesáti"}

func slozene(n int, jedn, des []string) string {
	if n < 20 {
		return jedn[n]
	}
	if n%10 == 0 {
		return des[n/10]
	}
	return des[n/10] + " " + jedn[n%10]
}

func nominativ(n int) string { return slozene(n, jednotkyNom, desitkyNom) }

func genitiv(n int) string { return slozene(n, jednotkyGen, desitkyGen) }

// akuzativ: "v jednu", "ve dvě", "ve dvacet jednu".
func akuzativ(n int) string {
	if n%10 == 1 && n != 11 {
		if n == 1 {
			return "jednu"
		}
		return desitkyNom[n/10] + " jednu"
	}
	return nominativ(n)
}

// lokativ: "po dvou", "po třech", "po šesti". Only used before a plural
// ("hodinách"), so 1 does not occur.
func lokativ(n int) string {
	switch n % 10 {
	case 3:
		if n != 13 {
			return strings.TrimSpace(desitkyGen[n/10] + " třech")
		}
	case 4:
		if n != 14 {
			return strings.TrimSpace(desitkyGen[n/10] + " čtyřech")
		}
	}
	return genitiv(n)
}

func hodinTvar(h int, jedna string) string {
	switch {
	case h == 1 || h == 21:
		return jedna
	case (h >= 2 && h <= 4) || (h >= 22 && h <= 24):
		return "hodiny"
	}
	return "hodin"
}

func hodinNom(h int) string { return hodinTvar(h, "hodina") }
func hodinAk(h int) string  { return hodinTvar(h, "hodinu") }

var radoveGen = []string{"", "prvního", "druhého", "třetího", "čtvrtého", "pátého", "šestého", "sedmého", "osmého", "devátého",
	"desátého", "jedenáctého", "dvanáctého", "třináctého", "čtrnáctého", "patnáctého", "šestnáctého", "sedmnáctého", "osmnáctého", "devatenáctého"}

// radovaGen: "dvacátého čtvrtého" (of the 24th), for dates.
func radovaGen(n int) string {
	switch {
	case n < 20:
		return radoveGen[n]
	case n < 30:
		if n == 20 {
			return "dvacátého"
		}
		return "dvacátého " + radoveGen[n-20]
	case n == 30:
		return "třicátého"
	}
	return "třicátého " + radoveGen[n-30]
}
