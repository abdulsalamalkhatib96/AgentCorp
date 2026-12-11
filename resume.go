package main

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
)

const toolResultType = "tool_result"
const waitingToolStatus = "waiting_tool"

// Versioned migration: unlike the original bootstrap SQL, this only takes the
// table DDL lock once. Stop old binaries before migrating.
func migrateToolResume(ctx context.Context,tx *sql.Tx)error{
 var exists bool
 if err:=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_schema_version WHERE version=7)").Scan(&exists);err!=nil{return err}
 if exists{return nil}
 statements:=[]string{
  "ALTER TABLE ac_tasks DROP CONSTRAINT IF EXISTS ac_tasks_status_check",
  "ALTER TABLE ac_tasks ADD CONSTRAINT ac_tasks_status_check CHECK(status IN ('awaiting_approval','queued','running','waiting_tools','completed','failed','cancelled'))",
  "CREATE INDEX IF NOT EXISTS ac_tasks_waiting_tools ON ac_tasks(company_id,updated_at,id) WHERE status='waiting_tools'",
  "CREATE INDEX IF NOT EXISTS ac_tools_resume ON ac_tool_calls(company_id,task_id,node_id) WHERE task_id IS NOT NULL AND status IN ('succeeded','failed','unknown','rejected')",
  "INSERT INTO ac_schema_version(version) VALUES(7)",
 }
 for _,s:=range statements{if _,err:=tx.ExecContext(ctx,s);err!=nil{return err}};return nil
}

// The proposed call and the suspended checkpoint commit together. No worker
// lease is held across human approval, including across process restarts.
func(e *enterprise) suspendToolMission(ctx context.Context,j enterpriseJob,node graphNode,proposal string)error{
 var request toolRequest
 if err:=decodeStrict([]byte(proposal),&request);err!=nil{return err}
 tx,err:=e.beginWorkerTx(ctx,j.Company);if err!=nil{return err};defer tx.Rollback()
 res,err:=tx.ExecContext(ctx,`UPDATE ac_tasks SET status='waiting_tools',steps=$4::jsonb,advanced=$5::jsonb,updated_at=now(),lease_token=NULL,lease_until=NULL
 WHERE company_id=$1 AND id=$2 AND lease_token=$3 AND status='running' AND lease_until>now()`,j.Company,j.ID,j.Lease,encodeJSON(j.Steps),encodeJSON(j.Advanced))
 if err!=nil{return err};n,err:=res.RowsAffected();if err!=nil{return err};if n!=1{return errors.New("Mission lease lost")}
 id:=randomID()
 if err=e.proposeTool(ctx,tx,identity{company:j.Company},id,node.AgentID,j.ID,node.ID,request);err!=nil{return err}
 if err=audit(ctx,tx,identity{company:j.Company},"tool.proposed",id);err!=nil{return err}
 if err=audit(ctx,tx,identity{company:j.Company},"task.waiting_tools",j.ID);err!=nil{return err}
 return tx.Commit()
}

// Only the reconciliation transaction can mark a graph resumable. A failed,
// rejected or unknown call fails the mission without replay or downstream work.
func(e *enterprise) resumeToolMission(ctx context.Context)(bool,error){
 tx,err:=e.beginDispatcherTx(ctx);if err!=nil{return false,err};defer tx.Rollback()
 var company,id,node,callID,status string
 var stepsRaw,advancedRaw,result []byte
 err=tx.QueryRowContext(ctx,`SELECT t.company_id,t.id,c.node_id,c.id,c.status
 FROM ac_tasks t JOIN ac_tool_calls c ON (c.company_id,c.task_id)=(t.company_id,t.id)
 WHERE t.status='waiting_tools' AND c.status IN ('succeeded','failed','unknown','rejected')
 AND EXISTS(SELECT 1 FROM jsonb_array_elements(t.steps) s WHERE s->>'node'=c.node_id AND s->>'status'='waiting_tool')
 ORDER BY t.updated_at,t.id FOR UPDATE OF t SKIP LOCKED LIMIT 1`).Scan(&company,&id,&node,&callID,&status)
 if errors.Is(err,sql.ErrNoRows){return false,nil};if err!=nil{return false,err}
 if err=e.adoptWorker(ctx,tx,company);err!=nil{return false,err}
 if err=tx.QueryRowContext(ctx,"SELECT t.steps,t.advanced,c.result FROM ac_tasks t JOIN ac_tool_calls c ON c.company_id=t.company_id AND c.task_id=t.id WHERE t.company_id=$1 AND t.id=$2 AND c.id=$3",company,id,callID).Scan(&stepsRaw,&advancedRaw,&result);err!=nil{return false,err}
 var steps []Step;var run advancedRun
 if json.Unmarshal(stepsRaw,&steps)!=nil||json.Unmarshal(advancedRaw,&run)!=nil{return false,errors.New("Invalid suspended workflow")}
 index:=-1;waiting:=0
 for k,s:=range steps{if s.Status==waitingToolStatus{waiting++;if s.Node==node&&s.ArtifactType==toolResultType{index=k}}}
 if index<0||waiting!=1{return false,errors.New("Invalid suspended step")}
 next,message:="queued",""
 // Result is untrusted structured JSON. Never forward raw request arguments.
 if status=="succeeded"&&len(result)>0&&len(result)<=16384&&json.Valid(result){
  steps[index].Status="done";steps[index].Output=string(result)
  run.ResumeReady=true;run.Events=append(run.Events,"tool.resolved:"+node)
 }else{
  next="failed";message="Tool did not return a usable successful result; inspect the tool call before any new attempt"
  steps[index].Status="failed";steps[index].Output=""
  for k:=range steps{if steps[k].Status=="pending"{steps[k].Status="skipped"}}
  run.ResumeReady=false;run.Events=append(run.Events,"tool.stopped:"+node+":"+status)
 }
 if _,err=tx.ExecContext(ctx,"UPDATE ac_tasks SET status=$3,steps=$4::jsonb,advanced=$5::jsonb,error=$6,updated_at=now() WHERE company_id=$1 AND id=$2 AND status='waiting_tools'",company,id,next,encodeJSON(steps),encodeJSON(run),message);err!=nil{return false,err}
 if err=audit(ctx,tx,identity{company:company},"task.tool_reconciled",id);err!=nil{return false,err}
 return true,tx.Commit()
}

func validResumption(j enterpriseJob)error{
 r:=j.Advanced
 if r==nil||!r.ResumeReady||r.Calls<1||r.Calls>r.Options.MaxCalls||!r.Options.Tools{return errors.New("Missing durable resume authorization")}
 if err:=validateGraph(r.Graph,j.Plan,24);err!=nil{return err}
 if len(j.Steps)!=len(r.Graph.Nodes){return errors.New("Step count mismatch")}
 nodes:=map[string]graphNode{};for _,n:=range r.Graph.Nodes{nodes[n.ID]=n}
 seen:=map[string]bool{};resolved:=false
 for _,s:=range j.Steps{
  n,ok:=nodes[s.Node];if !ok||seen[s.Node]||n.AgentID!=s.Agent||n.OutputType!=s.ArtifactType||(s.Status!="pending"&&s.Status!="done"){return fmt.Errorf("Invalid resume step %s",s.Node)}
  seen[s.Node]=true
  if s.Status=="done"&&s.ArtifactType==toolResultType{
   if !json.Valid([]byte(s.Output))||len(s.Output)>16384{return errors.New("Invalid stored tool result")};resolved=true
  }
 }
 if !resolved{return errors.New("No resolved tool checkpoint")}
 return nil
}

// A wave can contain at most one blocking tool node; other independent model
// nodes may run concurrently but no new wave starts until this tool resolves.
func boundedWave(ready []graphNode,limit int)[]graphNode{
 out:=make([]graphNode,0,limit);tool:=false
 for _,n:=range ready{
  if len(out)>=limit{break}
  if n.OutputType==toolResultType{if tool{continue};tool=true}
  out=append(out,n)
 }
 return out
}
