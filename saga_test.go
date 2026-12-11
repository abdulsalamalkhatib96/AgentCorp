package main

import(
 "context"
 "database/sql"
 "errors"
 "sync"
 "testing"
 "time"
)

func TestReverseOrderSagaCompensation(t *testing.T){
 e:=testEnterprise(t);ctx,cancel:=context.WithTimeout(context.Background(),60*time.Second);defer cancel()
 owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 roster:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/enterprise/agents",nil));agent:=roster[0].ID
 base:="/api/enterprise/tools"
 expect(t,owner.call("POST",base+"/grants",map[string]any{"AgentID":agent,"ConnectionID":"builtin","Tool":artifactTool,"Enabled":true}),201)
 // Also exercise the batch API under the tenant writer role.
 for _,role:=range []string{tenantReader,tenantWriter}{
  if _,err:=e.db.ExecContext(ctx,"DO $$ BEGIN IF NOT EXISTS(SELECT 1 FROM pg_roles WHERE rolname='"+role+"') THEN CREATE ROLE "+role+" NOLOGIN NOBYPASSRLS; END IF; END $$");err!=nil{t.Fatal(err)}
 }
 if err:=e.installTenantReadPolicies(ctx);err!=nil{t.Fatal(err)}
 if err:=e.installTenantWritePolicies(ctx);err!=nil{t.Fatal(err)}
 e.deploy.rls=true;e.deploy.rlsWrites=true
 request:=func(name string)toolRequest{return toolRequest{ConnectionID:"builtin",Tool:artifactTool,Arguments:[]byte(encodeJSON(map[string]string{"name":name,"content":"test compensation fixture"}))}}
 approve:=func(id string){t.Helper();expect(t,owner.call("POST",base+"/calls/"+id+"/approve",map[string]string{}),201)}
 run:=func(id string){t.Helper();j,err:=e.claimTool(ctx);if err!=nil||j.ID!=id{t.Fatalf("claim wanted %s got %s: %v",id,j.ID,err)};e.executeTool(ctx,j)}
 makeMission:=func()(string,[]sagaInverse){
  t.Helper()
  w:=owner.call("POST","/api/tasks",map[string]string{"goal":"Saga integration fixture"});expect(t,w,201)
  task:=readResponse[map[string]string](t,w)["id"]
  inverses:=[]sagaInverse{}
  for k:=0;k<2;k++{
   w=owner.call("POST",base+"/calls",map[string]any{"agent_id":agent,"request":request("original")});expect(t,w,201)
   id:=readResponse[map[string]string](t,w)["id"];approve(id);run(id)
   // Fixtures link confirmed calls to a failed mission, as the durable DAG does.
   if _,err:=e.db.ExecContext(ctx,"UPDATE ac_tool_calls SET task_id=$3,node_id=$4,created_at=now()+$5*interval '1 second' WHERE company_id=$1 AND id=$2 AND status='succeeded'",owner.company,id,task,id,k);err!=nil{t.Fatal(err)}
   inverses=append(inverses,sagaInverse{OriginalID:id,AgentID:agent,Request:request("inverse")})
  }
  if _,err:=e.db.ExecContext(ctx,"UPDATE ac_tasks SET status='failed' WHERE company_id=$1 AND id=$2",owner.company,task);err!=nil{t.Fatal(err)}
  return task,inverses
 }
 status:=func(id string)string{t.Helper();var s string;if err:=e.db.QueryRowContext(ctx,"SELECT status FROM ac_tool_calls WHERE company_id=$1 AND id=$2",owner.company,id).Scan(&s);err!=nil{t.Fatal(err)};return s}
 readOrder:=func(task string,inverses []sagaInverse)[]string{
  t.Helper();rows,err:=e.db.QueryContext(ctx,"SELECT original_id,inverse_id FROM ac_compensations WHERE company_id=$1 AND saga_task_id=$2 ORDER BY saga_position",owner.company,task);if err!=nil{t.Fatal(err)};defer rows.Close()
  var out []string;for rows.Next(){var original,id string;if err=rows.Scan(&original,&id);err!=nil{t.Fatal(err)};if original!=inverses[len(inverses)-len(out)-1].OriginalID{t.Fatal("not reverse order")};out=append(out,id)}
  if err=rows.Err();err!=nil||len(out)!=2{t.Fatalf("order %v %v",out,err)};return out
 }
 task,inv:=makeMission()
 path:=base+"/compensations/mission/"+task
 expect(t,owner.call("POST",path,map[string]any{"inverses":inv[:1]}),400)
 var wg sync.WaitGroup;codes:=make(chan int,2)
 for k:=0;k<2;k++{wg.Add(1);go func(){defer wg.Done();codes<-owner.call("POST",path,map[string]any{"inverses":inv}).Code}()};wg.Wait();close(codes)
 counts:=map[int]int{};for n:=range codes{counts[n]++};if counts[201]!=1||counts[409]!=1{t.Fatalf("saga duplicate %v",counts)}
 ordered:=readOrder(task,inv)
 approve(ordered[1])
 if _,err:=e.claimTool(ctx);!errors.Is(err,sql.ErrNoRows){t.Fatal("later inverse dispatched before predecessor")}
 approve(ordered[0]);run(ordered[0]);if status(ordered[0])!="succeeded"{t.Fatal("first inverse failed")}
 run(ordered[1]);if status(ordered[1])!="succeeded"{t.Fatal("second inverse failed")}
 task,inv=makeMission();path=base+"/compensations/mission/"+task
 expect(t,owner.call("POST",path,map[string]any{"inverses":inv}),201);ordered=readOrder(task,inv)
 approve(ordered[1]);expect(t,owner.call("POST",base+"/calls/"+ordered[0]+"/reject",map[string]string{}),201)
 if err:=e.stopBlockedCompensations(ctx);err!=nil{t.Fatal(err)}
 if status(ordered[1])!="rejected"{t.Fatal("blocked inverse not rejected")}
 if _,err:=e.claimTool(ctx);!errors.Is(err,sql.ErrNoRows){t.Fatal("blocked inverse claimed")}
 task,inv=makeMission()
 if _,err:=e.db.ExecContext(ctx,"UPDATE ac_tool_calls SET status='unknown' WHERE company_id=$1 AND id=$2",owner.company,inv[0].OriginalID);err!=nil{t.Fatal(err)}
 expect(t,owner.call("POST",base+"/compensations/mission/"+task,map[string]any{"inverses":inv[1:]}),409)
 expect(t,owner.call("GET",base+"/compensations",nil),200)
}
