package main

import (
 "context"
 "crypto/subtle"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "net"
 "net/http"
 "net/url"
 "os"
 "strconv"
 "strings"
 "sync/atomic"
 "time"
)

type deployment struct{
 origin,host,cert,key,process,opsToken string
 credits,rls,rate,rlsWrites,rlsWorkers,rlsRuntime,modelBudget bool
 modelRates map[string]modelRateCeiling
 mcpRates map[string]map[string]int64
 stripeSecret string
 stripeLive bool
}
func deploymentFromEnv(dsn string)(deployment,error){
 d:=deployment{origin:os.Getenv("AGENTCORP_PUBLIC_ORIGIN"),cert:os.Getenv("AGENTCORP_TLS_CERT"),key:os.Getenv("AGENTCORP_TLS_KEY"),process:os.Getenv("AGENTCORP_PROCESS"),opsToken:os.Getenv("AGENTCORP_OPS_TOKEN"),
 credits:os.Getenv("AGENTCORP_ENFORCE_CREDITS")=="1",rls:os.Getenv("AGENTCORP_RLS_READS")=="1",rate:os.Getenv("AGENTCORP_SHARED_RATE_LIMIT")=="1",rlsWrites:os.Getenv("AGENTCORP_RLS_WRITES")=="1",modelBudget:os.Getenv("AGENTCORP_ENFORCE_MODEL_BUDGET")=="1"}
 d.rlsWorkers=os.Getenv("AGENTCORP_RLS_WORKERS")=="1"
 d.rlsRuntime=os.Getenv("AGENTCORP_RLS_RUNTIME")=="1"
 if d.rlsRuntime&&!d.rlsWorkers{return d,errors.New("Runtime roles require scoped workers")}
 if d.rlsWorkers&&!d.rls{return d,errors.New("Scoped workers require scoped reads")}
 d.stripeSecret=os.Getenv("AGENTCORP_STRIPE_WEBHOOK_SECRET");d.stripeLive=os.Getenv("AGENTCORP_STRIPE_LIVE")=="1"
 if d.stripeSecret!=""{if !strings.HasPrefix(d.stripeSecret,"whsec_")||len(d.stripeSecret)<20||!d.credits{return d,errors.New("Stripe webhook requires signing secret and credit enforcement")};if d.stripeLive&&d.origin==""{return d,errors.New("Live Stripe requires explicit TLS origin")}}
 if d.modelBudget{if !d.credits{return d,errors.New("Model budget requires credit enforcement")};var err error;d.modelRates,err=loadRateCeilings();if err!=nil{return d,err};d.mcpRates,err=loadMCPCeilings();if err!=nil{return d,err}}
 if d.rlsWrites&&!d.rls{return d,errors.New("Scoped writes require scoped reads")}
 if d.process==""{d.process="all"}
 if d.process!="all"&&d.process!="web"&&d.process!="worker"{return d,errors.New("Invalid AGENTCORP_PROCESS")}
 if d.opsToken!=""&&len(d.opsToken)<32{return d,errors.New("Operations token must be at least 32 bytes")}
 if d.origin!=""{
  u,err:=url.Parse(d.origin)
  if err!=nil||u.Scheme!="https"||u.Hostname()==""||u.User!=nil||u.Path!=""||u.RawQuery!=""||u.ForceQuery||u.Fragment!=""||u.Opaque!=""||u.Host!=strings.ToLower(u.Host){return d,errors.New("Public origin must be canonical HTTPS origin without trailing slash")}
  d.host=u.Host
  if d.process!="worker"&&(d.cert==""||d.key==""){return d,errors.New("Direct TLS certificate and key required")}
  if !d.credits||!d.rls||!d.rate||!d.rlsWrites||!d.rlsWorkers||!d.rlsRuntime||!d.modelBudget{return d,errors.New("TLS candidate requires all scoped roles, credit/cost enforcement and shared rate limits")}
  db,err:=url.Parse(dsn);if err!=nil||(db.Scheme!="postgres"&&db.Scheme!="postgresql")||db.Query().Get("sslmode")!="verify-full"{return d,errors.New("TLS candidate requires PostgreSQL sslmode=verify-full")}
 }
 return d,nil
}
type tenantContextKey struct{}
func withTenant(ctx context.Context,i identity)context.Context{return context.WithValue(ctx,tenantContextKey{},i)}
const tenantReader="agentcorp_tenant_reader"
func quoteSQLIdentifier(s string)string{return "\""+strings.ReplaceAll(s,"\"","\"\"")+"\""}
var tenantReadTables=[]string{"ac_memberships","ac_companies","ac_departments","ac_agents","ac_providers","ac_tasks","ac_agent_memory","ac_audit","ac_tool_connections","ac_tool_catalog","ac_tool_grants","ac_tool_calls","ac_artifacts","ac_org_roles","ac_objectives","ac_knowledge","ac_goal_tasks","ac_meetings","ac_decisions","ac_schedules","ac_schedule_runs","ac_entitlements","ac_usage_ledger","ac_model_budgets","ac_compensations"}
func(e *enterprise) installTenantReadPolicies(ctx context.Context)error{
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,"SELECT pg_advisory_xact_lock(42010001)");err!=nil{return err}
 var safe bool
 if err=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname=$1 AND NOT rolsuper AND NOT rolbypassrls AND NOT rolcanlogin AND NOT rolcreaterole AND NOT rolcreatedb AND NOT EXISTS(SELECT 1 FROM pg_auth_members WHERE member=pg_roles.oid))",tenantReader).Scan(&safe);err!=nil{return err}
 if !safe{return errors.New("Create dedicated NOLOGIN NOBYPASSRLS agentcorp_tenant_reader role first")}
 var schema string;if err=tx.QueryRowContext(ctx,"SELECT current_schema()").Scan(&schema);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"GRANT USAGE ON SCHEMA "+quoteSQLIdentifier(schema)+" TO "+tenantReader);err!=nil{return err}
 // The runtime owner intentionally retains unrestricted access for global worker claims.
 // Only read projections adopt the restricted role, inside a scoped transaction.
 companyExpr:="current_setting('agentcorp.company_id',true)"
 memberExpr:="EXISTS(SELECT 1 FROM ac_memberships m WHERE m.company_id="+companyExpr+" AND m.user_id=current_setting('agentcorp.user_id',true))"
 tables:=append(append([]string{},tenantReadTables...),"ac_users")
 for _,table:=range tables{
  name:=quoteSQLIdentifier(schema)+"."+quoteSQLIdentifier(table)
  if _,err=tx.ExecContext(ctx,"ALTER TABLE "+name+" ENABLE ROW LEVEL SECURITY");err!=nil{return err}
  if _,err=tx.ExecContext(ctx,"DROP POLICY IF EXISTS agentcorp_read_scope ON "+name);err!=nil{return err}
  predicate:="company_id="+companyExpr+" AND "+memberExpr
  if table=="ac_memberships"{predicate="company_id="+companyExpr}
  if table=="ac_companies"{predicate="id="+companyExpr+" AND "+memberExpr}
  if table=="ac_users"{predicate=memberExpr+" AND EXISTS(SELECT 1 FROM ac_memberships m2 WHERE m2.company_id="+companyExpr+" AND m2.user_id=ac_users.id)"}
  if _,err=tx.ExecContext(ctx,"DROP POLICY IF EXISTS agentcorp_read_permissive ON "+name);err!=nil{return err}
  if _,err=tx.ExecContext(ctx,"CREATE POLICY agentcorp_read_permissive ON "+name+" FOR SELECT TO "+tenantReader+" USING (true)");err!=nil{return err}
  if _,err=tx.ExecContext(ctx,"CREATE POLICY agentcorp_read_scope ON "+name+" AS RESTRICTIVE FOR SELECT TO "+tenantReader+" USING ("+predicate+")");err!=nil{return err}
  // Explicitly deny secrets even if a future read projection accidentally selects them.
  cols:=""
  switch table{
  case "ac_users":cols="id,email"
  case "ac_providers":cols="company_id,id,name,model"
  case "ac_tool_connections":cols="company_id,id,name,kind,alias,enabled"
  }
  if _,err=tx.ExecContext(ctx,"REVOKE ALL ON "+name+" FROM "+tenantReader);err!=nil{return err}
  grant:="SELECT";if cols!=""{grant+=" ("+cols+")"}
  if _,err=tx.ExecContext(ctx,"GRANT "+grant+" ON "+name+" TO "+tenantReader);err!=nil{return err}
 }
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+tenantReader);err!=nil{return errors.New("Runtime database role cannot assume tenant reader")}
 var bypass bool;if err=tx.QueryRowContext(ctx,"SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&bypass);err!=nil||bypass{return errors.New("Unsafe tenant reader role")}
 for _,pair:=range [][2]string{{"ac_users","password_hash"},{"ac_providers","encrypted_key"},{"ac_tool_connections","encrypted_token"}}{
  var unsafe bool
  if err=tx.QueryRowContext(ctx,"SELECT has_column_privilege($1,$2,'SELECT')",quoteSQLIdentifier(schema)+"."+quoteSQLIdentifier(pair[0]),pair[1]).Scan(&unsafe);err!=nil||unsafe{return errors.New("Tenant reader has unsafe secret access")}
 }
 if _,err=tx.ExecContext(ctx,"RESET ROLE");err!=nil{return err}
 return tx.Commit()
}
func(e *enterprise) projection(ctx context.Context,query string,args ...any)(json.RawMessage,error){
 i,ok:=ctx.Value(tenantContextKey{}).(identity)
 if !e.deploy.rls||!ok{return queryJSON(ctx,e.db,query,args...)}
 tx,err:=e.db.BeginTx(ctx,&sql.TxOptions{ReadOnly:true});if err!=nil{return nil,err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+tenantReader);err!=nil{return nil,err}
 if _,err=tx.ExecContext(ctx,"SELECT set_config('agentcorp.company_id',$1,true),set_config('agentcorp.user_id',$2,true)",i.company,i.user);err!=nil{return nil,err}
 var role string
 err=tx.QueryRowContext(ctx,"SELECT role FROM ac_memberships WHERE company_id=$1 AND user_id=$2",i.company,i.user).Scan(&role)
 if errors.Is(err,sql.ErrNoRows)||err==nil&&role!=i.role{return nil,reject(403,"Company authorization changed")}
 if err!=nil{return nil,err}
 out,err:=queryJSON(ctx,tx,query,args...);if err!=nil{return nil,err};if err=tx.Commit();err!=nil{return nil,err};return out,nil
}
func(e *enterprise) consumeRate(ctx context.Context,scope string,limit int)(bool,error){
 var hits int
 err:=e.db.QueryRowContext(ctx,`INSERT INTO ac_rate_windows(scope,bucket,hits) VALUES($1,floor(extract(epoch FROM now())/60)::bigint,1)
 ON CONFLICT(scope,bucket) DO UPDATE SET hits=ac_rate_windows.hits+1 WHERE ac_rate_windows.hits<$2 RETURNING hits`,scope,limit).Scan(&hits)
 if errors.Is(err,sql.ErrNoRows){return false,nil};return err==nil,err
}
func remoteKey(r *http.Request)string{
 host,_,err:=net.SplitHostPort(r.RemoteAddr);if err!=nil{host=r.RemoteAddr}
 return digest(host)
}
func(e *enterprise) requestLimit(w http.ResponseWriter,r *http.Request)bool{
 if !e.deploy.rate||!strings.HasPrefix(r.URL.Path,"/api/"){return true}
 limit:=240;scope:="ip:"+remoteKey(r)
 if r.URL.Path=="/api/auth/login"{
  // Per-IP plus fleet-wide bound on expensive password verification.
  limit=12;scope="login:"+remoteKey(r)
  ok,err:=e.consumeRate(r.Context(),"login:global",120)
  if err!=nil{apiError(w,503,"Rate limiter unavailable");return false}
  if !ok{w.Header().Set("Retry-After","60");apiError(w,429,"Too many sign-in attempts");return false}
 }
 ok,err:=e.consumeRate(r.Context(),scope,limit)
 if err!=nil{apiError(w,503,"Rate limiter unavailable");return false}
 if !ok{w.Header().Set("Retry-After","60");apiError(w,429,"Request limit reached");return false}
 return true
}
func(e *enterprise) hostAllowed(r *http.Request)bool{
 if e.deploy.origin!=""{return r.TLS!=nil&&r.Host==e.deploy.host}
 host:=r.Host;if h,_,err:=net.SplitHostPort(host);err==nil{host=h}
 return host=="localhost"||host=="127.0.0.1"||host=="[::1]"||host=="::1"
}
func(e *enterprise) originAllowed(r *http.Request)bool{
 origin:=e.deploy.origin;if origin==""{origin="http://"+r.Host}
 return r.Header.Get("Origin")==origin&&strings.Split(r.Header.Get("Content-Type"),";")[0]=="application/json"
}
type operationalCounters struct{requests,errors,modelDenied,toolDenied atomic.Uint64}
type statusWriter struct{http.ResponseWriter;code int}
func(w *statusWriter)WriteHeader(code int){if w.code==0{w.code=code;w.ResponseWriter.WriteHeader(code)}}
func(w *statusWriter)Write(b []byte)(int,error){if w.code==0{w.WriteHeader(200)};return w.ResponseWriter.Write(b)}
func(e *enterprise) measured(h http.Handler)http.Handler{
 return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){start:=time.Now();e.counters.requests.Add(1);s:=&statusWriter{ResponseWriter:w};h.ServeHTTP(s,r);if s.code>=500{e.counters.errors.Add(1)};name:=r.Pattern;if name==""{name="HTTP unmatched"};e.traces.record(name,"",2,start,s.code>=500)})
}
func(e *enterprise) opsRoutes(m *http.ServeMux){
 m.HandleFunc("GET /healthz",func(w http.ResponseWriter,r *http.Request){w.Header().Set("Cache-Control","no-store");jsonResponse(w,200,map[string]string{"status":"ok"})})
 m.HandleFunc("GET /readyz",func(w http.ResponseWriter,r *http.Request){
  w.Header().Set("Cache-Control","no-store");ctx,cancel:=context.WithTimeout(r.Context(),2*time.Second);defer cancel()
  if e.db.PingContext(ctx)!=nil{apiError(w,503,"Not ready");return}
  var version bool;if err:=e.db.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_schema_version WHERE version=12)").Scan(&version);err!=nil||!version{apiError(w,503,"Not ready");return}
  jsonResponse(w,200,map[string]string{"status":"ready"})
 })
 m.HandleFunc("GET /ops/metrics",func(w http.ResponseWriter,r *http.Request){
  if e.deploy.opsToken==""||subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")),[]byte("Bearer "+e.deploy.opsToken))!=1{apiError(w,404,"Not found");return}
  ctx,cancel:=context.WithTimeout(r.Context(),3*time.Second);defer cancel()
  var missions,tools,schedules int64
  if err:=e.db.QueryRowContext(ctx,"SELECT (SELECT count(*) FROM ac_tasks WHERE status='queued'),(SELECT count(*) FROM ac_tool_calls WHERE status='queued'),(SELECT count(*) FROM ac_schedules WHERE enabled AND next_run<=now())").Scan(&missions,&tools,&schedules);err!=nil{apiError(w,503,"Metrics unavailable");return}
  w.Header().Set("Cache-Control","no-store");w.Header().Set("Content-Type","text/plain; version=0.0.4")
  if e.traces!=nil{fmt.Fprintf(w,"agentcorp_trace_dropped_total %d\n",e.traces.dropped.Load())}
 fmt.Fprintf(w,"agentcorp_http_requests_total %d\nagentcorp_http_errors_total %d\nagentcorp_model_credit_denials_total %d\nagentcorp_tool_credit_denials_total %d\nagentcorp_missions_queued %d\nagentcorp_tools_queued %d\nagentcorp_schedules_due %d\n",e.counters.requests.Load(),e.counters.errors.Load(),e.counters.modelDenied.Load(),e.counters.toolDenied.Load(),missions,tools,schedules)
 })
}
func(e *enterprise) maintenanceWorker(ctx context.Context){
 ticker:=time.NewTicker(time.Minute);defer ticker.Stop()
 for{
  call,cancel:=context.WithTimeout(ctx,10*time.Second)
  _,_=e.db.ExecContext(call,"DELETE FROM ac_rate_windows WHERE bucket<floor(extract(epoch FROM now())/60)::bigint-5")
  _,_=e.db.ExecContext(call,"DELETE FROM ac_sessions WHERE expires_at<=now()")
  _,_=e.db.ExecContext(call,"UPDATE ac_usage_ledger SET status='uncertain' WHERE status='reserved' AND created_at<now()-interval '15 minutes'")
  cancel()
  select{case <-ctx.Done():return;case <-ticker.C:}
 }
}
var errCredits=errors.New("Execution credits unavailable or entitlement inactive")
func(e *enterprise) reserveCredit(ctx context.Context,company,kind,reference string)(string,error){return e.reservePricedCredit(ctx,company,kind,reference,0)}
func(e *enterprise) reservePricedCredit(ctx context.Context,company,kind,reference string,cost int64)(string,error){
 tx,err:=e.beginWorkerTx(ctx,company);if err!=nil{return "",err};defer tx.Rollback()
 var left int64
 err=tx.QueryRowContext(ctx,"UPDATE ac_entitlements SET credits=credits-1,updated_at=now() WHERE company_id=$1 AND status='active' AND valid_until>now() AND credits>0 RETURNING credits",company).Scan(&left)
 if errors.Is(err,sql.ErrNoRows){return "",errCredits};if err!=nil{return "",err}
 if e.deploy.modelBudget&&(kind=="model"||kind=="mcp"){if err=reserveModelFunds(ctx,tx,company,cost);err!=nil{return "",err}}
 id:=randomID()
 if _,err=tx.ExecContext(ctx,"INSERT INTO ac_usage_ledger(company_id,id,kind,reference,status,reserved_microusd) VALUES($1,$2,$3,$4,'reserved',$5)",company,id,kind,reference,cost);err!=nil{return "",err}
 if err=tx.Commit();err!=nil{return "",err};return id,nil
}
func(e *enterprise) settleCredit(ctx context.Context,company,id string,success bool,tokens int){
 if id==""{return};status:="uncertain";if success{status="succeeded"};if tokens<0||tokens>1000000{tokens=0}
 call,cancel:=context.WithTimeout(context.WithoutCancel(ctx),5*time.Second);defer cancel()
 tx,err:=e.beginWorkerTx(call,company);if err!=nil{return};defer tx.Rollback()
 if _,err=tx.ExecContext(call,"UPDATE ac_usage_ledger SET status=$3,reported_tokens=$4 WHERE company_id=$1 AND id=$2 AND status='reserved'",company,id,status,tokens);err==nil{_ = tx.Commit()}
}
type meteredProvider struct{Provider;e *enterprise;company,provider,model string}
func(p meteredProvider)Run(ctx context.Context,a Agent,goal string,prior []Step)(string,int,error){
 cost,err:=p.e.modelReservation(p.model);if err!=nil{p.e.counters.modelDenied.Add(1);return "",0,err}
 id,err:=p.e.reservePricedCredit(ctx,p.company,"model",p.provider+":"+a.ID,cost)
 if err!=nil{p.e.counters.modelDenied.Add(1);return "",0,err}
 output,tokens,err:=p.Provider.Run(ctx,a,goal,prior)
 p.e.settleCredit(ctx,p.company,id,err==nil,tokens);return output,tokens,err
}
type entitlementGrant struct{Company,Operation,Plan,Status string;Credits int64;Until time.Time}
func(e *enterprise) grantCredits(ctx context.Context,g entitlementGrant)error{
 if !companyID(g.Company)||!validText(g.Operation,3,120)||g.Credits<0||g.Credits>1000000||g.Until.IsZero()||(g.Status!="active"&&g.Status!="suspended")||(g.Plan!="trial"&&g.Plan!="starter"&&g.Plan!="business"&&g.Plan!="enterprise"){return errors.New("Invalid entitlement grant")}
 tx,err:=e.beginBillingTx(ctx);if err!=nil{return err};defer tx.Rollback()
 res,err:=tx.ExecContext(ctx,"INSERT INTO ac_credit_grants(company_id,id,credits,plan,status,valid_until) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING",g.Company,g.Operation,g.Credits,g.Plan,g.Status,g.Until)
 if err!=nil{return err};n,err:=res.RowsAffected();if err!=nil{return err}
 if n==0{
  var same bool
  if err=tx.QueryRowContext(ctx,"SELECT credits=$3 AND plan=$4 AND status=$5 AND valid_until=$6 FROM ac_credit_grants WHERE company_id=$1 AND id=$2",g.Company,g.Operation,g.Credits,g.Plan,g.Status,g.Until).Scan(&same);err!=nil{return err}
  if !same{return errors.New("Operation ID reused with different parameters")};return tx.Commit()
 }
 if _,err=tx.ExecContext(ctx,`INSERT INTO ac_entitlements(company_id,plan,status,credits,valid_until) VALUES($1,$2,$3,$4,$5)
 ON CONFLICT(company_id) DO UPDATE SET plan=EXCLUDED.plan,status=EXCLUDED.status,credits=ac_entitlements.credits+EXCLUDED.credits,valid_until=EXCLUDED.valid_until,updated_at=now()`,g.Company,g.Plan,g.Status,g.Credits,g.Until);err!=nil{return err}
 if err=audit(ctx,tx,identity{company:g.Company},"entitlement.updated",g.Operation);err!=nil{return err};return tx.Commit()
}
func(e *enterprise) billingRoutes(tenant tenantRoute){
 tenant("GET /api/billing","manage",func(w http.ResponseWriter,r *http.Request,i identity)error{
  return e.read(r.Context(),w,`SELECT jsonb_build_object('entitlement',(SELECT jsonb_build_object('plan',plan,'status',status,'credits',credits,'valid_until',valid_until) FROM ac_entitlements WHERE company_id=$1),
 'model_budget',(SELECT jsonb_build_object('remaining_microusd',remaining_microusd,'valid_until',valid_until) FROM ac_model_budgets WHERE company_id=$1), 'model_budget_enforced',$3::boolean,
 'usage',COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY created_at DESC) FROM (SELECT id,kind,reference,status,reported_tokens,reserved_microusd,created_at FROM ac_usage_ledger WHERE company_id=$1 ORDER BY created_at DESC LIMIT 100) x),'[]'),
 'enforced',$2::boolean)`,i.company,e.deploy.credits,e.deploy.modelBudget)
 })
}
func(e *enterprise) provisionTenant(ctx context.Context,email,password,name string)(string,error){
 email=strings.ToLower(strings.TrimSpace(email));if !validEmail(email){return "",errors.New("Invalid email")}
 hash,err:=passwordHash(password);if err!=nil{return "",err}
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return "",err};defer tx.Rollback()
 user:=randomID()
 if _,err=tx.ExecContext(ctx,"INSERT INTO ac_users(id,email,password_hash) VALUES($1,$2,$3)",user,email,hash);err!=nil{return "",err}
 company,err:=createCompany(ctx,tx,user,name);if err!=nil{return "",err}
 if err=tx.Commit();err!=nil{return "",err};return company,nil
}
func runOperator(ctx context.Context,dsn,command string)error{
 e,err:=openEnterprise(ctx,dsn,os.Getenv("AGENTCORP_MASTER_KEY"));if err!=nil{return err};defer e.db.Close()
 e.deploy.rlsRuntime=os.Getenv("AGENTCORP_RLS_RUNTIME")=="1"
 switch command{
 case "provision":
  id,err:=e.provisionTenant(ctx,os.Getenv("AGENTCORP_OPERATOR_EMAIL"),os.Getenv("AGENTCORP_OPERATOR_PASSWORD"),os.Getenv("AGENTCORP_OPERATOR_COMPANY_NAME"))
  if err!=nil{return err};fmt.Println("Company ID:",id);return nil
 case "stripe-bind":
  credits,err:=strconv.ParseInt(os.Getenv("AGENTCORP_OPERATOR_CREDITS"),10,64);if err!=nil{return errors.New("Invalid credits")}
  paid,err:=strconv.ParseInt(os.Getenv("AGENTCORP_STRIPE_MINIMUM_PAID"),10,64);if err!=nil{return errors.New("Invalid invoice minimum")}
  return e.bindStripe(ctx,stripeBinding{Company:os.Getenv("AGENTCORP_OPERATOR_COMPANY_ID"),Subscription:os.Getenv("AGENTCORP_STRIPE_SUBSCRIPTION_ID"),Customer:os.Getenv("AGENTCORP_STRIPE_CUSTOMER_ID"),Price:os.Getenv("AGENTCORP_STRIPE_PRICE_ID"),Plan:os.Getenv("AGENTCORP_OPERATOR_PLAN"),Currency:"usd",Credits:credits,MinimumPaid:paid,Live:os.Getenv("AGENTCORP_STRIPE_LIVE")=="1"})
 case "budget":
 n,err:=strconv.ParseInt(os.Getenv("AGENTCORP_OPERATOR_BUDGET_MICROUSD"),10,64);if err!=nil{return errors.New("Invalid model budget amount")}
 until,err:=time.Parse(time.RFC3339,os.Getenv("AGENTCORP_OPERATOR_VALID_UNTIL"));if err!=nil{return errors.New("Invalid budget expiry")}
 return e.grantModelBudget(ctx,modelBudgetGrant{Company:os.Getenv("AGENTCORP_OPERATOR_COMPANY_ID"),Operation:os.Getenv("AGENTCORP_OPERATOR_OPERATION"),Micros:n,Until:until})
 case "credit":
 if strings.HasPrefix(os.Getenv("AGENTCORP_OPERATOR_OPERATION"),"stripe:"){return errors.New("Reserved Stripe operation prefix")}
  n,err:=strconv.ParseInt(os.Getenv("AGENTCORP_OPERATOR_CREDITS"),10,64);if err!=nil{return errors.New("Invalid credit count")}
  until,err:=time.Parse(time.RFC3339,os.Getenv("AGENTCORP_OPERATOR_VALID_UNTIL"));if err!=nil{return errors.New("Invalid entitlement expiry")}
  return e.grantCredits(ctx,entitlementGrant{Company:os.Getenv("AGENTCORP_OPERATOR_COMPANY_ID"),Operation:os.Getenv("AGENTCORP_OPERATOR_OPERATION"),Plan:os.Getenv("AGENTCORP_OPERATOR_PLAN"),Status:os.Getenv("AGENTCORP_OPERATOR_STATUS"),Credits:n,Until:until})
 default:return errors.New("Unknown operator command")
 }
}
