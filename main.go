package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var assets embed.FS

type Agent struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	Color string `json:"color"`
}

var agents = []Agent{{"ceo", "Nova", "Executive planner", "#9b8aff"}, {"research", "Atlas", "Research analyst", "#5fd9cf"}, {"engineer", "Forge", "Solutions engineer", "#68a9ff"}, {"review", "Sage", "Quality reviewer", "#f9b96b"}}

type Step struct {
	Node         string `json:"node,omitempty"`
	ArtifactType string `json:"artifact_type,omitempty"`
	Agent        string `json:"agent"`
	Status       string `json:"status"`
	Output       string `json:"output,omitempty"`
	Tokens       int    `json:"tokens"`
}
type Task struct {
	ID      string    `json:"id"`
	Goal    string    `json:"goal"`
	Status  string    `json:"status"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
	Steps   []Step    `json:"steps"`
	Error   string    `json:"error,omitempty"`
}
type State struct {
	Tasks []Task `json:"tasks"`
}
type Engine struct {
	mu       sync.Mutex
	state    State
	path     string
	provider Provider
	wake     chan struct{}
}
type Provider interface {
	Run(context.Context, Agent, string, []Step) (string, int, error)
	Mode() string
}

func newEngine(path string, p Provider) (*Engine, error) {
	e := &Engine{path: path, provider: p, wake: make(chan struct{}, 1), state: State{Tasks: []Task{}}}
	b, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(b, &e.state); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for i := range e.state.Tasks {
		t := &e.state.Tasks[i]
		if t.Status == "running" {
			t.Status = "failed"
			t.Error = "Interrupted by restart; create a new task to retry."
			t.Updated = time.Now().UTC()
			for j := range t.Steps {
				if t.Steps[j].Status == "running" {
					t.Steps[j].Status = "failed"
				} else if t.Steps[j].Status == "pending" {
					t.Steps[j].Status = "skipped"
				}
			}
		}
	}
	if err = e.save(e.state); err != nil {
		return nil, err
	}
	return e, nil
}
func (e *Engine) save(s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(e.path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), e.path)
}
func clone(s State) State {
	out := State{Tasks: make([]Task, len(s.Tasks))}
	copy(out.Tasks, s.Tasks)
	for i := range out.Tasks {
		out.Tasks[i].Steps = append([]Step(nil), s.Tasks[i].Steps...)
	}
	return out
}
func (e *Engine) snapshot() State { e.mu.Lock(); defer e.mu.Unlock(); return clone(e.state) }
func (e *Engine) mutate(fn func(*State) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := clone(e.state)
	if err := fn(&s); err != nil {
		return err
	}
	if err := e.save(s); err != nil {
		return err
	}
	e.state = s
	return nil
}
func (e *Engine) signal() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

var errConflict = errors.New("invalid task state")
var errMissing = errors.New("task not found")
var errCapacity = errors.New("task capacity reached")

func (e *Engine) create(goal string) (Task, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Task{}, err
	}
	now := time.Now().UTC()
	t := Task{ID: hex.EncodeToString(id[:]), Goal: goal, Status: "awaiting_approval", Created: now, Updated: now}
	for _, a := range agents {
		t.Steps = append(t.Steps, Step{Agent: a.ID, Status: "pending"})
	}
	err := e.mutate(func(s *State) error {
		if len(s.Tasks) >= 500 {
			return errCapacity
		}
		s.Tasks = append([]Task{t}, s.Tasks...)
		return nil
	})
	return t, err
}
func (e *Engine) change(id string, fn func(*Task) error) error {
	return e.mutate(func(s *State) error {
		for i := range s.Tasks {
			if s.Tasks[i].ID == id {
				if err := fn(&s.Tasks[i]); err != nil {
					return err
				}
				s.Tasks[i].Updated = time.Now().UTC()
				return nil
			}
		}
		return errMissing
	})
}
func (e *Engine) approve(id string) error {
	err := e.change(id, func(t *Task) error {
		if t.Status != "awaiting_approval" {
			return errConflict
		}
		t.Status = "queued"
		return nil
	})
	if err == nil {
		e.signal()
	}
	return err
}
func (e *Engine) cancel(id string) error {
	return e.change(id, func(t *Task) error {
		if t.Status != "awaiting_approval" && t.Status != "queued" {
			return errConflict
		}
		t.Status = "cancelled"
		for i := range t.Steps {
			t.Steps[i].Status = "skipped"
		}
		return nil
	})
}
func (e *Engine) claim() (Task, error) {
	var claimed Task
	err := e.mutate(func(s *State) error {
		for i := len(s.Tasks) - 1; i >= 0; i-- {
			t := &s.Tasks[i]
			if t.Status == "queued" {
				t.Status = "running"
				t.Updated = time.Now().UTC()
				claimed = *t
				claimed.Steps = append([]Step(nil), t.Steps...)
				return nil
			}
		}
		return errMissing
	})
	return claimed, err
}
func (e *Engine) worker(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		t, err := e.claim()
		if err == nil {
			e.execute(ctx, t)
			continue
		}
		if !errors.Is(err, errMissing) {
			log.Printf("claim: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-e.wake:
		case <-time.After(2 * time.Second):
		}
	}
}
func (e *Engine) execute(ctx context.Context, t Task) {
	fail := func(i int, reason string) {
		if err := e.change(t.ID, func(x *Task) error {
			x.Status = "failed"
			x.Error = reason
			for j := i; j < len(x.Steps); j++ {
				if j == i {
					x.Steps[j].Status = "failed"
				} else {
					x.Steps[j].Status = "skipped"
				}
			}
			return nil
		}); err != nil {
			log.Printf("persist failure: %v", err)
		}
	}
	for i, a := range agents {
		if err := e.change(t.ID, func(x *Task) error { x.Steps[i].Status = "running"; return nil }); err != nil {
			fail(i, "Unable to persist progress")
			return
		}
		call, cancel := context.WithTimeout(ctx, 90*time.Second)
		out, tokens, err := e.provider.Run(call, a, t.Goal, t.Steps[:i])
		cancel()
		if err != nil {
			fail(i, err.Error())
			return
		}
		t.Steps[i] = Step{Agent: a.ID, Status: "done", Output: out, Tokens: tokens}
		if err = e.change(t.ID, func(x *Task) error {
			x.Steps[i] = t.Steps[i]
			if i == len(agents)-1 {
				x.Status = "completed"
			}
			return nil
		}); err != nil {
			fail(i, "Unable to persist result")
			return
		}
	}
}
func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func apiError(w http.ResponseWriter, status int, msg string) {
	jsonResponse(w, status, map[string]string{"error": msg})
}
func (e *Engine) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/office", e.officeSnapshot)
	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, map[string]any{"tasks": e.snapshot().Tasks, "agents": agents, "mode": e.provider.Mode(), "max_calls_per_task": len(agents)})
	})
	m.HandleFunc("POST /api/tasks", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Goal string `json:"goal"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			apiError(w, 400, "Invalid JSON")
			return
		}
		in.Goal = strings.TrimSpace(in.Goal)
		if len(in.Goal) < 3 || len(in.Goal) > 4000 {
			apiError(w, 400, "Goal must contain 3–4000 bytes")
			return
		}
		t, err := e.create(in.Goal)
		if err != nil {
			if errors.Is(err, errCapacity) {
				apiError(w, 409, err.Error())
			} else {
				apiError(w, 500, "Storage error")
			}
			return
		}
		jsonResponse(w, 201, t)
	})
	m.HandleFunc("POST /api/tasks/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		var err error
		switch r.PathValue("action") {
		case "approve":
			err = e.approve(r.PathValue("id"))
		case "cancel":
			err = e.cancel(r.PathValue("id"))
		default:
			apiError(w, 404, "Unknown action")
			return
		}
		if err != nil {
			status := 500
			msg := "Storage error"
			if errors.Is(err, errMissing) {
				status = 404
				msg = err.Error()
			} else if errors.Is(err, errConflict) {
				status = 409
				msg = err.Error()
			}
			apiError(w, status, msg)
			return
		}
		jsonResponse(w, 200, map[string]bool{"ok": true})
	})
	static, _ := fs.Sub(assets, "web")
	m.Handle("GET /", http.FileServer(http.FS(static)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "localhost" && host != "127.0.0.1" && host != "[::1]" && host != "::1" {
			apiError(w, 403, "Local access only")
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if r.Method == "POST" {
			if r.Header.Get("Origin") != "http://"+r.Host || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				apiError(w, 403, "Same-origin JSON required")
				return
			}
		}
		m.ServeHTTP(w, r)
	})
}
func main() {
 if command:=os.Getenv("AGENTCORP_OPERATOR_COMMAND");command!=""{dsn:=os.Getenv("DATABASE_URL");if dsn==""{log.Fatal("Operator command requires DATABASE_URL")};ctx,cancel:=context.WithTimeout(context.Background(),60*time.Second);defer cancel();if err:=runOperator(ctx,dsn,command);err!=nil{log.Fatal(err)};return}
 if os.Getenv("AGENTCORP_PUBLIC_ORIGIN")!=""&&os.Getenv("DATABASE_URL")==""{log.Fatal("TLS candidate requires PostgreSQL")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := runEnterprise(ctx, dsn); err != nil {
			log.Fatal(err)
		}
		return
	}
	path := os.Getenv("AGENTCORP_DATA")
	if path == "" {
		path = "data/state.json"
	}
	p := providerFromEnv()
	e, err := newEngine(path, p)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go e.worker(ctx)
	port := os.Getenv("AGENTCORP_PORT")
	if port == "" {
		port = "8080"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1024 || n > 65535 {
		log.Fatal("AGENTCORP_PORT must be between 1024 and 65535")
	}
	srv := &http.Server{Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(n)), Handler: e.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	fmt.Printf("AgentCorp HQ · http://localhost:%d · %s mode\n", n, p.Mode())
	if err = srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
