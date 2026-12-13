package web

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/commands"
	"git.subcult.tv/subculture-collective/mantik/internal/hostinfo"
	"git.subcult.tv/subculture-collective/mantik/internal/hostjob"
	"git.subcult.tv/subculture-collective/mantik/internal/words"
)

// The routes under /api/jobs start, list and stop runs on this machine, as
// the terminal app's Runs tab does. A request names a kind of run and its
// fields; the server builds the program and its arguments itself and never
// starts a shell. It runs only:
//
//   - the mantik binary with a command commands.List offers, with --api-url
//     naming this server's service when the command calls the service and
//     the arguments name no address of their own;
//   - systemctl --user start, restart or stop of one of Mantik's units;
//   - journalctl --user --no-pager --lines=200 --unit of one of Mantik's units;
//   - mantik recover --operation recheck of one recorded problem, against this
//     server's service;
//   - mantik investigate, research and daily-brief, which the server builds
//     from a stock, a question and a writer (runs.go);
//   - mantik book with an owner action on a paper book, built by
//     internal/bookaction from the book as the service has it (book.go).
//
// Everything else is refused with 400 before anything runs.

// exceptionID is what a problem's id looks like. It cannot start with a dash,
// so it is never read as an option, and it needs no escaping in a path.
var exceptionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)

// helpTimeout is how long a command's --help may take, as in the terminal app.
const helpTimeout = 10 * time.Second

// JobRequest is what POST /api/jobs takes. Fields that do not belong to Kind
// must be left out.
type JobRequest struct {
	// Kind is "mantik", "systemctl", "journalctl", "recheck", "investigate",
	// "research", "daily-brief" or "book".
	Kind string `json:"kind"`
	// Command is a mantik command from GET /api/commands.
	Command string `json:"command,omitempty"`
	// Arguments are a mantik command's arguments as typed. They are split as
	// the terminal app splits them: at spaces, except inside quotes.
	Arguments string `json:"arguments,omitempty"`
	// Settings is a file of NAME=value lines whose values a mantik command gets
	// in its environment. The values are never sent back.
	Settings string `json:"settings,omitempty"`
	// Confirmed says the owner said yes to the warning a 409 answer gave.
	Confirmed bool `json:"confirmed,omitempty"`
	// Book, Version, Action, Strategy, ReceivedAt, Receipt, ActionID and Pin
	// are an owner action on a paper book; see BookRequest.
	BookRequest
	// Verb is systemctl's start, restart or stop.
	Verb string `json:"verb,omitempty"`
	// Unit is one of Mantik's systemd user units, for systemctl and journalctl.
	Unit string `json:"unit,omitempty"`
	// Exception is the recorded problem a "recheck" checks again.
	Exception string `json:"exception,omitempty"`
	// Title names the run in the list. Without one the server names it.
	Title string `json:"title,omitempty"`
	// Symbol, Question and Writer belong to "investigate": one stock, an
	// optional question of at most 500 bytes, and who writes it up (claude,
	// codex or none; claude when left out).
	Symbol   string `json:"symbol,omitempty"`
	Question string `json:"question,omitempty"`
	Writer   string `json:"writer,omitempty"`
}

// JobView is one run, as GET /api/jobs lists it.
type JobView struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
	// Command is the command as a reader would type it.
	Command string `json:"command"`
	// State is "running", "done" or "failed". A stopped run failed with the
	// error "stopped".
	State   string    `json:"state"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	Error   string    `json:"error,omitempty"`
}

// JobOutput is what GET /api/jobs/{id} answers: the run and its output so
// far, as plain lines.
type JobOutput struct {
	JobView
	Lines []string `json:"lines"`
}

// Confirmation is the 409 answer to a run that needs a yes first.
type Confirmation struct {
	Error   string `json:"error"`
	Code    string `json:"code"`
	Title   string `json:"title"`
	Warning string `json:"warning"`
	// Terms are the exact terms a book action sends, as the terminal app
	// shows them under its warning. ActionID and Pin identify them; the
	// confirmed request sends both back.
	Terms    string `json:"terms,omitempty"`
	ActionID string `json:"action_id,omitempty"`
	Pin      string `json:"pin,omitempty"`
}

// CommandList is what GET /api/commands answers.
type CommandList struct {
	Commands []commands.Command `json:"commands"`
	// SettingsFile is the collector's settings file, which the form names as
	// an example. SettingsFound says it exists: a form whose arguments name
	// DATABASE_URL then starts with it, as commands.DefaultSettings does.
	SettingsFile  string `json:"settings_file"`
	SettingsFound bool   `json:"settings_found"`
}

func jobView(j *hostjob.Job) JobView {
	ended, err := j.Result()
	return jobViewOf(j, ended, err)
}

func jobViewOf(j *hostjob.Job, ended time.Time, err error) JobView {
	v := JobView{ID: j.ID, Title: j.Title, Command: hostjob.CommandLine(j.Argv), State: "running", Started: j.Started, Ended: ended}
	if !ended.IsZero() {
		v.State = "done"
		if err != nil {
			v.State, v.Error = "failed", words.Plain(err.Error())
		}
	}
	return v
}

// jobs serves GET /api/jobs, the runs newest first, and POST /api/jobs, which
// starts one.
func (s *Server) jobs() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Jobs == nil {
			writeJSON(w, http.StatusServiceUnavailable, "this mantik web starts no runs", "jobs_unavailable")
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			list := []JobView{}
			for _, j := range slices.Backward(s.cfg.Jobs.Jobs()) {
				list = append(list, jobView(j))
			}
			writeData(w, s, map[string][]JobView{"jobs": list})
		case http.MethodPost:
			s.startJob(w, r)
		default:
			w.Header().Set("Allow", "GET, HEAD, POST")
			writeJSON(w, http.StatusMethodNotAllowed, "runs are listed with GET and started with POST", "method_not_allowed")
		}
	})
}

// refusal is a request the server will not run, in the reader's words. Its
// status is 400 unless it says otherwise.
type refusal struct {
	message, code string
	status        int
}

func (r refusal) Error() string { return r.message }

func refuse(code, message string) error { return refusal{message, code, http.StatusBadRequest} }

func (s *Server) startJob(w http.ResponseWriter, r *http.Request) {
	if media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || media != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, "send the run as JSON", "unsupported_media_type")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	var req JobRequest
	if err := d.Decode(&req); err != nil || d.More() {
		writeJSON(w, http.StatusBadRequest, "the run could not be read", "bad_request")
		return
	}
	title, env, argv, err := s.jobArgv(r.Context(), req)
	var ask needsYes
	var no refusal
	switch {
	case errors.As(err, &ask):
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(ask.answer)
		return
	case errors.As(err, &no):
		writeJSON(w, no.status, no.message, no.code)
		return
	case err != nil:
		s.cfg.Log.Warn("a run cannot be checked", "error", err)
		writeJSON(w, http.StatusBadGateway, err.Error(), "host_unreadable")
		return
	}
	j, err := s.cfg.Jobs.Start(title, env, argv...)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, "the run could not be started", "internal")
		return
	}
	s.cfg.Log.Info("run started", "id", j.ID, "title", j.Title)
	w.Header().Set("Location", "/api/jobs/"+strconv.Itoa(j.ID))
	raw, _ := json.Marshal(jobView(j))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(append(raw, '\n'))
}

// needsYes is a run that waits for the owner's yes to answer's warning.
type needsYes struct{ answer Confirmation }

func (n needsYes) Error() string { return n.answer.Warning }

// jobArgv checks a request against the allow-list and builds what to run. A
// refusal, a needsYes or an error reading the host's units comes back as
// the error.
func (s *Server) jobArgv(ctx context.Context, req JobRequest) (title string, env, argv []string, err error) {
	title = words.Plain(req.Title)
	if len([]rune(title)) > 80 {
		return "", nil, nil, refuse("bad_title", "the title is longer than 80 characters")
	}
	if req.Kind != "investigate" && (req.Symbol != "" || req.Question != "" || req.Writer != "") {
		return "", nil, nil, refuse("not_allowed", req.Kind+" takes no stock, question or writer")
	}
	mantikOnly := req.Command != "" || req.Arguments != "" || req.Settings != "" || req.Confirmed
	if req.Kind != "book" && req.BookRequest != (BookRequest{}) {
		return "", nil, nil, refuse("not_allowed", "only a book action takes a book")
	}
	if req.Kind != "recheck" && req.Exception != "" {
		return "", nil, nil, refuse("not_allowed", req.Kind+" takes no problem")
	}
	switch req.Kind {
	case "book":
		if req.Command != "" || req.Arguments != "" || req.Settings != "" || req.Verb != "" || req.Unit != "" {
			return "", nil, nil, refuse("not_allowed", "a book action takes a book, its version and the action's terms only")
		}
		return s.bookArgv(ctx, req)
	case "investigate", "research", "daily-brief":
		title, argv, err = s.runArgv(ctx, req)
		return title, nil, argv, err
	case "recheck":
		// The terminal app's System › Problems › check again. The service is
		// this server's own, so the browser never names an address.
		if mantikOnly || req.Verb != "" || req.Unit != "" {
			return "", nil, nil, refuse("not_allowed", "recheck takes a problem only")
		}
		if !exceptionID.MatchString(req.Exception) {
			return "", nil, nil, refuse("not_allowed", "that is not a recorded problem's id")
		}
		if title == "" {
			title = "Checking a problem"
		}
		return title, nil, []string{s.cfg.Binary, "recover", "--api-url", s.serviceArg(), "--exception", req.Exception, "--operation", "recheck", "--request-id", "web-" + strconv.FormatInt(s.cfg.Now().UnixNano(), 36)}, nil
	case "mantik":
		if req.Verb != "" || req.Unit != "" {
			return "", nil, nil, refuse("not_allowed", "a mantik run takes a command, arguments and a settings file only")
		}
		if !commands.Offered(req.Command) {
			return "", nil, nil, refuse("not_allowed", "mantik web does not run that command")
		}
		args, err := commands.Arguments(req.Arguments)
		if err != nil {
			return "", nil, nil, refuse("bad_arguments", err.Error())
		}
		// The values stay in env; an error names the file, never a line of it.
		if env, err = hostjob.ReadEnvFile(req.Settings); err != nil {
			return "", nil, nil, refuse("bad_settings", err.Error())
		}
		if commands.NeedsConfirmation(req.Command, args) && !req.Confirmed {
			return "", nil, nil, needsYes{Confirmation{Error: commands.PaperOrderWarning, Code: "confirm_required", Title: commands.ConfirmTitle(req.Command), Warning: commands.PaperOrderWarning}}
		}
		if title == "" {
			title = "mantik " + req.Command
		}
		// As the terminal app's own runs do, the run calls the service this
		// server forwards to, unless its arguments name another.
		args = commands.WithService(req.Command, args, s.serviceArg())
		return title, env, append([]string{s.cfg.Binary, req.Command}, args...), nil
	case "systemctl", "journalctl":
		if mantikOnly {
			return "", nil, nil, refuse("not_allowed", req.Kind+" takes a unit only")
		}
		if req.Kind == "systemctl" && !slices.Contains([]string{"start", "restart", "stop"}, req.Verb) {
			return "", nil, nil, refuse("not_allowed", "systemctl may only start, restart or stop")
		}
		if req.Kind == "journalctl" && req.Verb != "" {
			return "", nil, nil, refuse("not_allowed", "journalctl takes a unit only")
		}
		if err := s.mantikUnit(ctx, req.Unit); err != nil {
			return "", nil, nil, err
		}
		if req.Kind == "journalctl" {
			if title == "" {
				title = "Log of " + req.Unit
			}
			return title, nil, []string{"journalctl", "--user", "--no-pager", "--lines=200", "--unit", req.Unit}, nil
		}
		if title == "" {
			title = strings.ToUpper(req.Verb[:1]) + req.Verb[1:] + " " + req.Unit
		}
		return title, nil, []string{"systemctl", "--user", req.Verb, req.Unit}, nil
	}
	return "", nil, nil, refuse("not_allowed", "mantik web does not run that kind")
}

// mantikUnit accepts one of Mantik's own systemd user units that the services
// list shows now. A name that could not be one is refused before anything
// runs, so it can never be read as an option or a path.
func (s *Server) mantikUnit(ctx context.Context, name string) error {
	if !hostinfo.IsMantikUnit(name) {
		return refuse("not_allowed", "that is not one of Mantik's services")
	}
	u, ok, err := s.listedUnit(ctx, name)
	if err != nil {
		return err
	}
	if !ok || u.Docker {
		return refuse("not_allowed", "that is not one of Mantik's services")
	}
	return nil
}

// jobID finds the run a path names.
func (s *Server) jobID(w http.ResponseWriter, r *http.Request) (*hostjob.Job, bool) {
	if s.cfg.Jobs == nil {
		writeJSON(w, http.StatusServiceUnavailable, "this mantik web starts no runs", "jobs_unavailable")
		return nil, false
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err == nil && id > 0 {
		if j, ok := s.cfg.Jobs.Job(id); ok {
			return j, true
		}
	}
	writeJSON(w, http.StatusNotFound, "there is no such run", "unknown_job")
	return nil, false
}

// job serves GET /api/jobs/{id}: the run and its output so far.
func (s *Server) job() http.Handler {
	return readOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		j, ok := s.jobID(w, r)
		if !ok {
			return
		}
		lines, ended, err := j.State()
		if len(lines) == 1 && lines[0] == "" {
			lines = []string{} // it has printed nothing
		}
		writeData(w, s, JobOutput{JobView: jobViewOf(j, ended, err), Lines: lines})
	}))
}

// stopJob serves POST /api/jobs/{id}/stop. It asks the run to stop and does
// not wait; stopping a run that has ended does nothing.
func (s *Server) stopJob() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeJSON(w, http.StatusMethodNotAllowed, "a run is stopped with POST", "method_not_allowed")
			return
		}
		j, ok := s.jobID(w, r)
		if !ok {
			return
		}
		if j.Running() {
			s.cfg.Log.Info("run stop asked", "id", j.ID)
		}
		j.Stop()
		writeData(w, s, jobView(j))
	})
}

// commandList serves GET /api/commands: the commands the terminal app's
// Runs › All commands lists.
func (s *Server) commandList() http.Handler {
	return readOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := commands.SettingsFile()
		_, err := os.Stat(file)
		writeData(w, s, CommandList{Commands: commands.List(), SettingsFile: file, SettingsFound: file != "" && err == nil})
	}))
}

// commandHelp serves GET /api/commands/{name}/help: what `mantik <name>
// --help` prints, as plain lines, read as the terminal app reads it.
func (s *Server) commandHelp() http.Handler {
	return readOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !commands.Offered(name) {
			writeJSON(w, http.StatusNotFound, "mantik web does not offer that command", "unknown_command")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), helpTimeout)
		defer cancel()
		raw, err := exec.CommandContext(ctx, s.cfg.Binary, name, "--help").CombinedOutput()
		if len(raw) == 0 && err != nil {
			s.cfg.Log.Warn("a command's help cannot be read", "command", name, "error", err)
			writeJSON(w, http.StatusBadGateway, "mantik "+name+" --help printed nothing", "host_unreadable")
			return
		}
		lines := []string{}
		for line := range strings.SplitSeq(strings.TrimRight(string(raw), "\n"), "\n") {
			lines = append(lines, hostjob.PlainLine(line))
		}
		writeData(w, s, map[string][]string{"lines": lines})
	}))
}
