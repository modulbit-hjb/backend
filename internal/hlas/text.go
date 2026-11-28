package hlas

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// ProRec rewrites an approved plan sentence into the words it should be read
// as. It only changes how things are said (times, dates, units, abbreviations,
// punctuation), never what is said, so the audio matches the approved text.
//
// Piper's phonemizer reads plain Czech words and cardinal numbers well, but
// not "7:30", "24. 11.", "mg" or "CT"; those become words here.
func ProRec(text string) string {
	s := zkratky(text)
	s = data(s)
	s = casy(s)
	s = jednotky(s)
	s = krat(s)
	s = poHodinach(s)
	s = reCislo.ReplaceAllString(s, "${1}číslo ")
	s = strings.ReplaceAll(s, "—", ",")
	s = strings.ReplaceAll(s, "–", ",")
	s = zavorky(s)
	return uklid(s)
}

var (
	reSlovo  = regexp.MustCompile(`[\p{L}\p{N}]+`)
	reKodDie = regexp.MustCompile(`^(\d+)(\p{Lu}+)$`)
	reCislo  = regexp.MustCompile(`(^|[\s(])č\.\s*`)
)

// Abbreviations that appear in plan texts, written the way a nurse would say
// them to a patient.
var zkratkyMapa = map[string]string{
	"RTG":  "rentgen",
	"CT":   "cé té",
	"EKG":  "é ká gé",
	"UZV":  "ultrazvuk",
	"JIP":  "jednotka intenzivní péče",
	"ARO":  "áro",
	"ERCP": "é er cé pé",
	"CŽK":  "centrální žilní katétr",
}

var pismena = map[rune]string{
	'A': "á", 'B': "bé", 'C': "cé", 'Č': "čé", 'D': "dé", 'Ď': "ďé", 'E': "é", 'F': "ef", 'G': "gé",
	'H': "há", 'I': "í", 'J': "jé", 'K': "ká", 'L': "el", 'M': "em", 'N': "en", 'Ň': "eň", 'O': "ó",
	'P': "pé", 'Q': "kvé", 'R': "er", 'Ř': "eř", 'S': "es", 'Š': "eš", 'T': "té", 'Ť': "ťé", 'U': "ú",
	'V': "vé", 'W': "dvojité vé", 'X': "iks", 'Y': "ypsilon", 'Z': "zet", 'Ž': "žet",
}

// hlaskuj spells letters, reading "CH" as one letter as Czech does.
func hlaskuj(s string) string {
	var out []string
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		if r[i] == 'C' && i+1 < len(r) && r[i+1] == 'H' {
			out = append(out, "chá")
			i++
			continue
		}
		if p, ok := pismena[r[i]]; ok {
			out = append(out, p)
		} else {
			out = append(out, string(r[i]))
		}
	}
	return strings.Join(out, " ")
}

// zkratky handles words in capitals: known abbreviations, diet codes ("0S",
// "0CH") and emphasis ("NEUŽÍVAT"), which is read as a normal word. A new
// abbreviation in plan texts needs adding to zkratkyMapa.
func zkratky(s string) string {
	return reSlovo.ReplaceAllStringFunc(s, func(w string) string {
		if z, ok := zkratkyMapa[w]; ok {
			return z
		}
		if m := reKodDie.FindStringSubmatch(w); m != nil {
			return m[1] + " " + hlaskuj(m[2])
		}
		// Unknown capitals are emphasis ("NEUŽÍVAT", "NE"), not an abbreviation.
		if velkymi(w) {
			return strings.ToLower(w)
		}
		return w
	})
}

func velkymi(w string) bool {
	pism := 0
	for _, r := range w {
		if unicode.IsLower(r) {
			return false
		}
		if unicode.IsLetter(r) {
			pism++
		}
	}
	return pism >= 2
}

var (
	reDatum = regexp.MustCompile(`(\d{1,2})\.\s?(\d{1,2})\.(\s?\d{4})?`)
	reVelke = regexp.MustCompile(`^\s+\p{Lu}`)
)

var mesice = []string{"", "ledna", "února", "března", "dubna", "května", "června", "července", "srpna", "září", "října", "listopadu", "prosince"}

// data reads "24. 11." as "dvacátého čtvrtého listopadu".
func data(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range reDatum.FindAllStringSubmatchIndex(s, -1) {
		den, _ := strconv.Atoi(s[m[2]:m[3]])
		mes, _ := strconv.Atoi(s[m[4]:m[5]])
		if den < 1 || den > 31 || mes < 1 || mes > 12 || (m[0] > 0 && isDigit(s[m[0]-1])) {
			continue
		}
		b.WriteString(s[last:m[0]])
		b.WriteString(radovaGen(den) + " " + mesice[mes])
		if m[6] >= 0 {
			b.WriteString(" " + strings.TrimSpace(s[m[6]:m[7]]))
		}
		// The date's final dot may also have ended the sentence.
		if rest := s[m[1]:]; rest == "" || reVelke.MatchString(rest) {
			b.WriteString(".")
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

var reCas = regexp.MustCompile(`(?i:(^|[^\p{L}])(od|do|ve|v|kolem|okolo)\s+)?(\d{1,2}):(\d{2})`)

// casy reads clock times, declined after the preposition before them:
// "do 5:00" → "do pěti hodin", "ve 22:00" → "ve dvacet dvě hodiny",
// "v 7:30" → "v sedm třicet", "od 0:00" → "od půlnoci".
func casy(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range reCas.FindAllStringSubmatchIndex(s, -1) {
		h, _ := strconv.Atoi(s[m[6]:m[7]])
		min, _ := strconv.Atoi(s[m[8]:m[9]])
		if h > 24 || min > 59 || (h == 24 && min > 0) {
			continue
		}
		pred, predPos := "", m[0]
		if m[4] >= 0 {
			pred, predPos = s[m[4]:m[5]], m[4]
		}
		b.WriteString(s[last:predPos])
		b.WriteString(cas(pred, h, min))
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func cas(pred string, h, min int) string {
	p := strings.ToLower(pred)
	sPred := func(x string) string {
		if pred == "" {
			return x
		}
		return pred + " " + x
	}
	if min == 0 && (h == 0 || h == 24) {
		switch p {
		case "v", "ve":
			o := "o"
			if pred[0] == 'V' {
				o = "O"
			}
			return o + " půlnoci"
		case "":
			return "půlnoc"
		}
		return pred + " půlnoci"
	}
	switch p {
	case "od", "do", "kolem", "okolo":
		if min == 0 {
			hod := "hodin"
			if h == 1 || h == 21 {
				hod = "hodiny"
			}
			return sPred(genitiv(h) + " " + hod)
		}
		// "do dvaceti tří deseti" is hard to follow; units make it clear.
		hod := "hodin"
		if h == 1 || h == 21 {
			hod = "hodiny"
		}
		mn := "minut"
		if min%10 == 1 && min != 11 {
			mn = "minuty"
		}
		return sPred(genitiv(h) + " " + hod + " " + genitiv(min) + " " + mn)
	case "v", "ve":
		if min == 0 {
			return sPred(akuzativ(h) + " " + hodinAk(h))
		}
		return sPred(akuzativ(h) + " " + minuty(min))
	}
	if min == 0 {
		return nominativ(h) + " " + hodinNom(h)
	}
	return nominativ(h) + " " + minuty(min)
}

func minuty(m int) string {
	if m < 10 {
		return "nula " + nominativ(m)
	}
	return nominativ(m)
}

var (
	reJednotka = regexp.MustCompile(`(\d+)(?:,(\d+))?\s?(mmHg|mg|ml|kg|mcg|µg|g|l|%|°C)([^\p{L}]|$)`)
	reDesetina = regexp.MustCompile(`(\d+),(\d+)`)
)

// Unit forms: one, two to four, five and more (also zero), and after a decimal.
var jednotkyMapa = map[string][4]string{
	"mg":   {"miligram", "miligramy", "miligramů", "miligramu"},
	"ml":   {"mililitr", "mililitry", "mililitrů", "mililitru"},
	"g":    {"gram", "gramy", "gramů", "gramu"},
	"kg":   {"kilogram", "kilogramy", "kilogramů", "kilogramu"},
	"mcg":  {"mikrogram", "mikrogramy", "mikrogramů", "mikrogramu"},
	"µg":   {"mikrogram", "mikrogramy", "mikrogramů", "mikrogramu"},
	"l":    {"litr", "litry", "litrů", "litru"},
	"%":    {"procento", "procenta", "procent", "procenta"},
	"°C":   {"stupeň Celsia", "stupně Celsia", "stupňů Celsia", "stupně Celsia"},
	"mmHg": {"milimetr rtuťového sloupce", "milimetry rtuťového sloupce", "milimetrů rtuťového sloupce", "milimetru rtuťového sloupce"},
}

// jednotky reads "7,5 mg" as "7 celých 5 miligramu", then any other decimal.
func jednotky(s string) string {
	s = reJednotka.ReplaceAllStringFunc(s, func(x string) string {
		m := reJednotka.FindStringSubmatch(x)
		tvary := jednotkyMapa[m[3]]
		if m[2] != "" {
			return desetinne(m[1], m[2]) + " " + tvary[3] + m[4]
		}
		n, err := strconv.Atoi(m[1])
		cislo, t := m[1], tvary[2]
		switch {
		case err != nil:
		case n == 1:
			// Units are masculine except "procento"; the phonemizer would say "jedna".
			cislo, t = "jeden", tvary[0]
			if m[3] == "%" {
				cislo = "jedno"
			}
		case n >= 2 && n <= 4:
			t = tvary[1]
		}
		return cislo + " " + t + m[4]
	})
	return reDesetina.ReplaceAllStringFunc(s, func(x string) string {
		m := reDesetina.FindStringSubmatch(x)
		return desetinne(m[1], m[2])
	})
}

func desetinne(cele, des string) string {
	n, _ := strconv.Atoi(cele)
	slovo := "celých"
	switch {
	case n == 1:
		slovo = "celá"
	case n >= 2 && n <= 4:
		slovo = "celé"
	}
	return cele + " " + slovo + " " + des
}

var reKrat = regexp.MustCompile(`(\d+)\s?×`)

var kratMapa = map[string]string{"1": "jednou", "2": "dvakrát", "3": "třikrát", "4": "čtyřikrát", "5": "pětkrát", "6": "šestkrát"}

func krat(s string) string {
	return reKrat.ReplaceAllStringFunc(s, func(x string) string {
		n := reKrat.FindStringSubmatch(x)[1]
		if k, ok := kratMapa[n]; ok {
			return k
		}
		return n + " krát"
	})
}

var reZavorka = regexp.MustCompile(`\s*\(([^()]*)\)`)

// zavorky turns brackets into pauses and drops one that only repeats what
// was just said ("do půlnoci (do 0:00)" is "do půlnoci" twice once read).
func zavorky(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range reZavorka.FindAllStringSubmatchIndex(s, -1) {
		pred := s[last:m[0]]
		uvnitr := strings.TrimSpace(s[m[2]:m[3]])
		b.WriteString(pred)
		if uvnitr != "" && !strings.HasSuffix(strings.ToLower(strings.TrimSpace(b.String())), strings.ToLower(uvnitr)) {
			b.WriteString(", " + uvnitr + ",")
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

var (
	reMezery    = regexp.MustCompile(`\s+`)
	reCarkaPred = regexp.MustCompile(`\s*,\s*([,.:;!?])`)
	reCarky     = regexp.MustCompile(`\s*,\s*`)
)

func uklid(s string) string {
	s = reMezery.ReplaceAllString(s, " ")
	for {
		t := reCarkaPred.ReplaceAllString(s, "$1")
		if t == s {
			break
		}
		s = t
	}
	s = reCarky.ReplaceAllString(s, ", ")
	s = strings.TrimSpace(s)
	return strings.TrimLeft(s, ", ")
}

var rePoHodinach = regexp.MustCompile(`(^|[^\p{L}])([Pp]o) (\d{1,2}) (hodinách|minutách|dnech)`)

// poHodinach declines the number in "po 6 hodinách" ("po šesti hodinách").
func poHodinach(s string) string {
	return rePoHodinach.ReplaceAllStringFunc(s, func(x string) string {
		m := rePoHodinach.FindStringSubmatch(x)
		n, _ := strconv.Atoi(m[3])
		if n > 59 {
			return x
		}
		return m[1] + m[2] + " " + lokativ(n) + " " + m[4]
	})
}
