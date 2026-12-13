package cli

import (
	"path/filepath"
	"testing"
)

func TestOpenKalshiWeather(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "weather")
	if w, c, err := openKalshiWeather(kalshiWeatherFlags{}); w != nil || c != nil || err != nil {
		t.Fatal("off", err)
	}
	if _, _, err := openKalshiWeather(kalshiWeatherFlags{journal: journal}); err == nil {
		t.Fatal("journal without --kalshi-weather")
	}
	if _, _, err := openKalshiWeather(kalshiWeatherFlags{enabled: true}); err == nil {
		t.Fatal("--kalshi-weather without a journal")
	}
	if _, _, err := openKalshiWeather(kalshiWeatherFlags{enabled: true, journal: "relative"}); err == nil {
		t.Fatal("relative journal")
	}
	w, c, err := openKalshiWeather(kalshiWeatherFlags{enabled: true, journal: journal})
	if err != nil || w == nil || c == nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}
