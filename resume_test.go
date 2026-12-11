package main

import (
 "context"
 "encoding/json"
 "strings"
 "sync"
 "testing"
 "time"
)

type resumeFake struct{agent string;calls,planner,downstream int;seen string}
func(*resumeFake)Mode()string{return "fake"}
func(p *resumeFake)Run(_ context.Context,a Agent,goal string,prior []Step)(string,int,error){
 p.calls++
 if strings.HasPrefix(a.Role,"Workflow planner."){
  p.planner++
  return encodeJSON(graphPlan{Nodes:[]graphNode{
   {ID:"prepare",AgentID:p.agent,Instruction:"Prepare report",OutputType:"text"},
   {ID:"write",AgentID:p.agent,Instruction:"Write artifact",OutputType:toolResultType,Inputs:[]graphEdge{{"prepare","text"}}},
   {ID:"review",AgentID:p.agent,Instruction:"Verify returned artifact",OutputType:"text",Inputs:[]graphEdge{{"write",toolResultType}}},
  }}),10,nil
 }
 var input struct{Instruction string}
 if err:=json.Unmarshal([]byte(goal),&input);err!=nil{return "",0,err}
 switch input.Instruction{
 case "Write artifact":return `{"connection_id":"builtin","tool":"workspace.write_artifact","arguments":{"name":"Durable result","content":"Approved payload"}}`,10,nil
 case "Verify returned artifact":p.downstream++;if len(prior)==1{p.seen=prior[0].Output};return "Verified durable tool result",10,nil
 default:return "Prepared content",10,nil
 }
}
func TestDurableToolResume(t *testing.T){
 e:=testEnterprise(t)
 owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 agents:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/enterprise/agents",nil));agent:=agents[0].ID
 expect(t,owner.call("POST","/api/enterprise/tools/grants",map[string]any{"AgentID":agent,"ConnectionID":"builtin","Tool":artifactTool,"Enabled":true}),201)
 ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second);defer cancel()
 create:=func()(string,string,*resumeFake){
  t.Helper()
  w:=owner.call("POST","/api/tasks",map[string]any{"goal":"Create and inspect a report","advanced":map[string]any{"tools":true,"max_calls":5,"parallelism":1}})
  expect(t,w,201);id:=readResponse[map[string]string](t,w)["id"];expect(t,owner.call("POST","/api/tasks/"+id+"/approve",map[string]string{}),201)
  j,err:=e.claim(ctx);if err!=nil||j.ID!=id{t.Fatalf("claim: %v",err)}
  p:=&resumeFake{agent:agent};e.advancedJob(ctx,j,func(context.Context,string,string)(Provider,error){return p,nil})
  var status,call string;var lease *string
  if err=e.db.QueryRowContext(ctx,"SELECT status,lease_token FROM ac_tasks WHERE company_id=$1 AND id=$2",owner.company,id).Scan(&status,&lease);err!=nil||status!="waiting_tools"||lease!=nil{t.Fatalf("not suspended: %s %v %v",status,lease,err)}
  if err=e.db.QueryRowContext(ctx,"SELECT id FROM ac_tool_calls WHERE company_id=$1 AND task_id=$2 AND node_id='write'",owner.company,id).Scan(&call);err!=nil{t.Fatal(err)}
  if p.calls!=3||p.downstream!=0{t.Fatal("downstream ran before approval")}
  return id,call,p
 }
 id,call,p:=create()
 if worked,err:=e.resumeToolMission(ctx);err!=nil||worked{t.Fatal("unapproved call resumed")}
 if _,err:=e.claimTool(ctx);err==nil{t.Fatal("unapproved tool claimed")}
 expect(t,owner.call("POST","/api/enterprise/tools/calls/"+call+"/approve",map[string]string{}),201)
 tool,err:=e.claimTool(ctx);if err!=nil||tool.ID!=call{t.Fatalf("tool claim: %v",err)};e.executeTool(ctx,tool)
 // Two reconciliation workers must not queue the same continuation twice.
 var wg sync.WaitGroup;out:=make(chan bool,2)
 for k:=0;k<2;k++{wg.Add(1);go func(){defer wg.Done();worked,err:=e.resumeToolMission(ctx);if err!=nil{t.Error(err)};out<-worked}()};wg.Wait();close(out)
 count:=0;for v:=range out{if v{count++}};if count!=1{t.Fatalf("resume count %d",count)}
 resumed,err:=e.claim(ctx);if err!=nil||resumed.ID!=id||!resumed.Advanced.ResumeReady{t.Fatalf("resume checkpoint: %v",err)}
 if resumed.Advanced.Calls!=3{t.Fatal("lost attempt count")}
 e.advancedJob(ctx,resumed,func(context.Context,string,string)(Provider,error){return p,nil})
 var status string;var raw []byte
 if err=e.db.QueryRowContext(ctx,"SELECT status,advanced FROM ac_tasks WHERE company_id=$1 AND id=$2",owner.company,id).Scan(&status,&raw);err!=nil{t.Fatal(err)}
 var run advancedRun
 if json.Unmarshal(raw,&run)!=nil||status!="completed"||run.Calls!=4||run.ResumeReady||p.planner!=1||p.calls!=4||p.downstream!=1||!strings.Contains(p.seen,"artifact_id"){t.Fatalf("continuation failed: %s %+v %+v",status,run,p)}
 if worked,err:=e.resumeToolMission(ctx);err!=nil||worked{t.Fatal("completed mission replay")}
 var artifacts int;if err=e.db.QueryRowContext(ctx,"SELECT count(*) FROM ac_artifacts WHERE company_id=$1 AND call_id=$2",owner.company,call).Scan(&artifacts);err!=nil||artifacts!=1{t.Fatal("duplicate side effect")}
 id,call,p=create()
 expect(t,owner.call("POST","/api/enterprise/tools/calls/"+call+"/reject",map[string]string{}),201)
 if worked,err:=e.resumeToolMission(ctx);err!=nil||!worked{t.Fatalf("rejection reconciliation: %v",err)}
 if err=e.db.QueryRowContext(ctx,"SELECT status FROM ac_tasks WHERE company_id=$1 AND id=$2",owner.company,id).Scan(&status);err!=nil||status!="failed"||p.downstream!=0{t.Fatal("rejected tool did not stop DAG")}
 id,call,_=create()
 expect(t,owner.call("POST","/api/tasks/"+id+"/cancel",map[string]string{}),201)
 if err=e.db.QueryRowContext(ctx,"SELECT status FROM ac_tool_calls WHERE company_id=$1 AND id=$2",owner.company,call).Scan(&status);err!=nil||status!="rejected"{t.Fatal("cancellation left an executable proposal")}
 expect(t,owner.call("POST","/api/enterprise/tools/calls/"+call+"/approve",map[string]string{}),409)
}
func TestBlockingWaveAndTypedToolEdges(t *testing.T){
 nodes:=[]graphNode{{ID:"one",OutputType:toolResultType},{ID:"two",OutputType:toolResultType},{ID:"three",OutputType:"text"}}
 wave:=boundedWave(nodes,3);if len(wave)!=2||wave[0].ID!="one"||wave[1].ID!="three"{t.Fatal("multiple blocking tools in one wave")}
 plan:=[]plannedAgent{{Agent:Agent{ID:"a"}}}
 g:=graphPlan{Nodes:[]graphNode{{ID:"call",AgentID:"a",Instruction:"Call tool",OutputType:toolResultType},{ID:"read",AgentID:"a",Instruction:"Read result",OutputType:"text",Inputs:[]graphEdge{{"call",toolResultType}}}}}
 if err:=validateGraph(g,plan,2);err!=nil{t.Fatal(err)}
 g.Nodes[1].Inputs[0].Type="text";if validateGraph(g,plan,2)==nil{t.Fatal("type mismatch accepted")}
}
