package theoryrecord

import (
	"context"

	"git.subcult.tv/subculture-collective/mantik/internal/forwardtrial"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
	"git.subcult.tv/subculture-collective/mantik/internal/theory"
	"git.subcult.tv/subculture-collective/mantik/internal/theorycheck"
)

// Store reads everything a theory's record joins.
type Store interface {
	storage.TheoryRecordStore
	ForwardTrials(context.Context) ([]forwardtrial.Trial, error)
	ForwardTrialOutcomes(context.Context) ([]forwardtrial.Outcome, error)
}

// Load reads the records of the sets the query picks, at most limit sets,
// the latest note first.
func Load(ctx context.Context, s Store, q storage.TheoryRecordQuery, limit int) ([]Record, error) {
	sets, err := s.TheoryRecordSets(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(sets))
	for _, set := range sets {
		ids = append(ids, set.ID)
	}
	checks, err := s.TheoryCheckHistory(ctx, ids)
	if err != nil {
		return nil, err
	}
	trials, err := s.ForwardTrials(ctx)
	if err != nil {
		return nil, err
	}
	outcomes, err := s.ForwardTrialOutcomes(ctx)
	if err != nil {
		return nil, err
	}
	return Build(sets, checks, trials, outcomes), nil
}

// Prior reads the stored records a theory could repeat: the records of up to
// storage.MaxTheoryRecordSets sets with a theory that trades its first stock.
// A repeat trades the same stocks, so it is among them.
func Prior(ctx context.Context, s Store, t theory.Theory) ([]Record, error) {
	if len(t.Symbols) == 0 {
		return []Record{}, nil
	}
	return Load(ctx, s, storage.TheoryRecordQuery{Symbol: t.Symbols[0]}, storage.MaxTheoryRecordSets)
}

// Repeats returns the earliest stored theory proposed before self that a
// theory with self's rule repeats, with the reason, if there is one. self
// needs its set ID, number, note time and theory; see Self.
func Repeats(ctx context.Context, s Store, self Record) (theory.Ref, string, bool, error) {
	if self.Theory.Status != theory.Kept {
		return theory.Ref{}, "", false, nil
	}
	rule, err := theorycheck.Rule(self.Theory)
	if err != nil {
		return theory.Ref{}, "", false, nil
	}
	prior, err := Prior(ctx, s, self.Theory)
	if err != nil {
		return theory.Ref{}, "", false, err
	}
	first, ok := FirstBlocking(rule, prior, func(r Record) bool { return Before(r, self) })
	if !ok {
		return theory.Ref{}, "", false, nil
	}
	return first.Ref(), RepeatReason(first), true, nil
}

// DropRepeats reads the stored records each kept theory of a new set could
// repeat and drops the repeats; see MarkRepeats.
func DropRepeats(ctx context.Context, s Store, set theory.Set) (theory.Set, error) {
	read := map[string]bool{}
	seen := map[theory.Ref]bool{}
	prior := []Record{}
	for _, t := range set.Theories {
		if t.Status != theory.Kept || len(t.Symbols) == 0 || read[t.Symbols[0]] {
			continue
		}
		read[t.Symbols[0]] = true
		records, err := Prior(ctx, s, t)
		if err != nil {
			return set, err
		}
		for _, r := range records {
			if !seen[r.Ref()] {
				seen[r.Ref()] = true
				prior = append(prior, r)
			}
		}
	}
	return MarkRepeats(set, prior), nil
}
