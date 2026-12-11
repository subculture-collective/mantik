package secfilings

import (
	"encoding/xml"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Form13FCover is the header subset of a 13F-HR primary document: reporting
// period and filing manager name.
type Form13FCover struct {
	ManagerName string
	Period      time.Time
}

type form13FCoverWire struct {
	XMLName xml.Name `xml:"edgarSubmission"`
	Header  struct {
		FilerInfo struct {
			Period string `xml:"periodOfReport"`
		} `xml:"filerInfo"`
	} `xml:"headerData"`
	Form struct {
		Cover struct {
			Quarter string `xml:"reportCalendarOrQuarter"`
			Manager struct {
				Name string `xml:"name"`
			} `xml:"filingManager"`
		} `xml:"coverPage"`
	} `xml:"formData"`
}

// ParseForm13FCover reads the reporting period and manager name from a 13F
// primary document (the header/cover file, not the information table).
func ParseForm13FCover(body []byte) (Form13FCover, error) {
	var wire form13FCoverWire
	if err := xml.Unmarshal(body, &wire); err != nil {
		return Form13FCover{}, ErrConnectorUnavailable
	}
	periodText := strings.TrimSpace(wire.Header.FilerInfo.Period)
	if periodText == "" {
		periodText = strings.TrimSpace(wire.Form.Cover.Quarter)
	}
	period, err := parse13FDate(periodText)
	if err != nil {
		return Form13FCover{}, ErrConnectorUnavailable
	}
	manager := strings.TrimSpace(wire.Form.Cover.Manager.Name)
	if manager == "" {
		return Form13FCover{}, ErrConnectorUnavailable
	}
	return Form13FCover{ManagerName: manager, Period: period}, nil
}

func parse13FDate(s string) (time.Time, error) {
	for _, layout := range []string{"01-02-2006", "01/02/2006", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, ErrConnectorUnavailable
}

// Form13FHolding is one aggregated information-table position by CUSIP.
type Form13FHolding struct {
	CUSIP  string
	Name   string
	Shares int64
}

type informationTableWire struct {
	XMLName xml.Name `xml:"informationTable"`
	Rows    []struct {
		Name    string `xml:"nameOfIssuer"`
		CUSIP   string `xml:"cusip"`
		PutCall string `xml:"putCall"`
		Shares  struct {
			ShareCount string `xml:"sshPrnamt"`
			Type       string `xml:"sshPrnamtType"`
		} `xml:"shrsOrPrnAmt"`
	} `xml:"infoTable"`
}

// ParseInformationTable aggregates one 13F information table by CUSIP,
// summing share rows across managers/discretion lines. Option rows
// (putCall), principal amounts (sshPrnamtType other than SH) and rows without
// an integer share amount are skipped.
func ParseInformationTable(body []byte) ([]Form13FHolding, error) {
	var wire informationTableWire
	if err := xml.Unmarshal(body, &wire); err != nil {
		return nil, ErrConnectorUnavailable
	}
	byCusip := map[string]*Form13FHolding{}
	order := []string{}
	for _, r := range wire.Rows {
		if strings.TrimSpace(r.PutCall) != "" || strings.TrimSpace(r.Shares.Type) != "SH" {
			continue
		}
		shares, ok := ParseDecimalUnits(r.Shares.ShareCount)
		if !ok {
			continue
		}
		cusip := strings.TrimSpace(r.CUSIP)
		if cusip == "" {
			continue
		}
		h := byCusip[cusip]
		if h == nil {
			h = &Form13FHolding{CUSIP: cusip, Name: strings.TrimSpace(r.Name)}
			byCusip[cusip] = h
			order = append(order, cusip)
		}
		h.Shares += shares
	}
	out := make([]Form13FHolding, 0, len(order))
	for _, cusip := range order {
		out = append(out, *byCusip[cusip])
	}
	return out, nil
}

var issuerNameJunk = regexp.MustCompile(`[^A-Z0-9]+`)

var issuerNameDrop = map[string]bool{
	"INC": true, "CORP": true, "CORPORATION": true, "COMPANY": true, "CO": true,
	"PLC": true, "LTD": true, "LIMITED": true, "HOLDINGS": true, "HOLDING": true,
	"GROUP": true, "THE": true, "NEW": true, "CLASS": true,
}

// NormalizeIssuerName canonicalizes an issuer name for exact-match ticker
// mapping: uppercase alphanumerics, corporate-form words dropped. The same
// normalization is applied to both 13F issuer names and directory titles, so
// only names that agree after normalization match.
func NormalizeIssuerName(s string) string {
	cleaned := issuerNameJunk.ReplaceAllString(strings.ToUpper(s), " ")
	var tokens []string
	for _, tok := range strings.Fields(cleaned) {
		if !issuerNameDrop[tok] {
			tokens = append(tokens, tok)
		}
	}
	return strings.Join(tokens, " ")
}

// Form13FActivity maps one aggregated holding to an observed_holding
// snapshot at the reporting period end. The caller supplies the ticker
// mapped from the issuer name (unique normalized match in the EDGAR tickers
// directory); holdings are research material reported weeks after quarter
// end, and holdings snapshots never derive follow proposals.
func (c Form13FCover) Form13FActivity(h Form13FHolding, ticker string, index int) (ParsedActivity, error) {
	ticker = strings.ToUpper(strings.TrimSpace(ticker))
	if !tickerPattern.MatchString(ticker) || c.Period.IsZero() || h.Shares <= 0 || h.Shares > 100000000000 || index < 1 {
		return ParsedActivity{}, ErrInvalidInput
	}
	text := "Form 13F: " + c.ManagerName + " held " + strconv.FormatInt(h.Shares, 10) +
		" shares of " + ticker + " (" + h.Name + ", CUSIP " + h.CUSIP + ") at " + c.Period.Format(time.DateOnly)
	return ParsedActivity{
		Kind: "observed_holding", State: "snapshot", Symbol: ticker,
		Side: "long", QuantityUnits: h.Shares, PriceCents: 0,
		OccurredAt: c.Period, Index: index, Text: text,
	}, nil
}
