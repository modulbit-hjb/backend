package rukopis

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // distroless image has no zoneinfo

	"github.com/modulbit-hjb/backend/internal/karta"
)

var prague = func() *time.Location {
	l, err := time.LoadLocation("Europe/Prague")
	if err != nil {
		panic(err)
	}
	return l
}()

var (
	typyOrdinaci = []string{"lek", "dieta", "mobilita", "lacneni", "infuze", "sledovani", "jine"}
	typyUdalosti = []string{"odber", "vysetreni", "presun", "sdeleni", "prijem", "operace", "vizita", "kontrola", "konzilium",
		"souhlas", "mobilizace", "cennosti", "edukace", "propusteni", "strava", "priprava", "jine"}
	stavyUdalosti = []string{"zvazovano", "indikovano", "objednano", "pripravuje_se", "transport", "probiha", "dokonceno",
		"zruseno", "odlozeno", "vysledek_dostupny", "snimky_dostupne", "povoleno"}
	sdeleni = []string{karta.LzeSdelit, karta.PoUvolneniLekarem, karta.AzPoOsobnimSdeleni}
)

// Labels above the signature → who ordered it, as the cards write it.
var ordinoval = map[string]string{
	"odd.": "lékař oddělení", "lékař": "lékař oddělení", "chir.": "chirurg", "chir. amb.": "chirurg, ambulance",
	"anest.": "anesteziolog", "operatér": "operatér", "JIP": "lékař JIP", "GE": "gastroenterolog",
	"vizita": "lékař oddělení, vizita", "lékař JIP, vizita": "lékař JIP, vizita",
}

var str = map[string]any{"type": "string"}

var schemaKarty = obj(map[string]any{
	"ordinace": pole(obj(map[string]any{
		"radek":  str,
		"typ":    enum(typyOrdinaci...),
		"nazev":  str,
		"detail": str,
		"kod":    nul(str),
		"lek": nul(obj(map[string]any{
			"cesta": str, "davkovani": str, "ucel": str,
			"zarazeni": enum("novy", "chronicky"),
			"stav":     enum("plati", "pozastaveno"),
		})),
		"jednorazove": map[string]any{"type": "boolean"},
		"plati_od":    str,
		"ukoncuje":    pole(str),
	})),
	"udalosti": pole(obj(map[string]any{
		"typ":      enum(typyUdalosti...),
		"nazev":    str,
		"sdeleni":  enum(sdeleni...),
		"kontrast": nul(enum("ano", "ne")),
		"historie": pole(obj(map[string]any{
			"radek":         str,
			"stav":          enum(stavyUdalosti...),
			"cas_vysetreni": str,
		})),
	})),
	"diagnoza":       nul(obj(map[string]any{"text": str, "sdeleni": enum(sdeleni...), "radek": str})),
	"vstupni_obtize": nul(str),
	"ke_kontrole":    pole(obj(map[string]any{"radek": str, "proc": str})),
})

const systemPrevod = `Dostaneš přepis ručně psaných listů jednoho pacienta z chirurgie: ORDINACE (pokyny lékaře) a DEKURZ (průběh).
Každý řádek má id (např. L1R3 = list 1, řádek 3). Roztřiď je do struktury karty pacienta. Text řádků nepřepisuj, ten si vezmu sám.

ORDINACE: každý řádek z listu ORDINACE je právě jedna položka "ordinace".
- typ: lek (konkrétní lék), infuze, dieta (dieta, čaj, pití po doušcích), lacneni (nic ústy, nejíst/nepít), mobilita (klid na lůžku,
  chůze, vstávání), sledovani (monitorace, měření, glykémie, drén, bilance), jine (odběry, příprava, ostatní).
- nazev: krátký název (část před dvojtečkou, u léku název + síla, např. "Metformin 1000 mg"); detail: zbytek pokynu.
- kod: u diety číslo diety ("0S", "1", "3", "0CH"…), u mobility jeden z "volny", "chuze_s_dohledem", "informovat_pred_pohybem",
  "jen_lezeni"; jinak null.
- lek: jen u typu lek, jinak null. cesta "ústy" / "do žíly" / "pod kůži"; davkovani srozumitelně ("1 g po 6 hodinách");
  ucel laicky ("bolest", "cukrovka", "infekce"); zarazeni "chronicky" pro lék, který pacient bral doma, jinak "novy";
  stav "pozastaveno", když je lék vysazený/POZASTAVENO, jinak "plati".
- jednorazove: true, když jde o jeden úkon (jednorázová dávka, premedikace před sálem), ne trvalý pokyn.
- plati_od: "HH:MM", když pokyn výslovně platí až od pozdějšího času ("Od 20:00 smí vstávat"), jinak "hned".
- ukoncuje: id dřívějších řádků ORDINACE, které tento pokyn nahrazuje nebo ruší (nová dieta ruší lačnění, klid na lůžku
  po operaci ruší předchozí mobilitu, nová dávka téhož léku ruší starou). Jinak prázdné.

DEKURZ: každý řádek z listu DEKURZ je právě jeden záznam "historie" v nějaké události. Řádky o téže věci (jedno vyšetření,
jedna operace, jeden převoz) dej do jedné události v časovém pořadí, např. CT: indikovano → objednano → pripravuje_se →
transport → probiha → dokonceno → vysledek_dostupny. Samostatné záznamy (měření glykémie, podaný lék, kontrola) jsou
každý vlastní událost se stavem dokonceno.
- typ: odber (odběry krve, kanyla), vysetreni (RTG, CT, UZ, EKG…), operace, presun (převoz, přijetí na pokoj, návrat ze sálu),
  prijem (vyšetření při příchodu), vizita, kontrola (měření, glykémie, podání léku), konzilium (porada, jiný specialista),
  sdeleni (lékař pacientovi vysvětluje diagnózu nebo výsledky), souhlas (podpis informovaného souhlasu), mobilizace (první
  vstávání), cennosti, edukace, propusteni, strava, priprava (příprava na výkon), jine.
- nazev: krátce a srozumitelně pro pacienta ("CT břicha s kontrastem", "Měření cukru v krvi").
- stav (co se v tom řádku stalo):
    zvazovano = výkon se zvažuje, není rozhodnuto ("rozhodne se podle vývoje", "op. zvažována").
    indikovano = lékař rozhodl, že výkon bude ("Indikováno CT", "akutní žádanka").
    objednano = žádanka přijata / výkon zařazen, ale přesný čas ještě není ("zařazena na zítra", "čas nepotvrzen",
      "propuštění předběžně zítra").
    pripravuje_se = čas je potvrzený nebo probíhá příprava ("radiologie potvrdila čas 13:00", "operační program:
      první výkon v 7:30", "propuštění potvrzeno na 13:30", premedikace, lačnění před výkonem).
    transport = pacient je na cestě (odvoz na sál, na RTG). probiha = výkon právě běží (pacient na CT, operace zahájena,
      lékař u lůžka vyšetřuje). dokonceno = hotovo (vyšetření provedeno, operace ukončena, souhlas podepsán, lékař
      vysvětlil, odběr proveden). vysledek_dostupny = popis nebo výsledek vyšetření je k dispozici.
    povoleno = jen když lékař něco povolil (první vstávání, pití). zruseno, odlozeno = výkon zrušen / posunut.
  Endoskopie (ERCP, gastroskopie, kolonoskopie) je typ vysetreni, ne operace.
- cas_vysetreni: "HH:MM", když řádek potvrzuje čas, kdy vyšetření/operace proběhne; "nepotvrzen", když řádek říká, že čas
  není známý nebo se posunul; jinak "neuvedeno".
- sdeleni: co smí aplikace pacientovi ukázat sama. Výchozí je lze_sdelit: plánovaná i provedená vyšetření, odběry,
  operace, převozy, propuštění a to, co lékař pacientovi vysvětlil, pacient zná. az_po_osobnim_sdeleni jen u nepotvrzeného
  podezření na komplikaci nebo nového nepříznivého nálezu, který lékař pacientovi ještě osobně neřekl. po_uvolneni_lekarem
  nepoužívej. Když si nejsi jistý, zvol az_po_osobnim_sdeleni a dej řádek do ke_kontrole.
- kontrast: u CT/vyšetření s kontrastní látkou "ano", bez kontrastu "ne", jinak null.

diagnoza: pracovní diagnóza, pokud ji dekurz uvádí (text laicky, radek = kde je), jinak null.
vstupni_obtize: obtíže, se kterými pacient přišel, z prvního záznamu dekurzu, jinak null.
ke_kontrole: řádky, kde si zařazením nejsi jistý, nebo kde přepis vypadá nesmyslně. proc = krátce česky proč.
Každé id řádku použij právě jednou. Odpověz jen JSONem podle schématu.`

// Trideni is what the model returns: classification only, row ids instead of text.
type Trideni struct {
	Ordinace      []TridenaOrdinace `json:"ordinace"`
	Udalosti      []TridenaUdalost  `json:"udalosti"`
	Diagnoza      *TridenaDiagnoza  `json:"diagnoza"`
	VstupniObtize *string           `json:"vstupni_obtize"`
	KeKontrole    []Kontrola        `json:"ke_kontrole"`
}

type TridenaOrdinace struct {
	Radek       string      `json:"radek"`
	Typ         string      `json:"typ"`
	Nazev       string      `json:"nazev"`
	Detail      string      `json:"detail"`
	Kod         *string     `json:"kod"`
	Lek         *TridenyLek `json:"lek"`
	Jednorazove bool        `json:"jednorazove"`
	PlatiOd     string      `json:"plati_od"`
	Ukoncuje    []string    `json:"ukoncuje"`
}

type TridenyLek struct {
	Cesta     string `json:"cesta"`
	Davkovani string `json:"davkovani"`
	Ucel      string `json:"ucel"`
	Zarazeni  string `json:"zarazeni"`
	Stav      string `json:"stav"`
}

type TridenaUdalost struct {
	Typ      string          `json:"typ"`
	Nazev    string          `json:"nazev"`
	Sdeleni  string          `json:"sdeleni"`
	Kontrast *string         `json:"kontrast"`
	Historie []TridenyZaznam `json:"historie"`
}

type TridenyZaznam struct {
	Radek        string `json:"radek"`
	Stav         string `json:"stav"`
	CasVysetreni string `json:"cas_vysetreni"`
}

type TridenaDiagnoza struct {
	Text    string `json:"text"`
	Sdeleni string `json:"sdeleni"`
	Radek   string `json:"radek"`
}

// Karta is a card with what the conversion knows about it. The backend ignores
// "prevod" and keeps the card as uploaded, so the nurse UI can read it back.
type Karta struct {
	*karta.Karta
	Prevod Prevod `json:"prevod"`
}

type Prevod struct {
	ModelPrepisu string                `json:"model_prepisu,omitempty"`
	ModelPrevodu string                `json:"model_prevodu"`
	CenaUSD      float64               `json:"cena_usd"`
	Radky        map[string]RadekListu `json:"radky"`
	// Puvod: card item id (O01, U03) → sheet rows it was made from, in order.
	Puvod      map[string][]string `json:"puvod"`
	KeKontrole []Kontrola          `json:"ke_kontrole"`
	Nejiste    []Nejiste           `json:"nejiste"`
}

type RadekListu struct {
	List      int    `json:"list"`
	Druh      string `json:"druh"`
	Foto      string `json:"foto,omitempty"`
	FotoIndex int    `json:"foto_index,omitempty"`
	Cas       string `json:"cas"`
	Napsano   string `json:"napsano"`
}

type Kontrola struct {
	ID    string `json:"id,omitempty"` // card item; empty when the row is not in the card
	Radek string `json:"radek"`
	Proc  string `json:"proc"`
}

type Nejiste struct {
	ID    string   `json:"id"`
	Radek string   `json:"radek"`
	Slova []string `json:"slova"`
}

// radekID names a row by the sheet's position in the transcript, not its
// printed number, so two photos of sheets numbered alike do not collide.
func radekID(list, radek int) string { return fmt.Sprintf("L%dR%d", list, radek) }

// Roztrid asks the model to classify the rows of a transcript.
func (k *Klient) Roztrid(ctx context.Context, p *Prepis) (*Trideni, Cena, error) {
	var b strings.Builder
	for li, l := range p.Listy {
		fmt.Fprintf(&b, "\n=== List %d: %s, %s ===\n", li+1, strings.ToUpper(l.Druh), l.Datum)
		for ri, r := range l.Radky {
			if r.CelyRadekPreskrtnut {
				continue
			}
			fmt.Fprintf(&b, "%s %s [%s] %s\n", radekID(li+1, ri+1), r.Cas, r.Podpis, r.Plny)
		}
	}
	var t Trideni
	cena, err := k.zavolej(ctx, systemPrevod, b.String(), "karta", schemaKarty, 32000, &t)
	return &t, cena, err
}

// NaKartu reads the transcript into a card: Roztrid, then Sestav.
func (k *Klient) NaKartu(ctx context.Context, p *Prepis, hlavickaZ *karta.Karta) (*Karta, error) {
	t, cena, err := k.Roztrid(ctx, p)
	if err != nil {
		return nil, err
	}
	out, err := Sestav(p, t, hlavickaZ)
	if err != nil {
		return nil, err
	}
	out.Prevod.ModelPrevodu = k.Model
	out.Prevod.CenaUSD = p.Cena.USD + cena.USD
	return out, nil
}

type zdrojRadku struct {
	list  *List
	radek *Radek
	id    string
}

var (
	hhmm = regexp.MustCompile(`^\d{1,2}:\d{2}$`)
	// Times written 8.00 or 8,00 on paper.
	oddelovac = strings.NewReplacer(".", ":", ",", ":")
)

// Sestav builds the card from a transcript and the model's classification. The
// header comes from hlavickaZ when given (scoring against the organisers' cards),
// else from the sheet header. It never fails on a bad classification: rows the
// model skipped or used twice go in on their own and are listed in ke_kontrole.
func Sestav(p *Prepis, t *Trideni, hlavickaZ *karta.Karta) (*Karta, error) {
	radky := map[string]zdrojRadku{}
	var poradi []string
	for li := range p.Listy {
		l := &p.Listy[li]
		for ri := range l.Radky {
			id := radekID(li+1, ri+1)
			radky[id] = zdrojRadku{l, &l.Radky[ri], id}
			poradi = append(poradi, id)
		}
	}
	cas := func(id string) (time.Time, error) {
		z := radky[id]
		return time.ParseInLocation("2006-01-02 15:04", z.list.Datum+" "+fmt.Sprintf("%05s", oddelovac.Replace(strings.TrimSpace(z.radek.Cas))), prague)
	}
	// The same day's clock time, or the next day's when it is clearly before t
	// ("odvoz v 7:00" written at 22:00 means tomorrow).
	pozdeji := func(t time.Time, h string) (time.Time, bool) {
		if !hhmm.MatchString(h) {
			return time.Time{}, false
		}
		v, err := time.ParseInLocation("2006-01-02 15:04", t.Format("2006-01-02")+" "+fmt.Sprintf("%05s", h), prague)
		if err != nil {
			return time.Time{}, false
		}
		if v.Before(t.Add(-time.Hour)) {
			v = v.AddDate(0, 0, 1)
		}
		return v, true
	}
	for _, id := range poradi {
		if _, err := cas(id); err != nil {
			return nil, fmt.Errorf("row %s: time %q on %q: %w", id, radky[id].radek.Cas, radky[id].list.Datum, err)
		}
	}
	casOK := func(id string) time.Time { c, _ := cas(id); return c }

	kontrola := slices.Clone(t.KeKontrole)
	pouzite := map[string]bool{}
	for _, id := range poradi {
		if radky[id].radek.CelyRadekPreskrtnut {
			pouzite[id] = true
			kontrola = append(kontrola, Kontrola{Radek: id, Proc: "celý řádek je přeškrtnutý, do karty nešel"})
		}
	}
	vezmi := func(id, druh string) bool {
		z, ok := radky[id]
		switch {
		case !ok || z.list.Druh != druh:
			kontrola = append(kontrola, Kontrola{Radek: id, Proc: "model odkázal na neznámý řádek (" + druh + ")"})
			return false
		case pouzite[id]:
			kontrola = append(kontrola, Kontrola{Radek: id, Proc: "řádek zařazen dvakrát, použit jen poprvé"})
			return false
		}
		pouzite[id] = true
		return true
	}
	puvod := map[string][]string{}

	// Ordinances in row order.
	type ord struct {
		o        karta.Ordinace
		radek    string
		ukoncuje []string
	}
	var ords []ord
	tOrd := slices.Clone(t.Ordinace)
	slices.SortStableFunc(tOrd, func(a, b TridenaOrdinace) int {
		return cmp.Compare(slices.Index(poradi, a.Radek), slices.Index(poradi, b.Radek))
	})
	for _, m := range tOrd {
		if !vezmi(m.Radek, "ordinace") {
			continue
		}
		r := radky[m.Radek].radek
		od := casOK(m.Radek)
		if v, ok := pozdeji(od, m.PlatiOd); ok && v.After(od) {
			od = v
		}
		o := karta.Ordinace{Typ: m.Typ, Kod: m.Kod, Nazev: m.Nazev, Detail: m.Detail,
			PlatnostOd: karta.NewCas(od), Ordinoval: ordinovalZ(r.Podpis), ZnamoOd: karta.NewCas(casOK(m.Radek))}
		if m.Lek != nil {
			o.Zarazeni, o.Cesta, o.Davkovani, o.Ucel, o.Stav = m.Lek.Zarazeni, m.Lek.Cesta, m.Lek.Davkovani, m.Lek.Ucel, m.Lek.Stav
		}
		if m.Jednorazove {
			do := o.PlatnostOd
			o.PlatnostDo = &do
		}
		ords = append(ords, ord{o, m.Radek, m.Ukoncuje})
	}

	// Events.
	type udal struct {
		u     karta.Udalost
		radky []string
	}
	var udals []udal
	for _, m := range t.Udalosti {
		var hist []karta.HistorieZaznam
		var rs []string
		for _, h := range m.Historie {
			if !vezmi(h.Radek, "dekurz") {
				continue
			}
			c := casOK(h.Radek)
			z := karta.HistorieZaznam{Stav: h.Stav, Cas: karta.NewCas(c), Zapis: radky[h.Radek].radek.Plny}
			if h.CasVysetreni == "nepotvrzen" {
				z.CasVysetreni = karta.VolitelnyCas{Uveden: true}
			} else if v, ok := pozdeji(c, h.CasVysetreni); ok {
				vc := karta.NewCas(v)
				z.CasVysetreni = karta.VolitelnyCas{Uveden: true, Cas: &vc}
			}
			hist = append(hist, z)
			rs = append(rs, h.Radek)
		}
		if len(hist) == 0 {
			continue
		}
		// History in time order, rows with it.
		idx := make([]int, len(hist))
		for i := range idx {
			idx[i] = i
		}
		slices.SortStableFunc(idx, func(a, b int) int { return hist[a].Cas.T().Compare(hist[b].Cas.T()) })
		u := karta.Udalost{Typ: m.Typ, Nazev: m.Nazev, Sdeleni: m.Sdeleni}
		if m.Kontrast != nil {
			u.Kontrast = *m.Kontrast
		}
		var rsSerazene []string
		for _, i := range idx {
			u.Historie = append(u.Historie, hist[i])
			rsSerazene = append(rsSerazene, rs[i])
		}
		if u.Sdeleni == karta.PoUvolneniLekarem {
			u.UvolnenoOd = nil // hidden until a doctor releases it in a new card version
		}
		udals = append(udals, udal{u, rsSerazene})
	}

	// Rows the model left out still go in, each on its own, flagged.
	for _, id := range poradi {
		if pouzite[id] {
			continue
		}
		z := radky[id]
		kontrola = append(kontrola, Kontrola{Radek: id, Proc: "model řádek nezařadil, vložen samostatně"})
		c := karta.NewCas(casOK(id))
		if z.list.Druh == "ordinace" {
			ords = append(ords, ord{o: karta.Ordinace{Typ: "jine", Nazev: z.radek.Plny, PlatnostOd: c,
				Ordinoval: ordinovalZ(z.radek.Podpis), ZnamoOd: c}, radek: id})
		} else {
			udals = append(udals, udal{karta.Udalost{Typ: "jine", Nazev: zkrat(z.radek.Plny, 60), Sdeleni: karta.AzPoOsobnimSdeleni,
				Historie: []karta.HistorieZaznam{{Stav: "dokonceno", Cas: c, Zapis: z.radek.Plny}}}, []string{id}})
		}
	}

	// Ids, and ordinances ended by later ones.
	slices.SortStableFunc(ords, func(a, b ord) int { return cmp.Compare(slices.Index(poradi, a.radek), slices.Index(poradi, b.radek)) })
	oidRadku := map[string]int{}
	for i := range ords {
		ords[i].o.ID = fmt.Sprintf("O%02d", i+1)
		oidRadku[ords[i].radek] = i
		puvod[ords[i].o.ID] = []string{ords[i].radek}
	}
	for _, o := range ords {
		for _, rid := range o.ukoncuje {
			j, ok := oidRadku[rid]
			if !ok {
				continue
			}
			cil := &ords[j].o
			od := o.o.PlatnostOd
			if !cil.PlatnostOd.T().After(od.T()) && (cil.PlatnostDo == nil || cil.PlatnostDo.T().After(od.T())) {
				cil.PlatnostDo = &od
			}
		}
	}
	slices.SortStableFunc(udals, func(a, b udal) int { return a.u.Historie[0].Cas.T().Compare(b.u.Historie[0].Cas.T()) })
	k := &karta.Karta{VerzeFormatu: "0.1", Ordinace: []karta.Ordinace{}, Udalosti: []karta.Udalost{},
		Vysledky: []karta.Vysledek{}, Pomucky: []karta.Pomucka{}}
	pravda := true
	k.FiktivniData = &pravda
	for _, o := range ords {
		k.Ordinace = append(k.Ordinace, o.o)
	}
	for i, u := range udals {
		u.u.ID = fmt.Sprintf("U%02d", i+1)
		puvod[u.u.ID] = u.radky
		k.Udalosti = append(k.Udalosti, u.u)
	}

	// Header.
	var prvni time.Time
	k.Dny = map[string]string{}
	for _, id := range poradi {
		if radky[id].radek.CelyRadekPreskrtnut {
			continue
		}
		c := casOK(id)
		if prvni.IsZero() || c.Before(prvni) {
			prvni = c
		}
		k.Dny[c.Format("2006-01-02")] = c.Format("2. 1. 2006")
	}
	if hlavickaZ != nil {
		k.Pacient, k.Hospitalizace = hlavickaZ.Pacient, hlavickaZ.Hospitalizace
		k.Hospitalizace.PracovniDiagnoza = nil
	} else {
		h := p.Hlavicka
		if h == nil {
			h = &Hlavicka{}
		}
		k.Pacient = karta.Pacient{ID: p.Pacient, Jmeno: h.Jmeno, Vek: h.Vek, Pohlavi: h.Pohlavi, Jazyk: "cs",
			Alergie: cmp.Or(h.Alergie, "neuvedeno"), ZnamoOd: karta.NewCas(prvni)}
		pokoj := cmp.Or(h.Pokoj, "?")
		k.Hospitalizace = karta.Hospitalizace{Pracoviste: cmp.Or(h.Pracoviste, "Chirurgická klinika"),
			Oddeleni: cmp.Or(h.Oddeleni, "standardní lůžkové oddělení") + ", pokoj " + pokoj}
		for _, u := range k.Udalosti {
			if (u.Typ == "presun" || u.Typ == "prijem") && strings.Contains(strings.ToLower(u.Historie[0].Zapis), "přijat") {
				k.Hospitalizace.Prijeti = u.Historie[0].Cas.String()
				break
			}
		}
	}
	if t.VstupniObtize != nil {
		k.Hospitalizace.VstupniObtize = *t.VstupniObtize
	}
	if d := t.Diagnoza; d != nil {
		if _, ok := radky[d.Radek]; ok {
			k.Hospitalizace.PracovniDiagnoza = &karta.Diagnoza{Text: d.Text, Sdeleni: d.Sdeleni, ZnamoOd: karta.NewCas(casOK(d.Radek))}
		}
	}

	// What the nurse should look at.
	polozka := map[string]string{}
	for id, rs := range puvod {
		for _, r := range rs {
			polozka[r] = id
		}
	}
	for i := range kontrola {
		kontrola[i].ID = polozka[kontrola[i].Radek]
	}
	var nejiste []Nejiste
	for _, id := range poradi {
		if slova := radky[id].radek.Nejiste; len(slova) > 0 && polozka[id] != "" {
			nejiste = append(nejiste, Nejiste{ID: polozka[id], Radek: id, Slova: slova})
		}
	}
	rl := map[string]RadekListu{}
	for _, id := range poradi {
		z := radky[id]
		rl[id] = RadekListu{List: z.list.List, Druh: z.list.Druh, Foto: z.list.Foto, FotoIndex: z.list.FotoIndex,
			Cas: z.radek.Cas, Napsano: z.radek.Napsano}
	}
	if kontrola == nil {
		kontrola = []Kontrola{}
	}
	if nejiste == nil {
		nejiste = []Nejiste{}
	}
	return &Karta{Karta: k, Prevod: Prevod{ModelPrepisu: p.Model, Radky: rl, Puvod: puvod, KeKontrole: kontrola, Nejiste: nejiste}}, nil
}

func ordinovalZ(podpis string) string {
	if o, ok := ordinoval[podpis]; ok {
		return o
	}
	return podpis
}

func zkrat(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// JSON is the card as POST /api/karty takes it.
func (k *Karta) JSON() ([]byte, error) { return json.MarshalIndent(k, "", "  ") }
