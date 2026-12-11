package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type fakeProvider struct {
	failAt   string
	mu       sync.Mutex
	calls    []string
	previous []int
}

func (p *fakeProvider) Mode() string { return "test" }
func (p *fakeProvider) Run(_ context.Context, a Agent, _ string, previous []Step) (string, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, a.ID)
	p.previous = append(p.previous, len(previous))
	if a.ID == p.failAt {
		return "", 0, errors.New("simulated failure")
	}
	return a.ID + " result", 10, nil
}
func makeEngine(t *testing.T, p Provider) *Engine {
	t.Helper()
	e, err := newEngine(filepath.Join(t.TempDir(), "state.json"), p)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func TestApprovalExecutionPersistence(t *testing.T) {
	p := &fakeProvider{}
	e := makeEngine(t, p)
	task, err := e.create("Build a prototype")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.claim(); !errors.Is(err, errMissing) {
		t.Fatal("unapproved task claimed")
	}
	if err = e.approve(task.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.approve(task.ID); !errors.Is(err, errConflict) {
		t.Fatal("duplicate approval accepted")
	}
	claimed, err := e.claim()
	if err != nil {
		t.Fatal(err)
	}
	e.execute(context.Background(), claimed)
	got := e.snapshot().Tasks[0]
	if got.Status != "completed" || len(p.calls) != 4 {
		t.Fatalf("unexpected run: %+v", got)
	}
	for i, s := range got.Steps {
		if s.Status != "done" || s.Tokens != 10 || p.previous[i] != i {
			t.Fatal("dataflow or usage not persisted")
		}
	}
	loaded, err := newEngine(e.path, p)
	if err != nil || loaded.snapshot().Tasks[0].Status != "completed" {
		t.Fatal("reload failed", err)
	}
}
func TestFailureStopsDownstream(t *testing.T) {
	p := &fakeProvider{failAt: "research"}
	e := makeEngine(t, p)
	task, _ := e.create("test failure")
	_ = e.approve(task.ID)
	claimed, _ := e.claim()
	e.execute(context.Background(), claimed)
	got := e.snapshot().Tasks[0]
	if got.Status != "failed" || got.Steps[1].Status != "failed" || got.Steps[2].Status != "skipped" || len(p.calls) != 2 {
		t.Fatalf("failure handling: %+v", got)
	}
}
func TestConcurrentApproval(t *testing.T) {
	e := makeEngine(t, &fakeProvider{})
	task, _ := e.create("test race")
	var wg sync.WaitGroup
	results := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- e.approve(task.ID) }()
	}
	wg.Wait()
	close(results)
	n := 0
	for err := range results {
		if err == nil {
			n++
		} else if !errors.Is(err, errConflict) {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatalf("approvals = %d", n)
	}
}
func TestRecoveryAndCancel(t *testing.T) {
	e := makeEngine(t, &fakeProvider{})
	a, _ := e.create("interrupted")
	_ = e.approve(a.ID)
	_, _ = e.claim()
	b, _ := e.create("cancel me")
	if err := e.cancel(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.approve(b.ID); !errors.Is(err, errConflict) {
		t.Fatal("cancelled task approved")
	}
	loaded, err := newEngine(e.path, &fakeProvider{})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.snapshot().Tasks[1].Status != "failed" {
		t.Fatal("interrupted task not failed")
	}
}
func TestHTTPGuards(t *testing.T) {
	e := makeEngine(t, &fakeProvider{})
	h := e.handler()
	for _, tc := range []struct {
		method, path, host, origin, body string
		code                             int
	}{{"GET", "/api/state", "evil.test", "", "", 403}, {"GET", "/api/state", "localhost:8080", "", "", 200}, {"POST", "/api/tasks", "localhost:8080", "https://evil.test", `{"goal":"hello"}`, 403}, {"POST", "/api/tasks", "localhost:8080", "http://localhost:8080", `{"goal":"hello"} {}`, 400}, {"POST", "/api/tasks", "localhost:8080", "http://localhost:8080", `{"goal":"hello"}`, 201}, {"POST", "/api/tasks", "localhost:8080", "http://localhost:8080", `{"goal":"a"}`, 400}, {"GET", "/", "localhost:8080", "", "", 200}} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Errorf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.code)
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" && tc.host == "localhost:8080" {
			t.Error("security header missing")
		}
	}
}
func TestSnapshotIsolated(t *testing.T) {
	e := makeEngine(t, &fakeProvider{})
	_, _ = e.create("isolation")
	s := e.snapshot()
	s.Tasks[0].Steps[0].Status = "corrupt"
	if e.snapshot().Tasks[0].Steps[0].Status != "pending" {
		t.Fatal("shared mutable snapshot")
	}
}
func TestProviderHTTP(t *testing.T) {
	p := OpenAIProvider{key: "fake", model: "model", client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.openai.com" || r.Header.Get("Authorization") != "Bearer fake" {
			t.Fatal("unexpected request")
		}
		return &http.Response{StatusCode: 200, Body: ioNop(`{"choices":[{"message":{"content":"result"}}],"usage":{"total_tokens":42}}`)}, nil
	})}}
	out, tokens, err := p.Run(context.Background(), agents[0], "goal", nil)
	if err != nil || out != "result" || tokens != 42 {
		t.Fatal(out, tokens, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stringCloser struct{ *strings.Reader }

func (stringCloser) Close() error { return nil }
func ioNop(s string) stringCloser { return stringCloser{strings.NewReader(s)} }
