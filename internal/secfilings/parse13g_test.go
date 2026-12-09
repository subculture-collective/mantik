package secfilings

import (
	"testing"
	"time"
)

// Excerpt shaped like the structured Schedule 13G filings EDGAR now
// receives (X02 schema), trimmed to the cover fields the parser reads.
const sampleSchedule13G = `<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/schedule13g">
  <headerData><submissionType>SCHEDULE 13G/A</submissionType></headerData>
  <formData>
    <coverPageHeader>
      <eventDateRequiresFilingThisStatement>09/30/2026</eventDateRequiresFilingThisStatement>
      <issuerInfo>
        <issuerCik>0000701985</issuerCik>
        <issuerName>BATH &amp; BODY WORKS INC</issuerName>
        <issuerCusips><issuerCusipNumber>070830104</issuerCusipNumber></issuerCusips>
      </issuerInfo>
    </coverPageHeader>
    <coverPageHeaderReportingPersonDetails>
      <reportingPersonName>FMR LLC</reportingPersonName>
      <reportingPersonBeneficiallyOwnedAggregateNumberOfShares>26749087</reportingPersonBeneficiallyOwnedAggregateNumberOfShares>
      <classPercent>13.3</classPercent>
    </coverPageHeaderReportingPersonDetails>
    <coverPageHeaderReportingPersonDetails>
      <reportingPersonName>Abigail P. Johnson</reportingPersonName>
      <reportingPersonBeneficiallyOwnedAggregateNumberOfShares>26749087</reportingPersonBeneficiallyOwnedAggregateNumberOfShares>
      <classPercent>13.3</classPercent>
    </coverPageHeaderReportingPersonDetails>
  </formData>
</edgarSubmission>`

func TestParseSchedule13G(t *testing.T) {
	doc, err := ParseSchedule13G([]byte(sampleSchedule13G))
	if err != nil {
		t.Fatal(err)
	}
	if doc.IssuerCIK != "0000701985" || doc.IssuerName != "BATH & BODY WORKS INC" || doc.PersonName != "FMR LLC" || doc.Shares != "26749087" || doc.Percent != "13.3" {
		t.Fatalf("document = %+v", doc)
	}
	if !doc.EventDate.Equal(time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("event date = %v", doc.EventDate)
	}
	act, err := doc.Schedule13GActivity("BBWI")
	if err != nil {
		t.Fatal(err)
	}
	if act.Kind != "observed_holding" || act.State != "snapshot" || act.Side != "long" || act.QuantityUnits != 26749087 || act.PriceCents != 0 {
		t.Fatalf("activity = %+v", act)
	}
	// Fractional share aggregates are skipped, never rounded.
	doc.Shares = "26749087.90"
	if _, err := doc.Schedule13GActivity("BBWI"); err == nil {
		t.Fatal("expected fractional shares rejection")
	}
	// Mega-cap passive aggregates above the former 1e9 bound are retained.
	doc.Shares = "1099168953"
	if act, err := doc.Schedule13GActivity("AAPL"); err != nil || act.QuantityUnits != 1099168953 {
		t.Fatalf("mega-cap activity = %+v, %v", act, err)
	}
}

func TestParseSchedule13GUnsupported(t *testing.T) {
	if _, err := ParseSchedule13G([]byte(`<html><body>old html filing</body></html>`)); err == nil {
		t.Fatal("expected unsupported document error for HTML 13G")
	}
	if _, err := ParseSchedule13G([]byte(sampleSchedule13D)); err == nil {
		t.Fatal("expected unsupported document error for a 13D document")
	}
}
