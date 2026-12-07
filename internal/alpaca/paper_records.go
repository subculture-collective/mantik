package alpaca

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
)

// PaperRecords lists the stock order fences in the active journal directory
// and a digest of every retained file. It makes no provider request.
type PaperRecords struct {
	JournalID string `json:"journal_id"`
	Files     int    `json:"files"`
	// InventorySHA256 covers each file name and its content SHA-256, in name
	// order, excluding only the process lock. A restored copy has the same value.
	InventorySHA256 string                `json:"inventory_sha256"`
	Intents         map[string]StockOrder `json:"intents"`
	Aborts          []string              `json:"aborts"`
	Rejections      []string              `json:"rejections"`
	Responses       int                   `json:"responses"`
}

// PaperRecords reads the journal while holding its process lock, so no
// submitter can change it during the read.
func (j *Journal) PaperRecords() (PaperRecords, error) {
	f, err := j.root.Open(".")
	if err != nil {
		return PaperRecords{}, err
	}
	entries, readErr := f.ReadDir(20001)
	closeErr := f.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return PaperRecords{}, readErr
	}
	if closeErr != nil {
		return PaperRecords{}, closeErr
	}
	if len(entries) > 20000 {
		return PaperRecords{}, errors.New("journal artifact count exceeds bound")
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Name() != "lock" {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	out := PaperRecords{JournalID: j.ID, Files: len(names), Intents: map[string]StockOrder{}, Aborts: []string{}, Rejections: []string{}}
	inventory := sha256.New()
	for _, name := range names {
		raw, err := j.read(name, maxJournalFile)
		if err != nil {
			return PaperRecords{}, errors.Join(errors.New("unreadable journal file "+name), err)
		}
		sum := sha256.Sum256(raw)
		_, _ = io.WriteString(inventory, name+"\x00"+hex.EncodeToString(sum[:])+"\n")
		switch {
		case strings.HasPrefix(name, "paper-intent-") && strings.HasSuffix(name, ".json"):
			id := strings.TrimSuffix(strings.TrimPrefix(name, "paper-intent-"), ".json")
			var intent StockOrder
			if json.Unmarshal(raw, &intent) != nil || intent.ClientOrderID != id || intent.validate() != nil {
				if strings.HasPrefix(name, "paper-intent-mleg-") {
					return PaperRecords{}, errors.New("multi-leg option journal: paper records cover stock journals only")
				}
				return PaperRecords{}, errors.New("invalid retained paper intent " + name)
			}
			out.Intents[id] = intent
		case strings.HasPrefix(name, "paper-abort-") && strings.HasSuffix(name, ".json"):
			out.Aborts = append(out.Aborts, strings.TrimSuffix(strings.TrimPrefix(name, "paper-abort-"), ".json"))
		case strings.HasPrefix(name, "paper-rejected-") && strings.HasSuffix(name, ".json"):
			out.Rejections = append(out.Rejections, strings.TrimSuffix(strings.TrimPrefix(name, "paper-rejected-"), ".json"))
		case strings.HasPrefix(name, "paper-response-"):
			out.Responses++
		}
	}
	out.InventorySHA256 = hex.EncodeToString(inventory.Sum(nil))
	return out, nil
}
