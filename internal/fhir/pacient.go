package fhir

import "strconv"

// ShrnutiPacienta is what a patient list shows about a FHIR Patient, read
// the same way Import reads it into the card.
type ShrnutiPacienta struct {
	// KartaID is the card id an import of this Patient gets: our karta-id
	// identifier, else the first identifier, else the resource id.
	KartaID string `json:"karta_id"`
	Jmeno   string `json:"jmeno"`
	Pohlavi string `json:"pohlavi,omitempty"`
	Rocnik  *int   `json:"rocnik,omitempty"`
}

func Shrnuti(r *Resource) ShrnutiPacienta {
	var s ShrnutiPacienta
	for _, i := range r.Identifier {
		if i.System == SysKarta && i.Value != "" {
			s.KartaID = i.Value
		}
	}
	if s.KartaID == "" && len(r.Identifier) > 0 {
		s.KartaID = r.Identifier[0].Value
	}
	if s.KartaID == "" {
		s.KartaID = r.ID
	}
	if len(r.Name) > 0 {
		n := r.Name[0]
		s.Jmeno = n.Text
		if s.Jmeno == "" {
			s.Jmeno = spoj(" ", append(append([]string(nil), n.Given...), n.Family))
		}
	}
	switch {
	case r.e(extPohlavi) != "":
		s.Pohlavi = r.e(extPohlavi)
	case r.Gender == "male":
		s.Pohlavi = "muž"
	case r.Gender == "female":
		s.Pohlavi = "žena"
	}
	if len(r.BirthDate) >= 4 {
		if y, err := strconv.Atoi(r.BirthDate[:4]); err == nil {
			s.Rocnik = &y
		}
	}
	return s
}
