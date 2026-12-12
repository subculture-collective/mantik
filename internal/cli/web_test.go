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
	"strings"
	"sync"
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
