package fhir

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// TagPlanno is on every resource this app writes to a FHIR server.
var TagPlanno = Coding{System: csBase + "zdroj", Code: "planno", Display: "Planno"}

const (
	csOblastPlanu = csBase + "oblast-planu"
	extStavVety   = "stav-vety"
	extZdrojVety  = "zdroj-vety"
	// SysPlan identifies the plan (our plan id) a CarePlan was written from.
	SysPlan = Base + "/NamingSystem/plan-id"

	sysProvenanceAgent = "http://terminology.hl7.org/CodeSystem/provenance-participant-type"
)

// JePlanno tells whether a resource read from a server carries TagPlanno.
func JePlanno(raw json.RawMessage) bool {
	var r struct {
		Meta *Meta `json:"meta"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Meta == nil {
		return false
	}
	return hasCode(r.Meta.Tag, TagPlanno.System, TagPlanno.Code)
}

// Polozky maps card item ids (O04, U07, S01…) to the resources an export
// wrote them as ("MedicationRequest/FIKT-001-O04"), for references.
func Polozky(b *Bundle) map[string]string {
	out := map[string]string{}
	for _, e := range b.Entry {
		var r struct {
			ResourceType string
			ID           string
			Identifier   []Identifier
		}
		if json.Unmarshal(e.Resource, &r) != nil {
			continue
		}
		for _, i := range r.Identifier {
			if i.System == SysPolozka && i.Value != "" {
				out[i.Value] = r.ResourceType + "/" + r.ID
			}
		}
	}
	return out
}

// PlanDne is an approved plan as the patient sees it.
type PlanDne struct {
	ID           string
	SimCas       time.Time
	Schvalil     string
	SchvalenoAt  time.Time
	Vety         []VetaPlanu
	FiktivniData bool
}

type VetaPlanu struct {
	Oblast, Stav, Text string
	Zdroje             []string
	Cas, Od, Do        *time.Time
}

// CilPlanu says where a CarePlan points: the server's Patient and Encounter
// ids, and the card items as resources (Polozky; may be empty for a patient
// from another system, then sources stay plain ids).
type CilPlanu struct {
	ID, Pacient, Encounter string
	Polozky                map[string]string
}

// IDPlanu is the id of the patient's CarePlan: one, replaced on every approval.
func IDPlanu(kartaID string) string { return fhirID(kartaID, "plan") }

type carePlan struct {
	ResourceType   string       `json:"resourceType"`
	ID             string       `json:"id"`
	Meta           *Meta        `json:"meta"`
	Identifier     []Identifier `json:"identifier"`
	Status         string       `json:"status"`
	Intent         string       `json:"intent"`
	Title          string       `json:"title"`
	Subject        Reference    `json:"subject"`
	Encounter      *Reference   `json:"encounter,omitempty"`
	Period         *Period      `json:"period,omitempty"`
	Created        string       `json:"created"`
	Author         *Reference   `json:"author,omitempty"`
	SupportingInfo []Reference  `json:"supportingInfo,omitempty"`
	Activity       []cpActivity `json:"activity,omitempty"`
}

type cpActivity struct {
	Extension []Extension `json:"extension,omitempty"`
	Detail    cpDetail    `json:"detail"`
}

type cpDetail struct {
	Code            *CodeableConcept `json:"code,omitempty"`
	Status          string           `json:"status"`
	ScheduledPeriod *Period          `json:"scheduledPeriod,omitempty"`
	Description     string           `json:"description"`
}

func casPtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format(time.RFC3339)
}

// CarePlan writes an approved plan: one activity per sentence the patient
// sees (detail.description), its area as code, the sentence's state and the
// card items it came from as extensions.
func CarePlan(cil CilPlanu, p PlanDne) (json.RawMessage, error) {
	if cil.ID == "" || cil.Pacient == "" {
		return nil, fmt.Errorf("fhir: CarePlan needs an id and a patient")
	}
	meta := &Meta{Tag: []Coding{TagPlanno}}
	if p.FiktivniData {
		meta.Security = []Coding{{System: sysActReason, Code: "HTEST", Display: "test health data"}}
	}
	cp := carePlan{
		ResourceType: "CarePlan", ID: cil.ID, Meta: meta,
		Identifier: []Identifier{{System: SysPlan, Value: p.ID}},
		Status:     "active", Intent: "plan",
		Title:   "Plán dne pro pacienta",
		Subject: Reference{Reference: "Patient/" + cil.Pacient},
		Period:  &Period{Start: p.SimCas.Format(time.RFC3339)},
		Created: p.SchvalenoAt.Format(time.RFC3339),
	}
	if cil.Encounter != "" {
		cp.Encounter = &Reference{Reference: "Encounter/" + cil.Encounter}
	}
	if p.Schvalil != "" {
		cp.Author = &Reference{Display: p.Schvalil}
	}
	var podpora []string
	for _, v := range p.Vety {
		a := cpActivity{Detail: cpDetail{
			Code:        &CodeableConcept{Coding: []Coding{{System: csOblastPlanu, Code: v.Oblast}}},
			Status:      "in-progress",
			Description: v.Text,
		}}
		if v.Cas != nil {
			a.Detail.Status = "scheduled"
		}
		od := casPtr(v.Cas)
		if od == "" {
			od = casPtr(v.Od)
		}
		if od != "" || v.Do != nil {
			a.Detail.ScheduledPeriod = &Period{Start: od, End: casPtr(v.Do)}
		}
		var e exts
		if v.Stav != "" {
			e.code(extStavVety, v.Stav)
		}
		for _, z := range v.Zdroje {
			if ref, ok := cil.Polozky[z]; ok {
				e = append(e, Extension{URL: extBase + extZdrojVety, ValueReference: &Reference{Reference: ref, Display: z}})
				if !slices.Contains(podpora, ref) {
					podpora = append(podpora, ref)
				}
			} else {
				e.str(extZdrojVety, z)
			}
		}
		a.Extension = e
		cp.Activity = append(cp.Activity, a)
	}
	for _, ref := range podpora {
		cp.SupportingInfo = append(cp.SupportingInfo, Reference{Reference: ref})
	}
	return json.Marshal(cp)
}

type provenance struct {
	ResourceType string      `json:"resourceType"`
	Meta         *Meta       `json:"meta"`
	Target       []Reference `json:"target"`
	Recorded     string      `json:"recorded"`
	Agent        []provAgent `json:"agent"`
}

type provAgent struct {
	Type *CodeableConcept `json:"type,omitempty"`
	Who  Reference        `json:"who"`
}

// Provenance records that this app wrote targets ("Type/id") at kdy, on
// behalf of kdo (a nurse's name, may be empty).
func Provenance(targets []string, kdo string, kdy time.Time) (json.RawMessage, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("fhir: Provenance without targets")
	}
	p := provenance{
		ResourceType: "Provenance", Meta: &Meta{Tag: []Coding{TagPlanno}},
		Recorded: kdy.Format(time.RFC3339),
		Agent: []provAgent{{
			Type: &CodeableConcept{Coding: []Coding{{System: sysProvenanceAgent, Code: "assembler"}}},
			Who:  Reference{Display: "Planno"},
		}},
	}
	if kdo != "" {
		p.Agent = append(p.Agent, provAgent{
			Type: &CodeableConcept{Coding: []Coding{{System: sysProvenanceAgent, Code: "author"}}},
			Who:  Reference{Display: kdo},
		})
	}
	for _, t := range targets {
		p.Target = append(p.Target, Reference{Reference: t})
	}
	return json.Marshal(p)
}

// Upozorneni is an alert from the patient's tablet.
type Upozorneni struct {
	ID        string // our alert id (uuid)
	Typ       string // je_mi_zle | zavolat_sestru | nerozumi
	VetaText  string // nerozumi: the sentence the patient did not understand
	Vytvoreno time.Time
	Vyrizeno  *time.Time
	Vyridil   string
	Odvolano  bool // withdrawn by the patient
}

// IDUpozorneni is the Communication id of an alert; alert ids are uuids, so
// no patient prefix is needed (and a foreign card id could be too long).
func IDUpozorneni(id string) string { return fhirID("planno-upoz", strings.ReplaceAll(id, "-", "")) }

type communication struct {
	ResourceType string            `json:"resourceType"`
	ID           string            `json:"id"`
	Meta         *Meta             `json:"meta"`
	Identifier   []Identifier      `json:"identifier"`
	Status       string            `json:"status"`
	StatusReason *CodeableConcept  `json:"statusReason,omitempty"`
	Category     []CodeableConcept `json:"category"`
	Priority     string            `json:"priority"`
	Subject      Reference         `json:"subject"`
	Encounter    *Reference        `json:"encounter,omitempty"`
	About        []Reference       `json:"about,omitempty"`
	Sent         string            `json:"sent"`
	Received     string            `json:"received,omitempty"`
	Sender       Reference         `json:"sender"`
	Recipient    []Reference       `json:"recipient"`
	Payload      []cmPayload       `json:"payload"`
	Note         []Annotation      `json:"note,omitempty"`
}

type cmPayload struct {
	ContentString string `json:"contentString"`
}

const (
	sysCommCategory = "http://terminology.hl7.org/CodeSystem/communication-category"
	SysUpozorneni   = Base + "/NamingSystem/upozorneni-id"
)

// ZpravaUpozorneni writes a tablet alert as a Communication: from the patient to the ward nurse,
// in progress until a nurse handles it (completed) or the patient withdraws
// it (stopped). nerozumi points at the CarePlan (carePlan = its id, may be
// empty) and quotes the sentence.
func ZpravaUpozorneni(cil CilPlanu, carePlan string, u Upozorneni, fiktivni bool) (json.RawMessage, error) {
	if u.ID == "" || cil.Pacient == "" {
		return nil, fmt.Errorf("fhir: Communication needs an alert id and a patient")
	}
	meta := &Meta{Tag: []Coding{TagPlanno}}
	if fiktivni {
		meta.Security = []Coding{{System: sysActReason, Code: "HTEST", Display: "test health data"}}
	}
	c := communication{
		ResourceType: "Communication", ID: IDUpozorneni(u.ID), Meta: meta,
		Identifier: []Identifier{{System: SysUpozorneni, Value: u.ID}},
		Status:     "in-progress",
		Subject:    Reference{Reference: "Patient/" + cil.Pacient},
		Sent:       u.Vytvoreno.Format(time.RFC3339),
		Sender:     Reference{Reference: "Patient/" + cil.Pacient},
		Recipient:  []Reference{{Display: "sestra na oddělení"}},
	}
	if cil.Encounter != "" {
		c.Encounter = &Reference{Reference: "Encounter/" + cil.Encounter}
	}
	switch u.Typ {
	case "je_mi_zle":
		c.Category = []CodeableConcept{{Coding: []Coding{{System: sysCommCategory, Code: "alert"}}, Text: "Je mi špatně"}}
		c.Priority = "urgent"
		c.Payload = []cmPayload{{ContentString: "Pacient na tabletu hlásí: „Je mi špatně.“"}}
	case "zavolat_sestru":
		c.Category = []CodeableConcept{{Coding: []Coding{{System: sysCommCategory, Code: "notification"}}, Text: "Zavolat sestru"}}
		c.Priority = "asap"
		c.Payload = []cmPayload{{ContentString: "Pacient na tabletu žádá sestru."}}
	case "nerozumi":
		c.Category = []CodeableConcept{{Coding: []Coding{{System: sysCommCategory, Code: "notification"}}, Text: "Nerozumí plánu"}}
		c.Priority = "routine"
		text := "Pacient nerozumí větě plánu dne."
		if u.VetaText != "" {
			text = "Pacient nerozumí větě plánu dne: „" + u.VetaText + "“"
		}
		c.Payload = []cmPayload{{ContentString: text}}
		if carePlan != "" {
			c.About = []Reference{{Reference: "CarePlan/" + carePlan}}
		}
	default:
		return nil, fmt.Errorf("fhir: unknown alert type %q", u.Typ)
	}
	if u.Vyrizeno != nil {
		c.Received = u.Vyrizeno.Format(time.RFC3339)
		if u.Odvolano {
			c.Status = "stopped"
			c.StatusReason = &CodeableConcept{Text: "Odvoláno pacientem"}
		} else {
			c.Status = "completed"
			if u.Vyridil != "" {
				c.Note = []Annotation{{Text: "Vyřídil(a): " + u.Vyridil}}
			}
		}
	}
	return json.Marshal(c)
}
