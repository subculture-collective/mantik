package secfilings

import (
	"context"
	"encoding/xml"
	"math/big"
	"strings"
	"time"
)

// DelistingSource is the EDGAR surface for Form 25 collection (#261).
type DelistingSource interface {
	GetSubmissions(ctx context.Context, cik string) (SubmissionsResult, error)
	GetDocument(ctx context.Context, cik, accession, primaryDocument string) (DocumentResult, error)
}

// Form25Facts are the parsed facts of one removal notification. The filing
// is the exchange's (25-NSE) or issuer's (25) notice; acceptance is the
// EDGAR acceptance clock, used as the conservative KnownAt.
type Form25Facts struct {
	CIK            string
	Accession      string
	Form           string
	AcceptanceAt   time.Time
	Exchange       string
	SubjectCompany string
}

// ParseForm25 extracts exchange + subject company from a Form 25 document.
// Layouts vary (HTML/text/XML); only the stable fields are read, and an
// unparseable layout returns ErrInvalidInput so the caller can retain the
// raw filing and skip rather than guess.
func ParseForm25(body []byte) (Form25Facts, error) {
	text := string(body)
	if len(text) == 0 {
		return Form25Facts{}, ErrInvalidInput
	}
	// XML path: structured submission types carry subject company elements.
	if strings.HasPrefix(strings.TrimSpace(text), "<") {
		var doc struct {
			XMLName  xml.Name `xml:",any"`
			Exchange string   `xml:",chardata"`
		}
		_ = xml.Unmarshal(body, &doc)
	}
	facts := Form25Facts{}
	lower := strings.ToLower(text)
	for _, marker := range []string{"exchange:", "national securities exchange:"} {
		if i := strings.Index(lower, marker); i >= 0 {
			rest := text[i+len(marker):]
			if nl := strings.IndexAny(rest, "\n\r<"); nl >= 0 {
				rest = rest[:nl]
			}
			facts.Exchange = strings.TrimSpace(rest)
			break
		}
	}
	for _, marker := range []string{"subject company:", "issuer:"} {
		if i := strings.Index(lower, marker); i >= 0 {
			rest := text[i+len(marker):]
			if nl := strings.IndexAny(rest, "\n\r<"); nl >= 0 {
				rest = rest[:nl]
			}
			facts.SubjectCompany = strings.TrimSpace(rest)
			break
		}
	}
	if facts.SubjectCompany == "" && facts.Exchange == "" {
		return Form25Facts{}, ErrInvalidInput
	}
	return facts, nil
}

// CollectDelistings scans one CIK's submissions for Form 25 / 25-NSE filings
// and fetches each primary document. It returns the parsed facts with EDGAR
// acceptance clocks. Raw retention is the caller's journal duty, mirroring
// SecCopyWorker.
func CollectDelistings(ctx context.Context, src DelistingSource, cik string) ([]Form25Facts, error) {
	subs, err := src.GetSubmissions(ctx, cik)
	if err != nil {
		return nil, err
	}
	var out []Form25Facts
	for _, entry := range subs.Submissions.Filings {
		form := strings.ToUpper(entry.Form)
		if form != "25" && form != "25-NSE" && form != "25/A" && form != "25-NSE/A" {
			continue
		}
		doc, err := src.GetDocument(ctx, cik, entry.Accession, entry.PrimaryDocument)
		if err != nil {
			return nil, err
		}
		facts, err := ParseForm25(doc.Body)
		if err != nil {
			continue // retained raw by caller; unsupported layout skipped
		}
		facts.CIK = cik
		facts.Accession = entry.Accession
		facts.Form = entry.Form
		facts.AcceptanceAt = entry.AcceptanceDateTime
		out = append(out, facts)
	}
	return out, nil
}

// DeriveTerminalReturn computes an observed terminal return from retained
// consideration facts (#261). lastClose must be positive. Cash consideration
// per share and stock consideration (acquirer close × ratio) combine
// additively; a zero-recovery bankruptcy/liquidation is -1. Anything else
// is unavailable — never a conventional -30% guess.
func DeriveTerminalReturn(lastClose string, cashPerShare string, acquirerClose string, acquirerRatio string, zeroRecovery bool) (ret string, basis string) {
	_ = basis
	closeRat, ok := new(big.Rat).SetString(lastClose)
	if !ok || closeRat.Sign() <= 0 {
		return "", "unavailable"
	}
	total := new(big.Rat)
	hasCash, hasStock := false, false
	if cashPerShare != "" {
		cash, ok := new(big.Rat).SetString(cashPerShare)
		if !ok || cash.Sign() < 0 {
			return "", "unavailable"
		}
		total.Add(total, cash)
		hasCash = true
	}
	if acquirerRatio != "" {
		ratio, ok1 := new(big.Rat).SetString(acquirerRatio)
		acq, ok2 := new(big.Rat).SetString(acquirerClose)
		if !ok1 || !ok2 || ratio.Sign() < 0 || acq.Sign() < 0 {
			return "", "unavailable"
		}
		total.Add(total, new(big.Rat).Mul(ratio, acq))
		hasStock = true
	}
	if zeroRecovery {
		if hasCash || hasStock {
			return "", "unavailable"
		}
		return "-1", "zero_recovery"
	}
	if !hasCash && !hasStock {
		return "", "unavailable"
	}
	r := new(big.Rat).Quo(total, closeRat)
	r.Sub(r, big.NewRat(1, 1))
	basis = "cash"
	if hasCash && hasStock {
		basis = "cash_stock"
	} else if hasStock {
		basis = "stock"
	}
	return r.FloatString(9), basis
}
