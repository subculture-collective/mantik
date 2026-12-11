package secfilings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
)

func TestParseForm4DateWithTimezone(t *testing.T) {
	for _, value := range []string{"2024-01-02-05:00", "2024-01-02+09:00", "2024-01-02Z", "2024-01-02"} {
		doc, err := ParseForm4([]byte(`<ownershipDocument><issuer><issuerCik>320193</issuerCik><issuerTradingSymbol>AAPL</issuerTradingSymbol></issuer>` +
			`<reportingOwner><reportingOwnerId><rptOwnerCik>1780525</rptOwnerCik></reportingOwnerId></reportingOwner>` +
			`<nonDerivativeTable><nonDerivativeTransaction><transactionDate><value>` + value + `</value></transactionDate></nonDerivativeTransaction></nonDerivativeTable></ownershipDocument>`))
		if err != nil {
			t.Fatalf("%s: %v", value, err)
		}
		if got := doc.Transactions[0].Date; !got.Equal(time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("%s parsed as %s", value, got)
		}
	}
}

func TestParseInformationTableReadsOnlyShareRows(t *testing.T) {
	rows, err := ParseInformationTable([]byte(`<informationTable>` +
		`<infoTable><nameOfIssuer>TESLA INC</nameOfIssuer><cusip>88160RAG6</cusip><shrsOrPrnAmt><sshPrnamt>5000000</sshPrnamt><sshPrnamtType>PRN</sshPrnamtType></shrsOrPrnAmt></infoTable>` +
		`<infoTable><nameOfIssuer>APPLE INC</nameOfIssuer><cusip>037833100</cusip><shrsOrPrnAmt><sshPrnamt>10</sshPrnamt><sshPrnamtType>SH</sshPrnamtType></shrsOrPrnAmt></infoTable>` +
		`</informationTable>`))
	if err != nil || len(rows) != 1 || rows[0].CUSIP != "037833100" || rows[0].Shares != 10 {
		t.Fatalf("rows = %+v err = %v", rows, err)
	}
}

func TestFetchErrorsSayWhetherARetryCanHelp(t *testing.T) {
	status := http.StatusOK
	body := ""
	server := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})))
	defer server.Close()
	c, err := NewClientWithOrigins(server.URL, server.URL, "Go-http-client/2.0 Mantik Research mantik@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		status    int
		body      string
		permanent bool
	}{
		{http.StatusNotFound, "", true},
		{http.StatusGone, "", true},
		{http.StatusOK, strings.Repeat("x", MaxDocumentBytes+1), true},
		{http.StatusForbidden, "", false},
		{http.StatusTooManyRequests, "", false},
		{http.StatusServiceUnavailable, "", false},
	} {
		status, body = tc.status, tc.body
		_, err := c.GetDocument(context.Background(), "320193", "0000000000-26-000001", "doc.xml")
		if err == nil || errors.Is(err, ErrPermanent) != tc.permanent {
			t.Errorf("status %d (%d bytes): err = %v, want permanent=%v", tc.status, len(tc.body), err, tc.permanent)
		}
	}
}
