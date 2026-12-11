package secfilings

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Schedule13DDocument is the cover-page subset of a Schedule 13D beneficial
// ownership statement: issuer, first reporting person, event date, and that
// person's aggregate beneficial ownership. Filings before December 2024 are
// HTML, so ParseSchedule13D works on extracted cover text and fails closed
// (ErrConnectorUnavailable from the caller, who records the raw document and
// skips the filing) when the expected cover markers are absent. Later filings
// are XML and are read by ParseSchedule13DXML.
type Schedule13DDocument struct {
	// IssuerCIK is set only by the XML path; an HTML cover has none.
	IssuerCIK  string
	IssuerName string
	PersonName string
	Percent    string
	Shares     string
	EventDate  time.Time
}

var (
	scriptPattern    = regexp.MustCompile(`(?is)<script.*?</script>`)
	stylePattern     = regexp.MustCompile(`(?is)<style.*?</style>`)
	commentPattern   = regexp.MustCompile(`(?s)<!--.*?-->`)
	tagPattern       = regexp.MustCompile(`<[^>]*>`)
	breakPattern     = regexp.MustCompile(`(?i)<br[^>]*>|</(p|tr|div|table|td|th)>`)
	eventDatePattern = regexp.MustCompile(`([A-Z][a-z]+ \d{1,2}, \d{4})\s*\(Date of Event`)
	aggregatePattern = regexp.MustCompile(`AGGREGATE AMOUNT BENEFICIALLY OWNED BY EACH REPORTING PERSON\s*([0-9][0-9,]*)`)
	personPattern    = regexp.MustCompile(`NAMES OF REPORTING PERSONS\s+(.+?)\s+2\s+CHECK THE APPROPRIATE BOX`)
	percentPattern   = regexp.MustCompile(`PERCENT OF CLASS REPRESENTED BY\s*AMOUNT IN ROW \(11\)\s*([0-9.]+%)`)
)

// htmlTextLines reduces an HTML (or XML) filing document to normalized text
// lines: script/style and comments removed, block boundaries become line
// breaks, remaining tags become spaces, entities unescaped.
func htmlTextLines(body []byte) []string {
	if !utf8.Valid(body) {
		body = []byte(strings.ToValidUTF8(string(body), ""))
	}
	x := scriptPattern.ReplaceAllString(string(body), "")
	x = stylePattern.ReplaceAllString(x, "")
	x = commentPattern.ReplaceAllString(x, "")
	x = breakPattern.ReplaceAllString(x, "\n")
	x = tagPattern.ReplaceAllString(x, " ")
	x = html.UnescapeString(x)
	x = strings.ReplaceAll(x, "\u00a0", " ")
	var lines []string
	for _, l := range strings.Split(x, "\n") {
		l = strings.Join(strings.Fields(l), " ")
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// ParseSchedule13D extracts the cover-page fields from one Schedule 13D
// statement. All of issuer name, event date, and aggregate shares are
// required; a document without them is unsupported, not partially usable.
func ParseSchedule13D(body []byte) (Schedule13DDocument, error) {
	lines := htmlTextLines(body)
	var doc Schedule13DDocument
	for i, l := range lines {
		if l == "(Name of Issuer)" && i > 0 {
			doc.IssuerName = lines[i-1]
			break
		}
	}
	flat := strings.Join(lines, " ")
	if m := eventDatePattern.FindStringSubmatch(flat); m != nil {
		if t, err := time.Parse("January 2, 2006", m[1]); err == nil {
			doc.EventDate = t.UTC()
		}
	}
	if m := aggregatePattern.FindStringSubmatch(flat); m != nil {
		doc.Shares = m[1]
	}
	if m := personPattern.FindStringSubmatch(flat); m != nil {
		doc.PersonName = strings.TrimSpace(m[1])
	}
	if m := percentPattern.FindStringSubmatch(flat); m != nil {
		doc.Percent = m[1]
	}
	if doc.IssuerName == "" || doc.EventDate.IsZero() || doc.Shares == "" {
		return Schedule13DDocument{}, ErrConnectorUnavailable
	}
	return doc, nil
}

// Schedule13DActivity maps one parsed 13D cover page to an observed_holding
// snapshot: the aggregate shares beneficially owned by the first reporting
// person as of the event date. The symbol comes from the watched issuer
// entity's ticker list, which the caller supplies after verifying it is
// unambiguous. One snapshot per filing is emitted. Joint filers often report
// the same aggregate, but not always: a group member listed later can hold
// more than the first, which the snapshot does not claim to cover.
func (d Schedule13DDocument) Schedule13DActivity(symbol string) (ParsedActivity, error) {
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
	text := "Schedule 13D: " + person + " beneficially owned " + strconv.FormatInt(shares, 10) +
		" shares of " + symbol + " (" + d.IssuerName + ") as of " + d.EventDate.Format(time.DateOnly)
	if d.Percent != "" {
		text += " (" + d.Percent + " of class)"
	}
	return ParsedActivity{
		Kind: "observed_holding", State: "snapshot", Symbol: symbol,
		Side: "long", QuantityUnits: shares, PriceCents: 0,
		OccurredAt: d.EventDate, Index: 1, Text: text,
	}, nil
}
