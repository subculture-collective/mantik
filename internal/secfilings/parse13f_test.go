package secfilings

import (
	"testing"
	"time"
)

const sampleForm13FCover = `<?xml version="1.0"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/thirteenffiler">
  <headerData>
    <filerInfo><periodOfReport>09-30-2026</periodOfReport></filerInfo>
  </headerData>
  <formData>
    <coverPage>
      <reportCalendarOrQuarter>09-30-2026</reportCalendarOrQuarter>
      <filingManager><name>Berkshire Hathaway Inc</name></filingManager>
    </coverPage>
  </formData>
</edgarSubmission>`

const sampleInformationTable = `<?xml version="1.0"?>
<informationTable xmlns="http://www.sec.gov/edgar/thirteenffiler">
  <infoTable>
    <nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><value>300000</value>
    <shrsOrPrnAmt><sshPrnamt>1000</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt>
  </infoTable>
  <infoTable>
    <nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><value>150000</value>
    <shrsOrPrnAmt><sshPrnamt>500</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt>
  </infoTable>
  <infoTable>
    <nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><value>999000</value>
    <shrsOrPrnAmt><sshPrnamt>999</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt>
    <putCall>Call</putCall>
  </infoTable>
  <infoTable>
    <nameOfIssuer>COCA COLA CO</nameOfIssuer><cusip>191216100</cusip><value>140000</value>
    <shrsOrPrnAmt><sshPrnamt>2000</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt>
  </infoTable>
  <infoTable>
    <nameOfIssuer>ALLY FINL INC</nameOfIssuer><cusip>02005N100</cusip><value>21000</value>
    <shrsOrPrnAmt><sshPrnamt>700.5</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt>
  </infoTable>
</informationTable>`

func TestParseForm13F(t *testing.T) {
	cover, err := ParseForm13FCover([]byte(sampleForm13FCover))
	if err != nil {
		t.Fatal(err)
	}
	if cover.ManagerName != "Berkshire Hathaway Inc" || !cover.Period.Equal(time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("cover = %+v", cover)
	}
	rows, err := ParseInformationTable([]byte(sampleInformationTable))
	if err != nil {
		t.Fatal(err)
	}
	// Call row and fractional-share row skipped; Apple rows aggregate by CUSIP.
	if len(rows) != 2 || rows[0].CUSIP != "037833100" || rows[0].Shares != 1500 || rows[1].CUSIP != "191216100" || rows[1].Shares != 2000 {
		t.Fatalf("rows = %+v", rows)
	}
	act, err := cover.Form13FActivity(rows[0], "AAPL", 1)
	if err != nil {
		t.Fatal(err)
	}
	if act.Kind != "observed_holding" || act.State != "snapshot" || act.Side != "long" || act.QuantityUnits != 1500 || act.Symbol != "AAPL" {
		t.Fatalf("activity = %+v", act)
	}
	if got := NormalizeIssuerName("Coca-Cola Company"); got != "COCA COLA" {
		t.Fatalf("normalize = %q", got)
	}
	if got := NormalizeIssuerName("ALLY FINL INC"); got != "ALLY FINL" {
		t.Fatalf("normalize ally = %q", got)
	}
	if _, err := ParseInformationTable([]byte(sampleForm13FCover)); err == nil {
		t.Fatal("expected unsupported document error for cover-as-table")
	}
	if _, err := ParseForm13FCover([]byte(sampleInformationTable)); err == nil {
		t.Fatal("expected unsupported document error for table-as-cover")
	}
}
