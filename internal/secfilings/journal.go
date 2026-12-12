package secfilings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/privatejournal"
	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

const JournalSchema = "mantik-sec-journal-v1"

const maxLeafBytes = 20 << 20

type RawRecord struct {
	Schema      string    `json:"schema"`
	JournalID   string    `json:"journal_id"`
	WatchID     string    `json:"watch_id"`
	CIK         string    `json:"cik"`
	Endpoint    string    `json:"endpoint"`
	URL         string    `json:"url"`
	RequestedAt time.Time `json:"requested_at"`
	CompletedAt time.Time `json:"completed_at"`
	HTTPStatus  int       `json:"http_status"`
	Error       string    `json:"error,omitempty"`
	BodySHA256  string    `json:"body_sha256"`
	Body        string    `json:"body,omitempty"`
	SHA256      string    `json:"sha256"`
}

// RetainedItem marks one copy observation committed to the socialwatch
// store under one watch, so a restart does not re-emit it.
type RetainedItem struct {
	Schema        string    `json:"schema"`
	JournalID     string    `json:"journal_id"`
	WatchID       string    `json:"watch_id"`
	CIK           string    `json:"cik"`
	PostID        string    `json:"post_id"`
	Accession     string    `json:"accession"`
	Kind          string    `json:"kind"`
	OccurredAt    time.Time `json:"occurred_at"`
	CaptureID     string    `json:"capture_id"`
	CaptureSHA256 string    `json:"capture_sha256"`
	SHA256        string    `json:"sha256"`
}

// FilingItem marks one filing document finished for one watch (including
// filings that produced no observations or can never be read), so later
// cycles do not refetch it.
type FilingItem struct {
	Schema       string    `json:"schema"`
	JournalID    string    `json:"journal_id"`
	WatchID      string    `json:"watch_id"`
	CIK          string    `json:"cik"`
	Accession    string    `json:"accession"`
	Form         string    `json:"form"`
	ProcessedAt  time.Time `json:"processed_at"`
	EmittedCount int       `json:"emitted_count"`
	// Failure says why a filing was given up on; it is not fetched again.
	Failure string `json:"failure,omitempty"`
	SHA256  string `json:"sha256"`
}

// Journal retains raw EDGAR responses and write-once processing markers
// under an exclusive mode-0700 private directory lock.
type Journal struct {
	*privatejournal.Journal
}

func OpenJournal(dir string) (*Journal, error)         { return openJournal(dir, true) }
func OpenExistingJournal(dir string) (*Journal, error) { return openJournal(dir, false) }

func openJournal(dir string, create bool) (*Journal, error) {
	p, err := privatejournal.Open(dir, create, JournalSchema, "sec-journal-")
	if err != nil {
		return nil, err
	}
	return &Journal{Journal: p}, nil
}

func itemKey(parts ...string) string {
	return workerplan.Digest([]byte(strings.Join(parts, "\x00")))[:32]
}

// RecordRaw persists one HTTP acquisition attempt, including errors.
func (j *Journal) RecordRaw(watchID, cik string, cap RawCapture, err error) error {
	rec := RawRecord{
		Schema:      "mantik-sec-raw-v1",
		JournalID:   j.ID,
		WatchID:     watchID,
		CIK:         cik,
		Endpoint:    cap.Endpoint,
		URL:         cap.URL,
		RequestedAt: cap.RequestedAt.UTC(),
		CompletedAt: cap.CompletedAt.UTC(),
		HTTPStatus:  cap.HTTPStatus,
		BodySHA256:  cap.BodySHA256,
		Body:        string(cap.Body),
	}
	if err != nil {
		rec.Error = err.Error()
	}
	rec.SHA256 = workerplan.Hash(rec)
	raw, marshalErr := json.Marshal(rec)
	if marshalErr != nil {
		return marshalErr
	}
	// Content-addressed: the same answer to the same request is retained
	// once, with the times it was first received. Earlier raw-<time>-<random>
	// leaves stay as they are.
	name := "raw-" + workerplan.Digest(cap.Body) + "-" + itemKey(watchID, cap.URL, fmt.Sprint(cap.HTTPStatus), rec.Error) + ".json"
	if _, err := j.Read(name, maxLeafBytes); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return j.WriteOnce(name, raw, maxLeafBytes)
}

// RecordRetained marks one observation committed to the socialwatch store.
func (j *Journal) RecordRetained(item RetainedItem) error {
	item.Schema = "mantik-sec-retained-v1"
	item.JournalID = j.ID
	item.OccurredAt = item.OccurredAt.UTC()
	item.SHA256 = ""
	item.SHA256 = workerplan.Hash(item)
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return j.WriteOnce("retained-"+itemKey(item.WatchID, item.PostID)+".json", raw, 64<<10)
}

func (j *Journal) HasRetained(watchID, postID string) (bool, error) {
	_, err := j.Read("retained-"+itemKey(watchID, postID)+".json", 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// RecordFiling marks one filing document processed for one watch.
func (j *Journal) RecordFiling(item FilingItem) error {
	item.Schema = "mantik-sec-filing-v1"
	item.JournalID = j.ID
	item.ProcessedAt = item.ProcessedAt.UTC()
	item.SHA256 = ""
	item.SHA256 = workerplan.Hash(item)
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return j.WriteOnce("filing-"+itemKey(item.WatchID, item.Accession)+".json", raw, 64<<10)
}

func (j *Journal) HasFiling(watchID, accession string) (bool, error) {
	_, err := j.Read("filing-"+itemKey(watchID, accession)+".json", 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// MarketScope keys the market-wide intake's raw responses and filing
// markers. It cannot be a watch ID, so a watch never shares its markers.
const MarketScope = "@market"

// MarketOwner is one reporting owner of a market-wide filing.
type MarketOwner struct {
	CIK          string   `json:"cik"`
	Name         string   `json:"name"`
	Roles        []string `json:"roles"`
	OfficerTitle string   `json:"officer_title,omitempty"`
}

// MarketFiling is the market-wide intake's summary of one ownership report:
// what it says, and whether it opened a research case. The raw feed page and
// document it was read from are retained beside it.
type MarketFiling struct {
	Schema          string        `json:"schema"`
	JournalID       string        `json:"journal_id"`
	Accession       string        `json:"accession"`
	Form            string        `json:"form"`
	AcceptedAt      time.Time     `json:"accepted_at"`
	ProcessedAt     time.Time     `json:"processed_at"`
	IssuerCIK       string        `json:"issuer_cik,omitempty"`
	IssuerName      string        `json:"issuer_name,omitempty"`
	Symbol          string        `json:"symbol,omitempty"`
	Owners          []MarketOwner `json:"owners"`
	PurchaseShares  int64         `json:"purchase_shares"`
	PurchaseCents   int64         `json:"purchase_cents"`
	UnreadPurchases int           `json:"unread_purchases,omitempty"`
	Sales           int           `json:"sales"`
	Other           int           `json:"other_transactions"`
	DocumentSHA256  string        `json:"document_sha256,omitempty"`
	Outcome         string        `json:"outcome"`
	Question        string        `json:"question,omitempty"`
	CaseID          string        `json:"case_id,omitempty"`
	SHA256          string        `json:"sha256"`
}

func marketLeaf(f MarketFiling) string {
	return "market-" + f.ProcessedAt.UTC().Format("20060102T150405.000000000") + "-" + itemKey(f.Accession) + ".json"
}

// RecordMarketFiling retains one market-wide filing summary.
func (j *Journal) RecordMarketFiling(f MarketFiling) (MarketFiling, error) {
	f.Schema = "mantik-sec-market-filing-v1"
	f.JournalID = j.ID
	f.AcceptedAt, f.ProcessedAt = f.AcceptedAt.UTC(), f.ProcessedAt.UTC()
	if f.Owners == nil {
		f.Owners = []MarketOwner{}
	}
	f.SHA256 = ""
	f.SHA256 = workerplan.Hash(f)
	raw, err := json.Marshal(f)
	if err != nil {
		return f, err
	}
	return f, j.WriteOnce(marketLeaf(f), raw, 256<<10)
}

// RecentMarketFilings returns up to limit market-wide filing summaries,
// oldest first.
func (j *Journal) RecentMarketFilings(limit int) ([]MarketFiling, error) {
	names, err := j.List("market-")
	if err != nil {
		return nil, err
	}
	names = names[max(0, len(names)-limit):]
	out := make([]MarketFiling, 0, len(names))
	for _, name := range names {
		raw, err := j.Read(name, 256<<10)
		if err != nil {
			return nil, err
		}
		var f MarketFiling
		if err := json.Unmarshal(raw, &f); err != nil {
			return nil, fmt.Errorf("market filing %s: %w", name, err)
		}
		out = append(out, f)
	}
	return out, nil
}
