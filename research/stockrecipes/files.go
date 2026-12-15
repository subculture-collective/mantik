package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func readJSON(path string, dst any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s must contain one JSON document", path)
	}
	return nil
}

func freezeFile(input, path string) error {
	var in basketInput
	if err := readJSON(input, &in); err != nil {
		return err
	}
	frozen, err := freeze(in)
	if err != nil {
		return err
	}
	// Publish a complete receipt atomically without replacing a prior freeze.
	f, err := os.CreateTemp(filepath.Dir(path), ".stock-basket-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encoder := json.NewEncoder(f)
	encoder.SetIndent("", "  ")
	writeErr := encoder.Encode(frozen)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func emitFrozen(path string, out io.Writer) error {
	var frozen frozenBasket
	if err := readJSON(path, &frozen); err != nil {
		return err
	}
	hash, err := digest(frozen.Receipt)
	if err != nil {
		return err
	}
	if (frozen.Receipt.Schema != basketSchema && frozen.Receipt.Schema != liquidSchema) || hash != frozen.Digest {
		return fmt.Errorf("invalid stock basket receipt schema or digest")
	}
	_, err = io.WriteString(out, frozen.Receipt.Submission)
	return err
}
