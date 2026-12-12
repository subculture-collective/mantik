package theorycheck

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"git.subcult.tv/subculture-collective/mantik/internal/strategy/spec"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// ruleName stands in for a theory's own name when its rule is named: the
// strategy identity hashes the name, and a renamed copy is the same rule.
const ruleName = "rule"

// Rule names what a theory does, whatever the model called it: the strategy
// identity of its spec under a fixed name, with the sorted stocks it trades.
// Two theories with the same rule are the same theory, so research loop step
// 6 treats the later one as a repeat. Only a theory whose spec compiles has a
// rule.
func Rule(t theory.Theory) (string, error) {
	if len(t.Symbols) == 0 || len(t.Symbols) > theory.MaxSymbols {
		return "", errors.New("a theory trades 1 to 20 stocks")
	}
	var d spec.Definition
	decoder := json.NewDecoder(bytes.NewReader(t.Spec))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&d); err != nil {
		return "", err
	}
	d.Name = ruleName
	c, err := spec.CompileFor(d, len(t.Symbols))
	if err != nil {
		return "", err
	}
	id, err := c.Spec().ID()
	if err != nil {
		return "", err
	}
	symbols := slices.Sorted(slices.Values(t.Symbols))
	sum := sha256.Sum256([]byte(id + "\n" + strings.Join(symbols, ",")))
	return "rule-" + hex.EncodeToString(sum[:]), nil
}
