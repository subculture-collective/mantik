package hostinfo

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/workhealth"
)

// Problem says why a safety result is not current.
type Problem string

// The reasons a safety result is not current. A current result has none.
const (
	NotRunning      Problem = "not_running"      // the supervisor is not active
	StateUnreadable Problem = "state_unreadable" // systemd does not say when it started
	LogUnreadable   Problem = "log_unreadable"   // journald does not give its log
	NotReported     Problem = "not_reported"     // no result since it started
	Failing         Problem = "failing"          // the newest result does not pass; see Code
	Stale           Problem = "stale"            // the newest passing result is old; see Age
)

// Safety is the newest result of the supervisor's safety check. Anything that
// cannot be established is not current.
type Safety struct {
	Current bool    `json:"current"`
	Problem Problem `json:"problem,omitempty"`
	// Code is the failing check's code, for Failing.
	Code string `json:"code,omitempty"`
	// Age is how long ago the newest passing result was, for Stale.
	Age time.Duration `json:"age,omitempty"`
}

// SafetyAge is how old a passing result may be. The check runs every minute.
const SafetyAge = 5 * time.Minute

// Safety reads the supervisor's log, the only place that holds the result.
// Anything it cannot establish is not current.
func (s Services) Safety(ctx context.Context, u Unit) Safety {
	if u.Active != "active" {
		return Safety{Problem: NotRunning}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := s.runner().Output(ctx, "systemctl", "--user", "show", u.Unit, "--property=ActiveEnterTimestamp", "--value", "--timestamp=unix")
	started := strings.TrimSpace(string(raw))
	if err != nil || !strings.HasPrefix(started, "@") {
		return Safety{Problem: StateUnreadable}
	}
	raw, err = s.runner().Output(ctx, "journalctl", "--user", "--no-pager", "--output=cat", "--lines=2000", "--since="+started, "--unit", u.Unit)
	if err != nil {
		return Safety{Problem: LogUnreadable}
	}
	return ReadSafety(string(raw), s.now())
}

// ReadSafety finds the newest safety result in the supervisor's output: JSON
// objects of several lines, with other lines between them.
func ReadSafety(log string, now time.Time) Safety {
	newest := workhealth.Check{}
	var object strings.Builder
	for line := range strings.SplitSeq(log, "\n") {
		if line == "{" {
			object.Reset()
		}
		object.WriteString(line + "\n")
		var event struct {
			Kind   string
			Health *workhealth.Check
		}
		if line != "}" || json.Unmarshal([]byte(object.String()), &event) != nil {
			continue
		}
		if event.Kind == "safety" && event.Health != nil && event.Health.Code != "book_safety_cycle_in_progress" {
			newest = *event.Health
		}
	}
	switch {
	case newest.Code == "":
		return Safety{Problem: NotReported}
	case !newest.Ready:
		return Safety{Problem: Failing, Code: newest.Code}
	case now.Sub(newest.At) > SafetyAge:
		return Safety{Problem: Stale, Age: now.Sub(newest.At)}
	}
	return Safety{Current: true}
}
