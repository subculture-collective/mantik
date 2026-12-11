package socialwatch

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workerplan"
)

// No policy accepts a post more than a day after it occurred, so an entry
// retained longer ago than this can start no research and no copy-follow.
const currentLife = 24 * time.Hour

// ArchiveMark names the archived part of a journal: every entry up to Through
// is in the append-only archive. The working journal keeps copies of the
// archived entries that later work still reads; its last entry is always the
// head. The archive of finished dispatches has a chain of its own.
type ArchiveMark struct {
	Through            int       `json:"through"`
	HeadSHA256         string    `json:"head_sha256"`
	At                 time.Time `json:"at"`
	Dispatches         int64     `json:"dispatches,omitempty"`
	DispatchHeadSHA256 string    `json:"dispatch_head_sha256,omitempty"`
}

func (a ArchiveMark) valid() bool {
	return a.Through > 0 && pin.MatchString(a.HeadSHA256) && validTime(a.At) && a.Dispatches >= 0 && (a.Dispatches == 0) == (a.DispatchHeadSHA256 == "") && (a.Dispatches == 0 || pin.MatchString(a.DispatchHeadSHA256))
}

// VerifyEntry checks an entry against its own hash. The chain from one entry
// to the next, and the archive mark, say where the entry belongs.
func VerifyEntry(e Entry) error {
	sha := e.SHA256
	e.SHA256 = ""
	if _, _, err := e.Command.identity(); err != nil || e.Sequence < 1 || !validTime(e.At) || workerplan.Hash(e) != sha {
		return ErrInvalid
	}
	return nil
}

// CommandKey names the entry that a command ID produced; a capture's command
// ID is its capture ID. RecordKey names the entry that first issued a research
// request or copy-follow record. EntryKey names an entry by its hash.
func CommandKey(id string) string { return "command:" + id }
func RecordKey(id string) string  { return "record:" + id }
func EntryKey(sha string) string  { return "entry:" + sha }
func policyKey(sha string) string { return "policy:" + sha }
func postKey(s SourceRef) string  { return "source:" + sourceKey(s) }

// SourceKey names the entries that captured a post.
func SourceKey(s SourceRef) string { return postKey(s) }

// record is the research request or copy-follow record an entry names, the
// capture it rests on, and whether an earlier entry issued it.
func (e Entry) record() (id, capture string, duplicate bool) {
	switch {
	case e.Capture != nil && e.Capture.ResearchRequest != nil:
		return e.Capture.ResearchRequest.ID, e.Capture.ResearchRequest.CaptureID, e.Capture.ResearchRequestDuplicate
	case e.Research != nil:
		return e.Research.Request.ID, e.Research.Request.CaptureID, e.Research.ResearchRequestDuplicate
	case e.Follow != nil:
		return e.Follow.Proposal.ID, e.Follow.Proposal.CaptureID, e.Follow.FollowProposalDuplicate
	case e.FollowAccept != nil:
		return e.FollowAccept.Acceptance.ID, e.FollowAccept.Acceptance.CaptureID, e.FollowAccept.FollowAcceptanceDuplicate
	case e.FollowAdmission != nil:
		return e.FollowAdmission.Admission.ID, e.FollowAdmission.Admission.CaptureID, e.FollowAdmission.FollowAdmissionDuplicate
	case e.FollowExecutionIntent != nil:
		return e.FollowExecutionIntent.Intent.ID, e.FollowExecutionIntent.Intent.CaptureID, e.FollowExecutionIntent.FollowExecutionIntentDuplicate
	case e.FollowPlacement != nil:
		return e.FollowPlacement.Placement.ID, e.FollowPlacement.Placement.CaptureID, e.FollowPlacement.FollowPlacementDuplicate
	case e.FollowExit != nil:
		return e.FollowExit.Exit.ID, e.FollowExit.Exit.CaptureID, e.FollowExit.FollowExitDuplicate
	}
	return "", "", false
}

// ID is the command's identity, or "" when the command is invalid.
func (c Command) ID() string {
	id, _, err := c.identity()
	if err != nil {
		return ""
	}
	return id
}

// Keys are the names an entry is found by.
func (e Entry) Keys() []string {
	command, _, _ := e.Command.identity()
	keys := []string{CommandKey(command), EntryKey(e.SHA256)}
	if e.Policy != nil {
		keys = append(keys, policyKey(e.Policy.SHA256))
	}
	if e.Capture != nil && e.Capture.SourceAccepted {
		keys = append(keys, postKey(e.Capture.Source.Source))
	}
	if id, _, duplicate := e.record(); id != "" && !duplicate {
		keys = append(keys, RecordKey(id))
	}
	return keys
}

// Cites are the keys of the entries a command reads before it is applied.
func (c Command) Cites() []string {
	switch {
	case c.Capture != nil:
		o, err := c.Capture.Decode()
		if err != nil {
			return nil
		}
		keys := []string{policyKey(c.Capture.PolicySHA256), postKey(o.Source)}
		if o.RepostOf != nil {
			keys = append(keys, postKey(*o.RepostOf))
		}
		if o.Activity != nil && o.Activity.Announcement != nil {
			keys = append(keys, postKey(*o.Activity.Announcement))
		}
		return keys
	case c.Research != nil:
		return []string{CommandKey(c.Research.CaptureID)}
	case c.Follow != nil:
		return []string{CommandKey(c.Follow.CaptureID)}
	case c.FollowAccept != nil:
		return []string{RecordKey(c.FollowAccept.ProposalID)}
	case c.FollowAdmission != nil:
		return []string{RecordKey(c.FollowAdmission.AcceptanceID)}
	case c.FollowExecutionIntent != nil:
		return []string{RecordKey(c.FollowExecutionIntent.AdmissionID)}
	case c.FollowPlacement != nil:
		return []string{RecordKey(c.FollowPlacement.IntentID)}
	case c.FollowExit != nil:
		return []string{RecordKey(c.FollowExit.PlacementID)}
	}
	return nil
}

// Cites adds what the entry's result names to what its command reads. A
// journal that holds an entry also holds every entry it cites.
func (e Entry) Cites() []string {
	keys := e.Command.Cites()
	if id, capture, _ := e.record(); id != "" {
		keys = append(keys, RecordKey(id), CommandKey(capture))
	}
	return keys
}

// Carry adds verified archived entries to a working journal.
func (j Journal) Carry(archived []Entry) (Journal, error) {
	out := j
	out.Entries = slices.Clone(j.Entries)
	for _, e := range archived {
		if j.Archived == nil || e.Sequence > j.Archived.Through {
			return Journal{}, ErrInvalid
		}
		at, held := slices.BinarySearchFunc(out.Entries, e.Sequence, func(o Entry, n int) int { return o.Sequence - n })
		if !held {
			out.Entries = slices.Insert(out.Entries, at, e)
		}
	}
	if len(out.Entries) > MaxEntries {
		return Journal{}, ErrCapacity
	}
	return out, nil
}

// Prefix is the journal as it stood at its nth working entry.
func (j Journal) Prefix(n int) Journal {
	j.Entries = j.Entries[:n]
	if n == 0 {
		j.Archived = nil
	} else if last := j.Entries[n-1]; j.Archived != nil && last.Sequence < j.Archived.Through {
		j.Archived = &ArchiveMark{Through: last.Sequence, HeadSHA256: last.SHA256, At: last.At}
	}
	return j
}

// carry seeds the projection with one archived entry. The archive owner has
// already matched it to the archive; nothing is derived again.
func (p *projection) carry(e Entry) {
	id, _, _ := e.record()
	key := id[strings.LastIndex(id, "-")+1:]
	switch {
	case e.Policy != nil:
		p.policies[e.Policy.Command.Policy.ID] = *e.Policy
	case e.Capture != nil:
		c := *e.Capture
		p.captures[c.Command.ID] = c
		if c.SourceAccepted {
			p.sources[sourceKey(c.Source.Source)] = c
			p.versions[versionKey(c.Source)] = c
		}
		if c.ResearchRequest != nil {
			p.research[key] = *c.ResearchRequest
		}
	case e.Research != nil:
		p.research[key] = e.Research.Request
	case e.Follow != nil:
		p.follow[key] = e.Follow.Proposal
	case e.FollowAccept != nil:
		p.followAccepted[key] = e.FollowAccept.Acceptance
	case e.FollowAdmission != nil:
		p.followAdmissions[key] = e.FollowAdmission.Admission
	case e.FollowExecutionIntent != nil:
		p.followExecutionIntents[key] = e.FollowExecutionIntent.Intent
	case e.FollowPlacement != nil:
		p.followPlacements[key] = e.FollowPlacement.Placement
	case e.FollowExit != nil:
		p.followExits[key] = e.FollowExit.Exit
	}
}

// Rotate splits a journal for the archive. It returns the entries the archive
// does not hold yet, and a working journal without the entries nothing needs:
// the newest entries, everything from the last day, the newest policy of each
// watch, the entries named by needs, and whatever those cite all stay.
func Rotate(j Journal, at time.Time, needs []string) (Journal, []Entry, error) {
	p, err := replay(j)
	if err != nil || len(j.Entries) == 0 {
		return j, nil, err
	}
	index := map[string][]int{}
	for i, e := range j.Entries {
		for _, key := range e.Keys() {
			index[key] = append(index[key], i)
		}
	}
	// A kept order intent keeps its placements, and a kept placement its
	// exits, so the exit worker never sees an intent without the placement
	// it already recorded.
	followers := map[string][]int{}
	for i, e := range j.Entries {
		switch {
		case e.Command.FollowPlacement != nil:
			key := RecordKey(e.Command.FollowPlacement.IntentID)
			followers[key] = append(followers[key], i)
		case e.Command.FollowExit != nil:
			key := RecordKey(e.Command.FollowExit.PlacementID)
			followers[key] = append(followers[key], i)
		}
	}
	keep := make([]bool, len(j.Entries))
	var add func(int)
	add = func(i int) {
		if keep[i] {
			return
		}
		keep[i] = true
		for _, key := range j.Entries[i].Cites() {
			for _, n := range index[key] {
				add(n)
			}
		}
		if e := j.Entries[i]; e.FollowExecutionIntent != nil || e.FollowPlacement != nil {
			id, _, _ := e.record()
			for _, n := range followers[RecordKey(id)] {
				add(n)
			}
		}
	}
	for _, r := range p.policies {
		needs = append(needs, policyKey(r.SHA256))
	}
	for _, key := range needs {
		if len(index[key]) == 0 {
			return Journal{}, nil, ErrConflict
		}
		for _, i := range index[key] {
			add(i)
		}
	}
	size := 0
	for i := len(j.Entries) - 1; i >= 0; i-- {
		e := j.Entries[i]
		raw, err := json.Marshal(e)
		if err != nil {
			return Journal{}, nil, err
		}
		size += len(raw)
		newest := len(j.Entries)-i <= MaxEntries/4 && size <= MaxJournalBytes/4
		if i == len(j.Entries)-1 || newest || at.Sub(e.At) <= currentLife {
			add(i)
		}
	}
	mark := ArchiveMark{Through: j.Entries[len(j.Entries)-1].Sequence, HeadSHA256: p.head, At: p.last}
	archived := 0
	if j.Archived != nil {
		archived = j.Archived.Through
		mark.Dispatches, mark.DispatchHeadSHA256 = j.Archived.Dispatches, j.Archived.DispatchHeadSHA256
	}
	next := Journal{Schema: j.Schema, ReceiverID: j.ReceiverID, Archived: &mark, Entries: []Entry{}}
	var fresh []Entry
	for i, e := range j.Entries {
		if e.Sequence > archived {
			fresh = append(fresh, e)
		}
		if keep[i] {
			next.Entries = append(next.Entries, e)
		}
	}
	if _, err := replay(next); err != nil {
		return Journal{}, nil, err
	}
	return next, fresh, nil
}
