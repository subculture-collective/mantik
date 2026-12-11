package bluesky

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

const JournalSchema = "mantik-bluesky-journal-v1"
const maxLeafBytes = 4 << 20

type RawRecord struct {
	Schema      string    `json:"schema"`
	JournalID   string    `json:"journal_id"`
	WatchID     string    `json:"watch_id"`
	AccountDID  string    `json:"account_did"`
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

type RetainedItem struct {
	Schema        string    `json:"schema"`
	JournalID     string    `json:"journal_id"`
	WatchID       string    `json:"watch_id"`
	AccountDID    string    `json:"account_did"`
	PostURI       string    `json:"post_uri"`
	Kind          string    `json:"kind"`
	RepostOfDID   string    `json:"repost_of_did,omitempty"`
	RepostOfURI   string    `json:"repost_of_uri,omitempty"`
	OccurredAt    time.Time `json:"occurred_at"`
	CaptureID     string    `json:"capture_id"`
	CaptureSHA256 string    `json:"capture_sha256"`
	// ReceivedAt and BodySHA256 name the response this item was taken from.
	// A repeated body keeps only its first receive time in the raw leaf, so
	// the marker records its own. Both are absent on earlier markers.
	ReceivedAt time.Time `json:"received_at,omitzero"`
	BodySHA256 string    `json:"body_sha256,omitempty"`
	SHA256     string    `json:"sha256"`
}

type DeletedItem struct {
	Schema        string    `json:"schema"`
	JournalID     string    `json:"journal_id"`
	WatchID       string    `json:"watch_id"`
	AccountDID    string    `json:"account_did"`
	PostURI       string    `json:"post_uri"`
	DeletedAt     time.Time `json:"deleted_at"`
	CaptureID     string    `json:"capture_id"`
	CaptureSHA256 string    `json:"capture_sha256"`
	SHA256        string    `json:"sha256"`
}

// Journal retains raw Bluesky responses and write-once submission/deletion
// markers under an exclusive mode-0700 private directory lock.
type Journal struct {
	*privatejournal.Journal
}

func OpenJournal(dir string) (*Journal, error) {
	return openJournal(dir, true)
}

func OpenExistingJournal(dir string) (*Journal, error) {
	return openJournal(dir, false)
}

func openJournal(dir string, create bool) (*Journal, error) {
	p, err := privatejournal.Open(dir, create, JournalSchema, "bluesky-journal-")
	if err != nil {
		return nil, err
	}
	return &Journal{Journal: p}, nil
}

func itemKey(parts ...string) string {
	return workerplan.Digest([]byte(strings.Join(parts, "\x00")))[:32]
}

// RecordRaw persists one HTTP acquisition attempt (including error responses)
// before its payload is processed into socialwatch captures.
func (j *Journal) RecordRaw(watchID, accountDID string, cap RawCapture, err error) error {
	rec := RawRecord{
		Schema:      "mantik-bluesky-raw-v1",
		JournalID:   j.ID,
		WatchID:     watchID,
		AccountDID:  accountDID,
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

// RecordRetained marks a Bluesky post or repost as committed to SocialWatchStore.
func (j *Journal) RecordRetained(item RetainedItem) error {
	item.Schema = "mantik-bluesky-retained-v1"
	item.JournalID = j.ID
	item.OccurredAt = item.OccurredAt.UTC()
	item.ReceivedAt = item.ReceivedAt.UTC()
	item.SHA256 = ""
	item.SHA256 = workerplan.Hash(item)
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return j.WriteOnce("retained-"+itemKey(item.WatchID, item.PostURI)+".json", raw, 64<<10)
}

// RecordDeleted marks a previously retained post or repost as deleted on Bluesky.
func (j *Journal) RecordDeleted(item DeletedItem) error {
	item.Schema = "mantik-bluesky-deleted-v1"
	item.JournalID = j.ID
	item.DeletedAt = item.DeletedAt.UTC()
	item.SHA256 = ""
	item.SHA256 = workerplan.Hash(item)
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return j.WriteOnce("deleted-"+itemKey(item.WatchID, item.PostURI)+".json", raw, 64<<10)
}

func (j *Journal) HasRetained(watchID, postURI string) (bool, error) {
	_, err := j.Read("retained-"+itemKey(watchID, postURI)+".json", 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ActiveItems returns all retained posts/reposts that do not yet have a
// deletion marker recorded in this journal.
func (j *Journal) ActiveItems() ([]RetainedItem, error) {
	retainedNames, err := j.List("retained-")
	if err != nil {
		return nil, err
	}
	deletedNames, err := j.List("deleted-")
	if err != nil {
		return nil, err
	}
	deleted := make(map[string]bool, len(deletedNames))
	for _, name := range deletedNames {
		if strings.HasSuffix(name, ".json") {
			deleted[strings.TrimSuffix(strings.TrimPrefix(name, "deleted-"), ".json")] = true
		}
	}
	out := make([]RetainedItem, 0, len(retainedNames))
	for _, name := range retainedNames {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(name, "retained-"), ".json")
		if deleted[key] {
			continue
		}
		raw, err := j.Read(name, 64<<10)
		if err != nil {
			return nil, err
		}
		var item RetainedItem
		if workerplan.ReadBoundedShape(raw, &item, 64<<10) != nil || item.Schema != "mantik-bluesky-retained-v1" || item.JournalID != j.ID {
			return nil, privatejournal.ErrConflict
		}
		check := item
		check.SHA256 = ""
		if workerplan.Hash(check) != item.SHA256 {
			return nil, privatejournal.ErrConflict
		}
		out = append(out, item)
	}
	return out, nil
}
