package main

import (
 "context"
 "testing"
 "time"
)

func enableRuntimeScope(t *testing.T,e *enterprise,ctx context.Context){
 t.Helper()
 if !e.deploy.rlsWorkers{enableWorkerScope(t,e,ctx)}
 for _,role:=range []string{dispatcherRole,identityRole,billingRole}{
  if _,err:=e.db.ExecContext(ctx,"DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='"+role+"') THEN CREATE ROLE "+role+" NOLOGIN NOBYPASSRLS; END IF; END $$");err!=nil{t.Fatal(err)}
 }
 if err:=e.installRuntimePolicies(ctx);err!=nil{t.Fatal(err)}
 e.deploy.rlsRuntime=true
}
func TestRuntimeRolesAndSessionRevocation(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),60*time.Second);defer cancel()
 if !e.deploy.rlsRuntime{enableRuntimeScope(t,e,ctx)}
 client:=enterpriseClient{h:e.handler()}
 owner:=signIn(t,client,"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 otherCompany,err:=e.provisionTenant(ctx,"auth-other@example.test","other-secret-123","Foreign identity");if err!=nil{t.Fatal(err)}
 other:=signIn(t,client,"auth-other@example.test","other-secret-123");other.company=otherCompany
 var uid,otherID string
 if err=e.db.QueryRowContext(ctx,"SELECT id FROM ac_users WHERE email='owner@example.test'").Scan(&uid);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT id FROM ac_users WHERE email='auth-other@example.test'").Scan(&otherID);err!=nil{t.Fatal(err)}
 tx,err:=e.beginIdentityTx(ctx,uid,"","");if err!=nil{t.Fatal(err)}
 var count int
 if err=tx.QueryRowContext(ctx,"SELECT count(id) FROM ac_users").Scan(&count);err!=nil||count!=1{t.Fatalf("unscoped identity query %d %v",count,err)}
 if err=tx.QueryRowContext(ctx,"SELECT count(id) FROM ac_companies").Scan(&count);err!=nil||count!=1{t.Fatalf("company identity scope %d %v",count,err)}
 res,err:=tx.ExecContext(ctx,"UPDATE ac_users SET password_hash='forbidden' WHERE id=$1",otherID)
 if err!=nil{t.Fatal(err)};n,err:=res.RowsAffected();if err!=nil||n!=0{t.Fatal("cross-user password mutation")}
 if _,err=tx.ExecContext(ctx,"INSERT INTO ac_sessions(token_hash,user_id,expires_at) VALUES('forbidden',$1,now()+interval '1 hour')",otherID);err==nil{t.Fatal("cross-user session issuance")}
 tx.Rollback()
 tx,err=e.beginDispatcherTx(ctx);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"SELECT encrypted_key FROM ac_providers");err==nil{t.Fatal("dispatcher read provider key")};tx.Rollback()
 tx,err=e.beginDispatcherTx(ctx);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"SELECT arguments FROM ac_tool_calls");err==nil{t.Fatal("dispatcher read tool payload")};tx.Rollback()
 tx,err=e.beginDispatcherTx(ctx);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"SELECT goal FROM ac_tasks");err==nil{t.Fatal("dispatcher read goal")};tx.Rollback()
 tx,err=e.beginBillingTx(ctx);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"SELECT password_hash FROM ac_users");err==nil{t.Fatal("billing read identity secrets")};tx.Rollback()
 tx,err=e.beginBillingTx(ctx);if err!=nil{t.Fatal(err)}
 if _,err=tx.ExecContext(ctx,"SELECT goal FROM ac_tasks");err==nil{t.Fatal("billing read task payload")};tx.Rollback()
 // Password change must revoke all previously issued sessions for this user,
 // without revoking another user's session.
 second:=signIn(t,client,"owner@example.test","owner-secret-123");second.company=owner.company
 expect(t,owner.call("POST","/api/auth/password",map[string]string{"Current":"wrong-secret-123","Next":"new-secret-123"}),403)
 expect(t,owner.call("POST","/api/auth/password",map[string]string{"Current":"owner-secret-123","Next":"new-secret-123"}),200)
 expect(t,owner.call("GET","/api/companies",nil),401)
 expect(t,second.call("GET","/api/companies",nil),401)
 expect(t,other.call("GET","/api/companies",nil),200)
 renewed:=signIn(t,client,"owner@example.test","new-secret-123")
 expect(t,renewed.call("POST","/api/auth/logout",map[string]string{}),200)
 expect(t,renewed.call("GET","/api/companies",nil),401)
 // No role or auth scope may persist in the pool.
 var role string
 if err=e.db.QueryRowContext(ctx,"SELECT current_user").Scan(&role);err!=nil||role==identityRole||role==dispatcherRole{t.Fatal("runtime role leaked")}
}
