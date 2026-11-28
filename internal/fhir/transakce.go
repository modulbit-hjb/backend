package fhir

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// platneID is the FHIR R4 id datatype.
var platneID = regexp.MustCompile(`^[A-Za-z0-9\-.]{1,64}$`)

// Transakce turns a collection or searchset Bundle into a transaction a FHIR
// server can apply: every entry becomes PUT <type>/<id>, so the server keeps
// the ids from the Bundle and references like "Patient/FIKT-001" stay valid.
// Sending the same transaction twice updates the resources instead of
// creating copies.
//
// base is the server's base URL ("http://iris:52773/fhir/r4"); entries get
// fullUrl base/<type>/<id>. An empty base leaves fullUrl out, which FHIR
// allows for PUT. OperationOutcome entries of a searchset are dropped.
// b is not modified.
func Transakce(b *Bundle, base string) (*Bundle, error) {
	if b == nil || b.ResourceType != "Bundle" {
		return nil, fmt.Errorf("fhir: transakce needs a Bundle")
	}
	if b.Type != "collection" && b.Type != "searchset" {
		return nil, fmt.Errorf("fhir: transakce from a %q Bundle; expected collection or searchset", b.Type)
	}
	base = strings.TrimRight(base, "/")

	out := &Bundle{ResourceType: "Bundle", ID: b.ID, Meta: b.Meta, Type: "transaction", Timestamp: b.Timestamp}
	videno := map[string]int{}
	var chyby []string
	for i, e := range b.Entry {
		var h struct {
			ResourceType string `json:"resourceType"`
			ID           string `json:"id"`
		}
		if err := json.Unmarshal(e.Resource, &h); err != nil || h.ResourceType == "" {
			chyby = append(chyby, fmt.Sprintf("entry[%d]: not a resource", i))
			continue
		}
		if h.ResourceType == "OperationOutcome" && b.Type == "searchset" {
			continue
		}
		if !platneID.MatchString(h.ID) {
			chyby = append(chyby, fmt.Sprintf("entry[%d] (%s): id %q is not a valid FHIR id", i, h.ResourceType, h.ID))
			continue
		}
		url := h.ResourceType + "/" + h.ID
		if j, ok := videno[url]; ok {
			chyby = append(chyby, fmt.Sprintf("entry[%d]: %s is already entry[%d]", i, url, j))
			continue
		}
		videno[url] = i

		ne := Entry{Resource: e.Resource, Request: &EntryRequest{Method: "PUT", URL: url}}
		if base != "" {
			ne.FullURL = base + "/" + url
		}
		out.Entry = append(out.Entry, ne)
	}
	if len(chyby) > 0 {
		return nil, fmt.Errorf("fhir: transakce: %s", strings.Join(chyby, "; "))
	}
	return out, nil
}
