package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEnterprisePermissions(t *testing.T) {
	for _, tc := range []struct {
		role, action string
		want         bool
	}{
		{"owner", "members", true}, {"admin", "members", false}, {"viewer", "read", true}, {"viewer", "create", false}, {"member", "create", true}, {"member", "approve", false}, {"admin", "approve", true}, {"unknown", "read", false}, {"owner", "unknown", false},
	} {
		if got := allowed(tc.role, tc.action); got != tc.want {
			t.Errorf("%s/%s: got %v", tc.role, tc.action, got)
		}
	}
}

func testEnterprise(t *testing.T) *enterprise {
	t.Helper()
	dsn := os.Getenv("AGENTCORP_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("AGENTCORP_TEST_DATABASE_URL not configured")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		t.Fatal("test DSN must be a PostgreSQL URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	root, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "ac_test_" + randomID()[:16]
	if _, err = root.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		root.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = root.ExecContext(c, "DROP SCHEMA "+schema+" CASCADE")
		_ = root.Close()
	})
	params := u.Query()
	params.Set("search_path", schema)
	u.RawQuery = params.Encode()
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	e, err := openEnterprise(ctx, u.String(), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.db.Close() })
	if err = e.bootstrap(ctx, "owner@example.test", "owner-secret-123"); err != nil {
		t.Fatal(err)
	}
	if err = e.bootstrap(ctx, "other@example.test", "other-secret-123"); err != nil {
 t.Fatal(err)
 }
 if os.Getenv("AGENTCORP_TEST_SCOPED_WORKERS")=="1"{enableWorkerScope(t,e,ctx)}
 if os.Getenv("AGENTCORP_TEST_SCOPED_RUNTIME")=="1"{enableRuntimeScope(t,e,ctx)}
 return e
}

type enterpriseClient struct {
	h       http.Handler
	cookie  *http.Cookie
	company string
}

func (c enterpriseClient) call(method, path string, body any) *httptest.ResponseRecorder {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, "http://localhost"+path, bytes.NewReader(b))
	req.Header.Set("X-Company-ID", c.company)
	if method == "POST" {
		req.Header.Set("Origin", "http://localhost")
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, req)
	return w
}
func expect(t *testing.T, w *httptest.ResponseRecorder, code int) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("got HTTP %d, wanted %d: %s", w.Code, code, w.Body.String())
	}
}
func readResponse[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func signIn(t *testing.T, c enterpriseClient, email, password string) enterpriseClient {
	t.Helper()
	w := c.call("POST", "/api/auth/login", map[string]string{"Email": email, "Password": password})
	expect(t, w, 200)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("session cookie attributes missing")
	}
	c.cookie = cookies[0]
	return c
}
func TestEnterpriseIsolationAndQueue(t *testing.T) {
	e := testEnterprise(t)
	h := e.handler()
	anonymous := enterpriseClient{h: h}
	expect(t, anonymous.call("GET", "/api/state", nil), 401)
	expect(t, anonymous.call("POST", "/api/auth/login", map[string]string{"Email": "owner@example.test", "Password": "wrong-secret-123"}), 401)
	owner := signIn(t, anonymous, "owner@example.test", "owner-secret-123")
	companies := readResponse[[]struct{ ID, Name, Role string }](t, owner.call("GET", "/api/companies", nil))
	if len(companies) != 1 || companies[0].Role != "owner" {
		t.Fatalf("wrong bootstrap companies: %+v", companies)
	}
	owner.company = companies[0].ID
	other := owner
	w := owner.call("POST", "/api/companies", map[string]string{"Name": "Second company"})
	expect(t, w, 201)
	other.company = readResponse[map[string]string](t, w)["id"]
	w = owner.call("POST", "/api/enterprise/members", map[string]string{"Email": "viewer@example.test", "Password": "viewer-secret-123", "Role": "viewer"})
	expect(t, w, 201)
	memberID := readResponse[map[string]string](t, w)["id"]
	viewer := signIn(t, anonymous, "viewer@example.test", "viewer-secret-123")
	viewer.company = owner.company
	expect(t, viewer.call("GET", "/api/state", nil), 200)
	expect(t, viewer.call("POST", "/api/tasks", map[string]string{"Goal": "A test mission"}), 403)
	expect(t, viewer.call("GET", "/api/enterprise/audit", nil), 403)
	forged := viewer
	forged.company = other.company
	expect(t, forged.call("GET", "/api/state", nil), 403)
	expect(t, owner.call("POST", "/api/enterprise/members/"+memberID+"/role", map[string]string{"Role": "member"}), 201)
	// A role change applies to an existing session; no client-trusted permissions.
	w = viewer.call("POST", "/api/tasks", map[string]string{"Goal": "A test mission"})
	expect(t, w, 201)
	taskID := readResponse[map[string]string](t, w)["id"]
	expect(t, viewer.call("POST", "/api/tasks/"+taskID+"/approve", map[string]string{}), 403)
	expect(t, other.call("POST", "/api/tasks/"+taskID+"/approve", map[string]string{}), 404)
	codes := make(chan int, 2)
	var wg sync.WaitGroup
	for k := 0; k < 2; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- owner.call("POST", "/api/tasks/"+taskID+"/approve", map[string]string{}).Code
		}()
	}
	wg.Wait()
	close(codes)
	count := map[int]int{}
	for code := range codes {
		count[code]++
	}
	if count[201] != 1 || count[409] != 1 {
		t.Fatalf("approval race: %+v", count)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	jobs := make(chan enterpriseJob, 2)
	errs := make(chan error, 2)
	for k := 0; k < 2; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			j, err := e.claim(ctx)
			if err == nil {
				jobs <- j
			} else {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(jobs)
	close(errs)
	if len(jobs) != 1 || len(errs) != 1 {
		t.Fatal("claim must have exactly one winner")
	}
	if err := <-errs; !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	job := <-jobs
	if job.ID != taskID || len(job.Plan) != 4 {
		t.Fatal("wrong mission snapshot")
	}
	wrong := job
	wrong.Lease = randomID()
	if err := e.checkpoint(ctx, wrong, "running", ""); err == nil {
		t.Fatal("stale token accepted")
	}
	e.executeJob(ctx, job)
	var status string
	if err := e.db.QueryRowContext(ctx, "SELECT status FROM ac_tasks WHERE company_id=$1 AND id=$2", owner.company, taskID).Scan(&status); err != nil || status != "completed" {
		t.Fatalf("execution: %s %v", status, err)
	}
	w = owner.call("POST", "/api/tasks", map[string]string{"Goal": "Test expired lease"})
	expect(t, w, 201)
	id := readResponse[map[string]string](t, w)["id"]
	expect(t, owner.call("POST", "/api/tasks/"+id+"/approve", map[string]string{}), 201)
	j, err := e.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.ExecContext(ctx, "UPDATE ac_tasks SET lease_until=now()-interval '1 second' WHERE company_id=$1 AND id=$2", j.Company, j.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.expire(ctx); err != nil {
		t.Fatal(err)
	}
	if err = e.checkpoint(ctx, j, "completed", ""); err == nil {
		t.Fatal("expired worker accepted")
	}
	if err = e.db.QueryRowContext(ctx, "SELECT status FROM ac_tasks WHERE company_id=$1 AND id=$2", j.Company, j.ID).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("lease recovery: %s %v", status, err)
	}
	expect(t, owner.call("POST", "/api/enterprise/members/"+memberID+"/remove", map[string]string{}), 201)
	expect(t, viewer.call("GET", "/api/state", nil), 403)
	expect(t, owner.call("GET", "/api/enterprise/audit", nil), 200)
	// Cross-origin writes cannot use the owner's browser session.
	req := httptest.NewRequest("POST", "http://localhost/api/tasks", strings.NewReader("{}"))
	req.AddCookie(owner.cookie)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	expect(t, rec, 403)
}
func TestEnterpriseProviderVault(t *testing.T) {
	e := testEnterprise(t)
	owner := signIn(t, enterpriseClient{h: e.handler()}, "owner@example.test", "owner-secret-123")
	companies := readResponse[[]struct{ ID string }](t, owner.call("GET", "/api/companies", nil))
	owner.company = companies[0].ID
	secret := "test-only-provider-secret"
	w := owner.call("POST", "/api/enterprise/providers", map[string]string{"Name": "Test provider", "Model": "test-model", "Key": secret})
	expect(t, w, 201)
	id := readResponse[map[string]string](t, w)["id"]
	w = owner.call("GET", "/api/enterprise/providers", nil)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), "encrypted_key") {
		t.Fatal("secret disclosed")
	}
	var ciphertext []byte
	if err := e.db.QueryRow("SELECT encrypted_key FROM ac_providers WHERE company_id=$1 AND id=$2", owner.company, id).Scan(&ciphertext); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, []byte(secret)) {
		t.Fatal("plaintext persisted")
	}
	plain, err := e.decrypt(owner.company, id, ciphertext)
	if err != nil || plain != secret {
		t.Fatal("decryption failed")
	}
	if _, err = e.decrypt(randomID(), id, ciphertext); err == nil {
		t.Fatal("cross-tenant ciphertext substitution accepted")
	}
	ciphertext[len(ciphertext)-1] ^= 1
	if _, err = e.decrypt(owner.company, id, ciphertext); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}
