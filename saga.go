package main

import (
 "context"
 "database/sql"
 "net/http"
)

func migrateSaga(ctx context.Context,tx *sql.Tx)error{
 var exists bool
 if err:=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_schema_version WHERE version=12)").Scan(&exists);err!=nil{return err};if exists{return nil}
 for _,stmt:=range []string{
  "ALTER TABLE ac_compensations ADD COLUMN saga_task_id text",
  "ALTER TABLE ac_compensations ADD COLUMN saga_position integer",
  "ALTER TABLE ac_compensations ADD CONSTRAINT ac_compensation_saga_task FOREIGN KEY(company_id,saga_task_id) REFERENCES ac_tasks(company_id,id)",
  "ALTER TABLE ac_compensations ADD CONSTRAINT ac_compensation_saga_position CHECK ((saga_task_id IS NULL AND saga_position IS NULL) OR (saga_task_id IS NOT NULL AND saga_position BETWEEN 1 AND 24 AND saga_position IS NOT NULL))",
  "CREATE UNIQUE INDEX ac_compensation_saga_order ON ac_compensations(company_id,saga_task_id,saga_position) WHERE saga_task_id IS NOT NULL",
  "INSERT INTO ac_schema_version(version) VALUES(12)",
 }{if _,err:=tx.ExecContext(ctx,stmt);err!=nil{return err}}
 return nil
}
type sagaInverse struct{
 OriginalID string `json:"original_id"`
 AgentID string `json:"agent_id"`
 Request toolRequest `json:"request"`
}

// Only explicit, operator-supplied inverses are used. Unknown side effects
// require external reconciliation rather than an inferred rollback.
func(e *enterprise) proposeSaga(w http.ResponseWriter,r *http.Request,i identity)error{
 var in struct{Inverses []sagaInverse `json:"inverses"`}
 if err:=decodeBody(w,r,&in);err!=nil{return err}
 if len(in.Inverses)<1||len(in.Inverses)>24{return reject(400,"Provide 1–24 exact inverse calls")}
 byOriginal:=map[string]sagaInverse{}
 for _,v:=range in.Inverses{
  if !companyID(v.OriginalID)||!companyID(v.AgentID){return reject(400,"Invalid original or employee")}
  if _,ok:=byOriginal[v.OriginalID];ok{return reject(400,"Duplicate original call")}
  byOriginal[v.OriginalID]=v
 }
 task:=r.PathValue("id");ctx:=r.Context()
 return e.write(ctx,w,i,"compensation.saga_proposed",task,func(tx *sql.Tx)error{
  var state string
  if err:=tx.QueryRowContext(ctx,"SELECT status FROM ac_tasks WHERE company_id=$1 AND id=$2 FOR UPDATE",i.company,task).Scan(&state);err!=nil{return err}
  if state!="failed"&&state!="cancelled"{return reject(409,"Mission must be failed or cancelled")}
  rows,err:=tx.QueryContext(ctx,`SELECT id,status FROM ac_tool_calls WHERE company_id=$1 AND task_id=$2 ORDER BY created_at DESC,id DESC FOR UPDATE`,i.company,task)
  if err!=nil{return err}
  var originals []string
  uncertain:=false
  for rows.Next(){var id,status string;if err=rows.Scan(&id,&status);err!=nil{rows.Close();return err};switch status{
   case "succeeded":originals=append(originals,id)
   case "rejected": // Never dispatched.
   default:uncertain=true
  }}
  err=rows.Err();rows.Close();if err!=nil{return err}
  if uncertain{return reject(409,"Reconcile incomplete or uncertain original calls externally first")}
  if len(originals)!=len(byOriginal){return reject(400,"Exactly one inverse is required for every successful mission tool")}
  for _,original:=range originals{
   if _,ok:=byOriginal[original];!ok{return reject(400,"Inverse does not match a successful mission tool")}
   var exists bool
   if err=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_compensations WHERE company_id=$1 AND (original_id=$2 OR inverse_id=$2))",i.company,original).Scan(&exists);err!=nil{return err}
   if exists{return reject(409,"Mission already has a compensation or inverse")}
  }
  for n,original:=range originals{
   inverse:=byOriginal[original];id:=randomID()
   if err=e.proposeTool(ctx,tx,i,id,inverse.AgentID,"","",inverse.Request);err!=nil{return err}
   if _,err=tx.ExecContext(ctx,"INSERT INTO ac_compensations(company_id,original_id,inverse_id,saga_task_id,saga_position) VALUES($1,$2,$3,$4,$5)",i.company,original,id,task,n+1);err!=nil{return err}
   if err=audit(ctx,tx,i,"compensation.proposed",id);err!=nil{return err}
  }
  return nil
 })
}

const sagaClaimGuard=` AND NOT EXISTS (
 SELECT 1 FROM ac_compensations n JOIN ac_compensations p
 ON p.company_id=n.company_id AND p.saga_task_id=n.saga_task_id AND p.saga_position<n.saga_position
 JOIN ac_tool_calls prior ON (prior.company_id,prior.id)=(p.company_id,p.inverse_id)
 WHERE n.company_id=q.company_id AND n.inverse_id=q.id AND n.saga_task_id IS NOT NULL AND prior.status<>'succeeded'
 )`

// Global maintenance, analogous to expired-lease reconciliation. A failed,
// unknown or rejected inverse blocks all later inverses; no automatic retry.
func(e *enterprise) stopBlockedCompensations(ctx context.Context)error{
 _,err:=e.db.ExecContext(ctx,`WITH stopped AS (
 UPDATE ac_tool_calls q SET status='rejected',error='Earlier compensation did not succeed; inspect saga before further action',updated_at=now()
 WHERE q.status IN ('pending','queued') AND EXISTS (
 SELECT 1 FROM ac_compensations n JOIN ac_compensations p
 ON p.company_id=n.company_id AND p.saga_task_id=n.saga_task_id AND p.saga_position<n.saga_position
 JOIN ac_tool_calls prior ON (prior.company_id,prior.id)=(p.company_id,p.inverse_id)
 WHERE n.company_id=q.company_id AND n.inverse_id=q.id AND n.saga_task_id IS NOT NULL AND prior.status IN ('failed','unknown','rejected'))
 RETURNING q.company_id,q.id)
 INSERT INTO ac_audit(company_id,action,target_id) SELECT company_id,'compensation.blocked',id FROM stopped`)
 return err
}
