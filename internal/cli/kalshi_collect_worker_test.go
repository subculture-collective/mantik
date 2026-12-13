package cli

import (
	"path/filepath"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

func TestOpenKalshiCollect(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "collect")
	off := kalshiCollectFlags{series: "KXHIGHCHI,KXHIGHNY", interval: service.DefaultKalshiCollectInterval}
	if w, c, err := openKalshiCollect(off); w != nil || c != nil || err != nil {
		t.Fatal("off", err)
	}
	for name, f := range map[string]kalshiCollectFlags{
		"journal without --kalshi-collect":  {series: off.series, interval: off.interval, journal: journal},
		"series without --kalshi-collect":   {series: "KXHIGHNY", interval: off.interval},
		"interval without --kalshi-collect": {series: off.series, interval: time.Hour},
		"no journal":                        {enabled: true, series: off.series, interval: off.interval},
		"relative journal":                  {enabled: true, series: off.series, interval: off.interval, journal: "relative"},
		"repeated series":                   {enabled: true, series: "KXHIGHNY,KXHIGHNY", interval: off.interval, journal: journal},
		"empty series":                      {enabled: true, series: "KXHIGHNY,", interval: off.interval, journal: journal},
		"bad series":                        {enabled: true, series: "KX/HIGH", interval: off.interval, journal: journal},
		"interval too short":                {enabled: true, series: off.series, interval: time.Second, journal: journal},
	} {
		if _, _, err := openKalshiCollect(f); err == nil {
			t.Fatal(name, "admitted")
		}
	}
	w, c, err := openKalshiCollect(kalshiCollectFlags{enabled: true, series: " KXHIGHCHI, KXHIGHNY ", interval: time.Hour, journal: journal})
	if err != nil || w == nil || c == nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}
