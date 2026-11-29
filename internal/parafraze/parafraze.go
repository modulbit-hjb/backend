// Package parafraze rewrites the sentences of an approved-style plan for a
// child patient through a language model (OpenRouter), following the child's
// profile (age band, fear of blood and needles, sensitivity, autism).
//
// The model only ever sees the plan sentences, never the card, so data that
// the plan does not show (az_po_osobnim_sdeleni, unknown times) cannot leak
// into the paraphrase. Every answer is checked here (Zkontroluj) against the
// hard rules; a sentence that fails keeps its original text. The nurse
// approves the child texts together with the plan.
package parafraze

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modulbit-hjb/backend/internal/rukopis"
)

// Príznaky profilu, které zadává sestra.
const (
	StrachKrev = "strach_krev" // bojí se krve a jehel
	Citlivy    = "citlivy"     // citlivé, úzkostné dítě
	Autismus   = "autismus"    // porucha autistického spektra
)

var Priznaky = []string{StrachKrev, Citlivy, Autismus}

func PlatnyPriznak(p string) bool { return slices.Contains(Priznaky, p) }

// Profil is what the paraphrase depends on.
type Profil struct {
	Vek      int      // 0 = not known
	Priznaky []string // subset of Priznaky
}

// Pasmo is the age band the wording follows.
func (p Profil) Pasmo() string {
	switch {
	case p.Vek > 0 && p.Vek <= 6:
		return "do6"
	case p.Vek >= 13:
		return "13-17"
	default:
		return "7-12"
	}
}

// Klic identifies the profile for caching: same band and flags, same text.
func (p Profil) Klic() string {
	f := slices.Clone(p.Priznaky)
	slices.Sort(f)
	return p.Pasmo() + "|" + strings.Join(slices.Compact(f), ",")
}

func (p Profil) ma(priznak string) bool { return slices.Contains(p.Priznaky, priznak) }

// Veta is one plan sentence to rewrite.
type Veta struct {
	Oblast string `json:"oblast"`
	Stav   string `json:"stav"`
	Text   string `json:"text"`
}

// Hash keys the cache: the same sentence in the same area and state.
func (v Veta) Hash() string {
	h := sha256.Sum256([]byte(v.Oblast + "\x00" + v.Stav + "\x00" + v.Text))
	return hex.EncodeToString(h[:])
}

// Vysledek is the paraphrase of one sentence. Empty Text = keep the original
// (Chyba says why).
type Vysledek struct {
	Text       string
	Jednodussi []string
	Chyba      string
}

// Model is the OpenRouter client (rukopis.Klient).
type Model interface {
	JSON(ctx context.Context, system string, uzivatel any, nazev string, schema map[string]any, maxTokens int, out any) (rukopis.Cena, error)
}

const (
	davka = 20 // sentences per request
	// maxTokens covers the reasoning tokens too: a batch of 20 plan sentences
	// took 6000–7000 completion tokens with anthropic/claude-haiku-5.5.
	maxTokens = 16000
)

// Parafrazuj rewrites vety for the profile. The error is set only when no
// batch reached the model; a failed batch leaves its sentences with
// Vysledek.Chyba, like a sentence that broke a rule.
func Parafrazuj(ctx context.Context, m Model, p Profil, vety []Veta) ([]Vysledek, error) {
	out := make([]Vysledek, len(vety))
	var posledni error
	uspech := false
	for zacatek := 0; zacatek < len(vety); zacatek += davka {
		konec := min(zacatek+davka, len(vety))
		if err := parafrazujDavku(ctx, m, p, vety[zacatek:konec], out[zacatek:konec]); err != nil {
			posledni = err
			for i := zacatek; i < konec; i++ {
				out[i] = Vysledek{Chyba: err.Error()}
			}
			continue
		}
		uspech = true
	}
	if !uspech && posledni != nil {
		return nil, posledni
	}
	return out, nil
}

type vstupVety struct {
	ID     string `json:"id"`
	Oblast string `json:"oblast"`
	Stav   string `json:"stav"`
	Text   string `json:"text"`
}

type odpoved struct {
	Vety []struct {
		ID         string `json:"id"`
		Text       string `json:"text"`
		Jednodussi string `json:"jednodussi"`
	} `json:"vety"`
}

var schema = map[string]any{
	"type": "object", "additionalProperties": false, "required": []string{"vety"},
	"properties": map[string]any{
		"vety": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"id", "jednodussi", "text"},
				"properties": map[string]any{
					"id":         map[string]any{"type": "string", "description": "id věty ze vstupu"},
					"text":       map[string]any{"type": "string", "description": "věta přepsaná pro dítě"},
					"jednodussi": map[string]any{"type": "string", "description": "ještě kratší a jednodušší verze téhož"},
				},
			},
		},
	},
}

func parafrazujDavku(ctx context.Context, m Model, p Profil, vety []Veta, out []Vysledek) error {
	vstup := make([]vstupVety, len(vety))
	for i, v := range vety {
		vstup[i] = vstupVety{ID: strconv.Itoa(i + 1), Oblast: v.Oblast, Stav: v.Stav, Text: v.Text}
	}
	var o odpoved
	if _, err := m.JSON(ctx, Prompt(p), uzivatel(vstup), "detske_vety", schema, maxTokens, &o); err != nil {
		return err
	}
	for i := range out {
		out[i].Chyba = "model větu nevrátil"
	}
	for _, r := range o.Vety {
		i, err := strconv.Atoi(r.ID)
		if err != nil || i < 1 || i > len(vety) || out[i-1].Text != "" {
			continue
		}
		v := vety[i-1]
		text := strings.TrimSpace(r.Text)
		if err := Zkontroluj(v, text, p); err != nil {
			out[i-1] = Vysledek{Chyba: err.Error()}
			continue
		}
		res := Vysledek{Text: text, Jednodussi: []string{}}
		if j := strings.TrimSpace(r.Jednodussi); j != "" && j != text && Zkontroluj(v, j, p) == nil {
			res.Jednodussi = []string{j}
		}
		out[i-1] = res
	}
	return nil
}

func uzivatel(vety []vstupVety) string {
	var b strings.Builder
	b.WriteString("Přepiš tyto věty z plánu dne pro dítě. Vrať každou větu se stejným id.\n\n")
	for _, v := range vety {
		fmt.Fprintf(&b, "id %s | oblast %s | stav %s\n%s\n\n", v.ID, v.Oblast, nebo(v.Stav, "-"), v.Text)
	}
	return b.String()
}

func nebo(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Prompt is the system prompt for the profile.
func Prompt(p Profil) string {
	var b strings.Builder
	b.WriteString(`Přepisuješ věty z denního plánu dětského pacienta v nemocnici (chirurgie). Věty schválí zdravotní sestra a dítě si je přečte na tabletu nebo je uslyší nahlas. Každou větu přepiš zvlášť, česky.

Tvrdá pravidla (porušení je vážná chyba):
1. Nic nepřidávej. Žádný čas, den, číslo, dávku, lék, vyšetření, diagnózu, důvod ani slib, který ve větě není. Nehádej, co se bude dít.
2. Nic důležitého nevynechej: co se stane, kdy (jen když to věta říká) a co má dítě dělat.
3. Čísla a časy opiš přesně, číslicemi, tak jak jsou ve větě. Nepiš čísla slovy a nepřidávej nová.
4. Jídlo a pití (oblast jidlo_piti) je bezpečnostní údaj. Když věta říká, že se nesmí jíst nebo pít, řekni to jasně a přímo (například „Teď nic nejez a nepij.“). Když věta říká, ať se zeptá sestry, řekni to taky. Nikdy nenapiš, že dítě smí jíst nebo pít, když to věta výslovně neříká.
5. Když věta říká, že se ještě nerozhodlo, že něco ještě nevíme nebo že čas není jistý, řekni to taky (například „Ještě se nerozhodlo, jestli…“, „Zatím nevíme…“).
6. Neslibuj, že to nebude bolet nebo že se nic nestane. Nestraš a nepoužívej drastická slova.
7. Tykej. Krátké věty, běžná slova, žádná latina, odborné výrazy ani zkratky. Když název léku nebo vyšetření dítěti nic neřekne, popiš jednoduše, co to je, ale jen tak, jak to plyne z věty.
8. „text“ má nejvýš 3 krátké věty. „jednodussi“ je jedna ještě kratší věta se stejným obsahem (stejná pravidla).
`)
	b.WriteString("\nDítě:\n")
	switch p.Pasmo() {
	case "do6":
		b.WriteString("- Je mu nejvýš 6 let. Úplně jednoduchá slova, věty do 8 slov. Sestru můžeš nazvat „sestřička“.\n")
	case "13-17":
		b.WriteString("- Je mu 13 až 17 let. Mluv s respektem, ne dětinsky, ale jednoduše a bez odborných slov. Žádné zdrobněliny.\n")
	default:
		b.WriteString("- Je mu 7 až 12 let. Jednoduchá slova, věty do 12 slov. Sestru můžeš nazvat „sestřička“.\n")
	}
	if p.ma(StrachKrev) {
		b.WriteString("- Bojí se krve a jehel. Nepoužívej slova krev, jehla, píchnutí, injekce, kanyla, řez ani rána. Řekni pravdivě a klidně, co se stane, jinými slovy (například „sestřička ti vezme z ruky malý vzorek“, „tenká hadička v ruce“). U toho můžeš dodat, že se smí dívat jinam a pomalu dýchat.\n")
	}
	if p.ma(Citlivy) {
		b.WriteString("- Je citlivé a snadno se poleká. Mluv klidně a laskavě. Vyhni se slovům jako řezat, bolest, nebezpečí, komplikace. Nic nezamlčuj, jen to řekni jemně. Můžeš dodat „Když se budeš bát, řekni to sestře.“\n")
	}
	if p.ma(Autismus) {
		b.WriteString("- Má poruchu autistického spektra. Piš doslovně a konkrétně: bez přirovnání, metafor, nadsázky, vtipů a zdrobnělin (sestra je „sestra“). Jedna informace na větu, v pořadí, jak jdou po sobě („Nejdřív… Potom…“). Pro stejnou věc vždy stejné slovo. „Možná“ nebo „asi“ jen když to věta sama říká; pak přesně řekni, co se ještě neví.\n")
	}
	return b.String()
}

// Hard-rule checks on a paraphrase of v. They are deliberately strict: a
// rejected sentence falls back to the original approved text.
var (
	reCislo = regexp.MustCompile(`\d+`)
	// Units (any ending) and number words (whole words only, so „jednoduše“ passes).
	reCisloSlovy = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:(hodin|minut|tablet|kapk|dávk|půlnoc|poledn)\p{L}*|(jedna|jeden|jedno|jednu|dva|dvě|tři|čtyři|pět|šest|sedm|osm|devět|deset|jedenáct|dvanáct|dvacet|třicet|půl|čtvrt|mg|ml)(?:[^\p{L}]|$))`)
	reSlib       = regexp.MustCompile(`(?i)nebude to bolet|nebolí|nic se ti nestane|nic se nestane`)
	reNejistota  = regexp.MustCompile(`(?i)nevíme|nerozhod|nevíte|není jist|zatím není|neví`)
	reNejistotaD = regexp.MustCompile(`(?i)nevíme|neví|nerozhod|není jist|není jasn|zatím není`)
	reSestra     = regexp.MustCompile(`(?i)zeptejte se|sestr`)
	reSestraD    = regexp.MustCompile(`(?i)zeptej|sestr`)
	reNejist     = regexp.MustCompile(`(?i)nesmíš|nejez|nepij|nalačno|nic nej|nemůžeš jíst|nemůžeš pít|jíst zatím ne`)
	reSmiJist    = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(můžeš|smíš|můžete|smíte)\s+(jíst|se najíst|něco sníst)`) // whole words: „nesmíš jíst“ is no permission
	reOtazka     = regexp.MustCompile(`(?i)(co|jestli|zda|kdy|než)\s+(můžeš|smíš|můžete|smíte)\s+(jíst|se najíst|něco sníst)`)
	reKrev       = regexp.MustCompile(`(?i)krev|krve|krví|jehl|píchn|injekc|kanyl|řez|říznout|(?:^|[^\p{L}])rán[aěuy]`)
)

// Zkontroluj says why a paraphrase breaks the rules, nil when it is fine.
func Zkontroluj(v Veta, text string, p Profil) error {
	if text == "" {
		return errors.New("prázdný text")
	}
	if utf8.RuneCountInString(text) > 3*utf8.RuneCountInString(v.Text)+160 {
		return errors.New("text je moc dlouhý")
	}
	zdroj := strings.ToLower(v.Text)
	cisla := map[string]bool{}
	for _, c := range reCislo.FindAllString(v.Text, -1) {
		cisla[strings.TrimLeft(c, "0")] = true
	}
	for _, c := range reCislo.FindAllString(text, -1) {
		if !cisla[strings.TrimLeft(c, "0")] {
			return fmt.Errorf("číslo %s není v původní větě", c)
		}
	}
	for _, m := range reCisloSlovy.FindAllStringSubmatch(text, -1) {
		if slovo := strings.ToLower(m[1] + m[2]); !strings.Contains(zdroj, slovo) {
			return fmt.Errorf("„%s“ není v původní větě", slovo)
		}
	}
	if reSlib.MatchString(text) {
		return errors.New("slibuje, že to nebude bolet")
	}
	if reNejistota.MatchString(v.Text) && !reNejistotaD.MatchString(text) {
		return errors.New("neříká, že se ještě nerozhodlo / nevíme")
	}
	if reSestra.MatchString(v.Text) && strings.Contains(zdroj, "zeptejte") && !reSestraD.MatchString(text) {
		return errors.New("neříká, ať se zeptá sestry")
	}
	if v.Oblast == "jidlo_piti" {
		switch v.Stav {
		case "ne", "nevime":
			if !reNejist.MatchString(text) {
				return errors.New("neříká jasně, že nesmí jíst")
			}
		case "zeptat_se":
			if !reSestraD.MatchString(text) {
				return errors.New("neříká, ať se na jídlo zeptá sestry")
			}
		}
		// „Zeptej se, co smíš jíst“ is a question, not permission.
		if v.Stav != "ano" && reSmiJist.MatchString(reOtazka.ReplaceAllString(text, "")) {
			return errors.New("říká, že smí jíst nebo pít")
		}
	}
	if p.ma(StrachKrev) && reKrev.MatchString(text) {
		return errors.New("obsahuje slovo, kterého se dítě bojí")
	}
	return nil
}
