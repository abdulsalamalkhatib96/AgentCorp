package main

import (
 "context"
 "database/sql"
 "errors"
)

const tenantWorker="agentcorp_tenant_worker"

// The dispatcher still claims globally with the runtime account. Once the
// company is known, work runs with a restricted transaction-local role.
func(e *enterprise) installTenantWorkerPolicies(ctx context.Context)error{
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,"SELECT pg_advisory_xact_lock(42010003)");err!=nil{return err}
 var safe bool
 if err=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname=$1 AND NOT rolsuper AND NOT rolbypassrls AND NOT rolcanlogin AND NOT rolcreaterole AND NOT rolcreatedb AND NOT EXISTS(SELECT 1 FROM pg_auth_members WHERE member=pg_roles.oid))",tenantWorker).Scan(&safe);err!=nil{return err}
 if !safe{return errors.New("Create dedicated NOLOGIN NOBYPASSRLS agentcorp_tenant_worker first")}
 var schema string;if err=tx.QueryRowContext(ctx,"SELECT current_schema()").Scan(&schema);err!=nil{return err}
 quoted:=quoteSQLIdentifier(schema)
 for _,stmt:=range []string{
  "GRANT USAGE ON SCHEMA "+quoted+" TO "+tenantWorker,
  "REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA "+quoted+" FROM "+tenantWorker,
  "REVOKE ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA "+quoted+" FROM "+tenantWorker,
 }{if _,err=tx.ExecContext(ctx,stmt);err!=nil{return err}}
 // UPDATE(company_id) permits row locks without granting mutations of
 // authorization/metadata columns. RLS rejects any change of company_id.
 tables:=map[string]string{
  "ac_memberships":"SELECT, UPDATE (company_id)",
  "ac_agents":"SELECT, UPDATE (company_id)",
  "ac_departments":"SELECT",
  "ac_org_roles":"SELECT, UPDATE (company_id)",
  "ac_objectives":"SELECT, UPDATE (company_id)",
  "ac_knowledge":"SELECT, UPDATE (company_id)",
  "ac_providers":"SELECT (company_id,id,model,encrypted_key)",
  "ac_tasks":"SELECT, INSERT, UPDATE (status,steps,advanced,error,updated_at,lease_token,lease_until)",
  "ac_agent_memory":"SELECT, INSERT, DELETE",
  "ac_goal_tasks":"SELECT, INSERT",
  "ac_meetings":"SELECT, UPDATE (minutes)",
  "ac_decisions":"INSERT",
  "ac_schedules":"SELECT, UPDATE (enabled,reason,runs,next_run)",
  "ac_schedule_runs":"SELECT, INSERT",
  "ac_tool_connections":"SELECT, UPDATE (company_id)",
  "ac_tool_catalog":"SELECT, UPDATE (company_id)",
  "ac_tool_grants":"SELECT, UPDATE (company_id)",
  "ac_tool_calls":"SELECT, INSERT, UPDATE (status,result,error,updated_at,lease_token,lease_until)",
  "ac_artifacts":"INSERT",
  "ac_entitlements":"SELECT, UPDATE (credits,updated_at)",
  "ac_model_budgets":"SELECT, UPDATE (remaining_microusd,updated_at)",
  "ac_usage_ledger":"SELECT, INSERT, UPDATE (status,reported_tokens)",
  "ac_audit":"INSERT",
 }
 company:="current_setting('agentcorp.company_id',true)"
 for table,priv:=range tables{
  name:=quoted+"."+quoteSQLIdentifier(table)
  predicate:="company_id="+company
  if table=="ac_audit"{predicate+=" AND (actor_id IS NULL OR EXISTS(SELECT 1 FROM ac_memberships m WHERE m.company_id="+company+" AND m.user_id=actor_id))"}
  for _,stmt:=range []string{
   "ALTER TABLE "+name+" ENABLE ROW LEVEL SECURITY",
   "DROP POLICY IF EXISTS agentcorp_worker_allow ON "+name,
   "DROP POLICY IF EXISTS agentcorp_worker_scope ON "+name,
   "CREATE POLICY agentcorp_worker_allow ON "+name+" FOR ALL TO "+tenantWorker+" USING (true) WITH CHECK (true)",
   "CREATE POLICY agentcorp_worker_scope ON "+name+" AS RESTRICTIVE FOR ALL TO "+tenantWorker+" USING ("+predicate+") WITH CHECK ("+predicate+")",
   "GRANT "+priv+" ON "+name+" TO "+tenantWorker,
  }{if _,err=tx.ExecContext(ctx,stmt);err!=nil{return err}}
 }
 if _,err=tx.ExecContext(ctx,"GRANT USAGE ON SEQUENCE "+quoted+".ac_audit_id_seq TO "+tenantWorker);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+tenantWorker);err!=nil{return errors.New("Runtime cannot assume tenant worker")}
 for _,table:=range []string{"ac_users","ac_sessions","ac_stripe_bindings","ac_stripe_invoices","ac_stripe_payment_holds","ac_credit_grants","ac_model_budget_grants"}{
  var unsafe bool
  if err=tx.QueryRowContext(ctx,"SELECT has_table_privilege($1,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE') OR has_any_column_privilege($1,'SELECT,INSERT,UPDATE')",quoted+"."+quoteSQLIdentifier(table)).Scan(&unsafe);err!=nil||unsafe{return errors.New("Tenant worker has unsafe identity or billing access")}
 }
 if _,err=tx.ExecContext(ctx,"RESET ROLE");err!=nil{return err};return tx.Commit()
}
func(e *enterprise) adoptWorker(ctx context.Context,tx *sql.Tx,company string)error{
 if !e.deploy.rlsWorkers{return nil}
 if !companyID(company){return errors.New("Invalid worker company scope")}
 if _,err:=tx.ExecContext(ctx,"SET LOCAL ROLE "+tenantWorker);err!=nil{return err}
 _,err:=tx.ExecContext(ctx,"SELECT set_config('agentcorp.company_id',$1,true),set_config('agentcorp.user_id','',true)",company)
 return err
}
func(e *enterprise) beginWorkerTx(ctx context.Context,company string)(*sql.Tx,error){
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return nil,err}
 if err=e.adoptWorker(ctx,tx,company);err!=nil{tx.Rollback();return nil,err}
 return tx,nil
}
func(e *enterprise) scopedDispatch(ctx context.Context,j queuedTool)(toolAccess,error){
 tx,err:=e.beginWorkerTx(ctx,j.Company);if err!=nil{return toolAccess{},err};defer tx.Rollback()
 return e.checkDispatch(ctx,tx,j,false)
}
func(e *enterprise) scopedToolMetadata(ctx context.Context,company,agent,connection,name string)(toolAccess,error){
 tx,err:=e.beginWorkerTx(ctx,company);if err!=nil{return toolAccess{},err};defer tx.Rollback()
 return accessToolMetadata(ctx,tx,company,agent,connection,name,false)
}
