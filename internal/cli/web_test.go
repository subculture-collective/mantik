package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/loopbacktest"
	"git.subcult.tv/subculture-collective/mantik/internal/web"
)

// syncBuffer lets the test read the server's log while it writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestWebCommandSignsInAndForwards(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MANTIK_API_TOKEN", "cli-test-token")
	service := httptest.NewServer(loopbacktest.GoClientOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cli-test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})))
	defer service.Close()

	ctx, cancel := context.WithCancel(t.Context())
	logs := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runWeb(ctx, []string{"--addr", "127.0.0.1:0", "--api-url", service.URL}, io.Discard, logs)
	}()
	listening := regexp.MustCompile(`url=(http://127\.0\.0\.1:\d+)`)
	var base string
	for deadline := time.Now().Add(5 * time.Second); base == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if m := listening.FindStringSubmatch(logs.String()); m != nil {
			base = m[1]
		}
	}
	if base == "" {
		cancel()
		t.Fatalf("the server did not start: %s", logs)
	}

	var link bytes.Buffer
	if err := runWeb(t.Context(), []string{"link", "--url", base}, &link, io.Discard); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(home, ".local", "state", "mantik", web.SecretFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sign-in key: %v", err)
	}
	u, err := url.Parse(strings.TrimSpace(link.String()))
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.PostForm(base+"/sign-in", url.Values{"code": {u.Query().Get("code")}})
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Request.URL.Path != "/" {
		t.Fatalf("sign-in ended at %s with %d", res.Request.URL, res.StatusCode)
	}
	res, err = client.Get(base + "/v1/operations")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || string(body) != `{"ok":true}` {
		t.Fatalf("forward: %d %s", res.StatusCode, body)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "cli-test-token") {
		t.Fatal("the service token reached the log")
	}
}

func TestWebCommandRefusesARemoteAddressByDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	err := runWeb(t.Context(), []string{"--addr", "0.0.0.0:40881"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "--allow-remote") {
		t.Fatalf("0.0.0.0: %v", err)
	}
	if err := runWeb(t.Context(), []string{"link", "--for", "2h"}, io.Discard, io.Discard); err == nil {
		t.Fatal("made a two-hour link")
	}
}

// TestWebCommandStopsItsRunsWhenItStops starts a run through mantik web, stops
// mantik web and checks that the run's process ended before runWeb returned,
// as the terminal app's runs end when it quits.
func TestWebCommandStopsItsRunsWhenItStops(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MANTIK_API_TOKEN", "cli-test-token")
	pidFile := filepath.Join(t.TempDir(), "pid")
	binary := filepath.Join(t.TempDir(), "mantik")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho $$ > '"+pidFile+"'\nexec sleep 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	was := mantikBinary
	mantikBinary = func() string { return binary }
	t.Cleanup(func() { mantikBinary = was })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logs := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runWeb(ctx, []string{"--addr", "127.0.0.1:0", "--api-url", "http://127.0.0.1:9"}, io.Discard, logs)
	}()
	listening := regexp.MustCompile(`url=(http://127\.0\.0\.1:\d+)`)
	var base string
	for deadline := time.Now().Add(5 * time.Second); base == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if m := listening.FindStringSubmatch(logs.String()); m != nil {
			base = m[1]
		}
	}
	if base == "" {
		t.Fatalf("the server did not start: %s", logs)
	}
	var link bytes.Buffer
	if err := runWeb(t.Context(), []string{"link", "--url", base}, &link, io.Discard); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(strings.TrimSpace(link.String()))
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.PostForm(base+"/sign-in", url.Values{"code": {u.Query().Get("code")}})
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	res, err = client.Post(base+"/api/jobs", "application/json", strings.NewReader(`{"kind":"mantik","command":"version"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("start: %d", res.StatusCode)
	}
	pid := 0
	for deadline := time.Now().Add(5 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	}
	if pid == 0 || syscall.Kill(pid, 0) != nil {
		t.Fatalf("the run is not running (pid %d)", pid)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("mantik web did not stop")
	}
	if err := syscall.Kill(pid, 0); err == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatal("the run outlived mantik web")
	}
}

// A run started from the browser gets the service token in its environment,
// as the terminal app's runs do, even when mantik web found it in the install
// file rather than in MANTIK_API_TOKEN. It also calls the service mantik web
// forwards to, here not the commands' default.
func TestWebCommandGivesItsRunsTheServiceAndItsToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MANTIK_API_TOKEN", "") // restored after the test; runWeb sets it
	state := t.TempDir()
	t.Setenv("MANTIK_STATE_DIR", state)
	if err := os.WriteFile(filepath.Join(state, ".env"), []byte("MANTIK_PORT=9\nMANTIK_API_TOKEN=install-file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(t.TempDir(), "token")
	argsFile := filepath.Join(t.TempDir(), "args")
	binary := filepath.Join(t.TempDir(), "mantik")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf %s \"$*\" > '"+argsFile+"'\nprintf %s \"$MANTIK_API_TOKEN\" > '"+seen+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	was := mantikBinary
	mantikBinary = func() string { return binary }
	t.Cleanup(func() { mantikBinary = was })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logs := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runWeb(ctx, []string{"--addr", "127.0.0.1:0", "--api-url", "http://127.0.0.1:9"}, io.Discard, logs)
	}()
	listening := regexp.MustCompile(`url=(http://127\.0\.0\.1:\d+)`)
	var base string
	for deadline := time.Now().Add(5 * time.Second); base == "" && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if m := listening.FindStringSubmatch(logs.String()); m != nil {
			base = m[1]
		}
	}
	if base == "" {
		t.Fatalf("the server did not start: %s", logs)
	}
	var link bytes.Buffer
	if err := runWeb(t.Context(), []string{"link", "--url", base}, &link, io.Discard); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(strings.TrimSpace(link.String()))
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	res, err := client.PostForm(base+"/sign-in", url.Values{"code": {u.Query().Get("code")}})
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	res, err = client.Post(base+"/api/jobs", "application/json", strings.NewReader(`{"kind":"mantik","command":"bluesky-watch","arguments":"--account carl.bsky.social --pause"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("start: %d", res.StatusCode)
	}
	var got []byte
	for deadline := time.Now().Add(5 * time.Second); len(got) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		got, _ = os.ReadFile(seen)
	}
	if string(got) != "install-file-token" {
		t.Fatalf("the run saw MANTIK_API_TOKEN %q", got)
	}
	if args, _ := os.ReadFile(argsFile); string(args) != "bluesky-watch --account carl.bsky.social --pause --api-url http://127.0.0.1:9" {
		t.Fatalf("the run got %q", args)
	}
	if strings.Contains(logs.String(), "install-file-token") {
		t.Fatal("the token is in the log")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
