package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/migrations"
)

func TestMemoryKalshiPaperBooks(t *testing.T) { kalshiPaperBookContracts(t, NewMemory()) }

func TestPostgresContractsKalshiPaperBooks(t *testing.T) {
	p := timerPostgres(t, "kalshi_paper_books")
	kalshiPaperBookContracts(t, p)
	ctx := context.Background()
	before, err := p.KalshiBookLog(ctx, "paper")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := p.pool.Exec(ctx, migrations.KalshiPaperBooks); err != nil {
			t.Fatal("paper book migration replay", err)
		}
	}
	after, err := p.KalshiBookLog(ctx, "paper")
	if err != nil || after.Version != before.Version || len(after.Sleeves) != len(before.Sleeves) {
		t.Fatal("migration replay changed the book", err)
	}
	for _, table := range []string{"mantik_kalshi_books", "mantik_kalshi_book_sleeves", "mantik_kalshi_book_commands"} {
		for _, sql := range []string{"UPDATE " + table + " SET book_id=book_id", "DELETE FROM " + table, "TRUNCATE " + table + " CASCADE"} {
			if table == "mantik_kalshi_books" {
				sql = strings.Replace(sql, "book_id=book_id", "id=id", 1)
			}
			if _, err := p.pool.Exec(ctx, sql); err == nil {
				t.Fatal("append-only table operation admitted", sql)
			}
		}
	}
	// The database refuses what the store would never write.
	for _, sql := range []string{
		`INSERT INTO mantik_kalshi_book_commands(book_id,seq,kind,sleeve_id,at,evidence,payload) VALUES('paper',999,'order','alpha',now(),'{}','{}')`,
		`INSERT INTO mantik_kalshi_book_commands(book_id,seq,kind,sleeve_id,at,evidence,payload) VALUES('paper',999,'expiry','alpha',now(),'{nothex}','{}')`,
		`INSERT INTO mantik_kalshi_book_commands(book_id,seq,kind,sleeve_id,at,evidence,payload) VALUES('paper',999,'pause','alpha',now(),'{}','{}')`,
		`INSERT INTO mantik_kalshi_book_commands(book_id,seq,kind,sleeve_id,at,evidence,payload) VALUES('paper',999,'expiry','nobody',now(),'{}','{}')`,
		`INSERT INTO mantik_kalshi_book_sleeves(book_id,sleeve_id,label,capital_micros,opened_seq) VALUES('paper','live','live',1,998)`,
	} {
		if _, err := p.pool.Exec(ctx, sql); err == nil {
			t.Fatal("invalid row admitted", sql)
		}
	}
	// Writers racing at one version: exactly one commits.
	log, err := p.KalshiBookLog(ctx, "paper")
	if err != nil {
		t.Fatal(err)
	}
	const writers = 8
	results := make([]error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = p.AppendKalshiBookCommands(ctx, "paper", log.Version, []KalshiBookCommand{paperCommand(KalshiBookExpiry, "alpha", nil, `{"at":"2026-01-02T03:04:05Z"}`)})
		}()
	}
	wg.Wait()
	won := 0
	for _, err := range results {
		if err == nil {
			won++
		} else if !errors.Is(err, ErrKalshiBookConflict) {
			t.Fatal(err)
		}
	}
	if after, err := p.KalshiBookLog(ctx, "paper"); won != 1 || err != nil || after.Version != log.Version+1 {
		t.Fatal("racing writers", won, err)
	}
}

func paperCommand(kind, sleeve string, evidence []string, payload string) KalshiBookCommand {
	return KalshiBookCommand{Kind: kind, Sleeve: sleeve, At: time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC), Evidence: evidence, Payload: json.RawMessage(payload)}
}

func kalshiPaperBookContracts(t *testing.T, s KalshiPaperBookStore) {
	t.Helper()
	ctx := context.Background()
	hash := strings.Repeat("ab", 32)
	if _, err := s.KalshiBookLog(ctx, "paper"); !errors.Is(err, ErrKalshiBookNotFound) {
		t.Fatal("missing book", err)
	}
	if _, err := s.AppendKalshiBookCommands(ctx, "paper", 0, []KalshiBookCommand{paperCommand(KalshiBookPause, "", nil, `{}`)}); !errors.Is(err, ErrKalshiBookNotFound) {
		t.Fatal("append to missing book", err)
	}
	for _, bad := range []KalshiBook{{ID: "", InitialMicros: 1}, {ID: "paper", InitialMicros: 0}, {ID: "paper", InitialMicros: 1000000000001}, {ID: "bad id", InitialMicros: 1}} {
		if _, err := s.CreateKalshiBook(ctx, bad); err == nil {
			t.Fatal("invalid book admitted", bad)
		}
	}
	book, err := s.CreateKalshiBook(ctx, KalshiBook{ID: "paper", InitialMicros: 100000000})
	if err != nil || book.CreatedAt.IsZero() {
		t.Fatal(book, err)
	}
	if again, err := s.CreateKalshiBook(ctx, KalshiBook{ID: "paper", InitialMicros: 100000000}); err != nil || !again.CreatedAt.Equal(book.CreatedAt) {
		t.Fatal("repeat create", again, err)
	}
	if _, err := s.CreateKalshiBook(ctx, KalshiBook{ID: "paper", InitialMicros: 5}); !errors.Is(err, ErrKalshiBookConflict) {
		t.Fatal("book reused with another balance", err)
	}
	open := func(sleeve, label string, capital string) KalshiBookCommand {
		return paperCommand(KalshiBookOpen, sleeve, nil, `{"label":"`+label+`","capital_micros":`+capital+`}`)
	}
	for name, batch := range map[string][]KalshiBookCommand{
		"empty":           {},
		"unknown kind":    {paperCommand("transfer", "alpha", nil, `{}`)},
		"unopened sleeve": {paperCommand(KalshiBookExpiry, "alpha", nil, `{}`)},
		"bad label":       {open("alpha", "live", "1")},
		"bad recipe":      {paperCommand(KalshiBookOpen, "alpha", nil, `{"label":"trial","capital_micros":1,"recipe":"kalshi-longshot-v1"}`)},
		"over balance":    {open("alpha", "trial", "100000001")},
		"two opens":       {open("alpha", "trial", "1"), open("alpha", "trial", "1")},
		"order no hash":   {open("alpha", "trial", "1"), paperCommand(KalshiBookOrder, "alpha", nil, `{}`)},
		"bad hash":        {open("alpha", "trial", "1"), paperCommand(KalshiBookOrder, "alpha", []string{"ABC"}, `{}`)},
		"array payload":   {paperCommand(KalshiBookPause, "", nil, `[]`)},
		"sleeve pause":    {open("alpha", "trial", "1"), paperCommand(KalshiBookPause, "alpha", nil, `{}`)},
		"no clock":        {{Kind: KalshiBookPause, Payload: json.RawMessage(`{}`)}},
	} {
		if _, err := s.AppendKalshiBookCommands(ctx, "paper", 0, batch); !errors.Is(err, ErrInvalidKalshiRecord) {
			t.Fatal(name, "admitted", err)
		}
	}
	version, err := s.AppendKalshiBookCommands(ctx, "paper", 0, []KalshiBookCommand{
		paperCommand(KalshiBookOpen, "alpha", nil, `{"label":"rehearsal","capital_micros":40000000,"recipe":"`+hash+`"}`),
		paperCommand(KalshiBookOrder, "alpha", []string{hash, hash, hash, hash}, `{"fills":1}`),
		paperCommand(KalshiBookFill, "alpha", []string{hash, hash, hash}, `{"fill":{}}`),
	})
	if err != nil || version != 3 {
		t.Fatal(version, err)
	}
	if _, err := s.AppendKalshiBookCommands(ctx, "paper", 0, []KalshiBookCommand{paperCommand(KalshiBookPause, "", nil, `{}`)}); !errors.Is(err, ErrKalshiBookConflict) {
		t.Fatal("stale version admitted", err)
	}
	if _, err := s.AppendKalshiBookCommands(ctx, "paper", 3, []KalshiBookCommand{open("beta", KalshiSleeveTrial, "60000001")}); !errors.Is(err, ErrInvalidKalshiRecord) {
		t.Fatal("sleeves exceeded the paper balance", err)
	}
	version, err = s.AppendKalshiBookCommands(ctx, "paper", 3, []KalshiBookCommand{open("beta", KalshiSleevePromoted, "60000000"), paperCommand(KalshiBookPause, "", nil, `{"at":"2026-01-02T03:04:05Z"}`), paperCommand(KalshiBookSettlement, "beta", []string{hash}, `{}`)})
	if err != nil || version != 6 {
		t.Fatal(version, err)
	}
	log, err := s.KalshiBookLog(ctx, "paper")
	if err != nil || log.Version != 6 || len(log.Commands) != 6 || log.Book.InitialMicros != 100000000 {
		t.Fatal(log, err)
	}
	if len(log.Sleeves) != 2 || log.Sleeves[0] != (KalshiBookSleeve{ID: "alpha", Label: KalshiSleeveRehearsal, CapitalMicros: 40000000, OpenedSeq: 1}) || log.Sleeves[1] != (KalshiBookSleeve{ID: "beta", Label: KalshiSleevePromoted, CapitalMicros: 60000000, OpenedSeq: 4}) {
		t.Fatal(log.Sleeves)
	}
	for i, c := range log.Commands {
		if c.Seq != int64(i+1) || !c.At.Equal(time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)) || c.Evidence == nil {
			t.Fatal(i, c)
		}
	}
	if !strings.Contains(string(log.Commands[0].Payload), hash) {
		t.Fatal("the sleeve's recipe was not kept", string(log.Commands[0].Payload))
	}
	if log.Commands[4].Sleeve != "" || log.Commands[4].Kind != KalshiBookPause || len(log.Commands[1].Evidence) != 4 {
		t.Fatal(log.Commands)
	}
	// The returned log is detached from the store.
	log.Commands[1].Evidence[0] = "changed"
	if again, _ := s.KalshiBookLog(ctx, "paper"); again.Commands[1].Evidence[0] != hash {
		t.Fatal("log aliases the store")
	}
}
