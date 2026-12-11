package main
import(
 "context"
 "database/sql"
 "net/http"
)
func migrateSecureExecution(ctx context.Context,tx *sql.Tx)error{
 var exists bool
 if err:=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_schema_version WHERE version=9)").Scan(&exists);err!=nil{return err};if exists{return nil}
 for _,stmt:=range []string{
  "ALTER TABLE ac_usage_ledger DROP CONSTRAINT IF EXISTS ac_usage_ledger_kind_check",
  "ALTER TABLE ac_usage_ledger ADD CONSTRAINT ac_usage_ledger_kind_check CHECK(kind IN ('model','mcp','sandbox'))",
  "INSERT INTO ac_schema_version(version) VALUES(9)",
 }{if _,err:=tx.ExecContext(ctx,stmt);err!=nil{return err}};return nil
}
// An inverse is a separately approved tool call. Success means the inverse
// returned success, not that an external effect was proven reverted.
func(e *enterprise) proposeCompensation(w http.ResponseWriter,r *http.Request,i identity)error{
 var in struct{AgentID string `json:"agent_id"`;Request toolRequest `json:"request"`}
 if err:=decodeBody(w,r,&in);err!=nil{return err}
 original:=r.PathValue("id");id:=randomID();ctx:=r.Context()
 return e.write(ctx,w,i,"compensation.proposed",id,func(tx *sql.Tx)error{
  var state string
  if err:=tx.QueryRowContext(ctx,"SELECT status FROM ac_tool_calls WHERE company_id=$1 AND id=$2 FOR UPDATE",i.company,original).Scan(&state);err!=nil{return err}
  if state!="succeeded"{return reject(409,"Only confirmed successful calls can be compensated; inspect unknown outcomes externally")}
  var exists bool
  if err:=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_compensations WHERE company_id=$1 AND (original_id=$2 OR inverse_id=$2))",i.company,original).Scan(&exists);err!=nil{return err}
  if exists{return reject(409,"Compensation already exists or call is an inverse")}
  if err:=e.proposeTool(ctx,tx,i,id,in.AgentID,"","",in.Request);err!=nil{return err}
  _,err:=tx.ExecContext(ctx,"INSERT INTO ac_compensations(company_id,original_id,inverse_id) VALUES($1,$2,$3)",i.company,original,id)
  return err
 })
}
func(e *enterprise) compensationRoutes(tenant tenantRoute){
 tenant("POST /api/enterprise/tools/compensations/mission/{id}","manage",e.proposeSaga)
 tenant("POST /api/enterprise/tools/compensations/{id}","manage",e.proposeCompensation)
 tenant("GET /api/enterprise/tools/compensations","manage",func(w http.ResponseWriter,r *http.Request,i identity)error{
  return e.read(r.Context(),w,`SELECT COALESCE(jsonb_agg(to_jsonb(x) ORDER BY created_at DESC),'[]') FROM (
 SELECT c.original_id,c.inverse_id,c.created_at,c.saga_task_id,c.saga_position,t.status FROM ac_compensations c JOIN ac_tool_calls t ON (t.company_id,t.id)=(c.company_id,c.inverse_id)
 WHERE c.company_id=$1 ORDER BY c.created_at DESC LIMIT 100) x`,i.company)
 })
}
