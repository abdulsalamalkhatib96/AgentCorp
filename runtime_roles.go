package main

import (
 "context"
 "database/sql"
 "errors"
)

const dispatcherRole="agentcorp_dispatcher"
const identityRole="agentcorp_identity"
const billingRole="agentcorp_billing"

func prepareRuntimeRole(ctx context.Context,tx *sql.Tx,schema,role string)error{
 var safe bool
 if err:=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname=$1 AND NOT rolsuper AND NOT rolbypassrls AND NOT rolcanlogin AND NOT rolcreaterole AND NOT rolcreatedb AND NOT EXISTS(SELECT 1 FROM pg_auth_members WHERE member=pg_roles.oid))",role).Scan(&safe);err!=nil{return err}
 if !safe{return errors.New("Missing or unsafe runtime role: "+role)}
 for _,stmt:=range []string{
  "GRANT USAGE ON SCHEMA "+schema+" TO "+role,
  "REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA "+schema+" FROM "+role,
  "REVOKE ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA "+schema+" FROM "+role,
 }{if _,err:=tx.ExecContext(ctx,stmt);err!=nil{return err}}
 return nil
}
func installRolePolicy(ctx context.Context,tx *sql.Tx,name,role,priv,predicate string)error{
 for _,stmt:=range []string{
  "ALTER TABLE "+name+" ENABLE ROW LEVEL SECURITY",
  "DROP POLICY IF EXISTS "+role+"_allow ON "+name,
  "DROP POLICY IF EXISTS "+role+"_scope ON "+name,
  "CREATE POLICY "+role+"_allow ON "+name+" FOR ALL TO "+role+" USING (true) WITH CHECK (true)",
  "CREATE POLICY "+role+"_scope ON "+name+" AS RESTRICTIVE FOR ALL TO "+role+" USING ("+predicate+") WITH CHECK ("+predicate+")",
  "GRANT "+priv+" ON "+name+" TO "+role,
 }{if _,err:=tx.ExecContext(ctx,stmt);err!=nil{return err}}
 return nil
}
func denyTableAccess(ctx context.Context,tx *sql.Tx,schema string,tables []string)error{
 for _,table:=range tables{
  var unsafe bool
  if err:=tx.QueryRowContext(ctx,"SELECT has_table_privilege($1,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE') OR has_any_column_privilege($1,'SELECT,INSERT,UPDATE')",schema+"."+quoteSQLIdentifier(table)).Scan(&unsafe);err!=nil||unsafe{return errors.New("Unsafe runtime role access: "+table)}
 }
 return nil
}
func(e *enterprise) installRuntimePolicies(ctx context.Context)error{
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,"SELECT pg_advisory_xact_lock(42010004)");err!=nil{return err}
 var schema string;if err=tx.QueryRowContext(ctx,"SELECT current_schema()").Scan(&schema);err!=nil{return err}
 schema=quoteSQLIdentifier(schema)
 for _,role:=range []string{dispatcherRole,identityRole,billingRole}{if err=prepareRuntimeRole(ctx,tx,schema,role);err!=nil{return err}}
 // Global dispatch can access queue metadata and steps for lease recovery,
 // not goals, plans, credentials, tool arguments or tool results.
 dispatch:=map[string]string{
  "ac_tasks":"SELECT (company_id,id,status,steps,created_at,updated_at,lease_token,lease_until), UPDATE (status,steps,error,updated_at,lease_token,lease_until)",
  "ac_tool_calls":"SELECT (company_id,id,status,created_at,updated_at,lease_token,lease_until,tool_name,connection_id,task_id,node_id), UPDATE (status,error,updated_at,lease_token,lease_until)",
  "ac_schedules":"SELECT (company_id,id,enabled,next_run,runs,max_runs), UPDATE (next_run)",
  "ac_compensations":"SELECT (company_id,inverse_id,saga_task_id,saga_position)",
  "ac_audit":"INSERT (company_id,action,target_id)",
 }
 for table,priv:=range dispatch{if err=installRolePolicy(ctx,tx,schema+"."+quoteSQLIdentifier(table),dispatcherRole,priv,"true");err!=nil{return err}}
 if _,err=tx.ExecContext(ctx,"GRANT USAGE ON SEQUENCE "+schema+".ac_audit_id_seq TO "+dispatcherRole);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+dispatcherRole);err!=nil{return err}
 if err=denyTableAccess(ctx,tx,schema,[]string{"ac_users","ac_sessions","ac_providers","ac_tool_connections","ac_entitlements","ac_model_budgets","ac_stripe_bindings","ac_knowledge","ac_memberships"});err!=nil{return err}
 for _,pair:=range [][2]string{{"ac_tasks","goal"},{"ac_tasks","plan"},{"ac_tool_calls","arguments"},{"ac_tool_calls","result"}}{
  var unsafe bool;if err=tx.QueryRowContext(ctx,"SELECT has_column_privilege($1,$2,'SELECT')",schema+"."+quoteSQLIdentifier(pair[0]),pair[1]).Scan(&unsafe);err!=nil||unsafe{return errors.New("Dispatcher has unsafe payload access")}
 }
 if _,err=tx.ExecContext(ctx,"RESET ROLE");err!=nil{return err}
 user:="current_setting('agentcorp.auth_user',true)"
 email:="current_setting('agentcorp.auth_email',true)"
 token:="current_setting('agentcorp.auth_token',true)"
 identity:=map[string][2]string{
  "ac_users":{"SELECT (id,email,password_hash), UPDATE (password_hash)","id="+user+" OR email="+email},
  "ac_sessions":{"SELECT, INSERT, DELETE","user_id="+user+" OR token_hash="+token},
  "ac_memberships":{"SELECT","user_id="+user},
  "ac_companies":{"SELECT (id,name)","EXISTS(SELECT 1 FROM ac_memberships m WHERE m.company_id=ac_companies.id AND m.user_id="+user+")"},
 }
 for table,c:=range identity{if err=installRolePolicy(ctx,tx,schema+"."+quoteSQLIdentifier(table),identityRole,c[0],c[1]);err!=nil{return err}}
 for _,stmt:=range []string{
  "DROP POLICY IF EXISTS agentcorp_identity_password ON "+schema+".ac_users",
  "CREATE POLICY agentcorp_identity_password ON "+schema+".ac_users AS RESTRICTIVE FOR UPDATE TO "+identityRole+" USING (id="+user+") WITH CHECK (id="+user+")",
  "DROP POLICY IF EXISTS agentcorp_identity_session_insert ON "+schema+".ac_sessions",
  "CREATE POLICY agentcorp_identity_session_insert ON "+schema+".ac_sessions AS RESTRICTIVE FOR INSERT TO "+identityRole+" WITH CHECK (user_id="+user+")",
 }{if _,err=tx.ExecContext(ctx,stmt);err!=nil{return err}}
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+identityRole);err!=nil{return err}
 if err=denyTableAccess(ctx,tx,schema,[]string{"ac_tasks","ac_providers","ac_tool_connections","ac_tool_calls","ac_entitlements","ac_model_budgets","ac_stripe_bindings","ac_knowledge","ac_agent_memory"});err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"RESET ROLE");err!=nil{return err}
 // Payment reconciliation is globally keyed by Stripe identifiers. It must
 // never read workforce data, sessions, model credentials or tool payloads.
 billing:=map[string]string{
  "ac_stripe_bindings":"SELECT, INSERT, UPDATE (closed,paid_through)",
  "ac_stripe_invoices":"SELECT, INSERT",
  "ac_stripe_payment_holds":"SELECT, INSERT",
  "ac_entitlements":"SELECT, INSERT, UPDATE (plan,status,credits,valid_until,updated_at)",
  "ac_credit_grants":"SELECT, INSERT",
  "ac_model_budgets":"SELECT, INSERT, UPDATE (remaining_microusd,valid_until,updated_at)",
  "ac_model_budget_grants":"SELECT, INSERT",
  "ac_audit":"INSERT (company_id,actor_id,action,target_id)",
 }
 for table,priv:=range billing{
  predicate:="true";if table=="ac_audit"{predicate="actor_id IS NULL"}
  if err=installRolePolicy(ctx,tx,schema+"."+quoteSQLIdentifier(table),billingRole,priv,predicate);err!=nil{return err}
 }
 if _,err=tx.ExecContext(ctx,"GRANT USAGE ON SEQUENCE "+schema+".ac_audit_id_seq TO "+billingRole);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+billingRole);err!=nil{return err}
 if err=denyTableAccess(ctx,tx,schema,[]string{"ac_users","ac_sessions","ac_memberships","ac_providers","ac_tool_connections","ac_tool_calls","ac_tasks","ac_knowledge","ac_agent_memory","ac_usage_ledger"});err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"RESET ROLE");err!=nil{return err}
 return tx.Commit()
}
func(e *enterprise) beginBillingTx(ctx context.Context)(*sql.Tx,error){
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return nil,err}
 if e.deploy.rlsRuntime{if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+billingRole);err!=nil{tx.Rollback();return nil,err}}
 return tx,nil
}
func(e *enterprise) beginDispatcherTx(ctx context.Context)(*sql.Tx,error){
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return nil,err}
 if e.deploy.rlsRuntime{if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+dispatcherRole);err!=nil{tx.Rollback();return nil,err}}
 return tx,nil
}
func(e *enterprise) dispatchExec(ctx context.Context,query string)error{
 tx,err:=e.beginDispatcherTx(ctx);if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,query);err!=nil{return err};return tx.Commit()
}
func(e *enterprise) beginIdentityTx(ctx context.Context,user,email,token string)(*sql.Tx,error){
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return nil,err}
 if e.deploy.rlsRuntime{
  if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+identityRole);err!=nil{tx.Rollback();return nil,err}
  if _,err=tx.ExecContext(ctx,"SELECT set_config('agentcorp.auth_user',$1,true),set_config('agentcorp.auth_email',$2,true),set_config('agentcorp.auth_token',$3,true)",user,email,token);err!=nil{tx.Rollback();return nil,err}
 }
 return tx,nil
}
func(e *enterprise) identityUser(ctx context.Context,tx *sql.Tx,user string)error{
 if !e.deploy.rlsRuntime{return nil}
 _,err:=tx.ExecContext(ctx,"SELECT set_config('agentcorp.auth_user',$1,true)",user);return err
}
