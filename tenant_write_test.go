package main

import(
 "context"
 "testing"
 "time"
)

func TestScopedAdministrativeWrites(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),40*time.Second);defer cancel()
 for _,role:=range []string{tenantReader,tenantWriter}{
  if _,err:=e.db.ExecContext(ctx,"DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='"+role+"') THEN CREATE ROLE "+role+" NOLOGIN NOBYPASSRLS; END IF; END $$");err!=nil{t.Fatal(err)}
 }
 if err:=e.installTenantReadPolicies(ctx);err!=nil{t.Fatal(err)}
 if err:=e.installTenantWritePolicies(ctx);err!=nil{t.Fatal(err)}
 e.deploy.rls=true;e.deploy.rlsWrites=true
 owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 other,err:=e.provisionTenant(ctx,"write-other@example.test","other-secret-123","Other company");if err!=nil{t.Fatal(err)}
 w:=owner.call("POST","/api/company/objectives",map[string]any{"title":"Scoped objective","goal":"Review system design","target":2});expect(t,w,201);objective:=readResponse[map[string]string](t,w)["id"]
 w=owner.call("POST","/api/company/knowledge",map[string]string{"title":"Scoped knowledge","content":"Data"});expect(t,w,201)
 knowledge:=readResponse[map[string]string](t,w)["id"]
 expect(t,owner.call("POST","/api/company/knowledge/"+knowledge+"/archive",map[string]string{}),201)
 expect(t,owner.call("POST","/api/enterprise/departments",map[string]string{"Name":"Scoped department"}),201)
 roster:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/enterprise/agents",nil))
 expect(t,owner.call("POST","/api/company/organization",map[string]string{"scope":"executive","agent_id":roster[0].ID}),201)
 var uid string;if err=e.db.QueryRowContext(ctx,"SELECT user_id FROM ac_memberships WHERE company_id=$1 AND role='owner'",owner.company).Scan(&uid);err!=nil{t.Fatal(err)}
 i:=identity{user:uid,company:owner.company,role:"owner"}
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer tx.Rollback()
 if err=adoptTenantWriter(ctx,tx,i);err!=nil{t.Fatal(err)}
 // Deliberately omit the tenant filter; only the scoped tenant is visible.
 var n int
 if err=tx.QueryRowContext(ctx,"SELECT count(*) FROM ac_departments WHERE company_id=$1",other).Scan(&n);err!=nil||n!=0{t.Fatalf("foreign rows visible: %d %v",n,err)}
 res,err:=tx.ExecContext(ctx,"UPDATE ac_objectives SET archived=true");if err!=nil{t.Fatal(err)}
 if affected,err:=res.RowsAffected();err!=nil||affected!=1{t.Fatalf("unexpected scope: %d %v",affected,err)}
 if _,err=tx.ExecContext(ctx,"INSERT INTO ac_knowledge(company_id,id,title,content) VALUES($1,$2,'Foreign','No')",other,randomID());err==nil{t.Fatal("cross-tenant insertion allowed")}
 _=tx.Rollback()
 expect(t,owner.call("POST","/api/company/objectives/"+objective+"/archive",map[string]string{}),201)
 // Verify role reset and no authorization bypass on unscoped API endpoints.
 var role string;if err=e.db.QueryRowContext(ctx,"SELECT current_user").Scan(&role);err!=nil||role==tenantWriter{t.Fatal("role leaked into pool")}
}
