package secfilings

import (
	"testing"
	"time"
)

const sampleForm4 = `<?xml version="1.0"?>
<ownershipDocument>
  <documentType>4</documentType>
  <issuer>
    <issuerCik>0000320193</issuerCik>
    <issuerName>Apple Inc.</issuerName>
    <issuerTradingSymbol>AAPL</issuerTradingSymbol>
  </issuer>
  <reportingOwner>
    <reportingOwnerId>
      <rptOwnerCik>0001780525</rptOwnerCik>
      <rptOwnerName>Newstead Jennifer</rptOwnerName>
    </reportingOwnerId>
  </reportingOwner>
  <nonDerivativeTable>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-12-01</value></transactionDate>
      <transactionCoding><transactionCode>S</transactionCode></transactionCoding>
      <transactionAmounts>
        <transactionShares><value>2398</value></transactionShares>
        <transactionPricePerShare><value>350.93</value></transactionPricePerShare>
        <transactionAcquiredDisposedCode><value>D</value></transactionAcquiredDisposedCode>
      </transactionAmounts>
      <postTransactionAmounts>
        <sharesOwnedFollowingTransaction><value>20404</value></sharesOwnedFollowingTransaction>
      </postTransactionAmounts>
    </nonDerivativeTransaction>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-11-20</value></transactionDate>
      <transactionCoding><transactionCode>A</transactionCode></transactionCoding>
      <transactionAmounts>
        <transactionShares><value>1000</value></transactionShares>
        <transactionPricePerShare><value>0</value></transactionPricePerShare>
        <transactionAcquiredDisposedCode><value>A</value></transactionAcquiredDisposedCode>
      </transactionAmounts>
      <postTransactionAmounts>
        <sharesOwnedFollowingTransaction><value>22802</value></sharesOwnedFollowingTransaction>
      </postTransactionAmounts>
    </nonDerivativeTransaction>
    <nonDerivativeTransaction>
      <transactionDate><value>2026-11-25</value></transactionDate>
      <transactionCoding><transactionCode>P</transactionCode></transactionCoding>
      <transactionAmounts>
        <transactionShares><value>10.5</value></transactionShares>
        <transactionPricePerShare><value>340.125</value></transactionPricePerShare>
        <transactionAcquiredDisposedCode><value>A</value></transactionAcquiredDisposedCode>
      </transactionAmounts>
      <postTransactionAmounts>
        <sharesOwnedFollowingTransaction><value>22812.5</value></sharesOwnedFollowingTransaction>
      </postTransactionAmounts>
    </nonDerivativeTransaction>
  </nonDerivativeTable>
</ownershipDocument>`

func TestParseForm4Activities(t *testing.T) {
	doc, err := ParseForm4([]byte(sampleForm4))
	if err != nil {
		t.Fatal(err)
	}
	if doc.IssuerCIK != "0000320193" || doc.IssuerSymbol != "AAPL" || len(doc.OwnerCIKs) != 1 || doc.OwnerCIKs[0] != "0001780525" {
		t.Fatalf("document = %+v", doc)
	}
	acts := doc.Form4Activities("0001780525")
	// Grant (code A) and fractional-share purchase are skipped; the sale
	// yields one fill and one holdings snapshot.
	if len(acts) != 2 {
		t.Fatalf("expected 2 activities, got %+v", acts)
	}
	fill := acts[0]
	if fill.Kind != "observed_fill" || fill.State != "reported" || fill.Side != "sell" || fill.QuantityUnits != 2398 || fill.PriceCents != 35093 || fill.Index != 1 {
		t.Fatalf("fill = %+v", fill)
	}
	holding := acts[1]
	if holding.Kind != "observed_holding" || holding.State != "snapshot" || holding.Side != "long" || holding.QuantityUnits != 20404 || holding.PriceCents != 0 {
		t.Fatalf("holding = %+v", holding)
	}
	if !fill.OccurredAt.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("fill occurred = %v", fill.OccurredAt)
	}
}

const sampleForm144 = `<?xml version="1.0" encoding="UTF-8"?>
<edgarSubmission xmlns="http://www.sec.gov/edgar/ownership" xmlns:ns2="http://www.sec.gov/edgar/common">
  <headerData><submissionType>144</submissionType></headerData>
  <formData>
    <issuerInfo>
      <issuerCik>0000320193</issuerCik>
      <issuerName>APPLE INC.</issuerName>
      <secFileNumber>001-36743</secFileNumber>
      <nameOfPersonForWhoseAccountTheSecuritiesAreToBeSold>Khan Trust</nameOfPersonForWhoseAccountTheSecuritiesAreToBeSold>
    </issuerInfo>
    <securitiesInformation>
      <securitiesClassTitle>Common</securitiesClassTitle>
      <noOfUnitsSold>55000</noOfUnitsSold>
      <aggregateMarketValue>19594289.00</aggregateMarketValue>
      <approxSaleDate>11/27/2026</approxSaleDate>
    </securitiesInformation>
    <noticeSignature>
      <noticeDate>11/27/2026</noticeDate>
    </noticeSignature>
  </formData>
</edgarSubmission>`

func TestParseForm144Activity(t *testing.T) {
	doc, err := ParseForm144([]byte(sampleForm144))
	if err != nil {
		t.Fatal(err)
	}
	if doc.IssuerCIK != "0000320193" || doc.PersonName != "Khan Trust" {
		t.Fatalf("document = %+v", doc)
	}
	act, err := doc.Form144Activity("AAPL", time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if act.Kind != "claimed_trade" || act.State != "declared" || act.Side != "sell" || act.QuantityUnits != 55000 || act.Symbol != "AAPL" {
		t.Fatalf("activity = %+v", act)
	}
	if !act.OccurredAt.Equal(time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("occurred = %v", act.OccurredAt)
	}
	if _, err := doc.Form144Activity("not a ticker", time.Time{}); err == nil {
		t.Fatal("expected invalid symbol error")
	}
}

func TestDecimalParsing(t *testing.T) {
	units := map[string]int64{"2398": 2398, "2398.0": 2398, "1,000": 1000, "0": 0}
	for in, want := range units {
		if got, ok := ParseDecimalUnits(in); !ok || got != want {
			t.Fatalf("ParseDecimalUnits(%q) = %d,%v want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"10.5", "-5", "", "abc"} {
		if _, ok := ParseDecimalUnits(bad); ok {
			t.Fatalf("expected ParseDecimalUnits(%q) to fail", bad)
		}
	}
	prices := map[string]int64{"350.93": 35093, "350.9": 35090, "350": 35000, "0.01": 1, "340.1200": 34012}
	for in, want := range prices {
		if got, ok := ParsePriceCents(in); !ok || got != want {
			t.Fatalf("ParsePriceCents(%q) = %d,%v want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"340.125", "-1.00", "", "abc"} {
		if _, ok := ParsePriceCents(bad); ok {
			t.Fatalf("expected ParsePriceCents(%q) to fail", bad)
		}
	}
}
