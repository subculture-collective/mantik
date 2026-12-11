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
