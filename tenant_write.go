package main

import (
 "context"
 "database/sql"
 "errors"
)

const tenantWriter="agentcorp_tenant_writer"

func scopedWriteAction(action string)bool{
 switch action{
 case "department.created","objective.created","objectives.archived","knowledge.created","knowledge.archived","organization.role_changed",
 "task.created","task.approve","task.cancel","agent.created","agent.enabled_changed","provider.created","memory.cleared",
 "meeting.created","decision.delegate","decision.reject","schedule.created","schedule.disabled",
 "mcp.registered","tool.grant_changed","tool.approve","tool.reject","tool.connection_disabled","tool.proposed","compensation.proposed","compensation.saga_proposed":return true
 default:return false
 }
}
func(e *enterprise) installTenantWritePolicies(ctx context.Context)error{
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,"SELECT pg_advisory_xact_lock(42010002)");err!=nil{return err}
 var safe bool
 if err=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname=$1 AND NOT rolsuper AND NOT rolbypassrls AND NOT rolcanlogin AND NOT rolcreaterole AND NOT rolcreatedb AND NOT EXISTS(SELECT 1 FROM pg_auth_members WHERE member=pg_roles.oid))",tenantWriter).Scan(&safe);err!=nil{return err}
 if !safe{return errors.New("Create dedicated NOLOGIN NOBYPASSRLS agentcorp_tenant_writer first")}
 var schema string;if err=tx.QueryRowContext(ctx,"SELECT current_schema()").Scan(&schema);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"GRANT USAGE ON SCHEMA "+quoteSQLIdentifier(schema)+" TO "+tenantWriter);err!=nil{return err}
 company:="current_setting('agentcorp.company_id',true)"
 actor:="current_setting('agentcorp.user_id',true)"
 member:="EXISTS(SELECT 1 FROM ac_memberships m WHERE m.company_id="+company+" AND m.user_id="+actor+" AND m.role IN ('owner','admin'))"
 creator:="EXISTS(SELECT 1 FROM ac_memberships m WHERE m.company_id="+company+" AND m.user_id="+actor+" AND m.role IN ('owner','admin','member'))"
 tables:=map[string]string{
  "ac_memberships":"SELECT",
  "ac_agents":"SELECT, INSERT, UPDATE (enabled)",
  "ac_providers":"SELECT (company_id,id,name,model), INSERT",
  "ac_tasks":"SELECT, INSERT, UPDATE (status,steps,updated_at)",
  "ac_goal_tasks":"SELECT, INSERT",
  "ac_meetings":"SELECT, INSERT",
  "ac_decisions":"SELECT, UPDATE (status,task_id)",
  "ac_schedules":"SELECT, INSERT, UPDATE (enabled,reason)",
  "ac_agent_memory":"SELECT, DELETE",
  "ac_tool_connections":"SELECT (company_id,id,name,kind,alias,endpoint,enabled), INSERT, UPDATE (enabled)",
  "ac_tool_catalog":"SELECT, INSERT, UPDATE (enabled)",
  "ac_tool_grants":"SELECT, INSERT, UPDATE (tool_name), DELETE",
  "ac_tool_calls":"SELECT, INSERT, UPDATE (status,approved_by,updated_at)",
  "ac_compensations":"SELECT, INSERT",
  "ac_departments":"SELECT, INSERT",
  "ac_objectives":"SELECT, INSERT, UPDATE (archived)",
  "ac_knowledge":"SELECT, INSERT, UPDATE (archived)",
  "ac_org_roles":"SELECT, INSERT, UPDATE (agent_id), DELETE",
  "ac_audit":"INSERT",
 }
 // Revoke inherited direct table grants in this schema, including secrets.
 if _,err=tx.ExecContext(ctx,"REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA "+quoteSQLIdentifier(schema)+" FROM "+tenantWriter);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"REVOKE ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA "+quoteSQLIdentifier(schema)+" FROM "+tenantWriter);err!=nil{return err}
 for table,priv:=range tables{
  name:=quoteSQLIdentifier(schema)+"."+quoteSQLIdentifier(table)
  predicate:="company_id="+company+" AND "+member
  if table=="ac_memberships"{predicate="company_id="+company}
  if table=="ac_tasks"||table=="ac_agents"{predicate="company_id="+company+" AND "+creator}
  if table=="ac_audit"{predicate="company_id="+company+" AND "+creator+" AND actor_id="+actor}
  for _,stmt:=range []string{
   "ALTER TABLE "+name+" ENABLE ROW LEVEL SECURITY",
   "DROP POLICY IF EXISTS agentcorp_writer_allow ON "+name,
   "DROP POLICY IF EXISTS agentcorp_writer_scope ON "+name,
   "CREATE POLICY agentcorp_writer_allow ON "+name+" FOR ALL TO "+tenantWriter+" USING (true) WITH CHECK (true)",
   "CREATE POLICY agentcorp_writer_scope ON "+name+" AS RESTRICTIVE FOR ALL TO "+tenantWriter+" USING ("+predicate+") WITH CHECK ("+predicate+")",
   "GRANT "+priv+" ON "+name+" TO "+tenantWriter,
  }{if _,err=tx.ExecContext(ctx,stmt);err!=nil{return err}}
  if table=="ac_tasks"||table=="ac_agents"{
   for _,suffix:=range []string{"insert","update","delete"}{if _,err=tx.ExecContext(ctx,"DROP POLICY IF EXISTS agentcorp_writer_"+suffix+" ON "+name);err!=nil{return err}}
   insert:=member
   if table=="ac_tasks"{insert=creator+" AND created_by="+actor+" AND status='awaiting_approval'"}
   for _,stmt:=range []string{
    "CREATE POLICY agentcorp_writer_insert ON "+name+" AS RESTRICTIVE FOR INSERT TO "+tenantWriter+" WITH CHECK ("+insert+")",
    "CREATE POLICY agentcorp_writer_update ON "+name+" AS RESTRICTIVE FOR UPDATE TO "+tenantWriter+" USING ("+member+") WITH CHECK ("+member+")",
    "CREATE POLICY agentcorp_writer_delete ON "+name+" AS RESTRICTIVE FOR DELETE TO "+tenantWriter+" USING ("+member+")",
   }{if _,err=tx.ExecContext(ctx,stmt);err!=nil{return err}}
  }
 }
 // The audit identity sequence is the only sequence required by this role.
 if _,err=tx.ExecContext(ctx,"GRANT USAGE ON SEQUENCE "+quoteSQLIdentifier(schema)+".ac_audit_id_seq TO "+tenantWriter);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"SET LOCAL ROLE "+tenantWriter);err!=nil{return errors.New("Runtime cannot assume tenant writer")}
 // Reject unsafe PUBLIC/column-level privileges instead of trusting the DBA setup.
 for _,pair:=range [][2]string{{"ac_users","password_hash"},{"ac_providers","encrypted_key"},{"ac_tool_connections","encrypted_token"}}{
  var unsafe bool
  if err=tx.QueryRowContext(ctx,"SELECT has_column_privilege($1,$2,'SELECT')",quoteSQLIdentifier(schema)+"."+quoteSQLIdentifier(pair[0]),pair[1]).Scan(&unsafe);err!=nil||unsafe{return errors.New("Tenant writer has unsafe secret access")}
 }
 for _,table:=range []string{"ac_users","ac_entitlements","ac_memberships","ac_sessions","ac_usage_ledger","ac_model_budgets","ac_stripe_bindings","ac_stripe_invoices"}{
  var unsafe bool
  if err=tx.QueryRowContext(ctx,"SELECT has_table_privilege($1,'INSERT,UPDATE,DELETE,TRUNCATE') OR has_any_column_privilege($1,'INSERT,UPDATE')",quoteSQLIdentifier(schema)+"."+quoteSQLIdentifier(table)).Scan(&unsafe);err!=nil||unsafe{return errors.New("Tenant writer has unsafe mutation access")}
 }
 if _,err=tx.ExecContext(ctx,"RESET ROLE");err!=nil{return err};return tx.Commit()
}
func adoptTenantWriter(ctx context.Context,tx *sql.Tx,i identity)error{
 if !allowed(i.role,"create"){return reject(403,"Write permission required")}
 if _,err:=tx.ExecContext(ctx,"SET LOCAL ROLE "+tenantWriter);err!=nil{return err}
 _,err:=tx.ExecContext(ctx,"SELECT set_config('agentcorp.company_id',$1,true),set_config('agentcorp.user_id',$2,true)",i.company,i.user)
 return err
}
