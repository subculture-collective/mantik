package secfilings

import (
	"encoding/xml"
	"strconv"
	"strings"
	"time"
)

// Schedule13GDocument is the cover-page subset of a structured (XML)
// Schedule 13G passive beneficial-ownership statement: issuer, event date,
// and the first reporting person's aggregate shares and class percent.
// Older HTML/text 13G filings are not parsed in this version; their raw
// documents remain in the acquisition journal.
type Schedule13GDocument struct {
	IssuerCIK  string
	IssuerName string
	PersonName string
	Percent    string
	Shares     string
	EventDate  time.Time
}

type schedule13GWire struct {
	XMLName xml.Name `xml:"edgarSubmission"`
	Form    struct {
		Cover struct {
			EventDate string `xml:"eventDateRequiresFilingThisStatement"`
			Issuer    struct {
				CIK  string `xml:"issuerCik"`
				Name string `xml:"issuerName"`
			} `xml:"issuerInfo"`
		} `xml:"coverPageHeader"`
		Persons []struct {
			Name    string `xml:"reportingPersonName"`
			Shares  string `xml:"reportingPersonBeneficiallyOwnedAggregateNumberOfShares"`
			Percent string `xml:"classPercent"`
		} `xml:"coverPageHeaderReportingPersonDetails"`
	} `xml:"formData"`
}

// ParseSchedule13G parses one structured Schedule 13G document. Documents
// without the XML cover structure (older HTML/text filings) are unsupported.
func ParseSchedule13G(body []byte) (Schedule13GDocument, error) {
	var wire schedule13GWire
	if err := xml.Unmarshal(body, &wire); err != nil {
		return Schedule13GDocument{}, ErrConnectorUnavailable
	}
	issuerCIK, ok := NormalizeCIK(wire.Form.Cover.Issuer.CIK)
	if !ok || len(wire.Form.Persons) == 0 {
		return Schedule13GDocument{}, ErrConnectorUnavailable
	}
	eventDate, err := time.Parse("01/02/2006", strings.TrimSpace(wire.Form.Cover.EventDate))
	if err != nil {
		return Schedule13GDocument{}, ErrConnectorUnavailable
	}
	first := wire.Form.Persons[0]
	doc := Schedule13GDocument{
		IssuerCIK:  issuerCIK,
		IssuerName: strings.TrimSpace(wire.Form.Cover.Issuer.Name),
		PersonName: strings.TrimSpace(first.Name),
		Percent:    strings.TrimSpace(first.Percent),
		Shares:     strings.TrimSpace(first.Shares),
		EventDate:  eventDate.UTC(),
	}
	if doc.IssuerName == "" || doc.Shares == "" {
		return Schedule13GDocument{}, ErrConnectorUnavailable
	}
	return doc, nil
}

// Schedule13GActivity maps one parsed 13G cover page to an observed_holding
// snapshot: the aggregate shares beneficially owned by the first reporting
// person as of the event date. Passive 13G holdings arrive weeks after
// quarter-end, so they are research material — the follow-proposal owner
// already rejects holdings snapshots. Fractional share counts are skipped
// rather than rounded via ErrInvalidInput from the caller.
func (d Schedule13GDocument) Schedule13GActivity(symbol string) (ParsedActivity, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if !tickerPattern.MatchString(symbol) || d.EventDate.IsZero() {
		return ParsedActivity{}, ErrInvalidInput
	}
	shares, ok := ParseDecimalUnits(d.Shares)
	if !ok || shares <= 0 || shares > 100000000000 {
		return ParsedActivity{}, ErrInvalidInput
	}
	person := d.PersonName
	if person == "" {
		person = "unknown reporting person"
	}
	text := "Schedule 13G: " + person + " beneficially owned " + strconv.FormatInt(shares, 10) +
		" shares of " + symbol + " (" + d.IssuerName + ") as of " + d.EventDate.Format(time.DateOnly)
	if d.Percent != "" {
		text += " (" + d.Percent + "% of class)"
	}
	return ParsedActivity{
		Kind: "observed_holding", State: "snapshot", Symbol: symbol,
		Side: "long", QuantityUnits: shares, PriceCents: 0,
		OccurredAt: d.EventDate, Index: 1, Text: text,
	}, nil
}
