package main

import (
 "context"
 "testing"
 "time"
)

func enableWorkerScope(t *testing.T,e *enterprise,ctx context.Context){
 t.Helper()
 if _,err:=e.db.ExecContext(ctx,"DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='agentcorp_tenant_worker') THEN CREATE ROLE agentcorp_tenant_worker NOLOGIN NOBYPASSRLS; END IF; END $$");err!=nil{t.Fatal(err)}
 if err:=e.installTenantWorkerPolicies(ctx);err!=nil{t.Fatal(err)}
 e.deploy.rlsWorkers=true
}
func TestTenantWorkerIsolation(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second);defer cancel()
 if !e.deploy.rlsWorkers{enableWorkerScope(t,e,ctx)}
 owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 foreign,err:=e.provisionTenant(ctx,"worker-other@example.test","other-secret-123","Other tenant");if err!=nil{t.Fatal(err)}
 w:=owner.call("POST","/api/enterprise/providers",map[string]string{"Name":"Worker test","Model":"test-model","Key":"test-secret-not-sent"});expect(t,w,201)
 provider:=readResponse[map[string]string](t,w)["id"]
 if _,err=e.provider(ctx,owner.company,provider);err!=nil{t.Fatal(err)}
 tx,err:=e.beginWorkerTx(ctx,foreign);if err!=nil{t.Fatal(err)}
 var count int
 if err=tx.QueryRowContext(ctx,"SELECT count(id) FROM ac_providers WHERE id=$1",provider).Scan(&count);err!=nil||count!=0{t.Fatalf("foreign provider visible %d %v",count,err)}
 if err=tx.QueryRowContext(ctx,"SELECT count(*) FROM ac_agents").Scan(&count);err!=nil||count!=4{t.Fatalf("unfiltered worker scope %d %v",count,err)}
 if _,err=tx.ExecContext(ctx,"INSERT INTO ac_agent_memory(company_id,agent_id,task_id,node_id,content) VALUES($1,'wrong','wrong','wrong','wrong')",owner.company);err==nil{t.Fatal("cross-company insertion allowed")}
 tx.Rollback()
 tx,err=e.beginWorkerTx(ctx,owner.company);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"SELECT password_hash FROM ac_users");err==nil{t.Fatal("worker read password hashes")}
 tx.Rollback()
 tx,err=e.beginWorkerTx(ctx,owner.company);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"UPDATE ac_entitlements SET status='active'");err==nil{t.Fatal("worker changed subscription status")}
 tx.Rollback()
 tx,err=e.beginWorkerTx(ctx,owner.company);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"UPDATE ac_memberships SET role='owner'");err==nil{t.Fatal("worker changed membership")}
 tx.Rollback()
 var role string
 if err=e.db.QueryRowContext(ctx,"SELECT current_user").Scan(&role);err!=nil||role==tenantWorker{t.Fatal("worker role leaked to pool")}
}
