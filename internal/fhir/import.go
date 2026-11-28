package fhir

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
)

// Import converts a FHIR R4 Bundle with one patient to a card. The card is
// not validated here; the caller marshals it and runs karta.Parse as for any
// upload. Warnings list fallbacks and skipped resources; errors (a
// *karta.ChybaValidace) are things no card can be made without.
func Import(data []byte) (*karta.Karta, []string, error) {
	var b Bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, nil, &karta.ChybaValidace{Chyby: []string{"fhir: " + err.Error()}}
	}
	if b.ResourceType != "Bundle" {
		return nil, nil, &karta.ChybaValidace{Chyby: []string{fmt.Sprintf("fhir: expected a Bundle, got resourceType %q", b.ResourceType)}}
	}
	im := importer{
		b: &b, idx: map[string]*Resource{}, pouzite: map[*Resource]bool{},
		ids: map[string]bool{}, vychozi: map[string]int{}, preskoceno: map[string]int{},
	}
	if err := im.nacti(); err != nil {
		return nil, nil, err
	}
	k := im.karta()
	if len(im.chyby) > 0 {
		return nil, im.varovani(), &karta.ChybaValidace{Chyby: im.chyby}
	}
	return k, im.varovani(), nil
}

// odSestry tells a resource this app wrote for a nurse-entered record: its
// card item id is S01, S02… (karta.Parse rejects such ids in a card).
func odSestry(r *Resource) bool {
	for _, i := range r.Identifier {
		if i.System == SysPolozka && len(i.Value) > 1 && i.Value[0] == 'S' && i.Value[1] >= '0' && i.Value[1] <= '9' {
			return true
		}
	}
	return false
}

// IsFHIR tells a FHIR resource from a card: cards have no resourceType.
func IsFHIR(data []byte) bool {
	var h struct {
		ResourceType string `json:"resourceType"`
	}
	return json.Unmarshal(data, &h) == nil && h.ResourceType != ""
}

type importer struct {
	b       *Bundle
	vse     []*Resource // in Bundle order
	idx     map[string]*Resource
	pouzite map[*Resource]bool // Observations/Devices consumed by a report/statement
	ids     map[string]bool
	pac     *Resource

	chyby      []string
	ostatni    []string
	vychozi    map[string]int // fallback description → count
	preskoceno map[string]int // resourceType (reason) → count
}

var znameTypy = map[string]bool{
	"Patient": true, "Encounter": true, "Condition": true, "AllergyIntolerance": true,
	"MedicationStatement": true, "MedicationRequest": true, "Medication": true,
	"NutritionOrder": true, "ServiceRequest": true, "Task": true, "Procedure": true,
	"DiagnosticReport": true, "Observation": true, "Device": true, "DeviceUseStatement": true,
}

func (im *importer) nacti() error {
	var chyby []string
	for i, e := range im.b.Entry {
		var h struct {
			ResourceType string `json:"resourceType"`
		}
		if err := json.Unmarshal(e.Resource, &h); err != nil || h.ResourceType == "" {
			chyby = append(chyby, fmt.Sprintf("fhir: entry[%d]: not a resource", i))
			continue
		}
		if !znameTypy[h.ResourceType] {
			im.preskoceno[h.ResourceType+" (not used by the card)"]++
			continue
		}
		r := &Resource{}
		if err := json.Unmarshal(e.Resource, r); err != nil {
			chyby = append(chyby, fmt.Sprintf("fhir: entry[%d] (%s): %v", i, h.ResourceType, err))
			continue
		}
		im.vse = append(im.vse, r)
		if r.ID != "" {
			im.idx[r.ResourceType+"/"+r.ID] = r
		}
		if e.FullURL != "" {
			im.idx[e.FullURL] = r
		}
	}
	for _, r := range im.vse {
		if r.ResourceType == "Patient" {
			if im.pac != nil {
				chyby = append(chyby, "fhir: more than one Patient; a card describes one patient")
				break
			}
			im.pac = r
		}
	}
	if im.pac == nil {
		chyby = append(chyby, "fhir: no Patient in the Bundle")
	}
	if len(chyby) > 0 {
		return &karta.ChybaValidace{Chyby: chyby}
	}
	return nil
}

func hasCode(cs []Coding, system, code string) bool {
	for _, c := range cs {
		if c.System == system && c.Code == code {
			return true
		}
	}
	return false
}

func (im *importer) najdi(r *Reference) *Resource {
	if r == nil || r.Reference == "" {
		return nil
	}
	if x := im.idx[r.Reference]; x != nil {
		return x
	}
	// Absolute "https://nis.example/fhir/Patient/123" → "Patient/123".
	p := strings.Split(strings.TrimRight(r.Reference, "/"), "/")
	if len(p) >= 2 {
		return im.idx[p[len(p)-2]+"/"+p[len(p)-1]]
	}
	return nil
}

func (im *importer) chyba(r *Resource, format string, a ...any) {
	im.chyby = append(im.chyby, fmt.Sprintf("fhir: %s/%s: %s", r.ResourceType, r.ID, fmt.Sprintf(format, a...)))
}

func (im *importer) varovani() []string {
	out := append([]string(nil), im.ostatni...)
	keys := func(m map[string]int) []string {
		ks := make([]string, 0, len(m))
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return ks
	}
	for _, k := range keys(im.vychozi) {
		out = append(out, fmt.Sprintf("fhir: %d× %s", im.vychozi[k], k))
	}
	for _, k := range keys(im.preskoceno) {
		out = append(out, fmt.Sprintf("fhir: skipped %d× %s", im.preskoceno[k], k))
	}
	return out
}

// cas picks the first non-empty candidate, falling back to meta.lastUpdated
// and Bundle.timestamp. what names the card field for the error.
func (im *importer) cas(r *Resource, what string, kandidati ...string) karta.Cas {
	for _, c := range kandidati {
		if c != "" {
			return karta.CasZ(normCas(c))
		}
	}
	if r.Meta != nil && r.Meta.LastUpdated != "" {
		im.vychozi[what+" taken from meta.lastUpdated"]++
		return karta.CasZ(normCas(r.Meta.LastUpdated))
	}
	if im.b.Timestamp != "" {
		im.vychozi[what+" taken from Bundle.timestamp"]++
		return karta.CasZ(normCas(im.b.Timestamp))
	}
	im.chyba(r, "no time for %s", what)
	return karta.Cas{}
}

func (im *importer) casOpt(kandidati ...string) *karta.Cas {
	for _, c := range kandidati {
		if c != "" {
			k := karta.CasZ(normCas(c))
			return &k
		}
	}
	return nil
}

var prague = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Prague"); err == nil {
		return l
	}
	return time.FixedZone("CET", 3600)
}()

// normCas turns a FHIR date ("2026-11-23", no time) into midnight in Prague;
// other values pass through and karta.Parse reports them if invalid.
func normCas(s string) string {
	if len(s) == 10 {
		if t, err := time.ParseInLocation("2006-01-02", s, prague); err == nil {
			return t.Format(time.RFC3339)
		}
	}
	return s
}

// sdeleni reads the extension or applies the cautious default.
func (im *importer) sdeleni(r *Resource, co, vychozi string) string {
	if s := r.e(extSdeleni); s != "" {
		return s
	}
	im.vychozi[fmt.Sprintf("%s without sdeleni, set to %q", co, vychozi)]++
	return vychozi
}

// polozkaID keeps the card id from our identifier; foreign resources get the
// prefix plus their own id, so a re-import keeps the same ids.
func (im *importer) polozkaID(r *Resource, prefix string) string {
	id := ""
	for _, i := range r.Identifier {
		if i.System == SysPolozka && i.Value != "" {
			id = i.Value
		}
	}
	if id == "" && r.ID != "" {
		id = prefix + "-" + r.ID
	}
	if id == "" {
		id = prefix + strconv.Itoa(len(im.ids)+1)
	}
	for base, n := id, 2; im.ids[id]; n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	im.ids[id] = true
	return id
}

func spoj(sep string, xs []string) string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return strings.Join(out, sep)
}

func popisy(cs []CodeableConcept) []string {
	var out []string
	for i := range cs {
		out = append(out, cs[i].popis())
	}
	return out
}

func noty(ns []Annotation) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Text)
	}
	return spoj("\n", out)
}

func (r *Reference) disp() string {
	if r == nil {
		return ""
	}
	return r.Display
}

func (p *Period) start() string {
	if p == nil {
		return ""
	}
	return p.Start
}

func (p *Period) end() string {
	if p == nil {
		return ""
	}
	return p.End
}

func kodp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// --- the card ---------------------------------------------------------------

func (im *importer) karta() *karta.Karta {
	// Empty lists stay [], as in the sample cards, for the nurse's edit form.
	k := &karta.Karta{
		VerzeFormatu: "0.1", Ordinace: []karta.Ordinace{}, Udalosti: []karta.Udalost{},
		Vysledky: []karta.Vysledek{}, Pomucky: []karta.Pomucka{},
	}
	// On the Bundle in a file; read back from a server only the Patient carries it.
	if im.b.Meta != nil && hasCode(im.b.Meta.Security, sysActReason, "HTEST") ||
		im.pac.Meta != nil && hasCode(im.pac.Meta.Security, sysActReason, "HTEST") {
		t := true
		k.FiktivniData = &t
	}
	im.pacient(k)
	var enc *Resource
	for _, r := range im.vse {
		if r.ResourceType == "Encounter" {
			if enc == nil || (enc.Status != "in-progress" && r.Status == "in-progress") {
				enc = r
			}
		}
	}
	if enc != nil {
		im.hospitalizace(k, enc)
	} else {
		im.ostatni = append(im.ostatni, "fhir: no Encounter, hospitalizace is empty")
	}

	for _, r := range im.vse {
		if odSestry(r) {
			continue // a nurse's record (S01…), written back by the app; not card data
		}
		switch r.ResourceType {
		case "Condition":
			im.condition(k, r)
		case "AllergyIntolerance":
			if r.VerificationStatus.kod(sysCondVerStatus) == "entered-in-error" ||
				r.VerificationStatus.kod("http://terminology.hl7.org/CodeSystem/allergyintolerance-verification") == "entered-in-error" {
				continue
			}
			k.Pacient.Alergie = spoj("; ", []string{k.Pacient.Alergie, r.Code.popis()})
		case "MedicationStatement":
			switch r.Status {
			case "completed", "entered-in-error", "stopped", "not-taken":
				continue
			}
			k.Pacient.PravidelneLeky = spoj("; ", []string{k.Pacient.PravidelneLeky, im.lek(r)})
		case "MedicationRequest", "NutritionOrder", "ServiceRequest":
			if o, ok := im.ordinace(r); ok {
				k.Ordinace = append(k.Ordinace, o)
			}
		case "Task", "Procedure":
			if u, ok := im.udalost(r); ok {
				k.Udalosti = append(k.Udalosti, u)
			}
		case "DiagnosticReport":
			if v, ok := im.report(r); ok {
				k.Vysledky = append(k.Vysledky, v)
			}
		case "DeviceUseStatement":
			if p, ok := im.pomucka(r); ok {
				k.Pomucky = append(k.Pomucky, p)
			}
		}
	}
	// Results and devices that no report or statement pointed to.
	for _, r := range im.vse {
		switch {
		case im.pouzite[r]:
		case r.ResourceType == "Observation":
			if v, ok := im.samostatnaObservace(r); ok {
				k.Vysledky = append(k.Vysledky, v)
			}
		case r.ResourceType == "Device" && r.Patient != nil:
			if p, ok := im.samostatneZarizeni(r); ok {
				k.Pomucky = append(k.Pomucky, p)
			}
		}
	}
	return k
}

func (im *importer) pacient(k *karta.Karta) {
	r := im.pac
	p := &k.Pacient
	sh := Shrnuti(r)
	p.ID, p.Jmeno, p.Pohlavi, p.Rocnik = sh.KartaID, sh.Jmeno, sh.Pohlavi, sh.Rocnik
	for _, c := range r.Communication {
		code := c.Language.kod(sysBCP47)
		if code == "" && len(c.Language.Coding) > 0 {
			code = c.Language.Coding[0].Code
		}
		if code != "" && (p.Jazyk == "" || c.Preferred != nil && *c.Preferred) {
			p.Jazyk = code
		}
	}
	p.Komunikace = r.e(extKomunikace)

	var encStart string
	for _, x := range im.vse {
		if x.ResourceType == "Encounter" && x.Period != nil {
			encStart = x.Period.Start
			break
		}
	}
	p.ZnamoOd = im.cas(r, "pacient.znamo_od", r.e(extZnamoOd), encStart)

	if x := najdi(r.Extension, extBase+extVek); x != nil && x.ValueInteger != nil {
		p.Vek = *x.ValueInteger
	} else if v, ok := vek(r.BirthDate, p.ZnamoOd.T()); ok {
		p.Vek = v
		im.vychozi["pacient.vek computed from birthDate"]++
	} else {
		im.ostatni = append(im.ostatni, "fhir: Patient has no birthDate, pacient.vek is 0")
	}
}

// vek is the age at t; a year-only birthDate gives the age at the end of that year.
func vek(birthDate string, t time.Time) (int, bool) {
	if t.IsZero() {
		return 0, false
	}
	if b, err := time.Parse("2006-01-02", birthDate); err == nil {
		v := t.Year() - b.Year()
		if t.YearDay() < b.YearDay() {
			v--
		}
		return v, true
	}
	if len(birthDate) >= 4 {
		if y, err := strconv.Atoi(birthDate[:4]); err == nil {
			return t.Year() - y, true
		}
	}
	return 0, false
}

func (im *importer) hospitalizace(k *karta.Karta, r *Resource) {
	h := &k.Hospitalizace
	h.Pracoviste = r.ServiceProvider.disp()
	if len(r.Location) > 0 {
		h.Oddeleni = r.Location[0].Location.Display
	}
	h.Prijeti = r.e(extPrijeti)
	if h.Prijeti == "" {
		h.Prijeti = normCas(r.Period.start())
	}
	h.VstupniObtize = spoj("; ", popisy(r.ReasonCode))
	h.Operace = r.e(extOperace)
	h.DosavadniPrubeh = r.e(extPrubeh)
	if v := r.e(extVerzeFormatu); v != "" {
		k.VerzeFormatu = v
	}
	k.Varianta = r.e(extVarianta)
	for _, d := range najdiVse(r.Extension, extBase+extDen) {
		datum, popis := najdi(d.Extension, extDenDatum).hodnota(), najdi(d.Extension, extDenPopis).hodnota()
		if datum != "" {
			if k.Dny == nil {
				k.Dny = map[string]string{}
			}
			k.Dny[datum] = popis
		}
	}
}

func (im *importer) condition(k *karta.Karta, r *Resource) {
	switch r.ClinicalStatus.kod(sysCondClinical) {
	case "inactive", "resolved", "remission":
		return
	}
	if r.VerificationStatus.kod(sysCondVerStatus) == "entered-in-error" ||
		r.VerificationStatus.kod(sysCondVerStatus) == "refuted" {
		return
	}
	cat := r.Category.kod(sysCondCategory)
	diagnoza := cat == "encounter-diagnosis" || cat == "" && r.Encounter != nil
	if !diagnoza {
		k.Pacient.ChronickaOnemocneni = append(k.Pacient.ChronickaOnemocneni, r.Code.popis())
		return
	}
	if k.Hospitalizace.PracovniDiagnoza != nil {
		im.preskoceno["Condition (only the first encounter diagnosis becomes pracovni_diagnoza)"]++
		return
	}
	k.Hospitalizace.PracovniDiagnoza = &karta.Diagnoza{
		Text:    r.Code.popis(),
		Sdeleni: im.sdeleni(r, "pracovni_diagnoza", karta.AzPoOsobnimSdeleni),
		ZnamoOd: im.cas(r, "pracovni_diagnoza.znamo_od", r.e(extZnamoOd), r.RecordedDate),
	}
}

// lek is the medication's name, from the concept or the referenced Medication.
func (im *importer) lek(r *Resource) string {
	if s := r.MedicationCodeableConcept.popis(); s != "" {
		return s
	}
	if m := im.najdi(r.MedicationReference); m != nil {
		return m.Code.popis()
	}
	return r.MedicationReference.disp()
}

var stavLeku = map[string]string{"active": "plati", "on-hold": "pozastaveno"}

func (im *importer) ordinace(r *Resource) (karta.Ordinace, bool) {
	o := karta.Ordinace{
		Stav:          r.e(extStavOrdinace),
		Sdeleni:       r.e(extSdeleni),
		UvolnenoOd:    im.casOpt(r.e(extUvolnenoOd)),
		Ucel:          r.e(extUcel),
		Zarazeni:      r.e(extZarazeni),
		PosledniDavka: r.e(extPosledniDavka),
		Cesta:         r.e("cesta"),
		Davkovani:     r.e("davkovani"),
		DuvodStavu:    r.e("duvod-stavu"),
	}
	nase := najdi(r.Extension, extBase+extStavOrdinace) != nil || r.Category.kod(csTypOrdinace) != "" || r.e(extTypOrdinace) != ""
	var od, do string
	switch r.ResourceType {
	case "MedicationRequest":
		if !nase {
			switch r.Status {
			case "stopped", "completed", "cancelled", "entered-in-error", "draft":
				im.preskoceno["MedicationRequest (status "+r.Status+")"]++
				return o, false
			}
		}
		o.Typ = r.Category.kod(csTypOrdinace)
		if o.Typ == "" {
			o.Typ = "lek"
		}
		if o.Stav == "" && !nase && o.Typ == "lek" {
			o.Stav = stavLeku[r.Status]
		}
		o.Nazev = im.lek(r)
		o.Kod = kodp(r.e(extKod))
		o.Detail = noty(r.Note)
		o.Duvod = spoj("; ", popisy(r.ReasonCode))
		o.Ordinoval = r.Requester.disp()
		o.DuvodStavu = spoj("; ", []string{o.DuvodStavu, r.StatusReason.popis()})
		var davky []string
		for i, d := range r.DosageInstruction {
			davky = append(davky, d.Text)
			if i == 0 && d.Route != nil {
				o.Cesta = d.Route.popis()
			}
		}
		o.Davkovani = spoj("; ", append([]string{o.Davkovani}, davky...))
		var p *Period
		if r.DispenseRequest != nil {
			p = r.DispenseRequest.ValidityPeriod
		}
		if p == nil && len(r.DosageInstruction) > 0 {
			p = r.DosageInstruction[0].Timing.bounds()
		}
		od, do = p.start(), p.end()
		o.ZnamoOd = im.cas(r, "ordinace.znamo_od", r.e(extZnamoOd), r.AuthoredOn)
		if od == "" {
			od = r.AuthoredOn
		}

	case "NutritionOrder":
		if !nase && (r.Status == "revoked" || r.Status == "completed" || r.Status == "entered-in-error") {
			im.preskoceno["NutritionOrder (status "+r.Status+")"]++
			return o, false
		}
		o.Typ = r.e(extTypOrdinace)
		if o.Typ == "" {
			o.Typ = "dieta"
		}
		if d := r.OralDiet; d != nil {
			if len(d.Type) > 0 {
				o.Nazev = d.Type[0].popis()
				o.Kod = kodp(d.Type[0].kod(kodSystem(o.Typ)))
			}
			o.Detail = d.Instruction
			if len(d.Schedule) > 0 {
				p := d.Schedule[0].bounds()
				od, do = p.start(), p.end()
			}
		}
		o.Duvod = r.e(extDuvod)
		o.Ordinoval = r.Orderer.disp()
		o.ZnamoOd = im.cas(r, "ordinace.znamo_od", r.e(extZnamoOd), r.DateTime)
		if od == "" {
			od = r.DateTime
		}

	case "ServiceRequest":
		if !nase && (r.Status == "revoked" || r.Status == "completed" || r.Status == "entered-in-error") {
			im.preskoceno["ServiceRequest (status "+r.Status+")"]++
			return o, false
		}
		o.Typ = r.Category.kod(csTypOrdinace)
		if o.Typ == "" {
			o.Typ = "jine"
			im.vychozi[`ordinace without our category, typ set to "jine"`]++
		}
		o.Nazev = r.Code.popis()
		o.Kod = kodp(r.Code.kod(kodSystem(o.Typ)))
		o.Detail = noty(r.Note)
		o.Duvod = spoj("; ", popisy(r.ReasonCode))
		o.Ordinoval = r.Requester.disp()
		od, do = r.OccurrencePeriod.start(), r.OccurrencePeriod.end()
		if od == "" {
			od = r.OccurrenceDate
		}
		o.ZnamoOd = im.cas(r, "ordinace.znamo_od", r.e(extZnamoOd), r.AuthoredOn)
		if od == "" {
			od = r.AuthoredOn
		}
	}
	o.ID = im.polozkaID(r, "O")
	if od == "" {
		od = o.ZnamoOd.String()
	}
	o.PlatnostOd = karta.CasZ(normCas(od))
	o.PlatnostDo = im.casOpt(do)
	return o, true
}

// Task.status → card event state, for Tasks without our businessStatus.
var stavUkolu = map[string]string{
	"draft": "zvazovano", "requested": "indikovano", "received": "objednano", "accepted": "objednano",
	"ready": "pripravuje_se", "in-progress": "probiha", "on-hold": "odlozeno", "completed": "dokonceno",
	"cancelled": "zruseno", "rejected": "zruseno", "failed": "zruseno",
}

var stavProcedury = map[string]string{
	"preparation": "pripravuje_se", "in-progress": "probiha", "on-hold": "odlozeno",
	"stopped": "zruseno", "not-done": "zruseno", "completed": "dokonceno", "unknown": "indikovano",
}

func (im *importer) udalost(r *Resource) (karta.Udalost, bool) {
	if r.Status == "entered-in-error" {
		im.preskoceno[r.ResourceType+" (entered-in-error)"]++
		return karta.Udalost{}, false
	}
	u := karta.Udalost{
		Kontrast:            r.e(extKontrast),
		Zadanka:             r.e(extZadanka),
		Poznamka:            noty(r.Note),
		SdelenoPacientovi:   r.eVse(extSdeleno),
		NesdelenoPacientovi: r.eVse(extNesdeleno),
		UvolnenoOd:          im.casOpt(r.e(extUvolnenoOd)),
	}
	var stav, kdy, naKdy string
	if r.ResourceType == "Task" {
		u.Typ = r.Code.kod(csTypUdalosti)
		if u.Typ == "" {
			u.Typ = "jine"
			im.vychozi[`udalost without our type code, typ set to "jine"`]++
		}
		u.Nazev = r.Description
		if u.Nazev == "" {
			u.Nazev = r.Code.popis()
		}
		stav = r.BusinessStatus.kod(csStavUdalost)
		if stav == "" {
			stav = stavUkolu[r.Status]
		}
		kdy = r.LastModified
		if kdy == "" {
			kdy = r.AuthoredOn
		}
		naKdy = r.ExecutionPeriod.start()
	} else { // Procedure
		u.Typ = "vysetreni"
		if s := strings.ToLower(r.Category.popisVse() + " " + r.Code.popis()); strings.Contains(s, "surg") ||
			strings.Contains(s, "chirurg") || strings.Contains(s, "operac") {
			u.Typ = "operace"
		}
		u.Nazev = r.Code.popis()
		stav = stavProcedury[r.Status]
		kdy = r.PerformedDateTime
		if kdy == "" {
			kdy = r.PerformedPeriod.start()
		}
	}
	u.ID = im.polozkaID(r, "U")

	for _, h := range najdiVse(r.Extension, extBase+extHistorie) {
		if najdi(h.Extension, extDoplneno) != nil {
			continue // a nurse's record: the app keeps it apart from the card
		}
		z := karta.HistorieZaznam{
			Stav:  najdi(h.Extension, extHistorieStav).hodnota(),
			Cas:   karta.CasZ(najdi(h.Extension, extHistorieCas).hodnota()),
			Zapis: najdi(h.Extension, extHistorieZapis).hodnota(),
			Duvod: najdi(h.Extension, extHistorieDuvod).hodnota(),
		}
		if c := najdi(h.Extension, extCasVysetreni).hodnota(); c != "" {
			z.CasVysetreni = karta.VolitelnyCas{Uveden: true, Cas: im.casOpt(c)}
		} else if najdi(h.Extension, extCasNepotvrzen) != nil {
			z.CasVysetreni = karta.VolitelnyCas{Uveden: true}
		}
		u.Historie = append(u.Historie, z)
	}
	if len(u.Historie) == 0 {
		// A foreign resource has only its current state: one history entry.
		if stav == "" {
			stav = "indikovano"
			im.vychozi[r.ResourceType+" with unknown status, set to \"indikovano\""]++
		}
		z := karta.HistorieZaznam{Stav: stav, Cas: im.cas(r, "udalosti.historie.cas", kdy)}
		if naKdy != "" {
			z.CasVysetreni = karta.VolitelnyCas{Uveden: true, Cas: im.casOpt(naKdy)}
		}
		u.Historie = []karta.HistorieZaznam{z}
	}
	u.Sdeleni = im.sdeleni(r, "udalost", karta.AzPoOsobnimSdeleni)
	return u, true
}

func (k Kategorie) popisVse() string {
	var out []string
	for i := range k {
		out = append(out, k[i].popis())
		for _, c := range k[i].Coding {
			out = append(out, c.Display)
		}
	}
	return strings.Join(out, " ")
}

var typPodleSekce = map[string]string{
	"LAB": "laborator", "CH": "laborator", "HM": "laborator", "CT": "ct", "RX": "rtg", "RAD": "rtg",
	"RUS": "uzv", "US": "uzv", "EC": "ekg", "CG": "ekg",
}

func (im *importer) report(r *Resource) (karta.Vysledek, bool) {
	if r.Status == "entered-in-error" || r.Status == "cancelled" {
		im.preskoceno["DiagnosticReport (status "+r.Status+")"]++
		return karta.Vysledek{}, false
	}
	v := karta.Vysledek{
		Typ:                r.Category.kod(csTypVysledku),
		Nazev:              r.Code.popis(),
		Odber:              im.casOpt(r.EffectiveDateTime, r.EffectivePeriod.start()),
		VyhodnocenoLekarem: im.casOpt(r.e(extVyhodnoceno)),
		UvolnenoOd:         im.casOpt(r.e(extUvolnenoOd)),
		ZaverLekare:        r.Conclusion,
		Poznamka:           r.e(extPoznamka),
	}
	if v.Typ == "" {
		v.Typ = typPodleSekce[r.Category.kod(sysV2Service)]
	}
	if v.Typ == "" {
		v.Typ = "protokol"
		if len(r.Result) > 0 {
			v.Typ = "laborator"
		}
	}
	for _, a := range r.PresentedForm {
		if strings.HasPrefix(a.ContentType, "text/plain") && len(a.Data) > 0 {
			v.Text = string(a.Data)
			break
		}
	}
	v.ZnamoOd = im.cas(r, "vysledky.znamo_od", r.Issued, r.e(extZnamoOd))
	v.ID = im.polozkaID(r, "V")
	var hodnoty []hodnota
	for i := range r.Result {
		o := im.najdi(&r.Result[i])
		if o == nil || o.ResourceType != "Observation" {
			im.ostatni = append(im.ostatni, fmt.Sprintf("fhir: DiagnosticReport/%s: result %q not in the Bundle", r.ID, r.Result[i].Reference))
			continue
		}
		im.pouzite[o] = true
		hodnoty = append(hodnoty, radek(o))
	}
	v.Hodnoty = marshalHodnoty(hodnoty)
	v.Sdeleni = im.sdeleni(r, "vysledek", karta.PoUvolneniLekarem)
	return v, true
}

func (im *importer) samostatnaObservace(r *Resource) (karta.Vysledek, bool) {
	if r.Status == "entered-in-error" || r.Status == "cancelled" {
		im.preskoceno["Observation (status "+r.Status+")"]++
		return karta.Vysledek{}, false
	}
	v := karta.Vysledek{
		Typ: "laborator", Nazev: r.Code.popis(),
		Odber:   im.casOpt(r.EffectiveDateTime, r.EffectivePeriod.start()),
		ZnamoOd: im.cas(r, "vysledky.znamo_od", r.Issued, r.e(extZnamoOd)),
		Hodnoty: marshalHodnoty([]hodnota{radek(r)}),
	}
	v.ID = im.polozkaID(r, "V")
	v.Sdeleni = im.sdeleni(r, "vysledek", karta.PoUvolneniLekarem)
	return v, true
}

// radek is one hodnoty row from an Observation.
func radek(o *Resource) hodnota {
	h := hodnota{Nazev: o.Code.popis(), Jednotka: o.e(extJednotka)}
	switch {
	case o.ValueQuantity != nil:
		if o.ValueQuantity.Value != "" {
			h.Hodnota = o.ValueQuantity.Value
		}
		if h.Jednotka == "" {
			h.Jednotka = o.ValueQuantity.Unit
		}
		if h.Jednotka == "" {
			h.Jednotka = o.ValueQuantity.Code
		}
	case o.ValueString != nil:
		h.Hodnota = *o.ValueString
	case o.ValueCodeable != nil:
		h.Hodnota = o.ValueCodeable.popis()
	}
	if len(o.ReferenceRange) > 0 {
		rr := o.ReferenceRange[0]
		s := rr.Text
		cislo := func(q *Quantity) string { return strings.ReplaceAll(string(q.Value), ".", ",") }
		switch {
		case s != "":
		case rr.Low != nil && rr.High != nil:
			s = cislo(rr.Low) + "–" + cislo(rr.High)
		case rr.High != nil:
			s = "do " + cislo(rr.High)
		case rr.Low != nil:
			s = "od " + cislo(rr.Low)
		}
		if s != "" {
			h.Ref = &s
		}
	}
	for _, in := range o.Interpretation {
		if p := in.kod(csPriznak); p != "" {
			h.Priznak = &p
			break
		}
		var p string
		switch in.kod(sysInterpretation) {
		case "H", "HH", "HU", ">":
			p = "vysoka"
		case "L", "LL", "LU", "<":
			p = "nizka"
		}
		if p != "" {
			h.Priznak = &p
			break
		}
	}
	return h
}

func marshalHodnoty(h []hodnota) json.RawMessage {
	if len(h) == 0 {
		return nil
	}
	b, _ := json.Marshal(h) // strings, numbers and nil only
	return b
}

var stavZarizeni = map[string]string{
	"active": "aktivni", "intended": "aktivni", "on-hold": "aktivni",
	"completed": "odstraneno", "stopped": "odstraneno",
}

func (im *importer) pomucka(r *Resource) (karta.Pomucka, bool) {
	if r.Status == "entered-in-error" {
		im.preskoceno["DeviceUseStatement (entered-in-error)"]++
		return karta.Pomucka{}, false
	}
	p := karta.Pomucka{
		Stav:           r.e(extStavPomucky),
		Zavedeno:       im.casOpt(r.TimingPeriod.start()),
		Odstraneno:     im.casOpt(r.TimingPeriod.end()),
		OverenoSestrou: im.casOpt(r.e(extOvereno)),
	}
	if p.Stav == "" {
		p.Stav = stavZarizeni[r.Status]
	}
	if p.Stav == "" {
		p.Stav = "aktivni"
	}
	if r.BodySite != nil {
		p.Umisteni = (*CodeableConcept)(r.BodySite).popis()
	}
	if d := im.najdi(r.Device); d != nil {
		im.pouzite[d] = true
		p.Nazev = nazevZarizeni(d)
	}
	if p.Nazev == "" {
		p.Nazev = r.Device.disp()
	}
	p.ZnamoOd = im.cas(r, "pomucky.znamo_od", r.e(extZnamoOd), r.RecordedOn)
	p.ID = im.polozkaID(r, "P")
	return p, true
}

func (im *importer) samostatneZarizeni(r *Resource) (karta.Pomucka, bool) {
	if r.Status == "entered-in-error" {
		return karta.Pomucka{}, false
	}
	p := karta.Pomucka{Nazev: nazevZarizeni(r), Stav: "aktivni"}
	if r.Status == "inactive" {
		p.Stav = "odstraneno"
	}
	p.ZnamoOd = im.cas(r, "pomucky.znamo_od", r.e(extZnamoOd))
	p.ID = im.polozkaID(r, "P")
	return p, true
}

func nazevZarizeni(d *Resource) string {
	for _, n := range d.DeviceName {
		if n.Name != "" {
			return n.Name
		}
	}
	if d.Typ != nil {
		return (*CodeableConcept)(d.Typ).popis()
	}
	return ""
}
