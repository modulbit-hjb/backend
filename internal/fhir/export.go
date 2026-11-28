package fhir

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
)

// Export converts a card to a FHIR R4 collection Bundle. Resource ids are
// derived from the card ids, so exporting the same card twice gives the same
// Bundle.
func Export(k *karta.Karta) (*Bundle, error) {
	x := exporter{k: k, pac: fhirID(k.Pacient.ID)}
	x.encID = fhirID(x.pac, "hospitalizace")
	x.pacient()
	x.hospitalizace()
	for _, o := range k.Ordinace {
		x.ordinace(o)
	}
	for _, u := range k.Udalosti {
		x.udalost(u)
	}
	for _, v := range k.Vysledky {
		if err := x.vysledek(v); err != nil {
			return nil, err
		}
	}
	for _, p := range k.Pomucky {
		x.pomucka(p)
	}

	b := &Bundle{ResourceType: "Bundle", ID: x.pac, Type: "collection"}
	var htest []Coding
	if k.FiktivniData != nil && *k.FiktivniData {
		// On the Bundle and on every resource: a FHIR server stores the
		// resources of a transaction, not the Bundle around them.
		htest = []Coding{{System: sysActReason, Code: "HTEST", Display: "test health data"}}
		b.Meta = &Meta{Security: htest}
	}
	for i := range x.out {
		// TagPlanno marks what this app wrote, so a write-back only ever
		// deletes its own resources on a FHIR server.
		x.out[i].Meta = &Meta{Security: htest, Tag: []Coding{TagPlanno}}
	}
	for _, r := range x.out {
		raw, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		b.Entry = append(b.Entry, Entry{Resource: raw})
	}
	return b, nil
}

type exporter struct {
	k          *karta.Karta
	pac, encID string
	out        []Resource
}

func (x *exporter) add(r Resource) { x.out = append(x.out, r) }

func (x *exporter) subj() *Reference { return ref("Patient", x.pac) }
func (x *exporter) enc() *Reference  { return ref("Encounter", x.encID) }

func polozka(id string) []Identifier { return []Identifier{{System: SysPolozka, Value: id}} }

func cas(c karta.Cas) string { return c.String() }

func casp(c *karta.Cas) string {
	if c == nil {
		return ""
	}
	return c.String()
}

func obdobi(od karta.Cas, do *karta.Cas) *Period {
	p := &Period{Start: cas(od), End: casp(do)}
	if *p == (Period{}) {
		return nil
	}
	return p
}

func (x *exporter) pacient() {
	p := x.k.Pacient
	r := Resource{
		ResourceType: "Patient", ID: x.pac,
		Identifier: []Identifier{{System: SysKarta, Value: p.ID}},
	}
	if p.Jmeno != "" {
		n := HumanName{Text: p.Jmeno}
		if i := strings.LastIndex(p.Jmeno, " "); i > 0 {
			n.Given, n.Family = strings.Fields(p.Jmeno[:i]), p.Jmeno[i+1:]
		}
		r.Name = []HumanName{n}
	}
	var e exts
	switch p.Pohlavi {
	case "muž":
		r.Gender = "male"
	case "žena":
		r.Gender = "female"
	case "":
	default:
		r.Gender = "unknown"
		e.str(extPohlavi, p.Pohlavi)
	}
	if p.Rocnik != nil {
		r.BirthDate = strconv.Itoa(*p.Rocnik)
	}
	if p.Jazyk != "" {
		r.Communication = []Communication{{
			Language:  CodeableConcept{Coding: []Coding{{System: sysBCP47, Code: p.Jazyk}}},
			Preferred: new(bool),
		}}
		*r.Communication[0].Preferred = true
	}
	e.cas(extZnamoOd, &p.ZnamoOd)
	e = append(e, Extension{URL: extBase + extVek, ValueInteger: &p.Vek})
	e.str(extKomunikace, p.Komunikace)
	r.Extension = e
	x.add(r)

	for i, c := range p.ChronickaOnemocneni {
		x.add(Resource{
			ResourceType: "Condition", ID: fhirID(x.pac, "chronicke", strconv.Itoa(i+1)),
			ClinicalStatus: &CodeableConcept{Coding: []Coding{{System: sysCondClinical, Code: "active"}}},
			Category:       Kategorie{{Coding: []Coding{{System: sysCondCategory, Code: "problem-list-item"}}}},
			Code:           text(c), Subject: x.subj(),
		})
	}
	if p.Alergie != "" {
		// Also "neudává"/"žádné": FHIR records "no known allergy" as an active
		// AllergyIntolerance whose code says so.
		x.add(Resource{
			ResourceType: "AllergyIntolerance", ID: fhirID(x.pac, "alergie"),
			ClinicalStatus: &CodeableConcept{Coding: []Coding{{System: sysAllergyClin, Code: "active"}}},
			Code:           text(p.Alergie), Patient: x.subj(),
		})
	}
	if p.PravidelneLeky != "" {
		x.add(Resource{
			ResourceType: "MedicationStatement", ID: fhirID(x.pac, "pravidelne-leky"), Status: "active",
			MedicationCodeableConcept: text(p.PravidelneLeky), Subject: x.subj(),
		})
	}
}

func (x *exporter) hospitalizace() {
	h := x.k.Hospitalizace
	r := Resource{
		ResourceType: "Encounter", ID: x.encID, Status: "in-progress",
		Class:           &Coding{System: sysActCode, Code: "IMP", Display: "inpatient encounter"},
		Subject:         x.subj(),
		ServiceProvider: display(h.Pracoviste),
		ReasonCode:      texty(h.VstupniObtize),
	}
	if h.Oddeleni != "" {
		r.Location = []EncounterLocation{{Location: Reference{Display: h.Oddeleni}}}
	}
	var e exts
	// Some cards have free text here ("plánovaný příjem k operaci 20. 11. 2026").
	if _, err := time.Parse(time.RFC3339, h.Prijeti); err == nil {
		r.Period = &Period{Start: h.Prijeti}
	} else {
		e.str(extPrijeti, h.Prijeti)
	}
	e.str(extOperace, h.Operace)
	e.str(extPrubeh, h.DosavadniPrubeh)
	e.str(extVerzeFormatu, x.k.VerzeFormatu)
	e.str(extVarianta, x.k.Varianta)
	dny := make([]string, 0, len(x.k.Dny))
	for d := range x.k.Dny {
		dny = append(dny, d)
	}
	sort.Strings(dny)
	for _, d := range dny {
		e = append(e, Extension{URL: extBase + extDen, Extension: []Extension{
			part(extDenDatum, Extension{ValueDate: strp(d)}),
			part(extDenPopis, Extension{ValueString: strp(x.k.Dny[d])}),
		}})
	}
	r.Extension = e
	x.add(r)

	if d := h.PracovniDiagnoza; d != nil {
		var e exts
		e.code(extSdeleni, d.Sdeleni)
		x.add(Resource{
			ResourceType: "Condition", ID: fhirID(x.pac, "pracovni-diagnoza"), Extension: e,
			ClinicalStatus:     &CodeableConcept{Coding: []Coding{{System: sysCondClinical, Code: "active"}}},
			VerificationStatus: &CodeableConcept{Coding: []Coding{{System: sysCondVerStatus, Code: "provisional"}}},
			Category:           Kategorie{{Coding: []Coding{{System: sysCondCategory, Code: "encounter-diagnosis"}}}},
			Code:               text(d.Text), Subject: x.subj(), Encounter: x.enc(),
			RecordedDate: cas(d.ZnamoOd),
		})
	}
}

// ordinace: lek/infuze → MedicationRequest, dieta/lacneni → NutritionOrder,
// anything else → ServiceRequest. The card's own typ and stav go along as
// extensions, because the FHIR status alone cannot tell them apart.
func (x *exporter) ordinace(o karta.Ordinace) {
	var e exts
	e.code(extStavOrdinace, o.Stav)
	e.code(extSdeleni, o.Sdeleni)
	e.cas(extUvolnenoOd, o.UvolnenoOd)
	typ := Kategorie{{Coding: []Coding{{System: csTypOrdinace, Code: o.Typ}}}}
	kod := ""
	if o.Kod != nil {
		kod = *o.Kod
	}
	r := Resource{
		ID: fhirID(x.pac, o.ID), Identifier: polozka(o.ID), Intent: "order",
		Encounter: x.enc(),
	}

	switch o.Typ {
	case "lek", "infuze":
		r.ResourceType = "MedicationRequest"
		r.Status = map[string]string{"": "active", "plati": "active", "pozastaveno": "on-hold"}[o.Stav]
		if r.Status == "" {
			r.Status = "unknown"
		}
		r.StatusReason = text(o.DuvodStavu)
		r.Category = append(Kategorie{{Coding: []Coding{{System: sysMedReqCategory, Code: "inpatient"}}}}, typ...)
		r.MedicationCodeableConcept = text(o.Nazev)
		r.Subject = x.subj()
		r.AuthoredOn = cas(o.ZnamoOd)
		r.Requester = display(o.Ordinoval)
		r.ReasonCode = texty(o.Duvod)
		r.Note = poznamka(o.Detail)
		if o.Davkovani != "" || o.Cesta != "" {
			r.DosageInstruction = []Dosage{{Text: o.Davkovani, Route: text(o.Cesta)}}
		}
		if p := obdobi(o.PlatnostOd, o.PlatnostDo); p != nil {
			r.DispenseRequest = &DispenseRequest{ValidityPeriod: p}
		}
		e.str(extUcel, o.Ucel)
		e.str(extZarazeni, o.Zarazeni)
		e.str(extPosledniDavka, o.PosledniDavka)
		e.str(extKod, kod)

	case "dieta", "lacneni":
		r.ResourceType = "NutritionOrder"
		r.Status = "active"
		r.Patient = x.subj()
		r.DateTime = cas(o.ZnamoOd)
		r.Orderer = display(o.Ordinoval)
		diet := &OralDiet{Instruction: o.Detail}
		if kod != "" || o.Nazev != "" {
			t := CodeableConcept{Text: o.Nazev}
			if kod != "" {
				t.Coding = []Coding{{System: kodSystem(o.Typ), Code: kod}}
			}
			diet.Type = []CodeableConcept{t}
		}
		if t := boundsTiming(obdobi(o.PlatnostOd, o.PlatnostDo)); t != nil {
			diet.Schedule = []Timing{*t}
		}
		r.OralDiet = diet
		// NutritionOrder has neither category nor reason in R4.
		e.code(extTypOrdinace, o.Typ)
		e.str(extDuvod, o.Duvod)
		x.ostatni(&e, o)

	default:
		r.ResourceType = "ServiceRequest"
		r.Status = "active"
		r.Category = typ
		if kod != "" || o.Nazev != "" {
			r.Code = &CodeableConcept{Text: o.Nazev}
			if kod != "" {
				r.Code.Coding = []Coding{{System: kodSystem(o.Typ), Code: kod}}
			}
		}
		r.Subject = x.subj()
		r.OccurrencePeriod = obdobi(o.PlatnostOd, o.PlatnostDo)
		r.AuthoredOn = cas(o.ZnamoOd)
		r.Requester = display(o.Ordinoval)
		r.ReasonCode = texty(o.Duvod)
		r.Note = poznamka(o.Detail)
		x.ostatni(&e, o)
	}
	r.Extension = e
	x.add(r)
}

// ostatni keeps medication-only fields if a card ever puts them elsewhere.
func (x *exporter) ostatni(e *exts, o karta.Ordinace) {
	e.str(extUcel, o.Ucel)
	e.str(extZarazeni, o.Zarazeni)
	e.str(extPosledniDavka, o.PosledniDavka)
	if o.Cesta != "" || o.Davkovani != "" || o.DuvodStavu != "" {
		e.str("cesta", o.Cesta)
		e.str("davkovani", o.Davkovani)
		e.str("duvod-stavu", o.DuvodStavu)
	}
}

// Task.status for the card's event states; businessStatus keeps the exact one.
var taskStatus = map[string]string{
	"zvazovano": "draft", "indikovano": "requested", "objednano": "accepted", "povoleno": "accepted",
	"pripravuje_se": "ready", "transport": "in-progress", "probiha": "in-progress",
	"dokonceno": "completed", "vysledek_dostupny": "completed", "snimky_dostupne": "completed",
	"zruseno": "cancelled", "odlozeno": "on-hold",
}

// udalost → Task: a workflow item with a business status. Its state history
// goes in the historie extension, one entry per change, in card order.
func (x *exporter) udalost(u karta.Udalost) {
	r := Resource{
		ResourceType: "Task", ID: fhirID(x.pac, u.ID), Identifier: polozka(u.ID),
		Status: "requested", Intent: "order",
		Code:        &CodeableConcept{Coding: []Coding{{System: csTypUdalosti, Code: u.Typ}}},
		Description: u.Nazev, For: x.subj(), Encounter: x.enc(), Note: poznamka(u.Poznamka),
	}
	var e exts
	for i, h := range u.Historie {
		if i == 0 {
			r.AuthoredOn = cas(h.Cas)
		}
		if i == len(u.Historie)-1 {
			r.LastModified = cas(h.Cas)
			r.BusinessStatus = &CodeableConcept{Coding: []Coding{{System: csStavUdalost, Code: h.Stav}}}
			if s, ok := taskStatus[h.Stav]; ok {
				r.Status = s
			} else {
				r.Status = "requested"
			}
		}
		parts := []Extension{part(extHistorieStav, Extension{ValueCode: strp(h.Stav)})}
		if !h.Cas.IsZero() {
			parts = append(parts, part(extHistorieCas, Extension{ValueDateTime: strp(cas(h.Cas))}))
		}
		if h.CasVysetreni.Uveden {
			if h.CasVysetreni.Cas == nil {
				parts = append(parts, part(extCasNepotvrzen, Extension{ValueBoolean: new(bool)}))
				*parts[len(parts)-1].ValueBoolean = true
			} else {
				parts = append(parts, part(extCasVysetreni, Extension{ValueDateTime: strp(cas(*h.CasVysetreni.Cas))}))
			}
		}
		if h.Zapis != "" {
			parts = append(parts, part(extHistorieZapis, Extension{ValueString: strp(h.Zapis)}))
		}
		if h.Duvod != "" {
			parts = append(parts, part(extHistorieDuvod, Extension{ValueString: strp(h.Duvod)}))
		}
		if h.Zdroj != "" {
			parts = append(parts, part(extDoplneno, Extension{ValueString: strp(h.Zdroj)}))
		}
		e = append(e, Extension{URL: extBase + extHistorie, Extension: parts})
	}
	e.str(extKontrast, u.Kontrast)
	e.str(extZadanka, u.Zadanka)
	e.strs(extSdeleno, u.SdelenoPacientovi)
	e.strs(extNesdeleno, u.NesdelenoPacientovi)
	e.code(extSdeleni, u.Sdeleni)
	e.cas(extUvolnenoOd, u.UvolnenoOd)
	r.Extension = e
	x.add(r)
}

// HL7 v2 table 0074 (diagnostic service section) for the card's result types.
var sekce = map[string]string{"laborator": "LAB", "ct": "CT", "rtg": "RX", "uzv": "RUS", "ekg": "EC"}

// hodnota is one row of vysledky[].hodnoty, in the card's key order.
type hodnota struct {
	Nazev    string  `json:"nazev"`
	Hodnota  any     `json:"hodnota"`
	Jednotka string  `json:"jednotka"`
	Ref      *string `json:"ref"`
	Priznak  *string `json:"priznak"`
}

var interpretace = map[string]string{"vysoka": "H", "nizka": "L"}

func (x *exporter) vysledek(v karta.Vysledek) error {
	id := fhirID(x.pac, v.ID)
	cat := Kategorie{{Coding: []Coding{{System: csTypVysledku, Code: v.Typ}}}}
	if s, ok := sekce[v.Typ]; ok {
		cat = append(Kategorie{{Coding: []Coding{{System: sysV2Service, Code: s}}}}, cat...)
	}
	r := Resource{
		ResourceType: "DiagnosticReport", ID: id, Identifier: polozka(v.ID), Status: "final",
		Category: cat, Code: &CodeableConcept{Text: v.Nazev}, Subject: x.subj(), Encounter: x.enc(),
		EffectiveDateTime: casp(v.Odber), Issued: cas(v.ZnamoOd), Conclusion: v.ZaverLekare,
	}
	if v.Text != "" {
		r.PresentedForm = []Attachment{{ContentType: "text/plain; charset=utf-8", Data: []byte(v.Text)}}
	}
	var e exts
	e.cas(extVyhodnoceno, v.VyhodnocenoLekarem)
	e.str(extPoznamka, v.Poznamka)
	e.code(extSdeleni, v.Sdeleni)
	e.cas(extUvolnenoOd, v.UvolnenoOd)
	r.Extension = e

	var hodnoty []hodnota
	if len(v.Hodnoty) > 0 && string(v.Hodnoty) != "null" {
		d := json.NewDecoder(strings.NewReader(string(v.Hodnoty)))
		d.UseNumber()
		if err := d.Decode(&hodnoty); err != nil {
			return fmt.Errorf("vysledky %s: hodnoty: %w", v.ID, err)
		}
	}
	var obs []Resource
	for i, h := range hodnoty {
		o := Resource{
			ResourceType: "Observation", ID: fhirID(id, strconv.Itoa(i+1)), Status: "final",
			Code: &CodeableConcept{Text: h.Nazev}, Subject: x.subj(), Encounter: x.enc(),
			EffectiveDateTime: casp(v.Odber), Issued: cas(v.ZnamoOd),
		}
		if v.Typ == "laborator" {
			o.Category = Kategorie{{Coding: []Coding{{System: sysObsCategory, Code: "laboratory"}}}}
		}
		var oe exts
		switch hv := h.Hodnota.(type) {
		case json.Number:
			o.ValueQuantity = &Quantity{Value: hv, Unit: h.Jednotka}
		case string:
			o.ValueString = &hv
			oe.str(extJednotka, h.Jednotka)
		case nil:
			oe.str(extJednotka, h.Jednotka)
		default:
			return fmt.Errorf("vysledky %s: hodnoty[%d].hodnota: unsupported %T", v.ID, i, hv)
		}
		if h.Priznak != nil {
			if c, ok := interpretace[*h.Priznak]; ok {
				o.Interpretation = []CodeableConcept{{Coding: []Coding{{System: sysInterpretation, Code: c}}}}
			} else {
				o.Interpretation = []CodeableConcept{{Coding: []Coding{{System: csPriznak, Code: *h.Priznak}}}}
			}
		}
		if h.Ref != nil && *h.Ref != "" {
			o.ReferenceRange = []ReferenceRange{rozsah(*h.Ref, h.Jednotka)}
		}
		o.Extension = oe
		r.Result = append(r.Result, *ref("Observation", o.ID))
		obs = append(obs, o)
	}
	x.add(r)
	for _, o := range obs {
		x.add(o)
	}
	return nil
}

var (
	reOdDo = regexp.MustCompile(`^(\d+(?:,\d+)?)\s*[–-]\s*(\d+(?:,\d+)?)$`)
	reDo   = regexp.MustCompile(`^do (\d+(?:,\d+)?)\b`)
)

// rozsah keeps the card's text and adds low/high when the text is a plain
// "4,0–10,0" or "do 5" (Czech decimal comma).
func rozsah(s, jednotka string) ReferenceRange {
	r := ReferenceRange{Text: s}
	q := func(v string) *Quantity {
		return &Quantity{Value: json.Number(strings.ReplaceAll(v, ",", ".")), Unit: jednotka}
	}
	if m := reOdDo.FindStringSubmatch(s); m != nil {
		r.Low, r.High = q(m[1]), q(m[2])
	} else if m := reDo.FindStringSubmatch(s); m != nil {
		r.High = q(m[1])
	}
	return r
}

func (x *exporter) pomucka(p karta.Pomucka) {
	id := fhirID(x.pac, p.ID)
	devID := fhirID(id, "zarizeni")
	dev := Resource{ResourceType: "Device", ID: devID, Patient: x.subj(), Status: "active"}
	if p.Nazev != "" {
		dev.DeviceName = []DeviceName{{Name: p.Nazev, Type: "user-friendly-name"}}
	}
	r := Resource{
		ResourceType: "DeviceUseStatement", ID: id, Identifier: polozka(p.ID),
		Subject: x.subj(), Device: ref("Device", devID),
		RecordedOn: cas(p.ZnamoOd),
	}
	if p.Zavedeno != nil || p.Odstraneno != nil {
		r.TimingPeriod = &Period{Start: casp(p.Zavedeno), End: casp(p.Odstraneno)}
	}
	if p.Umisteni != "" {
		r.BodySite = &JedenKod{Text: p.Umisteni}
	}
	var e exts
	switch p.Stav {
	case "aktivni":
		r.Status = "active"
	case "odstraneno":
		r.Status = "completed"
		dev.Status = "inactive"
	default:
		r.Status = "active"
		e.code(extStavPomucky, p.Stav)
	}
	e.cas(extOvereno, p.OverenoSestrou)
	r.Extension = e
	x.add(dev)
	x.add(r)
}
