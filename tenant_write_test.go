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

func TestScopedMissionAndToolWrites(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second);defer cancel()
 for _,role:=range []string{tenantReader,tenantWriter}{
  if _,err:=e.db.ExecContext(ctx,"DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='"+role+"') THEN CREATE ROLE "+role+" NOLOGIN NOBYPASSRLS; END IF; END $$");err!=nil{t.Fatal(err)}
 }
 if err:=e.installTenantReadPolicies(ctx);err!=nil{t.Fatal(err)}
 if err:=e.installTenantWritePolicies(ctx);err!=nil{t.Fatal(err)}
 e.deploy.rls=true;e.deploy.rlsWrites=true
 owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 w:=owner.call("POST","/api/enterprise/members",map[string]string{"Email":"member-scope@example.test","Password":"member-secret-123","Role":"member"});expect(t,w,201)
 member:=signIn(t,enterpriseClient{h:e.handler()},"member-scope@example.test","member-secret-123");member.company=owner.company
 w=member.call("POST","/api/tasks",map[string]string{"goal":"Scoped member mission"});expect(t,w,201);id:=readResponse[map[string]string](t,w)["id"]
 expect(t,member.call("POST","/api/tasks/"+id+"/approve",map[string]string{}),403)
 var uid string;if err:=e.db.QueryRowContext(ctx,"SELECT user_id FROM ac_memberships WHERE company_id=$1 AND role='member'",owner.company).Scan(&uid);err!=nil{t.Fatal(err)}
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{t.Fatal(err)};defer tx.Rollback()
 if err=adoptTenantWriter(ctx,tx,identity{user:uid,company:owner.company,role:"member"});err!=nil{t.Fatal(err)}
 res,err:=tx.ExecContext(ctx,"UPDATE ac_tasks SET status='queued' WHERE id=$1",id)
 if err==nil{n,_:=res.RowsAffected();if n!=0{t.Fatal("member bypassed task approval at DB")}}
 _=tx.Rollback()
 expect(t,owner.call("POST","/api/tasks/"+id+"/approve",map[string]string{}),201)
 expect(t,owner.call("POST","/api/tasks/"+id+"/cancel",map[string]string{}),201)
 agents:=readResponse[[]struct{ID string;Department string `json:"department_id"`}](t,owner.call("GET","/api/enterprise/agents",nil));agent:=agents[0].ID;dept:=agents[0].Department
 w=owner.call("POST","/api/enterprise/providers",map[string]string{"Name":"Scoped provider","Model":"mock-model","Key":"test-secret-no-call"});expect(t,w,201);provider:=readResponse[map[string]string](t,w)["id"]
 expect(t,owner.call("POST","/api/enterprise/agents",map[string]any{"Name":"Scoped agent","Role":"Engineer","DepartmentID":dept,"ProviderID":provider,"Position":99}),201)
 expect(t,owner.call("POST","/api/company/organization",map[string]string{"scope":dept,"agent_id":agent}),201)
 w=owner.call("POST","/api/company/objectives",map[string]any{"title":"Scoped goal","goal":"Test scoped task","target":1});expect(t,w,201);objective:=readResponse[map[string]string](t,w)["id"]
 expect(t,owner.call("POST","/api/company/delegate",map[string]any{"objective_id":objective,"department_id":dept,"knowledge_ids":[]string{}}),201)
 expect(t,owner.call("POST","/api/enterprise/tools/grants",map[string]any{"AgentID":agent,"ConnectionID":"builtin","Tool":artifactTool,"Enabled":true}),201)
 w=owner.call("POST","/api/enterprise/tools/calls",map[string]any{"agent_id":agent,"request":map[string]any{"connection_id":"builtin","tool":artifactTool,"arguments":map[string]string{"name":"scoped","content":"scope"}}});expect(t,w,201);call:=readResponse[map[string]string](t,w)["id"]
 expect(t,owner.call("POST","/api/enterprise/tools/calls/"+call+"/approve",map[string]string{}),201)
 job,err:=e.claimTool(ctx);if err!=nil{t.Fatal(err)};e.executeTool(ctx,job)
 var status string;if err=e.db.QueryRowContext(ctx,"SELECT status FROM ac_tool_calls WHERE company_id=$1 AND id=$2",owner.company,call).Scan(&status);err!=nil||status!="succeeded"{t.Fatalf("tool %s %v",status,err)}
 other,err:=e.provisionTenant(ctx,"scope-other@example.test","other-secret-123","Other company");if err!=nil{t.Fatal(err)}
 expect(t,owner.call("POST","/api/company/delegate",map[string]any{"objective_id":other,"department_id":dept,"knowledge_ids":[]string{}}),400)
}
