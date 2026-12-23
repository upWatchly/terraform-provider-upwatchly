package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type step struct {
	status int
	header map[string]string
	body   string
}

// script answers requests one by one and records what it got.
func script(t *testing.T, steps ...step) (*Client, *[]*http.Request, *[]time.Duration) {
	t.Helper()
	var requests []*http.Request
	// After a dropped answer the next request can start before the handler has returned.
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		defer mu.Unlock()
		if len(requests) >= len(steps) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		next := steps[len(requests)]
		requests = append(requests, r)
		if next.status == 0 {
			// The change is done, but its answer is lost.
			panic(http.ErrAbortHandler)
		}
		for name, value := range next.header {
			w.Header().Set(name, value)
		}
		w.WriteHeader(next.status)
		_, _ = io.WriteString(w, next.body)
	}))
	t.Cleanup(server.Close)
	c, err := New(Config{BaseURL: server.URL, APIKey: "secret-key", WorkspaceID: "workspace"})
	if err != nil {
		t.Fatal(err)
	}
	var delays []time.Duration
	c.sleep = func(ctx context.Context, delay time.Duration) error {
		delays = append(delays, delay)
		return ctx.Err()
	}
	return c, &requests, &delays
}

const done = `{"status":"succeeded","operationId":"op","result":{"id":"new"}}`
const revision = `{"data":{"configRevision":"7"}}`

func TestCreateRepeatsWithTheSameKey(t *testing.T) {
	c, requests, _ := script(t, step{}, step{status: 503}, step{status: 429, header: map[string]string{"Retry-After": "3"}}, step{status: 201, body: done})
	id, err := c.Create(t.Context(), "/v1/monitors", map[string]any{"name": "a"})
	if err != nil || id != "new" {
		t.Fatal(id, err)
	}
	key := (*requests)[0].Header.Get("Idempotency-Key")
	for _, r := range *requests {
		if key == "" || r.Header.Get("Idempotency-Key") != key || r.Header.Get("X-Workspace-Id") != "workspace" {
			t.Fatalf("headers differ: %v", r.Header)
		}
	}
}

func TestRateLimitWaits(t *testing.T) {
	steps := make([]step, 0, 9)
	for range 8 {
		steps = append(steps, step{status: 429, header: map[string]string{"Retry-After": "20"}})
	}
	c, _, delays := script(t, append(steps, step{status: 200, body: `{"data":{}}`})...)
	if err := c.Get(t.Context(), "/v1/x", &map[string]any{}); err != nil {
		t.Fatal("short waits must not use up the attempts:", err)
	}
	for _, delay := range *delays {
		if delay < 20*time.Second || delay > 21*time.Second {
			t.Fatal("wrong delay", delay)
		}
	}
	c, requests, _ := script(t, step{status: 429, header: map[string]string{"Retry-After": "1800"}})
	err := c.Get(t.Context(), "/v1/x", &map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "hourly limit") || len(*requests) != 1 {
		t.Fatal("a long wait must fail at once:", err)
	}
}

func TestServerErrorsStopAfterFiveAttempts(t *testing.T) {
	c, requests, _ := script(t, step{status: 503}, step{status: 503}, step{status: 503}, step{status: 503}, step{status: 503})
	if err := c.Get(t.Context(), "/v1/x", &map[string]any{}); !HasStatus(err, 503) || len(*requests) != 5 {
		t.Fatal(len(*requests), err)
	}
}

func TestClientErrorsAreNotRepeated(t *testing.T) {
	c, _, _ := script(t, step{status: 403, body: `{"error":{"code":"forbidden","message":"No access","requestId":"r1"}}`})
	err := c.Get(t.Context(), "/v1/x", &map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "No access (forbidden), request ID r1") || strings.Contains(err.Error(), "secret-key") {
		t.Fatal(err)
	}
}

func TestRevisionConflict(t *testing.T) {
	c, requests, _ := script(t, step{status: 200, body: revision}, step{status: 412},
		step{status: 200, body: `{"data":{"configRevision":"8"}}`}, step{status: 200, body: done})
	if err := c.Update(t.Context(), "/v1/monitors/a", "", map[string]any{"name": "b"}); err != nil {
		t.Fatal(err)
	}
	first, second := (*requests)[1].Header, (*requests)[3].Header
	if first.Get("If-Match") != `"7"` || second.Get("If-Match") != `"8"` || first.Get("Idempotency-Key") == second.Get("Idempotency-Key") {
		t.Fatal(first, second)
	}
	conflict := []step{{status: 200, body: revision}, {status: 412}}
	c, _, _ = script(t, append(append(conflict, conflict...), conflict...)...)
	if err := c.Delete(t.Context(), "/v1/monitors/a", ""); !HasStatus(err, 412) {
		t.Fatal(err)
	}
}

func TestKnownRevisionSavesARead(t *testing.T) {
	c, requests, _ := script(t, step{status: 200, body: done})
	if err := c.Update(t.Context(), "/v1/monitors/a", "7", map[string]any{"name": "b"}); err != nil || (*requests)[0].Header.Get("If-Match") != `"7"` {
		t.Fatal(err)
	}
	c, requests, _ = script(t, step{status: 412}, step{status: 200, body: revision}, step{status: 200, body: done})
	if err := c.Delete(t.Context(), "/v1/monitors/a", "6"); err != nil || (*requests)[2].Header.Get("If-Match") != `"7"` {
		t.Fatal(err)
	}
}

func TestOperations(t *testing.T) {
	c, requests, _ := script(t, step{status: 202, body: `{"status":"queued","operationId":"op"}`},
		step{status: 200, body: `{"status":"running","operationId":"op"}`}, step{status: 200, body: done})
	if err := c.Act(t.Context(), "/v1/monitors/a/pause"); err != nil {
		t.Fatal(err)
	}
	if path := (*requests)[2].URL.Path; path != "/v1/operations/op" {
		t.Fatal(path)
	}
	c, _, _ = script(t, step{status: 200, body: `{"status":"failed","operationId":"op","errorCode":"conflict"}`})
	if err := c.Act(t.Context(), "/v1/monitors/a/pause"); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatal("a failed change with status 200 must be an error:", err)
	}
}

func TestCancel(t *testing.T) {
	c, _, _ := script(t, step{status: 503})
	ctx, cancel := context.WithCancel(t.Context())
	c.sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	if err := c.Get(ctx, "/v1/x", &map[string]any{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestBaseURL(t *testing.T) {
	for address, ok := range map[string]bool{
		"": true, "https://api.example.com/": true, "http://127.0.0.1:3004": true, "http://[::1]:1": true,
		"http://api.example.com": false, "https://user:pass@example.com": false, "https://example.com?x=1": false, "example.com": false,
	} {
		if _, err := New(Config{BaseURL: address}); (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
}
