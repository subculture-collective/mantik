package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"

	"git.subcult.tv/subculture-collective/mantik/internal/kalshi"
)

func run(data []byte) ([]byte, error) {
	var in kalshi.ObservationInput
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		return nil, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("trailing input")
	}
	reports, err := in.Reports()
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(struct {
		Origin      string
		Diagnostics []kalshi.ObservationReport
	}{in.Origin, reports}, "", "  ")
}
func main() {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		log.Fatal(err)
	}
	a, err := run(data)
	if err != nil {
		log.Fatal(err)
	}
	b, err := run(data)
	if err != nil || !bytes.Equal(a, b) {
		log.Fatal("offline replay mismatch")
	}
	if _, err = os.Stdout.Write(append(a, '\n')); err != nil {
		log.Fatal(err)
	}
}
