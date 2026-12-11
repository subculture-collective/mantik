package secfilings

import (
	"encoding/xml"
	"strings"
	"time"
)

// schedule13DWire is the structured Schedule 13D that EDGAR has received since
// December 2024. Its element names differ from the 13G ones, including their
// case (issuerCIK here, issuerCik there).
type schedule13DWire struct {
	XMLName xml.Name `xml:"edgarSubmission"`
	Form    struct {
		Cover struct {
			EventDate string `xml:"dateOfEvent"`
			Issuer    struct {
				CIK  string `xml:"issuerCIK"`
				Name string `xml:"issuerName"`
			} `xml:"issuerInfo"`
		} `xml:"coverPageHeader"`
		Persons []struct {
			Name    string `xml:"reportingPersonName"`
			Shares  string `xml:"aggregateAmountOwned"`
			Percent string `xml:"percentOfClass"`
		} `xml:"reportingPersons>reportingPersonInfo"`
	} `xml:"formData"`
}

// ParseSchedule13DXML parses one structured Schedule 13D or 13D/A. Older HTML
// filings belong to ParseSchedule13D.
func ParseSchedule13DXML(body []byte) (Schedule13DDocument, error) {
	var wire schedule13DWire
	if err := xml.Unmarshal(body, &wire); err != nil {
		return Schedule13DDocument{}, ErrConnectorUnavailable
	}
	issuerCIK, ok := NormalizeCIK(wire.Form.Cover.Issuer.CIK)
	if !ok || len(wire.Form.Persons) == 0 {
		return Schedule13DDocument{}, ErrConnectorUnavailable
	}
	eventDate, err := time.Parse("01/02/2006", strings.TrimSpace(wire.Form.Cover.EventDate))
	if err != nil {
		return Schedule13DDocument{}, ErrConnectorUnavailable
	}
	first := wire.Form.Persons[0]
	doc := Schedule13DDocument{
		IssuerCIK:  issuerCIK,
		IssuerName: strings.TrimSpace(wire.Form.Cover.Issuer.Name),
		PersonName: strings.TrimSpace(first.Name),
		Shares:     strings.TrimSpace(first.Shares),
		EventDate:  eventDate.UTC(),
	}
	// The HTML cover's percentage carries its sign; match it.
	if percent := strings.TrimSpace(first.Percent); percent != "" {
		doc.Percent = percent + "%"
	}
	if doc.IssuerName == "" || doc.Shares == "" {
		return Schedule13DDocument{}, ErrConnectorUnavailable
	}
	return doc, nil
}
