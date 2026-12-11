package main

import (
	"context"
 "crypto/tls"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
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
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
)

//go:embed enterprise.sql
var enterpriseSchema string

type enterprise struct {
 sandbox sandboxRunner
 traces *traceSink
 deploy deployment
 counters operationalCounters
	mcpFactory    func(string, string) *mcpClient
	db            *sql.DB
	vault         cipher.AEAD
	loginMu       sync.Mutex
	loginWindow   time.Time
	loginAttempts int
}
type identity struct{ user, company, role string }
type plannedAgent struct {
	Agent
	ProviderID string `json:"provider_id,omitempty"`
}
type enterpriseJob struct {
	Task
	Company  string
 Kind string
	Lease    string
	Plan     []plannedAgent
	Advanced *advancedRun
}
type apiFailure struct {
	status  int
	message string
}

func (e apiFailure) Error() string            { return e.message }
func reject(status int, message string) error { return apiFailure{status, message} }
func report(w http.ResponseWriter, err error) {
	var failure apiFailure
	if errors.As(err, &failure) {
		apiError(w, failure.status, failure.message)
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		apiError(w, 404, "Not found")
		return
	}
	log.Printf("enterprise operation failed: %T", err)
	apiError(w, 500, "Operation failed")
}
func randomID() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("secure random generator failed")
	}
	return hex.EncodeToString(b[:])
}
func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func encodeJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return reject(400, "Invalid JSON")
	}
	return nil
}
func validText(s string, min, max int) bool { return len(strings.TrimSpace(s)) >= min && len(s) <= max }
func validPassword(s string) bool           { return len(s) >= 12 && len(s) <= 72 }
func validEmail(s string) bool {
	return len(s) <= 254 && strings.Count(s, "@") == 1 && !strings.ContainsAny(s, " \t\r\n") && !strings.HasPrefix(s, "@") && !strings.HasSuffix(s, "@")
}
func passwordHash(s string) (string, error) {
	if !validPassword(s) {
		return "", reject(400, "Password must be 12–72 bytes")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(s), 12)
	return string(b), err
}
func openEnterprise(ctx context.Context, dsn, master string) (*enterprise, error) {
	key, err := base64.StdEncoding.DecodeString(master)
	if err != nil || len(key) != 32 {
		return nil, errors.New("AGENTCORP_MASTER_KEY must be base64 of 32 random bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	vault, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(12)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(30 * time.Minute)
	e := &enterprise{db: db, vault: vault}
	if err = e.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return e, nil
}
func (e *enterprise) migrate(ctx context.Context) error {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42002001)"); err != nil {
		return err
	}
	for _, s := range strings.Split(enterpriseSchema, ";") {
		if strings.TrimSpace(s) != "" {
			if _, err = tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
	}
	if err=migrateToolResume(ctx,tx);err!=nil{return err}
 if err=migrateSecureExecution(ctx,tx);err!=nil{return err}
 if err=migrateSaga(ctx,tx);err!=nil{return err}
 if err = seedBuiltin(ctx, tx, ""); err != nil {
		return err
	}
	return tx.Commit()
}
func (e *enterprise) encrypt(company, id, key string) ([]byte, error) {
	nonce := make([]byte, e.vault.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return e.vault.Seal(nonce, nonce, []byte(key), []byte(company+"/"+id)), nil
}
func (e *enterprise) decrypt(company, id string, b []byte) (string, error) {
	n := e.vault.NonceSize()
	if len(b) < n {
		return "", errors.New("invalid ciphertext")
	}
	p, err := e.vault.Open(nil, b[:n], b[n:], []byte(company+"/"+id))
	return string(p), err
}
func audit(ctx context.Context, tx *sql.Tx, i identity, action, target string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO ac_audit(company_id,actor_id,action,target_id) VALUES($1,NULLIF($2,''),$3,$4)", i.company, i.user, action, target)
	return err
}
func createCompany(ctx context.Context, tx *sql.Tx, user, name string) (string, error) {
	if !validText(name, 2, 120) {
		return "", reject(400, "Invalid company name")
	}
	id, dept := randomID(), randomID()
	if _, err := tx.ExecContext(ctx, "INSERT INTO ac_companies(id,name) VALUES($1,$2)", id, strings.TrimSpace(name)); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO ac_memberships VALUES($1,$2,'owner')", id, user); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO ac_departments(company_id,id,name) VALUES($1,$2,'Operations')", id, dept); err != nil {
		return "", err
	}
	for pos, a := range agents {
		if _, err := tx.ExecContext(ctx, "INSERT INTO ac_agents(company_id,id,department_id,name,role,color,position) VALUES($1,$2,$3,$4,$5,$6,$7)", id, randomID(), dept, a.Name, a.Role, a.Color, (pos+1)*10); err != nil {
			return "", err
		}
	}
	if err := seedBuiltin(ctx, tx, id); err != nil {
		return "", err
	}
	return id, audit(ctx, tx, identity{user, id, "owner"}, "company.created", id)
}
func (e *enterprise) bootstrap(ctx context.Context, email, password string) error {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(42002002)"); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ac_users)").Scan(&exists); err != nil {
		return err
	}
	if exists {
		return tx.Commit()
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if !validEmail(email) {
		return errors.New("Set AGENTCORP_BOOTSTRAP_EMAIL for the initial owner")
	}
	hash, err := passwordHash(password)
	if err != nil {
		return err
	}
	id := randomID()
	if _, err = tx.ExecContext(ctx, "INSERT INTO ac_users(id,email,password_hash) VALUES($1,$2,$3)", id, email, hash); err != nil {
		return err
	}
	if _, err = createCompany(ctx, tx, id, "Headquarters"); err != nil {
		return err
	}
	return tx.Commit()
}
func (e *enterprise) session(ctx context.Context, r *http.Request) (identity, error) {
	c, err := r.Cookie("agentcorp_session")
	if err != nil || len(c.Value) != 64 {
		return identity{}, reject(401, "Sign in required")
	}
	i := identity{}
	tx,err:=e.beginIdentityTx(ctx,"","",digest(c.Value));if err!=nil{return i,err};defer tx.Rollback()
 err = tx.QueryRowContext(ctx, "SELECT user_id FROM ac_sessions WHERE token_hash=$1 AND expires_at>now()", digest(c.Value)).Scan(&i.user)
	if errors.Is(err, sql.ErrNoRows) {
		return i, reject(401, "Sign in required")
	}
	return i, err
}
func (e *enterprise) company(ctx context.Context, r *http.Request) (identity, error) {
	i, err := e.session(ctx, r)
	if err != nil {
		return i, err
	}
	i.company = r.Header.Get("X-Company-ID")
	if len(i.company) != 64 {
		return i, reject(403, "Select a company")
	}
	tx,err:=e.beginIdentityTx(ctx,i.user,"","");if err!=nil{return i,err};defer tx.Rollback()
 err = tx.QueryRowContext(ctx, "SELECT role FROM ac_memberships WHERE company_id=$1 AND user_id=$2", i.company, i.user).Scan(&i.role)
	if errors.Is(err, sql.ErrNoRows) {
		return i, reject(403, "Company access denied")
	}
	return i, err
}
func allowed(role, action string) bool {
	switch action {
	case "read":
		return role == "owner" || role == "admin" || role == "member" || role == "viewer"
	case "create":
		return role == "owner" || role == "admin" || role == "member"
	case "manage", "approve":
		return role == "owner" || role == "admin"
	case "members":
		return role == "owner"
	}
	return false
}
func (e *enterprise) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email, Password string }
	if err := decodeBody(w, r, &in); err != nil {
		return err
	}
	// Local deployment: one bounded authentication window per instance.
	e.loginMu.Lock()
	if time.Since(e.loginWindow) > time.Minute {
		e.loginWindow = time.Now()
		e.loginAttempts = 0
	}
	if e.loginAttempts >= 30 {
		e.loginMu.Unlock()
		return reject(429, "Too many sign-in attempts")
	}
	e.loginAttempts++
	e.loginMu.Unlock()
	email := strings.ToLower(strings.TrimSpace(in.Email))
 if e.deploy.rate&&validEmail(email){ok,err:=e.consumeRate(r.Context(),"login-account:"+digest(email),12);if err!=nil{return reject(503,"Rate limiter unavailable")};if !ok{w.Header().Set("Retry-After","60");return reject(429,"Too many sign-in attempts")}}
 if !validEmail(email) || !validPassword(in.Password) {
		return reject(401, "Invalid credentials")
	}
	tx, err := e.beginIdentityTx(r.Context(),"",email,"")
 if err != nil {return err};defer tx.Rollback()
 var id, hash string
	err = tx.QueryRowContext(r.Context(), "SELECT id,password_hash FROM ac_users WHERE email=$1", email).Scan(&id, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		// A fixed valid bcrypt hash keeps unknown-user work comparable.
		_ = bcrypt.CompareHashAndPassword([]byte("$2a$12$LQv3c1yqBWVHxkd0LHAkCOYz6TtxFoU5Zog2DQjFcG1lOqD0SL87K"), []byte(in.Password))
		return reject(401, "Invalid credentials")
	}
	if err != nil {
		return err
	}
	if err=e.identityUser(r.Context(),tx,id);err!=nil{return err}
 if err=tx.QueryRowContext(r.Context(),"SELECT password_hash FROM ac_users WHERE id=$1 FOR SHARE",id).Scan(&hash);err!=nil{return err}
 if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		return reject(401, "Invalid credentials")
	}
	token := randomID()
	if _, err = tx.ExecContext(r.Context(), "INSERT INTO ac_sessions(token_hash,user_id,expires_at) VALUES($1,$2,now()+interval '12 hours')", digest(token), id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: "agentcorp_session", Value: token, Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
	jsonResponse(w, 200, map[string]bool{"ok": true})
	return nil
}
func queryJSON(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, query string, args ...any) (json.RawMessage, error) {
	var out []byte
	err := q.QueryRowContext(ctx, query, args...).Scan(&out)
	return json.RawMessage(out), err
}
func (e *enterprise) read(ctx context.Context, w http.ResponseWriter, query string, args ...any) error {
	out, err := e.projection(ctx, query, args...)
	if err != nil {
		return err
	}
	jsonResponse(w, 200, out)
	return nil
}
func (e *enterprise) write(ctx context.Context, w http.ResponseWriter, i identity, action, target string, fn func(*sql.Tx) error) error {
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current string
	if err = tx.QueryRowContext(ctx, "SELECT role FROM ac_memberships WHERE company_id=$1 AND user_id=$2 FOR SHARE", i.company, i.user).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return reject(403, "Membership revoked")
		}
		return err
	}
	if current != i.role {
		return reject(403, "Role changed; retry")
	}
	if e.deploy.rlsWrites&&scopedWriteAction(action){if err=adoptTenantWriter(ctx,tx,i);err!=nil{return err}}
 if err = fn(tx); err != nil {
		return err
	}
	if err = audit(ctx, tx, i, action, target); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	jsonResponse(w, 201, map[string]string{"id": target})
	return nil
}
func (e *enterprise) createTask(w http.ResponseWriter, r *http.Request, i identity) error {
	var in struct {
		Goal     string
		Advanced *advancedOptions
	}
	if err := decodeBody(w, r, &in); err != nil {
		return err
	}
	in.Goal = strings.TrimSpace(in.Goal)
	if !validText(in.Goal, 3, 4000) {
		return reject(400, "Invalid goal")
	}
	ctx := r.Context()
	id := randomID()
	return e.write(ctx, w, i, "task.created", id, func(tx *sql.Tx) error {
 if err:=orgLock(ctx,tx,i.company);err!=nil{return err};if err:=companyActiveLimit(ctx,tx,i.company);err!=nil{return err}
		rows, err := tx.QueryContext(ctx, "SELECT id,name,role,color,COALESCE(provider_id,'') FROM ac_agents WHERE company_id=$1 AND enabled ORDER BY position,id LIMIT 13", i.company)
		if err != nil {
			return err
		}
		plan := []plannedAgent{}
		steps := []Step{}
		for rows.Next() {
			var a plannedAgent
			if err = rows.Scan(&a.ID, &a.Name, &a.Role, &a.Color, &a.ProviderID); err != nil {
				rows.Close()
				return err
			}
			plan = append(plan, a)
			steps = append(steps, Step{Agent: a.ID, Status: "pending"})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(plan) < 1 || len(plan) > 12 {
			return reject(409, "Configure 1–12 enabled agents")
		}
		var advanced any
		if in.Advanced != nil {
			if err = in.Advanced.normalize(plan); err != nil {
				return reject(400, err.Error())
			}
			advanced = encodeJSON(advancedRun{Options: *in.Advanced, Events: []string{}})
			steps = []Step{}
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO ac_tasks(company_id,id,created_by,goal,status,plan,steps,advanced) VALUES($1,$2,$3,$4,'awaiting_approval',$5::jsonb,$6::jsonb,$7::jsonb)", i.company, id, i.user, in.Goal, encodeJSON(plan), encodeJSON(steps), advanced)
		return err
	})
}
func (e *enterprise) taskAction(w http.ResponseWriter, r *http.Request, i identity) error {
	action, id := r.PathValue("action"), r.PathValue("id")
	ctx := r.Context()
	if action != "approve" && action != "cancel" {
		return reject(404, "Unknown action")
	}
	if !allowed(i.role, "approve") {
		return reject(403, "Approval role required")
	}
	return e.write(ctx, w, i, "task."+action, id, func(tx *sql.Tx) error {
		var status string
		var b []byte
		if err := tx.QueryRowContext(ctx, "SELECT status,steps FROM ac_tasks WHERE company_id=$1 AND id=$2 FOR UPDATE", i.company, id).Scan(&status, &b); err != nil {
			return err
		}
		var steps []Step
		if err := json.Unmarshal(b, &steps); err != nil {
			return err
		}
		if action == "approve" && status == "awaiting_approval" {
			status = "queued"
		 } else if action=="cancel"&&(status=="queued"||status=="awaiting_approval"||status=="waiting_tools"){
  if status=="waiting_tools"{
   var call string
   err:=tx.QueryRowContext(ctx,"UPDATE ac_tool_calls SET status='rejected',updated_at=now() WHERE company_id=$1 AND task_id=$2 AND status IN ('pending','queued') RETURNING id",i.company,id).Scan(&call)
   if errors.Is(err,sql.ErrNoRows){return reject(409,"Tool already dispatched or resolved; inspect its outcome")};if err!=nil{return err}
   if err=audit(ctx,tx,i,"tool.rejected",call);err!=nil{return err}
  }
  status="cancelled"
  for j:=range steps{if steps[j].Status=="pending"||steps[j].Status==waitingToolStatus{steps[j].Status="skipped"}}
		} else {
			return reject(409, "Invalid task state")
		}
		_, err := tx.ExecContext(ctx, "UPDATE ac_tasks SET status=$3,steps=$4::jsonb,updated_at=now() WHERE company_id=$1 AND id=$2", i.company, id, status, encodeJSON(steps))
		return err
	})
}
func (e *enterprise) manage(w http.ResponseWriter, r *http.Request, i identity, resource string) error {
	ctx := r.Context()
	if !allowed(i.role, "manage") {
		return reject(403, "Management role required")
	}
	id := randomID()
	switch resource {
	case "departments":
		var in struct{ Name string }
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		if !validText(in.Name, 2, 120) {
			return reject(400, "Invalid department name")
		}
		return e.write(ctx, w, i, "department.created", id, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO ac_departments(company_id,id,name) VALUES($1,$2,$3)", i.company, id, strings.TrimSpace(in.Name))
			return err
		})
	case "providers":
		var in struct{ Name, Model, Key string }
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		if !validText(in.Name, 2, 120) || !validText(in.Model, 1, 100) || !validText(in.Key, 8, 1024) {
			return reject(400, "Invalid OpenAI configuration")
		}
		encrypted, err := e.encrypt(i.company, id, in.Key)
		if err != nil {
			return err
		}
		return e.write(ctx, w, i, "provider.created", id, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO ac_providers(company_id,id,name,model,encrypted_key) VALUES($1,$2,$3,$4,$5)", i.company, id, strings.TrimSpace(in.Name), strings.TrimSpace(in.Model), encrypted)
			return err
		})
	case "agents":
		var in struct {
			Name, Role, DepartmentID, ProviderID string
			Position                             int
		}
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		if !validText(in.Name, 2, 80) || !validText(in.Role, 2, 1000) || in.Position < 1 || in.Position > 1000 {
			return reject(400, "Invalid agent")
		}
		return e.write(ctx, w, i, "agent.created", id, func(tx *sql.Tx) error {
			var exists bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ac_departments WHERE company_id=$1 AND id=$2) AND ($3='' OR EXISTS(SELECT 1 FROM ac_providers WHERE company_id=$1 AND id=$3))", i.company, in.DepartmentID, in.ProviderID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return reject(400, "Invalid department or provider")
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO ac_agents(company_id,id,department_id,provider_id,name,role,color,position) VALUES($1,$2,$3,NULLIF($4,''),$5,$6,'#68a9ff',$7)", i.company, id, in.DepartmentID, in.ProviderID, strings.TrimSpace(in.Name), strings.TrimSpace(in.Role), in.Position)
			return err
		})
	case "members":
		if !allowed(i.role, "members") {
			return reject(403, "Owner required")
		}
		var in struct{ Email, Password, Role string }
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		in.Email = strings.ToLower(strings.TrimSpace(in.Email))
		if !validEmail(in.Email) || (in.Role != "admin" && in.Role != "member" && in.Role != "viewer") {
			return reject(400, "Invalid user or role")
		}
		hash, err := passwordHash(in.Password)
		if err != nil {
			return err
		}
		return e.write(ctx, w, i, "member.created", id, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(ctx, "INSERT INTO ac_users(id,email,password_hash) VALUES($1,$2,$3) ON CONFLICT(email) DO NOTHING", id, in.Email, hash)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return reject(409, "Account already exists; invitations are not supported")
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO ac_memberships(company_id,user_id,role) VALUES($1,$2,$3)", i.company, id, in.Role)
			return err
		})
	}
	return reject(404, "Unknown resource")
}
func (e *enterprise) handler() http.Handler {
	m := http.NewServeMux()
	wrap := func(pattern string, fn func(http.ResponseWriter, *http.Request) error) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := fn(w, r); err != nil {
				report(w, err)
			}
		})
	}
	tenant := func(pattern, permission string, fn func(http.ResponseWriter, *http.Request, identity) error) {
		wrap(pattern, func(w http.ResponseWriter, r *http.Request) error {
			i, err := e.company(r.Context(), r)
			if err != nil {
				return err
			}
			if !allowed(i.role, permission) {
				return reject(403, "Permission denied")
			}
			if e.deploy.rate{ok,err:=e.consumeRate(r.Context(),"tenant:"+i.company,600);if err!=nil{return reject(503,"Rate limiter unavailable")};if !ok{w.Header().Set("Retry-After","60");return reject(429,"Company request limit reached")}}
 return fn(w, r.WithContext(withTenant(r.Context(),i)), i)
		})
	}
	e.opsRoutes(m)
 e.billingRoutes(tenant)
 e.toolRoutes(tenant)
 e.compensationRoutes(tenant)
	e.officeRoutes(tenant)
 e.companyRoutes(tenant)
	wrap("POST /api/billing/stripe/webhook", e.stripeWebhook)
 wrap("POST /api/auth/login", e.login)
	wrap("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) error {
		if c, err := r.Cookie("agentcorp_session"); err == nil {
			tx,err:=e.beginIdentityTx(r.Context(),"","",digest(c.Value));if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(r.Context(),"DELETE FROM ac_sessions WHERE token_hash=$1",digest(c.Value));err!=nil{return err};if err=tx.Commit();err!=nil{return err}
		}
		http.SetCookie(w, &http.Cookie{Name: "agentcorp_session", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
		jsonResponse(w, 200, map[string]bool{"ok": true})
		return nil
	})
	wrap("POST /api/auth/password", func(w http.ResponseWriter, r *http.Request) error {
		i, err := e.session(r.Context(), r)
		if err != nil {
			return err
		}
		var in struct{ Current, Next string }
		if err = decodeBody(w, r, &in); err != nil {
			return err
		}
		if !validPassword(in.Current) || !validPassword(in.Next) {
			return reject(400, "Passwords must be 12–72 bytes")
		}
		tx,err:=e.beginIdentityTx(r.Context(),i.user,"","");if err!=nil{return err};defer tx.Rollback()
 var hash string
		if err = tx.QueryRowContext(r.Context(), "SELECT password_hash FROM ac_users WHERE id=$1 FOR UPDATE", i.user).Scan(&hash); err != nil {
			return err
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Current)) != nil {
			return reject(403, "Current password is incorrect")
		}
		newHash, err := passwordHash(in.Next)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(r.Context(), "UPDATE ac_users SET password_hash=$2 WHERE id=$1", i.user, newHash); err != nil {
			return err
		}
		if _, err = tx.ExecContext(r.Context(), "DELETE FROM ac_sessions WHERE user_id=$1", i.user); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{Name: "agentcorp_session", Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil})
		jsonResponse(w, 200, map[string]bool{"ok": true})
		return nil
	})
	tenant("POST /api/enterprise/members/{id}/role", "members", func(w http.ResponseWriter, r *http.Request, i identity) error {
		var in struct{ Role string }
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		if in.Role != "admin" && in.Role != "member" && in.Role != "viewer" {
			return reject(400, "Invalid role")
		}
		id := r.PathValue("id")
		return e.write(r.Context(), w, i, "member.role_changed", id, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(r.Context(), "UPDATE ac_memberships SET role=$3 WHERE company_id=$1 AND user_id=$2 AND role<>'owner'", i.company, id, in.Role)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return sql.ErrNoRows
			}
			return nil
		})
	})
	tenant("POST /api/enterprise/members/{id}/remove", "members", func(w http.ResponseWriter, r *http.Request, i identity) error {
		id := r.PathValue("id")
		return e.write(r.Context(), w, i, "member.removed", id, func(tx *sql.Tx) error {
			result, err := tx.ExecContext(r.Context(), "DELETE FROM ac_memberships WHERE company_id=$1 AND user_id=$2 AND role<>'owner'", i.company, id)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return sql.ErrNoRows
			}
			return nil
		})
	})
	wrap("GET /api/companies", func(w http.ResponseWriter, r *http.Request) error {
		i, err := e.session(r.Context(), r)
		if err != nil {
			return err
		}
		tx,err:=e.beginIdentityTx(r.Context(),i.user,"","");if err!=nil{return err};defer tx.Rollback()
 data,err:=queryJSON(r.Context(),tx,"SELECT COALESCE(jsonb_agg(jsonb_build_object('id',c.id,'name',c.name,'role',m.role) ORDER BY c.name),'[]') FROM ac_memberships m JOIN ac_companies c ON c.id=m.company_id WHERE m.user_id=$1",i.user);if err!=nil{return err};jsonResponse(w,200,data);return nil
	})
	wrap("POST /api/companies", func(w http.ResponseWriter, r *http.Request) error {
		i, err := e.session(r.Context(), r)
		if err != nil {
			return err
		}
		var in struct{ Name string }
		if err = decodeBody(w, r, &in); err != nil {
			return err
		}
		if e.deploy.origin!=""{return reject(403,"Company provisioning is operator-managed in TLS mode")}
 // Provisioning new companies is reserved for users already owning one.
		var owner bool
		if err = e.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM ac_memberships WHERE user_id=$1 AND role='owner')", i.user).Scan(&owner); err != nil {
			return err
		}
		if !owner {
			return reject(403, "Owner required")
		}
		tx, err := e.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		id, err := createCompany(r.Context(), tx, i.user, in.Name)
		if err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		jsonResponse(w, 201, map[string]string{"id": id})
		return nil
	})
	tenant("GET /api/state", "read", func(w http.ResponseWriter, r *http.Request, i identity) error {
		return e.read(r.Context(), w, "SELECT jsonb_build_object('mode','enterprise','role',$2::text,'agents',COALESCE((SELECT jsonb_agg(jsonb_build_object('id',a.id,'name',a.name,'role',a.role,'color',a.color) ORDER BY a.position,a.id) FROM ac_agents a WHERE a.company_id=$1 AND a.enabled),'[]'),'tasks',COALESCE((SELECT jsonb_agg(jsonb_build_object('id',t.id,'goal',t.goal,'status',t.status,'created',t.created_at,'updated',t.updated_at,'steps',t.steps,'advanced',t.advanced,'error',t.error) ORDER BY t.created_at DESC) FROM (SELECT * FROM ac_tasks WHERE company_id=$1 ORDER BY created_at DESC LIMIT 100) t),'[]'))", i.company, i.role)
	})
	tenant("POST /api/tasks", "create", e.createTask)
	tenant("GET /api/enterprise/memory", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		return e.read(r.Context(), w, "SELECT COALESCE(jsonb_agg(jsonb_build_object('agent_id',agent_id,'task_id',task_id,'node_id',node_id,'content',content,'created_at',created_at) ORDER BY created_at DESC),'[]') FROM (SELECT * FROM ac_agent_memory WHERE company_id=$1 ORDER BY created_at DESC LIMIT 100) m", i.company)
	})
	tenant("POST /api/enterprise/memory/clear", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		return e.write(r.Context(), w, i, "memory.cleared", i.company, func(tx *sql.Tx) error { return e.clearMemory(r.Context(), tx, i) })
	})
	tenant("POST /api/tasks/{id}/{action}", "approve", e.taskAction)
	tenant("GET /api/enterprise/{resource}", "read", func(w http.ResponseWriter, r *http.Request, i identity) error {
		queries := map[string]string{
			"departments": "SELECT COALESCE(jsonb_agg(jsonb_build_object('id',id,'name',name) ORDER BY name),'[]') FROM ac_departments WHERE company_id=$1",
			"agents":      "SELECT COALESCE(jsonb_agg(jsonb_build_object('id',id,'name',name,'role',role,'department_id',department_id,'provider_id',provider_id,'position',position,'enabled',enabled) ORDER BY position,id),'[]') FROM ac_agents WHERE company_id=$1",
			"providers":   "SELECT COALESCE(jsonb_agg(jsonb_build_object('id',id,'name',name,'model',model) ORDER BY name),'[]') FROM ac_providers WHERE company_id=$1",
			"members":     "SELECT COALESCE(jsonb_agg(jsonb_build_object('id',u.id,'email',u.email,'role',m.role) ORDER BY u.email),'[]') FROM ac_memberships m JOIN ac_users u ON u.id=m.user_id WHERE m.company_id=$1",
			"audit":       "SELECT COALESCE(jsonb_agg(to_jsonb(a) ORDER BY a.id DESC),'[]') FROM (SELECT id,actor_id,action,target_id,created_at FROM ac_audit WHERE company_id=$1 ORDER BY id DESC LIMIT 100) a",
		}
		resource := r.PathValue("resource")
		q, ok := queries[resource]
		if !ok {
			return reject(404, "Unknown resource")
		}
		if (resource == "audit" || resource == "providers" || resource == "members") && !allowed(i.role, "manage") {
			return reject(403, "Management role required")
		}
		return e.read(r.Context(), w, q, i.company)
	})
	tenant("POST /api/enterprise/{resource}", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		return e.manage(w, r, i, r.PathValue("resource"))
	})
	tenant("POST /api/enterprise/agents/{id}/enabled", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		var in struct{ Enabled *bool }
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		if in.Enabled == nil {
			return reject(400, "Enabled required")
		}
		id := r.PathValue("id")
		return e.write(r.Context(), w, i, "agent.enabled_changed", id, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(r.Context(), "UPDATE ac_agents SET enabled=$3 WHERE company_id=$1 AND id=$2", i.company, id, *in.Enabled)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return sql.ErrNoRows
			}
			return nil
		})
	})
	// Reuse legacy static assets only. Never delegate /api to the JSON engine.
	embedded, _ := fs.Sub(assets,"web")
 static := http.FileServer(http.FS(embedded))
	m.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			apiError(w, 404, "Not found")
			return
		}
		static.ServeHTTP(w, r)
	}))
	return e.measured(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !e.hostAllowed(r) {
 apiError(w,403,"Untrusted host or transport")
			return
		}
		if e.deploy.origin!=""{w.Header().Set("Strict-Transport-Security","max-age=31536000")}
 w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		if r.Method == "POST" && r.URL.Path!="/api/billing/stripe/webhook" && !e.originAllowed(r) {
			apiError(w, 403, "Same-origin JSON required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		r=r.WithContext(ctx)
 if !e.requestLimit(w,r){return}
 m.ServeHTTP(w,r)
 }))
}

func (e *enterprise) claim(ctx context.Context) (enterpriseJob, error) {
	j := enterpriseJob{Lease: randomID()}
	var plan, steps, advanced []byte
	tx,err:=e.beginDispatcherTx(ctx);if err!=nil{return j,err};defer tx.Rollback()
 err = tx.QueryRowContext(ctx, `WITH candidate AS (SELECT company_id,id FROM ac_tasks WHERE status='queued' ORDER BY created_at,id FOR UPDATE SKIP LOCKED LIMIT 1)
 UPDATE ac_tasks t SET status='running',lease_token=$1,lease_until=now()+interval '120 seconds',updated_at=now()
 FROM candidate c WHERE t.company_id=c.company_id AND t.id=c.id RETURNING t.company_id,t.id`,j.Lease).Scan(&j.Company,&j.ID)
 if err!=nil{return j,err}
 if err=e.adoptWorker(ctx,tx,j.Company);err!=nil{return j,err}
 err=tx.QueryRowContext(ctx,"SELECT goal,status,plan,steps,advanced,kind FROM ac_tasks WHERE company_id=$1 AND id=$2",j.Company,j.ID).Scan(&j.Goal,&j.Status,&plan,&steps,&advanced,&j.Kind)
	if err != nil {
		return j, err
	}
	if err = json.Unmarshal(plan, &j.Plan); err != nil {
		return j, err
	}
	if len(advanced) > 0 {
		if err = json.Unmarshal(advanced, &j.Advanced); err != nil {
			return j, err
		}
	}
	if err=json.Unmarshal(steps,&j.Steps);err!=nil{return j,err};return j,tx.Commit()
}
func (e *enterprise) checkpoint(ctx context.Context, j enterpriseJob, status, message string) error {
 tx, err := e.beginWorkerTx(ctx,j.Company)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE ac_tasks SET status=$4,steps=$5::jsonb,error=$6,updated_at=now(),
 lease_token=CASE WHEN $4='running' THEN lease_token ELSE NULL END,lease_until=CASE WHEN $4='running' THEN now()+interval '120 seconds' ELSE NULL END
 WHERE company_id=$1 AND id=$2 AND lease_token=$3 AND status='running' AND lease_until>now()`, j.Company, j.ID, j.Lease, status, encodeJSON(j.Steps), message)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("job lease lost")
	}
	if status != "running" {
		if err = audit(ctx, tx, identity{company: j.Company}, "task."+status, j.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (e *enterprise) expire(ctx context.Context) error {
	// Unknown provider-side outcomes are not replayed automatically. Preserve completed steps.
	return e.dispatchExec(ctx, `WITH expired AS (UPDATE ac_tasks SET status='failed',error='Worker lease expired; inspect before retrying',lease_token=NULL,lease_until=NULL,updated_at=now(),
 steps=(SELECT COALESCE(jsonb_agg(CASE WHEN s->>'status'='running' THEN s||'{"status":"failed"}'::jsonb WHEN s->>'status'='pending' THEN s||'{"status":"skipped"}'::jsonb ELSE s END ORDER BY n),'[]'::jsonb) FROM jsonb_array_elements(steps) WITH ORDINALITY AS x(s,n))
 WHERE status='running' AND lease_until<=now() RETURNING company_id,id)
 INSERT INTO ac_audit(company_id,action,target_id) SELECT company_id,'task.lease_expired',id FROM expired`)
}
func (e *enterprise) provider(ctx context.Context, company, id string) (Provider, error) {
	if id == "" {
		return DemoProvider{}, nil
	}
	var model string
	var encrypted []byte
	tx,err:=e.beginWorkerTx(ctx,company);if err!=nil{return nil,err};defer tx.Rollback()
 if err := tx.QueryRowContext(ctx, "SELECT model,encrypted_key FROM ac_providers WHERE company_id=$1 AND id=$2", company, id).Scan(&model, &encrypted); err != nil {
		return nil, err
	}
	key, err := e.decrypt(company, id, encrypted)
	if err != nil {
		return nil, err
	}
	p:=OpenAIProvider{key:key,model:model,client:&http.Client{Timeout:85*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}}
 if e.deploy.credits{return meteredProvider{Provider:p,e:e,company:company,provider:id,model:model},nil};return p,nil
}
func (e *enterprise) executeJob(ctx context.Context, j enterpriseJob) {
 if j.Kind=="meeting"{e.executeMeeting(ctx,j,e.provider);return}
	if j.Advanced != nil {
		e.advancedJob(ctx, j, e.provider)
		return
	}
	if len(j.Plan) == 0 || len(j.Plan) != len(j.Steps) {
		return
	}
	for k, a := range j.Plan {
		if ctx.Err() != nil {
			return
		}
		j.Steps[k].Status = "running"
		if err := e.checkpoint(ctx, j, "running", ""); err != nil {
			return
		}
		call, cancel := context.WithTimeout(ctx, 90*time.Second)
		p, err := e.provider(call, j.Company, a.ProviderID)
		var out string
		var tokens int
		if err == nil {
			out, tokens, err = p.Run(call, a.Agent, j.Goal, j.Steps[:k])
		}
		cancel()
		if err != nil {
			j.Steps[k].Status = "failed"
			for x := k + 1; x < len(j.Steps); x++ {
				j.Steps[x].Status = "skipped"
			}
			_ = e.checkpoint(ctx, j, "failed", "Provider step failed; inspect configuration before retrying")
			return
		}
		j.Steps[k] = Step{Agent: a.ID, Status: "done", Output: out, Tokens: tokens}
		status := "running"
		if k == len(j.Plan)-1 {
			status = "completed"
		}
		if err = e.checkpoint(ctx, j, status, ""); err != nil {
			return
		}
	}
}
func (e *enterprise) worker(ctx context.Context) {
	for ctx.Err() == nil {
		if err := e.expire(ctx); err != nil {
			log.Printf("lease cleanup failed: %T", err)
		}
		if _,err:=e.resumeToolMission(ctx);err!=nil{log.Printf("tool resume reconciliation failed: %T",err)}
 j, err := e.claim(ctx)
		if err == nil {
			start:=time.Now();e.executeJob(ctx, j);e.traces.record("mission.execute",j.ID,5,start,false)
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			log.Printf("claim failed: %T", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func runEnterprise(ctx context.Context, dsn string) error {
 deploy,err:=deploymentFromEnv(dsn);if err!=nil{return err}
	start, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	e, err := openEnterprise(start, dsn, os.Getenv("AGENTCORP_MASTER_KEY"))
	if err != nil {
		return err
	}
	defer e.db.Close()
 e.deploy=deploy
 trace,err:=configuredTraceSink();if err!=nil{return err};e.traces=trace
 sandbox,err:=sandboxFromEnv();if err!=nil{return err};if sandbox!=nil{e.sandbox=sandbox}
 if deploy.origin!=""{
  var privileged bool
  if err=e.db.QueryRowContext(start,"SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&privileged);err!=nil||privileged{return errors.New("TLS candidate requires a non-superuser, NOBYPASSRLS database runtime role")}
 }
 if deploy.rls{if err=e.installTenantReadPolicies(start);err!=nil{return err}}
 if deploy.rlsWrites{if err=e.installTenantWritePolicies(start);err!=nil{return err}}
 if deploy.rlsWorkers{if err=e.installTenantWorkerPolicies(start);err!=nil{return err}}
 if deploy.rlsRuntime{if err=e.installRuntimePolicies(start);err!=nil{return err}}
	if err = e.bootstrap(start, os.Getenv("AGENTCORP_BOOTSTRAP_EMAIL"), os.Getenv("AGENTCORP_BOOTSTRAP_PASSWORD")); err != nil {
		return err
	}
	port := os.Getenv("AGENTCORP_PORT")
	if port == "" {
		port = "8080"
	}
	bind := os.Getenv("AGENTCORP_BIND")
	if bind == "" {
		bind = "127.0.0.1"
	}
	if bind != "127.0.0.1" && bind != "0.0.0.0" {
		return errors.New("Invalid bind address")
	}
	srv := &http.Server{Addr: net.JoinHostPort(bind, port), Handler: e.handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,MaxHeaderBytes:16384,TLSConfig:&tls.Config{MinVersion:tls.VersionTLS12}}
	workerCtx, stop := context.WithCancel(ctx)
	defer stop()
 traceCtx,traceStop:=context.WithCancel(context.Background());traceDone:=make(chan struct{});go func(){defer close(traceDone);e.traces.run(traceCtx)}();defer func(){traceStop();<-traceDone}()
	done := make(chan struct{})
 var workers sync.WaitGroup
 if deploy.process!="web"{
  workers.Add(4)
  go func(){defer workers.Done();e.worker(workerCtx)}()
  go func(){defer workers.Done();e.toolWorker(workerCtx)}()
  go func(){defer workers.Done();e.companyWorker(workerCtx)}()
  go func(){defer workers.Done();e.maintenanceWorker(workerCtx)}()
 }
 go func(){workers.Wait();close(done)}()
 if deploy.process=="worker"{<-ctx.Done();stop();<-done;return nil}
	go func() {
		<-workerCtx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	fmt.Printf("AgentCorp Enterprise · http://localhost:%s\n", port)
	if deploy.origin!=""{err=srv.ListenAndServeTLS(deploy.cert,deploy.key)}else{err=srv.ListenAndServe()}
	stop()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
