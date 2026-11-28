// Package fhir converts patient cards (package karta) to FHIR R4 Bundles and back.
//
// Export uses standard elements wherever their meaning matches the card, and
// extensions under Base only for what FHIR has no element for: when the
// hospital learned a fact (znamo_od), what the app may tell the patient
// (sdeleni, uvolneno_od) and the state history of an event. Export followed
// by import gives back the same card, except the organisers' format notes
// (jak_cist, upozorneni), which are not patient data.
//
// Import also takes Bundles from other systems, which do not carry those
// extensions. Missing times fall back to the nearest standard element and
// missing sdeleni to the most cautious value; each fallback is reported as a
// warning.
package fhir

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Base is the canonical URL prefix of this project's extensions, code systems
// and identifiers. It only names them; nothing needs to be served there.
const Base = "https://modulbit-hjb.github.io/fhir"

const (
	extBase = Base + "/StructureDefinition/"
	csBase  = Base + "/CodeSystem/"

	// SysKarta identifies the card (pacient.id), SysPolozka a card item (O01, U03…).
	SysKarta   = Base + "/NamingSystem/karta-id"
	SysPolozka = Base + "/NamingSystem/polozka-karty"

	csTypOrdinace = csBase + "typ-ordinace"
	csTypUdalosti = csBase + "typ-udalosti"
	csStavUdalost = csBase + "stav-udalosti"
	csTypVysledku = csBase + "typ-vysledku"
	csPriznak     = csBase + "priznak"

	sysV2Service      = "http://terminology.hl7.org/CodeSystem/v2-0074"
	sysInterpretation = "http://terminology.hl7.org/CodeSystem/v3-ObservationInterpretation"
	sysObsCategory    = "http://terminology.hl7.org/CodeSystem/observation-category"
	sysCondCategory   = "http://terminology.hl7.org/CodeSystem/condition-category"
	sysCondClinical   = "http://terminology.hl7.org/CodeSystem/condition-clinical"
	sysCondVerStatus  = "http://terminology.hl7.org/CodeSystem/condition-ver-status"
	sysAllergyClin    = "http://terminology.hl7.org/CodeSystem/allergyintolerance-clinical"
	sysMedReqCategory = "http://terminology.hl7.org/CodeSystem/medicationrequest-category"
	sysActCode        = "http://terminology.hl7.org/CodeSystem/v3-ActCode"
	sysActReason      = "http://terminology.hl7.org/CodeSystem/v3-ActReason"
	sysBCP47          = "urn:ietf:bcp:47"
)

// kodSystem is the code system of an ordinance's kod (diet number, mobility level).
func kodSystem(typ string) string { return csBase + "kod-" + typ }

// Bundle is the outer document. Bundle is a Resource but not a DomainResource,
// so it cannot carry extensions; card-level data lives on the Encounter.
type Bundle struct {
	ResourceType string  `json:"resourceType"`
	ID           string  `json:"id,omitempty"`
	Meta         *Meta   `json:"meta,omitempty"`
	Type         string  `json:"type"`
	Timestamp    string  `json:"timestamp,omitempty"`
	Total        *int    `json:"total,omitempty"`
	Link         []Link  `json:"link,omitempty"`
	Entry        []Entry `json:"entry,omitempty"`
}

// Link is a searchset page link ("self", "next").
type Link struct {
	Relation string `json:"relation"`
	URL      string `json:"url"`
}

// Entry is a Bundle entry. Request is set in a transaction (see Transakce),
// Response in the server's transaction-response, which may have no Resource.
type Entry struct {
	FullURL  string          `json:"fullUrl,omitempty"`
	Resource json.RawMessage `json:"resource,omitempty"`
	Request  *EntryRequest   `json:"request,omitempty"`
	Response *EntryResponse  `json:"response,omitempty"`
}

type EntryRequest struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	// IfMatch makes the update conditional on the version the server has ("W/\"3\"").
	IfMatch string `json:"ifMatch,omitempty"`
}

type EntryResponse struct {
	Status   string `json:"status"`
	Location string `json:"location,omitempty"`
	Etag     string `json:"etag,omitempty"`
}

type Meta struct {
	LastUpdated string   `json:"lastUpdated,omitempty"`
	Security    []Coding `json:"security,omitempty"`
	Tag         []Coding `json:"tag,omitempty"`
}

// Resource holds the elements this package reads or writes, for every
// resource type it handles. Elements whose type differs between resource
// types (category, bodySite) use lenient types so foreign resources decode.
type Resource struct {
	ResourceType string       `json:"resourceType"`
	ID           string       `json:"id,omitempty"`
	Meta         *Meta        `json:"meta,omitempty"`
	Extension    []Extension  `json:"extension,omitempty"`
	Identifier   []Identifier `json:"identifier,omitempty"`

	// Patient
	Name          []HumanName     `json:"name,omitempty"`
	Gender        string          `json:"gender,omitempty"`
	BirthDate     string          `json:"birthDate,omitempty"`
	Communication []Communication `json:"communication,omitempty"`

	// Encounter
	Class           *Coding             `json:"class,omitempty"`
	Period          *Period             `json:"period,omitempty"`
	ServiceProvider *Reference          `json:"serviceProvider,omitempty"`
	Location        []EncounterLocation `json:"-"`

	Status             string           `json:"status,omitempty"`
	StatusReason       *CodeableConcept `json:"statusReason,omitempty"`
	BusinessStatus     *CodeableConcept `json:"businessStatus,omitempty"`
	Intent             string           `json:"intent,omitempty"`
	ClinicalStatus     *CodeableConcept `json:"clinicalStatus,omitempty"`
	VerificationStatus *CodeableConcept `json:"verificationStatus,omitempty"`
	Category           Kategorie        `json:"category,omitempty"`
	Code               *CodeableConcept `json:"code,omitempty"`
	Description        string           `json:"description,omitempty"`

	MedicationCodeableConcept *CodeableConcept `json:"medicationCodeableConcept,omitempty"`
	MedicationReference       *Reference       `json:"medicationReference,omitempty"`

	Subject   *Reference `json:"subject,omitempty"`
	Patient   *Reference `json:"patient,omitempty"`
	For       *Reference `json:"for,omitempty"`
	Encounter *Reference `json:"encounter,omitempty"`
	Device    *Reference `json:"device,omitempty"`

	AuthoredOn   string     `json:"authoredOn,omitempty"`
	LastModified string     `json:"lastModified,omitempty"`
	DateTime     string     `json:"dateTime,omitempty"`
	RecordedDate string     `json:"recordedDate,omitempty"`
	RecordedOn   string     `json:"recordedOn,omitempty"`
	Requester    *Reference `json:"requester,omitempty"`
	Orderer      *Reference `json:"orderer,omitempty"`

	ReasonCode        []CodeableConcept `json:"reasonCode,omitempty"`
	Note              []Annotation      `json:"note,omitempty"`
	DosageInstruction []Dosage          `json:"dosageInstruction,omitempty"`
	DispenseRequest   *DispenseRequest  `json:"dispenseRequest,omitempty"`
	OralDiet          *OralDiet         `json:"oralDiet,omitempty"`
	OccurrencePeriod  *Period           `json:"occurrencePeriod,omitempty"`
	OccurrenceDate    string            `json:"occurrenceDateTime,omitempty"`
	ExecutionPeriod   *Period           `json:"executionPeriod,omitempty"`

	// Procedure (import only)
	PerformedDateTime string  `json:"performedDateTime,omitempty"`
	PerformedPeriod   *Period `json:"performedPeriod,omitempty"`

	// DiagnosticReport, Observation
	EffectiveDateTime string            `json:"effectiveDateTime,omitempty"`
	EffectivePeriod   *Period           `json:"effectivePeriod,omitempty"`
	Issued            string            `json:"issued,omitempty"`
	Result            []Reference       `json:"result,omitempty"`
	Conclusion        string            `json:"conclusion,omitempty"`
	PresentedForm     []Attachment      `json:"presentedForm,omitempty"`
	ValueQuantity     *Quantity         `json:"valueQuantity,omitempty"`
	ValueString       *string           `json:"valueString,omitempty"`
	ValueCodeable     *CodeableConcept  `json:"valueCodeableConcept,omitempty"`
	Interpretation    []CodeableConcept `json:"interpretation,omitempty"`
	ReferenceRange    []ReferenceRange  `json:"referenceRange,omitempty"`

	// Device, DeviceUseStatement
	DeviceName   []DeviceName `json:"deviceName,omitempty"`
	TimingPeriod *Period      `json:"timingPeriod,omitempty"`
	BodySite     *JedenKod    `json:"bodySite,omitempty"`
	// Device.type; Encounter.type is a list and AllergyIntolerance.type a code.
	Typ *JedenKod `json:"type,omitempty"`
}

// Encounter.location is a list of {location: Reference}, Procedure.location a
// single Reference, so it is decoded by hand.
type EncounterLocation struct {
	Location Reference `json:"location"`
}

func (r Resource) MarshalJSON() ([]byte, error) {
	type plain Resource
	b, err := json.Marshal(plain(r))
	if err != nil || r.ResourceType != "Encounter" || len(r.Location) == 0 {
		return b, err
	}
	loc, err := json.Marshal(r.Location)
	if err != nil {
		return nil, err
	}
	// Append the field before the closing brace (b always ends with "}").
	return append(append(b[:len(b)-1], `,"location":`...), append(loc, '}')...), nil
}

func (r *Resource) UnmarshalJSON(b []byte) error {
	type plain Resource
	if err := json.Unmarshal(b, (*plain)(r)); err != nil {
		return err
	}
	if r.ResourceType == "Encounter" {
		var e struct {
			Location []EncounterLocation `json:"location"`
		}
		if err := json.Unmarshal(b, &e); err != nil {
			return err
		}
		r.Location = e.Location
	}
	return nil
}

type Extension struct {
	URL            string      `json:"url"`
	ValueString    *string     `json:"valueString,omitempty"`
	ValueCode      *string     `json:"valueCode,omitempty"`
	ValueDateTime  *string     `json:"valueDateTime,omitempty"`
	ValueDate      *string     `json:"valueDate,omitempty"`
	ValueInteger   *int        `json:"valueInteger,omitempty"`
	ValueBoolean   *bool       `json:"valueBoolean,omitempty"`
	ValueReference *Reference  `json:"valueReference,omitempty"`
	Extension      []Extension `json:"extension,omitempty"`
}

type Identifier struct {
	System string `json:"system,omitempty"`
	Value  string `json:"value,omitempty"`
}

type HumanName struct {
	Text   string   `json:"text,omitempty"`
	Family string   `json:"family,omitempty"`
	Given  []string `json:"given,omitempty"`
}

type Communication struct {
	Language  CodeableConcept `json:"language"`
	Preferred *bool           `json:"preferred,omitempty"`
}

type Coding struct {
	System  string `json:"system,omitempty"`
	Code    string `json:"code,omitempty"`
	Display string `json:"display,omitempty"`
}

type CodeableConcept struct {
	Coding []Coding `json:"coding,omitempty"`
	Text   string   `json:"text,omitempty"`
}

// Kategorie is a list of CodeableConcepts that also accepts a single one
// (Procedure.category is 0..1, everywhere else it is 0..*).
type Kategorie []CodeableConcept

func (k *Kategorie) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '{' {
		var c CodeableConcept
		if err := json.Unmarshal(b, &c); err != nil {
			return err
		}
		*k = Kategorie{c}
		return nil
	}
	return json.Unmarshal(b, (*[]CodeableConcept)(k))
}

// JedenKod is a single CodeableConcept that also accepts a list, taking the
// first (DeviceUseStatement.bodySite is 0..1, Procedure.bodySite 0..*), and
// ignores a plain code (AllergyIntolerance.type).
type JedenKod CodeableConcept

func (j *JedenKod) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '"' {
		return nil
	}
	if len(b) > 0 && b[0] == '[' {
		var l []CodeableConcept
		if err := json.Unmarshal(b, &l); err != nil {
			return err
		}
		if len(l) > 0 {
			*j = JedenKod(l[0])
		}
		return nil
	}
	return json.Unmarshal(b, (*CodeableConcept)(j))
}

type Reference struct {
	Reference string `json:"reference,omitempty"`
	Display   string `json:"display,omitempty"`
}

type Period struct {
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
}

type Annotation struct {
	Text string `json:"text"`
}

type Dosage struct {
	Text   string           `json:"text,omitempty"`
	Route  *CodeableConcept `json:"route,omitempty"`
	Timing *Timing          `json:"timing,omitempty"`
}

type Timing struct {
	Repeat *struct {
		BoundsPeriod *Period `json:"boundsPeriod,omitempty"`
	} `json:"repeat,omitempty"`
}

func boundsTiming(p *Period) *Timing {
	if p == nil {
		return nil
	}
	t := &Timing{}
	t.Repeat = &struct {
		BoundsPeriod *Period `json:"boundsPeriod,omitempty"`
	}{p}
	return t
}

func (t *Timing) bounds() *Period {
	if t == nil || t.Repeat == nil {
		return nil
	}
	return t.Repeat.BoundsPeriod
}

type DispenseRequest struct {
	ValidityPeriod *Period `json:"validityPeriod,omitempty"`
}

type OralDiet struct {
	Type        []CodeableConcept `json:"type,omitempty"`
	Schedule    []Timing          `json:"schedule,omitempty"`
	Instruction string            `json:"instruction,omitempty"`
}

type Attachment struct {
	ContentType string `json:"contentType,omitempty"`
	Data        []byte `json:"data,omitempty"` // base64 in JSON
	Title       string `json:"title,omitempty"`
}

type Quantity struct {
	Value json.Number `json:"value,omitempty"`
	Unit  string      `json:"unit,omitempty"`
	// UCUM code, read on import when unit is missing.
	Code string `json:"code,omitempty"`
}

type ReferenceRange struct {
	Low  *Quantity `json:"low,omitempty"`
	High *Quantity `json:"high,omitempty"`
	Text string    `json:"text,omitempty"`
}

type DeviceName struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// --- small helpers shared by export and import ------------------------------

func ref(typ, id string) *Reference { return &Reference{Reference: typ + "/" + id} }

func display(s string) *Reference {
	if s == "" {
		return nil
	}
	return &Reference{Display: s}
}

func text(s string) *CodeableConcept {
	if s == "" {
		return nil
	}
	return &CodeableConcept{Text: s}
}

func texty(s string) []CodeableConcept {
	if s == "" {
		return nil
	}
	return []CodeableConcept{{Text: s}}
}

func poznamka(s string) []Annotation {
	if s == "" {
		return nil
	}
	return []Annotation{{Text: s}}
}

func strp(s string) *string { return &s }

// fhirID makes a valid resource id ([A-Za-z0-9-.]{1,64}) from card ids.
func fhirID(parts ...string) string {
	s := strings.Join(parts, "-")
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
			b[i] = '-'
		}
	}
	if len(b) > 64 {
		b = b[:64]
	}
	return string(b)
}

// kod returns the code of the first coding in system, or "".
func (c *CodeableConcept) kod(system string) string {
	if c == nil {
		return ""
	}
	for _, k := range c.Coding {
		if k.System == system {
			return k.Code
		}
	}
	return ""
}

// popis is the human-readable text: text, else the first display.
func (c *CodeableConcept) popis() string {
	if c == nil {
		return ""
	}
	if c.Text != "" {
		return c.Text
	}
	for _, k := range c.Coding {
		if k.Display != "" {
			return k.Display
		}
	}
	return ""
}

func (k Kategorie) kod(system string) string {
	for i := range k {
		if c := k[i].kod(system); c != "" {
			return c
		}
	}
	return ""
}
