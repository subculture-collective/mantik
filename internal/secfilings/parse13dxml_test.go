package secfilings

import (
	"strings"
	"testing"
	"time"
)

// Shaped like the structured Schedule 13D filings EDGAR receives (X0202
// schema), with invented parties and without addresses or contacts. The two
// reporting persons hold different amounts, as members of a group can.
const sampleSchedule13DXML = `<?xml version="1.0" encoding="UTF-8"?><edgarSubmission xmlns="http://www.sec.gov/edgar/schedule13D" xmlns:com="http://www.sec.gov/edgar/common">
  <schemaVersion>X0202</schemaVersion>
  <headerData>
    <submissionType>SCHEDULE 13D</submissionType>
    <filerInfo><filer><filerCredentials>
      <!-- Field: Pseudo-Tag; ID: Name; Data: Example Fund LP -->
      <cik>0000000002</cik><ccc>XXXXXXXX</ccc>
    </filerCredentials></filer></filerInfo>
  </headerData>
  <formData>
    <coverPageHeader>
      <securitiesClassTitle>Common Stock</securitiesClassTitle>
      <dateOfEvent>11/13/2026</dateOfEvent>
      <issuerInfo>
        <issuerCIK>0000000001</issuerCIK>
        <issuerCusips><issuerCusipNumber>000000000</issuerCusipNumber></issuerCusips>
        <issuerName>Example Issuer, Inc.</issuerName>
      </issuerInfo>
    </coverPageHeader>
    <reportingPersons>
      <reportingPersonInfo>
        <reportingPersonName>Example Fund LP</reportingPersonName>
        <memberOfGroup>a</memberOfGroup>
        <aggregateAmountOwned>19368421.00</aggregateAmountOwned>
        <percentOfClass>40.6</percentOfClass>
      </reportingPersonInfo>
      <reportingPersonInfo>
        <reportingPersonName>Example Holdings Ltd</reportingPersonName>
        <memberOfGroup>a</memberOfGroup>
        <aggregateAmountOwned>20000000.00</aggregateAmountOwned>
        <percentOfClass>41.9</percentOfClass>
      </reportingPersonInfo>
    </reportingPersons>
    <items1To7><item1><issuerName>Example Issuer, Inc.</issuerName></item1></items1To7>
  </formData>
</edgarSubmission>`

func TestParseSchedule13DXML(t *testing.T) {
	doc, err := ParseSchedule13DXML([]byte(sampleSchedule13DXML))
	if err != nil {
		t.Fatal(err)
	}
	want := Schedule13DDocument{
		IssuerCIK: "0000000001", IssuerName: "Example Issuer, Inc.", PersonName: "Example Fund LP",
		Shares: "19368421.00", Percent: "40.6%", EventDate: time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC),
	}
	if doc != want {
		t.Fatalf("document = %+v", doc)
	}
	act, err := doc.Schedule13DActivity("EXMP")
	if err != nil {
		t.Fatal(err)
	}
	if act.Kind != "observed_holding" || act.State != "snapshot" || act.Side != "long" || act.QuantityUnits != 19368421 || act.PriceCents != 0 || !act.OccurredAt.Equal(want.EventDate) {
		t.Fatalf("activity = %+v", act)
	}
}

func TestParseSchedule13DXMLAmendment(t *testing.T) {
	body := strings.NewReplacer(
		"<submissionType>SCHEDULE 13D</submissionType>", "<submissionType>SCHEDULE 13D/A</submissionType><previousAccessionNumber>0000000002-26-000001</previousAccessionNumber>",
		"<securitiesClassTitle>", "<amendmentNo>9</amendmentNo><securitiesClassTitle>",
		"19368421.00", "10665460",
	).Replace(sampleSchedule13DXML)
	doc, err := ParseSchedule13DXML([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if act, err := doc.Schedule13DActivity("EXMP"); err != nil || act.QuantityUnits != 10665460 {
		t.Fatalf("activity = %+v, %v", act, err)
	}
}

func TestParseSchedule13DXMLUnsupported(t *testing.T) {
	without := func(old string) string { return strings.Replace(sampleSchedule13DXML, old, "", 1) }
	for name, body := range map[string]string{
		"html 13D":      sampleSchedule13D,
		"13G":           sampleSchedule13G,
		"no issuer CIK": without("<issuerCIK>0000000001</issuerCIK>"),
		"no event date": without("<dateOfEvent>11/13/2026</dateOfEvent>"),
		// An amendment may omit the first person's amount; the second
		// person's must not stand in for it.
		"no first amount": without("<aggregateAmountOwned>19368421.00</aggregateAmountOwned>"),
	} {
		if _, err := ParseSchedule13DXML([]byte(body)); err == nil {
			t.Errorf("%s: expected unsupported document error", name)
		}
	}
}
