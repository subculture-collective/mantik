package secfilings

import (
	"encoding/xml"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ParsedActivity is one structured observation extracted from a filing
// document. The caller maps it into a mantik-copy-recording-v1 manifest;
// kinds preserve what the filing actually asserts.
type ParsedActivity struct {
	Kind          string // claimed_trade, observed_fill, observed_holding
	State         string
	Symbol        string
	Side          string // buy, sell, long, flat
	QuantityUnits int64
	PriceCents    int64
	OccurredAt    time.Time
	Index         int // 1-based position of the source transaction in the document
	Text          string
}

// Form4Document is the structured subset of an SEC ownership report
// (Form 4) needed for copy observations: issuer, reporting owners, and
// non-derivative transactions. Derivative transactions are not parsed in
// this version; their raw document remains in the acquisition journal.
type Form4Document struct {
	IssuerCIK    string
	IssuerName   string
	IssuerSymbol string
	OwnerCIKs    []string
	OwnerNames   []string
	// OwnerRoles holds each reporting owner's stated relationship to the
	// issuer, in the same order as OwnerCIKs.
	OwnerRoles   []Form4Roles
	Transactions []Form4Transaction
}

// Form4Roles is a reporting owner's relationship to the issuer.
type Form4Roles struct {
	Director     bool
	Officer      bool
	TenPercent   bool
	Other        bool
	OfficerTitle string
}

// Insider reports whether the owner is an officer, director or 10% owner.
func (r Form4Roles) Insider() bool { return r.Director || r.Officer || r.TenPercent }

type Form4Transaction struct {
	Index            int
	Date             time.Time
	Code             string
	Shares           string
	PricePerShare    string
	AcquiredDisposed string
	SharesOwnedAfter string
}

type form4Wire struct {
	XMLName xml.Name `xml:"ownershipDocument"`
	Issuer  struct {
		CIK    string `xml:"issuerCik"`
		Name   string `xml:"issuerName"`
		Symbol string `xml:"issuerTradingSymbol"`
	} `xml:"issuer"`
	Owners []struct {
		ID struct {
			CIK  string `xml:"rptOwnerCik"`
			Name string `xml:"rptOwnerName"`
		} `xml:"reportingOwnerId"`
		Relationship struct {
			Director     string `xml:"isDirector"`
			Officer      string `xml:"isOfficer"`
			TenPercent   string `xml:"isTenPercentOwner"`
			Other        string `xml:"isOther"`
			OfficerTitle string `xml:"officerTitle"`
		} `xml:"reportingOwnerRelationship"`
	} `xml:"reportingOwner"`
	NonDerivativeTable struct {
		Transactions []struct {
			Date struct {
				Value string `xml:"value"`
			} `xml:"transactionDate"`
			Coding struct {
				Code string `xml:"transactionCode"`
			} `xml:"transactionCoding"`
			Amounts struct {
				Shares struct {
					Value string `xml:"value"`
				} `xml:"transactionShares"`
				Price struct {
					Value string `xml:"value"`
				} `xml:"transactionPricePerShare"`
				AcquiredDisposed struct {
					Value string `xml:"value"`
				} `xml:"transactionAcquiredDisposedCode"`
			} `xml:"transactionAmounts"`
			PostAmounts struct {
				SharesOwned struct {
					Value string `xml:"value"`
				} `xml:"sharesOwnedFollowingTransaction"`
			} `xml:"postTransactionAmounts"`
		} `xml:"nonDerivativeTransaction"`
	} `xml:"nonDerivativeTable"`
}

// ParseForm4 parses one Form 4 ownership document.
func ParseForm4(body []byte) (Form4Document, error) {
	var wire form4Wire
	if err := xml.Unmarshal(body, &wire); err != nil {
		return Form4Document{}, ErrConnectorUnavailable
	}
	issuerCIK, ok := NormalizeCIK(wire.Issuer.CIK)
	if !ok {
		return Form4Document{}, ErrConnectorUnavailable
	}
	symbol := strings.ToUpper(strings.TrimSpace(wire.Issuer.Symbol))
	if !tickerPattern.MatchString(symbol) {
		return Form4Document{}, ErrConnectorUnavailable
	}
	doc := Form4Document{
		IssuerCIK:    issuerCIK,
		IssuerName:   strings.TrimSpace(wire.Issuer.Name),
		IssuerSymbol: symbol,
	}
	for _, o := range wire.Owners {
		cik, ok := NormalizeCIK(o.ID.CIK)
		if !ok {
			return Form4Document{}, ErrConnectorUnavailable
		}
		doc.OwnerCIKs = append(doc.OwnerCIKs, cik)
		doc.OwnerNames = append(doc.OwnerNames, strings.TrimSpace(o.ID.Name))
		rel := o.Relationship
		doc.OwnerRoles = append(doc.OwnerRoles, Form4Roles{
			Director: xmlTrue(rel.Director), Officer: xmlTrue(rel.Officer),
			TenPercent: xmlTrue(rel.TenPercent), Other: xmlTrue(rel.Other),
			OfficerTitle: strings.TrimSpace(rel.OfficerTitle),
		})
	}
	if len(doc.OwnerCIKs) == 0 {
		return Form4Document{}, ErrConnectorUnavailable
	}
	for i, t := range wire.NonDerivativeTable.Transactions {
		date, err := parseXSDate(strings.TrimSpace(t.Date.Value))
		if err != nil {
			return Form4Document{}, ErrConnectorUnavailable
		}
		doc.Transactions = append(doc.Transactions, Form4Transaction{
			Index:            i + 1,
			Date:             date,
			Code:             strings.ToUpper(strings.TrimSpace(t.Coding.Code)),
			Shares:           strings.TrimSpace(t.Amounts.Shares.Value),
			PricePerShare:    strings.TrimSpace(t.Amounts.Price.Value),
			AcquiredDisposed: strings.ToUpper(strings.TrimSpace(t.Amounts.AcquiredDisposed.Value)),
			SharesOwnedAfter: strings.TrimSpace(t.PostAmounts.SharesOwned.Value),
		})
	}
	return doc, nil
}

// xmlTrue reads an xs:boolean, which Form 4 writes as 1/0 or true/false.
func xmlTrue(s string) bool {
	s = strings.TrimSpace(s)
	return s == "1" || strings.EqualFold(s, "true")
}

// OpenMarketPurchases totals the filing's open-market purchases: code P
// transactions that acquired whole shares at a price exact in cents. A
// purchase whose shares or price cannot be read exactly is left out of the
// total rather than estimated; unread reports how many were left out.
func (d Form4Document) OpenMarketPurchases() (shares, cents int64, unread int) {
	for _, t := range d.Transactions {
		if t.Code != "P" || t.AcquiredDisposed != "A" {
			continue
		}
		n, okShares := ParseDecimalUnits(t.Shares)
		price, okPrice := ParsePriceCents(t.PricePerShare)
		if !okShares || !okPrice || n <= 0 || n > 100000000000 || price <= 0 || price > 100000000 || price > (math.MaxInt64-cents)/n {
			unread++
			continue
		}
		shares += n
		cents += n * price
	}
	return shares, cents, unread
}

// parseXSDate reads an xs:date, which may carry a timezone suffix, as the
// calendar date it names.
func parseXSDate(s string) (time.Time, error) {
	t, err := time.Parse(time.DateOnly+"Z07:00", s)
	if err != nil {
		return time.Parse(time.DateOnly, s)
	}
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC), nil
}

// ParseDecimalUnits converts a non-negative decimal string to integer units,
// reporting false when the value is not an exact integer.
func ParseDecimalUnits(s string) (int64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" || strings.HasPrefix(s, "-") {
		return 0, false
	}
	if strings.ContainsAny(s, "eE") {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || f < 0 || f != float64(int64(f)) {
			return 0, false
		}
		return int64(f), true
	}
	whole, frac, hasFrac := strings.Cut(s, ".")
	if hasFrac && strings.Trim(frac, "0") != "" {
		return 0, false
	}
	v, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// ParsePriceCents converts a per-share price decimal string to exact cents,
// reporting false when the price is not representable in whole cents.
func ParsePriceCents(s string) (int64, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" || strings.HasPrefix(s, "-") {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	frac = (frac + "00")[:min(len(frac)+2, 2)]
	if len(s) > len(whole)+1 && strings.Trim(s[len(whole)+1:], "0") != "" && len(strings.Trim(s[len(whole)+1:], "0")) > 0 {
		// More than two fractional digits with a non-zero digit beyond
		// cents cannot be represented exactly.
		extra := s[len(whole)+1:]
		if len(extra) > 2 && strings.Trim(extra[2:], "0") != "" {
			return 0, false
		}
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, false
	}
	return w*100 + f, true
}

// Form4Activities maps parsed Form 4 P (open-market purchase) and S (sale)
// transactions to copy observations: one observed_fill per transaction and
// one observed_holding snapshot from post-transaction shares owned. Other
// transaction codes (grants, gifts, conversions) are not open-market trades
// and are skipped; transactions with non-integer share counts are skipped
// rather than rounded. A price that is not exact in cents is retained as an
// absent price claim (0) instead of being rounded.
func (d Form4Document) Form4Activities(labelCIK string) []ParsedActivity {
	ownerName := labelCIK
	for i, cik := range d.OwnerCIKs {
		if cik == labelCIK && i < len(d.OwnerNames) {
			ownerName = d.OwnerNames[i]
		}
	}
	var out []ParsedActivity
	for _, t := range d.Transactions {
		var side string
		switch t.Code {
		case "P":
			if t.AcquiredDisposed != "A" {
				continue
			}
			side = "buy"
		case "S":
			if t.AcquiredDisposed != "D" {
				continue
			}
			side = "sell"
		default:
			continue
		}
		shares, ok := ParseDecimalUnits(t.Shares)
		if !ok || shares <= 0 || shares > 100000000000 {
			continue
		}
		price, exact := ParsePriceCents(t.PricePerShare)
		if !exact || price > 100000000 {
			price = 0
		}
		verb := "SELL"
		if side == "buy" {
			verb = "BUY"
		}
		text := "Form 4: " + ownerName + " " + verb + " " + strconv.FormatInt(shares, 10) +
			" shares of " + d.IssuerSymbol + " (" + d.IssuerName + ") on " +
			t.Date.Format(time.DateOnly) + ", code " + t.Code
		if price > 0 {
			text += " at $" + t.PricePerShare + "/share"
		}
		out = append(out, ParsedActivity{
			Kind: "observed_fill", State: "reported", Symbol: d.IssuerSymbol,
			Side: side, QuantityUnits: shares, PriceCents: price,
			OccurredAt: t.Date, Index: t.Index, Text: text,
		})
		if owned, ok := ParseDecimalUnits(t.SharesOwnedAfter); ok && owned <= 100000000000 {
			hside, htext := "long", "Form 4 holdings: "+ownerName+" held "+strconv.FormatInt(owned, 10)+
				" shares of "+d.IssuerSymbol+" ("+d.IssuerName+") after transaction on "+t.Date.Format(time.DateOnly)
			if owned == 0 {
				hside = "flat"
			}
			out = append(out, ParsedActivity{
				Kind: "observed_holding", State: "snapshot", Symbol: d.IssuerSymbol,
				Side: hside, QuantityUnits: owned, PriceCents: 0,
				OccurredAt: t.Date, Index: t.Index, Text: htext,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Index != out[j].Index {
			return out[i].Index < out[j].Index
		}
		return out[i].Kind == "observed_fill" && out[j].Kind != "observed_fill"
	})
	return out
}

// Form144Document is the structured subset of a Form 144 notice: issuer,
// proposed-sale amount, and sale/notice dates.
type Form144Document struct {
	IssuerCIK  string
	IssuerName string
	PersonName string
	UnitsSold  string
	NoticeDate time.Time
	ApproxDate time.Time
}

type form144Wire struct {
	XMLName xml.Name `xml:"edgarSubmission"`
	Form    struct {
		Issuer struct {
			CIK        string `xml:"issuerCik"`
			Name       string `xml:"issuerName"`
			PersonName string `xml:"nameOfPersonForWhoseAccountTheSecuritiesAreToBeSold"`
		} `xml:"issuerInfo"`
		Notice struct {
			Date string `xml:"noticeDate"`
		} `xml:"noticeSignature"`
		Info struct {
			UnitsSold  string `xml:"noOfUnitsSold"`
			ApproxDate string `xml:"approxSaleDate"`
		} `xml:"securitiesInformation"`
	} `xml:"formData"`
}

// ParseForm144 parses one Form 144 notice document.
func ParseForm144(body []byte) (Form144Document, error) {
	var wire form144Wire
	if err := xml.Unmarshal(body, &wire); err != nil {
		return Form144Document{}, ErrConnectorUnavailable
	}
	issuerCIK, ok := NormalizeCIK(wire.Form.Issuer.CIK)
	if !ok {
		return Form144Document{}, ErrConnectorUnavailable
	}
	doc := Form144Document{
		IssuerCIK:  issuerCIK,
		IssuerName: strings.TrimSpace(wire.Form.Issuer.Name),
		PersonName: strings.TrimSpace(wire.Form.Issuer.PersonName),
		UnitsSold:  strings.TrimSpace(wire.Form.Info.UnitsSold),
	}
	parseDateLoose := func(s string) time.Time {
		s = strings.TrimSpace(s)
		if s == "" {
			return time.Time{}
		}
		for _, layout := range []string{time.DateOnly, "01/02/2006", "1/2/2006"} {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC()
			}
		}
		return time.Time{}
	}
	doc.NoticeDate = parseDateLoose(wire.Form.Notice.Date)
	doc.ApproxDate = parseDateLoose(wire.Form.Info.ApproxDate)
	return doc, nil
}

// Form144Activity maps one Form 144 notice to a claimed_trade observation:
// a proposed sale is a declared intent, not an observed fill. The symbol
// comes from the watched issuer entity's ticker list, which the caller
// supplies after verifying it is unambiguous.
func (d Form144Document) Form144Activity(symbol string, filingDate time.Time) (ParsedActivity, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	if !tickerPattern.MatchString(symbol) {
		return ParsedActivity{}, ErrInvalidInput
	}
	units, ok := ParseDecimalUnits(d.UnitsSold)
	if !ok || units <= 0 || units > 100000000000 {
		return ParsedActivity{}, errors.New("form 144 units not a positive integer within bounds")
	}
	occurred := d.NoticeDate
	if occurred.IsZero() {
		occurred = d.ApproxDate
	}
	if occurred.IsZero() {
		occurred = filingDate
	}
	if occurred.IsZero() {
		return ParsedActivity{}, errors.New("form 144 has no usable date")
	}
	person := d.PersonName
	if person == "" {
		person = "unknown seller"
	}
	text := "Form 144: " + person + " proposed to sell " + strconv.FormatInt(units, 10) +
		" shares of " + symbol + " (" + d.IssuerName + ") around " + occurred.Format(time.DateOnly)
	return ParsedActivity{
		Kind: "claimed_trade", State: "declared", Symbol: symbol,
		Side: "sell", QuantityUnits: units, PriceCents: 0,
		OccurredAt: occurred, Index: 1, Text: text,
	}, nil
}
