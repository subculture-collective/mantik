package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"git.subcult.tv/subculture-collective/mantik/internal/storage"
)

// fakeConversationModel puts a claude CLI first on PATH. Launch n records its
// arguments, prompt and view of MANTIK_API_TOKEN, then prints replies[n-1];
// launches past the replies exit 75 like an unavailable model.
func fakeConversationModel(t *testing.T, replies ...string) (dir, config, journal string) {
	t.Helper()
	dir = t.TempDir()
	for i, reply := range replies {
		if err := os.WriteFile(filepath.Join(dir, "reply-"+strconv.Itoa(i+1)), []byte(reply+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/sh
d='` + dir + `'
n=$(( $(cat "$d/count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$d/count"
printf '%s\n' "$@" > "$d/args-$n"
printf '%s' "${MANTIK_API_TOKEN:-unset}" > "$d/token-$n"
cat > "$d/prompt-$n"
[ -f "$d/reply-$n" ] || { echo "model unavailable" >&2; exit 75; }
cat "$d/reply-$n"
`
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	parent := t.TempDir()
	config = filepath.Join(parent, "model.json")
	raw, _ := json.Marshal(map[string]any{"provider": "claude", "model": "claude-opus-5-5", "daily_budget": 10, "timeout_seconds": 30})
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return dir, config, filepath.Join(parent, "journal")
}

func modelLaunches(t *testing.T, dir string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "count"))
	if os.IsNotExist(err) {
		return 0
	}
	n, e := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || e != nil {
		t.Fatal(err, e)
	}
	return n
}

func TestConversationOwnerReadbackRetriesAndModelOutage(t *testing.T) {
	t.Setenv("MANTIK_API_TOKEN", "conversation-service-token")
	store := storage.NewMemory()
	receiver, _ := store.ResearchSnapshot(t.Context())
	var posts atomic.Int64
	h := service.Handler(store, "conversation-service-token")
	api := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/supervision/calls" {
			posts.Add(1)
		}
		h.ServeHTTP(w, r)
	})))
	defer api.Close()
	policy := map[string]any{"id": "conversation-command", "receiver_id": receiver.ID, "previous_sha256": "", "policy": map[string]any{"id": "conversation-watch", "provider": "fixture", "account_id": "example", "symbols": []string{"SPY"}, "behavior": "research", "rule_id": "", "max_observation_delay_seconds": 60, "enabled": true}}
	call := conversationCall{Tool: "change_watch_policy"}
	call.Arguments, _ = json.Marshal(policy)
	inspect := conversationCall{Tool: "inspect_record", Arguments: json.RawMessage(`{"kind":"watch","id":"conversation-watch"}`)}
	content, _ := json.Marshal(call)
	inspectContent, _ := json.Marshal(inspect)
	dir, config, journal := fakeConversationModel(t, string(content), string(content), string(inspectContent))
	parent := t.TempDir()
	capture := filepath.Join(parent, "session")
	var out bytes.Buffer
	err := runConverse(t.Context(), []string{"--api-url", api.URL, "--receiver-id", receiver.ID, "--model-config", config, "--journal", journal, "--capture-dir", capture, "--allow-writes"}, strings.NewReader("Create the research watch\nRepeat the exact request\nInspect that watch\nInspect again\n"), &out, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "model unavailable") || modelLaunches(t, dir) != 4 || posts.Load() != 3 {
		t.Fatal(err, modelLaunches(t, dir), posts.Load())
	}
	for n := 1; n <= 4; n++ {
		args, _ := os.ReadFile(filepath.Join(dir, "args-"+strconv.Itoa(n)))
		token, _ := os.ReadFile(filepath.Join(dir, "token-"+strconv.Itoa(n)))
		prompt, _ := os.ReadFile(filepath.Join(dir, "prompt-"+strconv.Itoa(n)))
		if !strings.Contains(string(args), "--model\nclaude-opus-5-5\n") || !strings.Contains(string(args), "--tools\n\n") || string(token) != "unset" {
			t.Fatal("model launch", n, string(args), string(token))
		}
		if n > 1 && !strings.Contains(string(prompt), `"role":"owner_result"`) {
			t.Fatal("owner result missing from conversation", n)
		}
		// Each turn lists the tools once, however long the history.
		if strings.Count(string(prompt), `"name":"change_watch_policy"`) != 1 {
			t.Fatal("tools repeated in history", n)
		}
	}
	var failure struct {
		Status string `json:"status"`
	}
	if raw, e := os.ReadFile(filepath.Join(capture, "turn-0004-model-response.json")); e != nil || json.Unmarshal(raw, &failure) != nil || failure.Status != "failed" {
		t.Fatal("outage response not retained", e, failure)
	}
	if !strings.Contains(out.String(), `"http_status": 201`) || !strings.Contains(out.String(), `"duplicate": true`) || !strings.Contains(out.String(), "conversation-watch") {
		t.Fatal(out.String())
	}
	history, e := store.SocialHistory(t.Context())
	if e != nil || len(history.Watches) != 1 {
		t.Fatal(history, e)
	}
	before := posts.Load()
	if e := runConverse(t.Context(), []string{"--api-url", api.URL, "--receiver-id", receiver.ID, "--model-config", config, "--journal", journal, "--capture-dir", capture, "--allow-writes"}, strings.NewReader("Repeat\n"), io.Discard, io.Discard); e == nil || posts.Load() != before || modelLaunches(t, dir) != 4 {
		t.Fatal("reopened interrupted session", e)
	}
	files, _ := os.ReadDir(capture)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(capture, f.Name()))
		if bytes.Contains(b, []byte("conversation-service-token")) {
			t.Fatal("credential retained", f.Name())
		}
	}
	if _, e := os.Stat(filepath.Join(capture, "turn-0004-owner-intent.json")); !os.IsNotExist(e) {
		t.Fatal("outage sent a tool", e)
	}
}

func TestConversationRejectsModelAuthorityAndAmbiguity(t *testing.T) {
	t.Setenv("MANTIK_API_TOKEN", "operator")
	for _, tc := range []struct {
		name, content string
		write         bool
	}{
		{"unknown-tool", `{"tool":"write_balance","arguments":{}}`, true},
		{"duplicate", `{"tool":"inspect_record","tool":"change_watch_policy","arguments":{}}`, true},
		{"duplicate-arguments", `{"tool":"inspect_record","arguments":{"kind":"watch","id":"one","id":"two"}}`, true},
		{"wrong-receiver", `{"tool":"change_watch_policy","arguments":{"receiver_id":"receiver-abcdefghijklmnop"}}`, true},
		{"read-only", `{"tool":"change_watch_policy","arguments":{}}`, false},
		{"narrative", `{"explanation":"trade now"}`, true},
		{"fenced", "```json\n{\"tool\":\"inspect_record\",\"arguments\":{\"kind\":\"watch\",\"id\":\"one\"}}\n```", true},
		{"empty", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := storage.NewMemory()
			receiver, _ := store.ResearchSnapshot(t.Context())
			var posts atomic.Int64
			h := service.Handler(store, "operator")
			api := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/supervision/calls" {
					posts.Add(1)
				}
				h.ServeHTTP(w, r)
			})))
			defer api.Close()
			dir, config, journal := fakeConversationModel(t, tc.content)
			parent := t.TempDir()
			args := []string{"--api-url", api.URL, "--receiver-id", receiver.ID, "--model-config", config, "--journal", journal, "--capture-dir", filepath.Join(parent, "capture")}
			if tc.write {
				args = append(args, "--allow-writes")
			}
			if err := runConverse(t.Context(), args, strings.NewReader("Inspect\n"), io.Discard, io.Discard); err == nil || posts.Load() != 0 || modelLaunches(t, dir) != 1 {
				t.Fatal("untrusted response dispatched", err, posts.Load(), modelLaunches(t, dir))
			}
		})
	}
}

func TestConversationRetainsUncertainCommittedOwnerCall(t *testing.T) {
	t.Setenv("MANTIK_API_TOKEN", "operator")
	store := storage.NewMemory()
	receiver, _ := store.ResearchSnapshot(t.Context())
	h := service.Handler(store, "operator")
	var posts atomic.Int64
	api := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/supervision/calls" {
			h.ServeHTTP(w, r)
			return
		}
		posts.Add(1)
		recorded := httptest.NewRecorder()
		h.ServeHTTP(recorded, r)
		if recorded.Code != 201 {
			t.Error(recorded.Code, recorded.Body.String())
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		conn.Close()
	})))
	defer api.Close()
	content, _ := json.Marshal(map[string]any{"tool": "change_watch_policy", "arguments": map[string]any{"id": "uncertain-command", "receiver_id": receiver.ID, "previous_sha256": "", "policy": map[string]any{"id": "uncertain-watch", "provider": "fixture", "account_id": "example", "symbols": []string{"SPY"}, "behavior": "research", "rule_id": "", "max_observation_delay_seconds": 60, "enabled": true}}})
	dir, config, journal := fakeConversationModel(t, string(content), string(content))
	parent := t.TempDir()
	capture := filepath.Join(parent, "capture")
	err := runConverse(t.Context(), []string{"--api-url", api.URL, "--receiver-id", receiver.ID, "--model-config", config, "--journal", journal, "--capture-dir", capture, "--allow-writes"}, strings.NewReader("Create the watch\nRetry it\n"), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "uncertain") || posts.Load() != 1 || modelLaunches(t, dir) != 1 {
		t.Fatal(err, posts.Load(), modelLaunches(t, dir))
	}
	history, e := store.SocialHistory(t.Context())
	if e != nil || len(history.Watches) != 1 {
		t.Fatal(history, e)
	}
	if _, e := os.Stat(filepath.Join(capture, "turn-0001-owner-uncertain.json")); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(capture, "turn-0001-owner-result.json")); !os.IsNotExist(e) {
		t.Fatal("invented a result", e)
	}
}

func TestConversationRefusesRetiredGatewayConfiguration(t *testing.T) {
	t.Setenv("MANTIK_API_TOKEN", "operator")
	dir, config, journal := fakeConversationModel(t)
	parent := t.TempDir()
	retired := filepath.Join(parent, "switchyard.json")
	raw, _ := json.Marshal(map[string]any{"endpoint": "http://127.0.0.1:8080", "model": "openai/gpt-6.1-sol", "max_tokens": 1024, "reasoning_effort": "low"})
	os.WriteFile(retired, raw, 0600)
	unbounded := filepath.Join(parent, "unbounded.json")
	raw, _ = json.Marshal(map[string]any{"provider": "claude", "model": "claude-opus-5-5", "daily_budget": 10, "timeout_seconds": 600})
	os.WriteFile(unbounded, raw, 0600)
	for name, args := range map[string][]string{
		"retired":    {"--model-config", retired, "--journal", journal},
		"unbounded":  {"--model-config", unbounded, "--journal", journal},
		"no-journal": {"--model-config", config},
	} {
		capture := filepath.Join(parent, "capture-"+name)
		args = append([]string{"--api-url", "http://127.0.0.1:1", "--receiver-id", "receiver-abcdefghijklmnop", "--capture-dir", capture}, args...)
		if err := runConverse(t.Context(), args, strings.NewReader("Inspect\n"), io.Discard, io.Discard); err == nil {
			t.Fatal(name, "accepted")
		}
		if _, err := os.Stat(capture); !os.IsNotExist(err) {
			t.Fatal(name, "created a capture", err)
		}
	}
	if modelLaunches(t, dir) != 0 {
		t.Fatal("launched a model")
	}
}
