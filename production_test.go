package main

import (
 "context"
 "encoding/json"
 "errors"
 "net/http/httptest"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"
)

type meterFake struct{calls atomic.Int64; fail bool}
func(*meterFake)Mode()string{return "fake"}
func(p *meterFake)Run(context.Context,Agent,string,[]Step)(string,int,error){
 p.calls.Add(1);if p.fail{return "",0,errors.New("unknown provider outcome")};return "model output",17,nil
}
func TestProductionCreditsAndConcurrency(t *testing.T){
 e:=testEnterprise(t);owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 if _,err:=e.reserveCredit(ctx,owner.company,"model","none");!errors.Is(err,errCredits){t.Fatalf("unfunded execution: %v",err)}
 grant:=entitlementGrant{Company:owner.company,Operation:"invoice-001",Plan:"starter",Status:"active",Credits:3,Until:time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)}
 if err:=e.grantCredits(ctx,grant);err!=nil{t.Fatal(err)}
 fake:=&meterFake{};p:=meteredProvider{Provider:fake,e:e,company:owner.company,provider:"mock-provider"}
 var wg sync.WaitGroup;var success,denied atomic.Int64
 for k:=0;k<24;k++{wg.Add(1);go func(){defer wg.Done();_,_,err:=p.Run(ctx,Agent{ID:"employee"},"goal",nil);if err==nil{success.Add(1)}else if errors.Is(err,errCredits){denied.Add(1)}else{t.Errorf("unexpected error: %v",err)}}()}
 wg.Wait()
 if success.Load()!=3||denied.Load()!=21||fake.calls.Load()!=3{t.Fatalf("credit overspend: success=%d denied=%d calls=%d",success.Load(),denied.Load(),fake.calls.Load())}
 var balance,total,tokens int64
 if err:=e.db.QueryRowContext(ctx,"SELECT credits FROM ac_entitlements WHERE company_id=$1",owner.company).Scan(&balance);err!=nil{t.Fatal(err)}
 if err:=e.db.QueryRowContext(ctx,"SELECT count(*),COALESCE(sum(reported_tokens),0) FROM ac_usage_ledger WHERE company_id=$1 AND status='succeeded'",owner.company).Scan(&total,&tokens);err!=nil{t.Fatal(err)}
 if balance!=0||total!=3||tokens!=51{t.Fatalf("ledger mismatch: %d %d %d",balance,total,tokens)}
 if err:=e.grantCredits(ctx,grant);err!=nil{t.Fatal(err)}
 if _,err:=e.reserveCredit(ctx,owner.company,"model","replay");!errors.Is(err,errCredits){t.Fatal("duplicate invoice replenished credits")}
 mismatch:=grant;mismatch.Credits=4;if err:=e.grantCredits(ctx,mismatch);err==nil{t.Fatal("conflicting operation accepted")}
 grant.Operation="invoice-002";grant.Credits=2
 if err:=e.grantCredits(ctx,grant);err!=nil{t.Fatal(err)}
 failing:=&meterFake{fail:true};p.Provider=failing
 if _,_,err:=p.Run(ctx,Agent{ID:"employee"},"goal",nil);err==nil{t.Fatal("expected provider error")}
 if err:=e.db.QueryRowContext(ctx,"SELECT count(*) FROM ac_usage_ledger WHERE company_id=$1 AND status='uncertain'",owner.company).Scan(&total);err!=nil||total!=1{t.Fatalf("unknown reservation lost: %d %v",total,err)}
 grant.Operation="invoice-suspend";grant.Credits=0;grant.Status="suspended"
 if err:=e.grantCredits(ctx,grant);err!=nil{t.Fatal(err)}
 if _,err:=e.reserveCredit(ctx,owner.company,"mcp","suspended");!errors.Is(err,errCredits){t.Fatal("suspended tenant dispatched")}
 grant.Operation="invoice-expired";grant.Status="active";grant.Until=time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
 if err:=e.grantCredits(ctx,grant);err!=nil{t.Fatal(err)}
 if _,err:=e.reserveCredit(ctx,owner.company,"mcp","expired");!errors.Is(err,errCredits){t.Fatal("expired tenant dispatched")}
 e.deploy.credits=true
 w:=owner.call("GET","/api/billing",nil);expect(t,w,200);if !strings.Contains(w.Body.String(),`"enforced":true`){t.Fatal("billing enforcement not exposed")}
}
func TestProductionTenantReadIsolation(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),40*time.Second);defer cancel()
 // CI has a disposable PostgreSQL cluster. The deployment DBA creates this role beforehand.
 if _,err:=e.db.ExecContext(ctx,`DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='agentcorp_tenant_reader') THEN CREATE ROLE agentcorp_tenant_reader NOLOGIN NOBYPASSRLS; END IF; END $$`);err!=nil{t.Fatal(err)}
 if err:=e.installTenantReadPolicies(ctx);err!=nil{t.Fatal(err)};e.deploy.rls=true
 owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 foreign,err:=e.provisionTenant(ctx,"foreign@example.test","foreign-secret-123","Foreign private company");if err!=nil{t.Fatal(err)}
 var uid string;if err=e.db.QueryRowContext(ctx,"SELECT user_id FROM ac_memberships WHERE company_id=$1 AND role='owner'",owner.company).Scan(&uid);err!=nil{t.Fatal(err)}
 i:=identity{user:uid,company:owner.company,role:"owner"}
 scoped:=withTenant(ctx,i)
 // Intentionally omit the application WHERE clause to prove database enforcement.
 raw,err:=e.projection(scoped,"SELECT COALESCE(jsonb_agg(id),'[]') FROM ac_companies");if err!=nil{t.Fatal(err)}
 var ids []string;if json.Unmarshal(raw,&ids)!=nil||len(ids)!=1||ids[0]!=owner.company{t.Fatalf("RLS leak: %s",raw)}
 raw,err=e.projection(scoped,"SELECT COALESCE(jsonb_agg(id),'[]') FROM ac_agents");if err!=nil{t.Fatal(err)}
 if json.Unmarshal(raw,&ids)!=nil||len(ids)!=4{t.Fatalf("agent isolation: %s",raw)}
 if _,err=e.projection(scoped,"SELECT COALESCE(jsonb_agg(password_hash),'[]') FROM ac_users");err==nil{t.Fatal("reader accessed password hashes")}
 if _,err=e.projection(scoped,"SELECT COALESCE(jsonb_agg(encrypted_key),'[]') FROM ac_providers");err==nil{t.Fatal("reader accessed provider keys")}
 for _,path:=range []string{"/api/state","/api/office","/api/company","/api/enterprise/tools","/api/enterprise/members","/api/enterprise/providers","/api/billing"}{w:=owner.call("GET",path,nil);expect(t,w,200);if strings.Contains(w.Body.String(),foreign)||strings.Contains(w.Body.String(),"Foreign private company"){t.Fatalf("foreign data in %s",path)}}
 unauthorized:=owner;unauthorized.company=foreign;expect(t,unauthorized.call("GET","/api/office",nil),403)
 i.company=foreign;if _,err=e.projection(withTenant(ctx,i),"SELECT COALESCE(jsonb_agg(id),'[]') FROM ac_companies");err==nil{t.Fatal("forged scoped context accepted")}
 // Pool connection role and settings must be reset after transaction.
 var role string;if err=e.db.QueryRowContext(ctx,"SELECT current_user").Scan(&role);err!=nil||role==tenantReader{t.Fatal("reader role leaked into pool")}
}
func TestProductionSharedRateAndTransport(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 var wg sync.WaitGroup;var allowedCount atomic.Int64
 for k:=0;k<20;k++{wg.Add(1);go func(){defer wg.Done();ok,err:=e.consumeRate(ctx,"concurrent-test",5);if err!=nil{t.Error(err)}else if ok{allowedCount.Add(1)}}()};wg.Wait()
 if allowedCount.Load()!=5{t.Fatalf("shared rate cap: %d",allowedCount.Load())}
 e.deploy=deployment{origin:"https://office.example.test",host:"office.example.test",rate:true,opsToken:strings.Repeat("x",32)}
 h:=e.handler()
 call:=func(method,url,origin,token string)*httptest.ResponseRecorder{
  r:=httptest.NewRequest(method,url,strings.NewReader("{}"));r.Header.Set("Content-Type","application/json");r.Header.Set("Origin",origin);r.Header.Set("Authorization",token);r.RemoteAddr="203.0.113.2:4567";r.Header.Set("X-Forwarded-For","127.0.0.1")
  w:=httptest.NewRecorder();h.ServeHTTP(w,r);return w
 }
 expect(t,call("GET","http://office.example.test/healthz","",""),403)
 expect(t,call("GET","https://evil.example.test/healthz","",""),403)
 w:=call("GET","https://office.example.test/healthz","","");expect(t,w,200)
 if w.Header().Get("Strict-Transport-Security")==""{t.Fatal("HSTS missing")}
 expect(t,call("GET","https://office.example.test/readyz","",""),200)
 expect(t,call("GET","https://office.example.test/office3d.html","",""),200)
 expect(t,call("POST","https://office.example.test/api/auth/login","https://evil.example.test",""),403)
 expect(t,call("GET","https://office.example.test/ops/metrics","",""),404)
 expect(t,call("GET","https://office.example.test/ops/metrics","","Bearer "+strings.Repeat("x",32)),200)
 for k:=0;k<12;k++{expect(t,call("POST","https://office.example.test/api/auth/login",e.deploy.origin,""),401)}
 expect(t,call("POST","https://office.example.test/api/auth/login",e.deploy.origin,""),429)
}
func TestProductionConfigurationFailClosed(t *testing.T){
 for _,key:=range []string{"AGENTCORP_PUBLIC_ORIGIN","AGENTCORP_TLS_CERT","AGENTCORP_TLS_KEY","AGENTCORP_PROCESS","AGENTCORP_OPS_TOKEN","AGENTCORP_ENFORCE_CREDITS","AGENTCORP_RLS_READS","AGENTCORP_SHARED_RATE_LIMIT","AGENTCORP_RLS_WRITES","AGENTCORP_RLS_WORKERS","AGENTCORP_RLS_RUNTIME","AGENTCORP_ENFORCE_MODEL_BUDGET","AGENTCORP_MODEL_RATE_CEILINGS","AGENTCORP_MCP_COST_CEILINGS","AGENTCORP_STRIPE_WEBHOOK_SECRET","AGENTCORP_STRIPE_LIVE"}{t.Setenv(key,"")}
 if _,err:=deploymentFromEnv("postgres://localhost/db?sslmode=disable");err!=nil{t.Fatal(err)}
 t.Setenv("AGENTCORP_PUBLIC_ORIGIN","http://example.test");if _,err:=deploymentFromEnv("postgres://localhost/db?sslmode=verify-full");err==nil{t.Fatal("insecure public origin accepted")}
 t.Setenv("AGENTCORP_PUBLIC_ORIGIN","https://example.test");t.Setenv("AGENTCORP_TLS_CERT","cert");t.Setenv("AGENTCORP_TLS_KEY","key")
 if _,err:=deploymentFromEnv("postgres://localhost/db?sslmode=verify-full");err==nil{t.Fatal("missing safety flags accepted")}
 t.Setenv("AGENTCORP_ENFORCE_CREDITS","1");t.Setenv("AGENTCORP_RLS_READS","1");t.Setenv("AGENTCORP_SHARED_RATE_LIMIT","1")
 if _,err:=deploymentFromEnv("postgres://localhost/db?sslmode=verify-full");err==nil{t.Fatal("incomplete scoped roles accepted")}
 t.Setenv("AGENTCORP_RLS_WRITES","1");t.Setenv("AGENTCORP_RLS_WORKERS","1");t.Setenv("AGENTCORP_RLS_RUNTIME","1");t.Setenv("AGENTCORP_ENFORCE_MODEL_BUDGET","1")
 t.Setenv("AGENTCORP_MODEL_RATE_CEILINGS",`{"test-model":{"max_input_tokens":100000,"input_microusd_per_million":1000000,"output_microusd_per_million":2000000}}`)
 if _,err:=deploymentFromEnv("postgres://localhost/db?sslmode=disable");err==nil{t.Fatal("insecure DB accepted")}
 if d,err:=deploymentFromEnv("postgres://localhost/db?sslmode=verify-full");err!=nil||d.host!="example.test"{t.Fatalf("valid TLS config: %+v %v",d,err)}
}
