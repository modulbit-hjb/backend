package rukopis

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"sync"

	"golang.org/x/sync/errgroup"
)

// VerzePromptu changes whenever a prompt or schema changes, so cached sheets
// (cmd/rukopis -cache) are read again.
const VerzePromptu = "3"

// Prepis has the shape of the organisers' *_rukopis_prepis.json ("zdroj" aside,
// which only the card knows), so the scripts that score it read both.
type Prepis struct {
	Pacient  string    `json:"pacient"`
	Hlavicka *Hlavicka `json:"hlavicka,omitempty"`
	Model    string    `json:"model,omitempty"`
	Cena     Cena      `json:"cena"`
	Listy    []List    `json:"listy"`
}

type List struct {
	List  int    `json:"list"`
	Druh  string `json:"druh"` // ordinace | dekurz
	Datum string `json:"datum"`
	// Foto is the upload's file name, FotoIndex its 1-based position in the upload.
	Foto      string  `json:"foto,omitempty"`
	FotoIndex int     `json:"foto_index,omitempty"`
	Radky     []Radek `json:"radky"`
}

type Radek struct {
	Cas                 string   `json:"cas"`
	Napsano             string   `json:"napsano"`
	Plny                string   `json:"plny"`
	Podpis              string   `json:"podpis"`
	Pisatel             string   `json:"pisatel"`
	Preskrtnuto         []string `json:"preskrtnuto,omitempty"`
	CelyRadekPreskrtnut bool     `json:"cely_radek_preskrtnut,omitempty"`
	Nejiste             []string `json:"nejiste,omitempty"`
}

type Hlavicka struct {
	Jmeno      string `json:"jmeno"`
	Vek        int    `json:"vek"`
	Pohlavi    string `json:"pohlavi"`
	Pokoj      string `json:"pokoj"`
	Alergie    string `json:"alergie"`
	Pracoviste string `json:"pracoviste"`
	Oddeleni   string `json:"oddeleni"`
}

// Foto is one uploaded sheet, already passed through PripravFoto.
type Foto struct {
	Nazev string
	Data  []byte
	Typ   string
}

// PrectenyList is what the model returns for one sheet.
type PrectenyList struct {
	CisloListu int      `json:"cislo_listu"`
	Druh       string   `json:"druh"`
	Datum      string   `json:"datum"`
	PacientID  string   `json:"pacient_id"`
	Hlavicka   Hlavicka `json:"hlavicka"`
	Radky      []Radek  `json:"radky"`
}

var schemaListu = obj(map[string]any{
	"cislo_listu": map[string]any{"type": "integer", "description": "'List č.' z hlavičky."},
	"druh":        enum("ordinace", "dekurz"),
	"datum":       s("Datum z hlavičky, YYYY-MM-DD."),
	"pacient_id":  s("ID z rámečku vpravo nahoře, např. FIKT-006."),
	"hlavicka": obj(map[string]any{
		"jmeno":      s("Jméno a příjmení z rámečku vpravo nahoře, normálně velkými a malými písmeny (Karel Dušek)."),
		"vek":        map[string]any{"type": "integer"},
		"pohlavi":    enum("muž", "žena"),
		"pokoj":      s("Číslo pokoje."),
		"alergie":    s("Text za 'alergie:', nebo 'neudává'."),
		"pracoviste": s("Klinika vlevo nahoře, např. 'Chirurgická klinika'."),
		"oddeleni":   s("Oddělení pod klinikou malými písmeny, např. 'standardní lůžkové oddělení'."),
	}),
	"radky": pole(obj(map[string]any{
		"cas":                   s("Čas z levého sloupce, HH:MM (např. 09:05)."),
		"napsano":               s("Přesně co je napsáno, se zkratkami, bez přeškrtnutých útržků."),
		"plny":                  s("Plné znění: zkratky rozepsané, jinak stejný text."),
		"podpis":                s("Popisek nad podpisem v pravém sloupci (např. 'lékař', 'sestra', 'odd.', 'chir.')."),
		"pisatel":               enum("lekar", "sestra", "anest"),
		"preskrtnuto":           pole(s("Přeškrtnutý útržek (začátek slova, který pisatel škrtl a napsal znovu).")),
		"cely_radek_preskrtnut": map[string]any{"type": "boolean", "description": "True, když je přeškrtnutý celý záznam (neplatí)."},
		"nejiste":               pole(s("Slovo nebo číslo, které nejde spolehlivě přečíst.")),
	})),
})

const systemOCR = `Přepisuješ fotky ručně psaných listů z chirurgického oddělení (smyšlení pacienti, soutěžní data).
List je buď ORDINACE (lékařské ordinace), nebo DEKURZ (průběh hospitalizace). Tabulka má sloupce Čas, Záznam/Ordinace, Podpis.

Pravidla:
- Jeden řádek tabulky = jeden záznam v pořadí shora dolů. Víc řádků textu v jedné buňce je jeden záznam.
- "napsano": doslova, včetně zkratek, interpunkce a velkých/malých písmen. Násobení piš "×" (2×, 1×), pomlčku mezi slovy "–".
  Přeškrtnuté útržky do "napsano" nedávej, patří do "preskrtnuto".
- "plny": stejný text, jen zkratky rozepsané do plných slov ve správném pádě. Nic nepřidávej, nevynechávej ani nepřeformulovávej.
  Věta začíná velkým písmenem i tam, kde zkratka na papíře začíná malým (pac. → Pacient, op. → Operace).
  Rozepisuj takto:
    op. = operace/operační, pac. = pacient/pacientka, p.o. = ústy, i.v. = do žíly, odd. = oddělení, pok. = pokoj,
    KO = krevní obraz, TT = teplota, TK = krevní tlak, sTK = systolický tlak, koag. = srážlivost,
    biochem. = biochemie, vyš. = vyšetření, kontr. = kontrola, předl. = předloktí, l./pr. = levé/pravé,
    h = hodin (po 6 h = po 6 hodinách), min = minut, max. = nejvýše, nejdř. = nejdříve, anest. = anesteziolog,
    tbl = tablety, j = jednotek, TT 38 °C = teplota 38 °C.
  Názvy léků, dávky, čísla, "×" a zkratky vyšetření (CT, RTG, EKG, CRP, ERCP, JIP, 18G) nech, jak jsou.
- "podpis": popisek nad klikyhákem v pravém sloupci, ve spisovném tvaru s diakritikou. Obvyklé: "lékař", "sestra",
  "operatér", "anest.", "odd.", "chir.", "chir. amb.", "JIP", "GE" (gastroenterolog), "vizita". Víc popisků spoj čárkou.
- "pisatel": "sestra", když popisek je sestra; "anest", když je to anesteziolog; jinak "lekar".
- Pozor na záměny: 0 a O, 1 a 7, 6 a G, 9 a 7. Čas je vždy HH:MM, kanyly se značí 18G/20G.
- Když něco nejde spolehlivě přečíst, napiš nejpravděpodobnější čtení a slovo dej do "nejiste". Nevymýšlej záznamy, které na listu nejsou.
Odpověz jen JSONem podle schématu.`

// PrectiList reads one sheet.
func (k *Klient) PrectiList(ctx context.Context, f Foto) (*PrectenyList, Cena, error) {
	obsah := []any{
		map[string]any{"type": "image_url", "image_url": map[string]any{
			"url": "data:" + f.Typ + ";base64," + base64.StdEncoding.EncodeToString(f.Data)}},
		map[string]any{"type": "text", "text": "Přepiš tento list."},
	}
	var p PrectenyList
	cena, err := k.zavolej(ctx, systemOCR, obsah, "list", schemaListu, 16000, &p)
	if err != nil {
		return nil, cena, fmt.Errorf("%s: %w", f.Nazev, err)
	}
	return &p, cena, nil
}

// Precti reads all sheets in parallel. hotovo (optional) is called after each sheet.
func (k *Klient) Precti(ctx context.Context, fotky []Foto, hotovo func(n int)) (*Prepis, error) {
	return Precti(ctx, fotky, k.PrectiList, k.Model, hotovo)
}

// Ctecka reads one sheet: Klient.PrectiList, or a cache in front of it.
type Ctecka func(context.Context, Foto) (*PrectenyList, Cena, error)

func Precti(ctx context.Context, fotky []Foto, precti Ctecka, model string, hotovo func(n int)) (*Prepis, error) {
	vysledky := make([]*PrectenyList, len(fotky))
	ceny := make([]Cena, len(fotky))
	var mu sync.Mutex
	n := 0
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(6)
	for i, f := range fotky {
		g.Go(func() error {
			p, c, err := precti(gctx, f)
			if err != nil {
				return err
			}
			vysledky[i], ceny[i] = p, c
			if hotovo != nil {
				mu.Lock()
				n++
				hotovo(n)
				mu.Unlock()
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	out := &Prepis{Model: model}
	for i, p := range vysledky {
		out.Cena.Pricti(ceny[i])
		if out.Pacient == "" {
			out.Pacient = p.PacientID
			h := p.Hlavicka
			out.Hlavicka = &h
		}
		out.Listy = append(out.Listy, List{List: p.CisloListu, Druh: p.Druh, Datum: p.Datum,
			Foto: fotky[i].Nazev, FotoIndex: i + 1, Radky: p.Radky})
	}
	// Sheets in their own numbering; photos may come in any order.
	slices.SortStableFunc(out.Listy, func(a, b List) int { return cmp.Compare(a.List, b.List) })
	return out, nil
}
