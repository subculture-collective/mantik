package secfilings

import (
	"testing"
	"time"
)

// Excerpt shaped like the cover pages of the real Third Point Schedule 13D
// filings (HTML table layout), trimmed to the rows the parser reads.
const sampleSchedule13D = `<?xml version="1.0"?>
<html><head><title>SC 13D</title><style>table{font-family:times}</style></head><body>
<p>Bath &amp; Body Works, Inc.<br>(Name of Issuer)</p>
<table>
<tr><td>October 23, 2024<br>(Date of Event which Requires Filing of this Statement)</td></tr>
<tr><td>1<br>NAMES OF REPORTING PERSONS</td><td>Third Point LLC</td></tr>
<tr><td>2<br>CHECK THE APPROPRIATE BOX IF A<br>MEMBER OF A GROUP</td><td>(a) &#9744; (b) &#9744;</td></tr>
<tr><td>11<br>AGGREGATE AMOUNT BENEFICIALLY<br>OWNED BY EACH REPORTING PERSON</td><td>8,000,000</td></tr>
<tr><td>13<br>PERCENT OF CLASS REPRESENTED BY<br>AMOUNT IN ROW (11)</td><td>3.65%</td></tr>
</table>
</body></html>`

func TestParseSchedule13D(t *testing.T) {
	doc, err := ParseSchedule13D([]byte(sampleSchedule13D))
	if err != nil {
		t.Fatal(err)
	}
	if doc.IssuerName != "Bath & Body Works, Inc." || doc.PersonName != "Third Point LLC" || doc.Shares != "8,000,000" || doc.Percent != "3.65%" {
		t.Fatalf("document = %+v", doc)
	}
	if !doc.EventDate.Equal(time.Date(2024, 10, 23, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("event date = %v", doc.EventDate)
	}
	act, err := doc.Schedule13DActivity("BBWI")
	if err != nil {
		t.Fatal(err)
	}
	if act.Kind != "observed_holding" || act.State != "snapshot" || act.Side != "long" || act.QuantityUnits != 8000000 || act.Symbol != "BBWI" || act.PriceCents != 0 {
		t.Fatalf("activity = %+v", act)
	}
	if _, err := doc.Schedule13DActivity("not a ticker"); err == nil {
		t.Fatal("expected invalid symbol error")
	}
}

func TestParseSchedule13DUnsupported(t *testing.T) {
	if _, err := ParseSchedule13D([]byte(`<html><body><p>Some other document</p></body></html>`)); err == nil {
		t.Fatal("expected unsupported document error")
	}
	if _, err := ParseSchedule13D([]byte(`not html at all`)); err == nil {
		t.Fatal("expected unsupported document error for plain text")
	}
}
