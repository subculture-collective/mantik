package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/theory"
)

// Record only what this invocation saw. History is joined at inspection time.
type researchRun struct {
	Started           time.Time
	Scan              string
	ObservedAt        *time.Time
	Picks, Considered *int
	Investigations    int
	Notes             map[string]noteCounts
	Complete          bool
}

type noteCounts struct {
	Proposals, Unread                  int
	Reply, InvalidReply, DeliveryError bool
}

func (r *researchRun) saved(n stockNote) {
	c := noteCounts{InvalidReply: n.WriteUpFailure != "", DeliveryError: n.TheoriesFailure != ""}
	if w := n.WriteUp; w != nil {
		c.Reply = true
		c.Proposals = len(w.Theories)
		c.Unread = w.UnreadTheories
	}
	r.Notes[theory.SetID(n.Symbol, n.At)] = c
}

func (r researchRun) save(dir string, out io.Writer) error {
	dir = filepath.Join(dir, "research-runs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, r.Started.UTC().Format("20060102T150405.000000000Z")+"-*.json")
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(r)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	_, err = fmt.Fprintln(out, "Research run:", filepath.Base(f.Name()))
	return err
}

type funnelCounts struct {
	Started                                                   time.Time
	Complete                                                  bool
	Scan                                                      string
	ObservedAt                                                *time.Time
	Picks, Considered                                         *int
	Investigations, Notes, NoReply, InvalidReplies, ProseOnly int
	UnreadProposals, TypedProposals, RejectedProposals, Kept  int
	DeliveryErrors, RecoveredSets, MissingSets                int
	Attempts, Waiting, Failed, Repeats, Leads                 int
	Drops                                                     map[string]int
}

func (r researchRun) report(ctx context.Context, e *tuiEnv) (funnelCounts, error) {
	f := funnelCounts{Started: r.Started, Complete: r.Complete, Scan: r.Scan, ObservedAt: r.ObservedAt, Picks: r.Picks, Considered: r.Considered, Investigations: r.Investigations, Notes: len(r.Notes), Drops: map[string]int{}}
	for id, n := range r.Notes {
		stamp, symbol, _ := strings.Cut(id, "-")
		if _, err := time.Parse("20060102T150405Z", stamp); err != nil || !stockSymbol.MatchString(symbol) {
			return f, fmt.Errorf("invalid note identity")
		}
		f.UnreadProposals += n.Unread
		f.TypedProposals += n.Proposals
		switch {
		case n.InvalidReply:
			f.InvalidReplies++
		case !n.Reply:
			f.NoReply++
		case n.Proposals+n.Unread == 0:
			f.ProseOnly++
		}
		if n.Proposals == 0 {
			continue
		}
		if n.DeliveryError {
			f.DeliveryErrors++
		}
		set, err := tuiGet[theory.Set](ctx, e, "/v1/theories/"+id, tuiFresh)
		if isStatus(err, 404) {
			f.MissingSets++
			continue
		}
		if err != nil {
			return f, err
		}
		if set.ID != id || len(set.Theories) != n.Proposals {
			return f, fmt.Errorf("inconsistent theory set %s", id)
		}
		if n.DeliveryError {
			f.RecoveredSets++
		}
		for _, t := range set.Theories {
			if t.Status == theory.Dropped {
				f.RejectedProposals++
				continue
			}
			f.Kept++
			check, err := tuiGet[theory.Check](ctx, e, fmt.Sprintf("/v1/theory-checks/%s/%d", id, t.Number), tuiFresh)
			if isStatus(err, 404) {
				f.Waiting++
				continue
			}
			if err != nil {
				return f, err
			}
			// Attempts are consecutive, and only failures can be retried.
			if check.SetID != id || check.Number != t.Number || check.Attempt < 1 {
				return f, fmt.Errorf("inconsistent history check for %s", id)
			}
			f.Attempts += check.Attempt
			switch {
			case check.Repeats != nil:
				f.Repeats++
			case check.Status == theory.Failed:
				f.Failed++
			case check.Status == theory.Lead:
				f.Leads++
			case check.Status == theory.Dropped:
				f.Drops[check.Reason]++
			default:
				return f, fmt.Errorf("unknown check status for %s", id)
			}
		}
	}
	return f, nil
}

func showFunnel(ctx context.Context, e *tuiEnv, name string, out io.Writer) error {
	if filepath.Base(name) != name || filepath.Ext(name) != ".json" {
		return fmt.Errorf("expected a research run filename")
	}
	b, err := os.ReadFile(filepath.Join(e.dir, "research-runs", name))
	if err != nil {
		return err
	}
	var r researchRun
	if err = json.Unmarshal(b, &r); err != nil {
		return err
	}
	if r.Started.IsZero() || r.Notes == nil {
		return fmt.Errorf("missing research run evidence")
	}
	f, err := r.report(ctx, e)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(f)
}
