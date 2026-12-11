package main

import (
 "context"
 "encoding/json"
 "strings"
 "sync"
 "testing"
 "time"
)

type meetingFake struct{department string;calls int;seen []int}
func(*meetingFake)Mode()string{return "fake"}
func(p *meetingFake)Run(_ context.Context,a Agent,_ string,prior []Step)(string,int,error){
 p.calls++;p.seen=append(p.seen,len(prior))
 if strings.HasPrefix(a.Role,"Meeting chair."){return encodeJSON(meetingMinutes{Summary:"Participants discussed the objective",Decisions:[]meetingAction{{Title:"Follow-up",Goal:"Review delivery risks",DepartmentID:p.department}}}),100,nil}
 return "Participant contribution",100,nil
}
type scriptedMeetingFake struct{meetingFake}
func(*scriptedMeetingFake)Mode()string{return "demo"}
func TestMeetingMinutesValidation(t *testing.T){
 allowed:=map[string]bool{"dept":true}
 good:=`{"summary":"Consensus with disagreement recorded","decisions":[{"title":"Review risks","goal":"Investigate risks","department_id":"dept"}]}`
 if _,err:=validateMinutes(good,allowed);err!=nil{t.Fatal(err)}
 for _,raw:=range []string{`{}`,`{"summary":"ok","decisions":[{"title":"Action","goal":"Execute","department_id":"foreign"}]}`,`{"summary":"ok","decisions":[],"extra":true}`,good+" {}"}{
  if _,err:=validateMinutes(raw,allowed);err==nil{t.Fatalf("Invalid minutes accepted: %s",raw)}
 }
}
func TestAutonomousCompany(t *testing.T){
 e:=testEnterprise(t);anonymous:=enterpriseClient{h:e.handler()}
 expect(t,anonymous.call("GET","/api/company",nil),401)
 owner:=signIn(t,anonymous,"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 roster:=readResponse[[]struct{ID string;Department string `json:"department_id"`}](t,owner.call("GET","/api/enterprise/agents",nil))
 if len(roster)<3{t.Fatal("seed agents missing")}
 dept:=roster[0].Department;manager:=roster[0].ID
 if dept==""{t.Fatal("department missing")}
 ctx,cancel:=context.WithTimeout(context.Background(),80*time.Second);defer cancel()
 base:="/api/company"
 post:=func(path string,body any,code int)string{t.Helper();w:=owner.call("POST",base+path,body);expect(t,w,code);if code!=201{return ""};return readResponse[map[string]string](t,w)["id"]}
 post("/organization",map[string]string{"scope":"executive","agent_id":manager},201)
 post("/organization",map[string]string{"scope":dept,"agent_id":manager},201)
 goal:=post("/objectives",map[string]any{"title":"Delivery target","goal":"Analyze delivery risk","target":3},201)
 knowledge:=post("/knowledge",map[string]string{"title":"Internal constraints","content":"Private company context marker"},201)
 input:=companyMission{ObjectiveID:goal,DepartmentID:dept,KnowledgeIDs:[]string{knowledge}}
 task:=post("/delegate",input,201)
 var status,taskGoal string;var raw []byte
 if err:=e.db.QueryRowContext(ctx,"SELECT status,goal,advanced FROM ac_tasks WHERE company_id=$1 AND id=$2",owner.company,task).Scan(&status,&taskGoal,&raw);err!=nil{t.Fatal(err)}
 var run advancedRun;if json.Unmarshal(raw,&run)!=nil||run.Options.Planner!=manager||run.Options.Tools||run.Options.Memory||run.Options.MaxCalls!=8||status!="awaiting_approval"||!strings.Contains(taskGoal,"Private company context marker"){t.Fatalf("Invalid delegated mission: %s %+v",status,run)}
 expect(t,owner.call("POST","/api/tasks/"+task+"/approve",map[string]string{}),201)
 j,err:=e.claim(ctx);if err!=nil||j.ID!=task{t.Fatalf("claim %v",err)};e.executeJob(ctx,j)
 // Existing demo provider generates a scripted workflow; KPI counts completion, not verified business success.
 var completed int
 if err=e.db.QueryRowContext(ctx,"SELECT count(*) FROM ac_goal_tasks g JOIN ac_tasks t ON (t.company_id,t.id)=(g.company_id,g.task_id) WHERE g.company_id=$1 AND g.objective_id=$2 AND t.status='completed'",owner.company,goal).Scan(&completed);err!=nil||completed!=1{t.Fatalf("KPI: %d %v",completed,err)}
 // Meetings have durable participant turns, a distinct chair synthesis and explicit approval.
 req:=meetingRequest{Title:"Strategy review",Agenda:"Discuss delivery risks",Chair:manager,Participants:[]string{manager,roster[1].ID,roster[2].ID}}
 meeting:=post("/meetings",req,201)
 var mt string;if err=e.db.QueryRowContext(ctx,"SELECT task_id FROM ac_meetings WHERE company_id=$1 AND id=$2",owner.company,meeting).Scan(&mt);err!=nil{t.Fatal(err)}
 if _,err=e.claim(ctx);err==nil{t.Fatal("unapproved meeting claimed")}
 expect(t,owner.call("POST","/api/tasks/"+mt+"/approve",map[string]string{}),201)
 j,err=e.claim(ctx);if err!=nil||j.Kind!="meeting"||j.ID!=mt{t.Fatalf("meeting claim: %+v %v",j,err)}
 w:=owner.call("GET","/api/office",nil);expect(t,w,200);var office struct{Agents []struct{ID string;Meeting int};Summary map[string]int}
 if json.Unmarshal(w.Body.Bytes(),&office)!=nil||office.Summary["meetings"]!=1{t.Fatal("meeting presence missing")}
 attending:=0;for _,a:=range office.Agents{if a.Meeting>0{attending++}};if attending!=3{t.Fatalf("meeting participants %d",attending)}
 p:=&meetingFake{department:dept}
 e.executeMeeting(ctx,j,func(context.Context,string,string)(Provider,error){return p,nil})
 if p.calls!=4||len(p.seen)!=4||p.seen[3]!=3{t.Fatalf("meeting turns %+v",p.seen)}
 var decision string
 if err=e.db.QueryRowContext(ctx,"SELECT id FROM ac_decisions WHERE company_id=$1 AND meeting_id=$2 AND status='pending'",owner.company,meeting).Scan(&decision);err!=nil{t.Fatal(err)}
 expect(t,owner.call("GET",base+"/meetings/"+meeting,nil),200)
 // Same decision cannot create two follow-up missions.
 codes:=make(chan int,2);var wg sync.WaitGroup
 for k:=0;k<2;k++{wg.Add(1);go func(){defer wg.Done();codes<-owner.call("POST",base+"/decisions/"+decision+"/delegate",map[string]string{}).Code}()};wg.Wait();close(codes)
 seen:=map[int]int{};for c:=range codes{seen[c]++};if seen[201]!=1||seen[409]!=1{t.Fatalf("duplicate delegation: %+v",seen)}
 var follow string
 if err=e.db.QueryRowContext(ctx,"SELECT task_id FROM ac_decisions WHERE company_id=$1 AND id=$2",owner.company,decision).Scan(&follow);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT status,advanced FROM ac_tasks WHERE company_id=$1 AND id=$2",owner.company,follow).Scan(&status,&raw);err!=nil{t.Fatal(err)}
 if json.Unmarshal(raw,&run)!=nil||status!="awaiting_approval"||run.Options.Tools{t.Fatal("decision bypassed approval")}
 // Demo meetings never generate actionable follow-up decisions.
 demoMeeting:=post("/meetings",req,201)
 if err=e.db.QueryRowContext(ctx,"SELECT task_id FROM ac_meetings WHERE company_id=$1 AND id=$2",owner.company,demoMeeting).Scan(&mt);err!=nil{t.Fatal(err)}
 expect(t,owner.call("POST","/api/tasks/"+mt+"/approve",map[string]string{}),201)
 j,err=e.claim(ctx);if err!=nil{t.Fatal(err)};e.executeJob(ctx,j)
 var count int
 if err=e.db.QueryRowContext(ctx,"SELECT count(*) FROM ac_decisions WHERE company_id=$1 AND meeting_id=$2",owner.company,demoMeeting).Scan(&count);err!=nil||count!=0{t.Fatal("demo decision generated")}
 // Schedule occurrences are atomic and cannot overlap; no catch-up burst.
 sched:=post("/schedules",companySchedule{companyMission:input,Title:"Recurring review",IntervalMinutes:60,MaxRuns:2},201)
 errorsCh:=make(chan error,2);for k:=0;k<2;k++{wg.Add(1);go func(){defer wg.Done();_,err:=e.tickSchedule(ctx);errorsCh<-err}()};wg.Wait();close(errorsCh);for err:=range errorsCh{if err!=nil{t.Fatal(err)}}
 var runs int;var scheduled string
 if err=e.db.QueryRowContext(ctx,"SELECT runs FROM ac_schedules WHERE company_id=$1 AND id=$2",owner.company,sched).Scan(&runs);err!=nil||runs!=1{t.Fatalf("schedule duplicate: %d %v",runs,err)}
 if err=e.db.QueryRowContext(ctx,"SELECT task_id FROM ac_schedule_runs WHERE company_id=$1 AND schedule_id=$2",owner.company,sched).Scan(&scheduled);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT status FROM ac_tasks WHERE company_id=$1 AND id=$2",owner.company,scheduled).Scan(&status);err!=nil||status!="awaiting_approval"{t.Fatal("schedule bypassed approval")}
 due:=func(id string){t.Helper();if _,err=e.db.ExecContext(ctx,"UPDATE ac_schedules SET next_run=now()-interval '1 hour' WHERE company_id=$1 AND id=$2",owner.company,id);err!=nil{t.Fatal(err)}}
 due(sched);if worked,err:=e.tickSchedule(ctx);err!=nil||!worked{t.Fatal("overlap tick failed")}
 if err=e.db.QueryRowContext(ctx,"SELECT runs FROM ac_schedules WHERE company_id=$1 AND id=$2",owner.company,sched).Scan(&runs);err!=nil||runs!=1{t.Fatal("overlap created a mission")}
 expect(t,owner.call("POST","/api/tasks/"+scheduled+"/cancel",map[string]string{}),201)
 due(sched);if _,err=e.tickSchedule(ctx);err!=nil{t.Fatal(err)}
 var enabled bool
 if err=e.db.QueryRowContext(ctx,"SELECT runs,enabled FROM ac_schedules WHERE company_id=$1 AND id=$2",owner.company,sched).Scan(&runs,&enabled);err!=nil||runs!=2||enabled{t.Fatal("run cap ignored")}
 auto:=post("/schedules",companySchedule{companyMission:input,Title:"Owner authorized auto",IntervalMinutes:60,MaxRuns:1,AutoQueue:true},201)
 if _,err=e.tickSchedule(ctx);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT t.status,t.advanced FROM ac_schedule_runs r JOIN ac_tasks t ON (t.company_id,t.id)=(r.company_id,r.task_id) WHERE r.company_id=$1 AND r.schedule_id=$2",owner.company,auto).Scan(&status,&raw);err!=nil{t.Fatal(err)}
 if json.Unmarshal(raw,&run)!=nil||status!="queued"||run.Options.Tools||run.Options.Memory{t.Fatal("unsafe auto policy")}
 // Archive referenced knowledge stops future schedule creation.
 pauseID:=post("/schedules",companySchedule{companyMission:input,Title:"Pause on archived source",IntervalMinutes:60,MaxRuns:2},201)
 post("/knowledge/"+knowledge+"/archive",map[string]string{},201)
 if _,err=e.tickSchedule(ctx);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT enabled,runs FROM ac_schedules WHERE company_id=$1 AND id=$2",owner.company,pauseID).Scan(&enabled,&runs);err!=nil||enabled||runs!=0{t.Fatal("archived source was used")}
 post("/delegate",input,400)
 // Cross-company references must not resolve.
 w=owner.call("POST","/api/companies",map[string]string{"Name":"Foreign company"});expect(t,w,201);other:=owner;other.company=readResponse[map[string]string](t,w)["id"]
 expect(t,other.call("POST",base+"/organization",map[string]string{"scope":"executive","agent_id":manager}),400)
 expect(t,other.call("POST",base+"/delegate",input),400)
 expect(t,other.call("GET",base+"/meetings/"+meeting,nil),404)
 expect(t,other.call("POST",base+"/decisions/"+decision+"/delegate",map[string]string{}),404)
 w=other.call("GET",base,nil);expect(t,w,200);if strings.Contains(w.Body.String(),"Private company context marker")||strings.Contains(w.Body.String(),meeting){t.Fatal("company data leaked")}
 // Only an owner may enable automatic model charges, and membership revocation stops existing schedules.
 w=owner.call("POST","/api/enterprise/members",map[string]string{"Email":"company-admin@example.test","Password":"admin-secret-123","Role":"admin"});expect(t,w,201);adminID:=readResponse[map[string]string](t,w)["id"]
 admin:=signIn(t,anonymous,"company-admin@example.test","admin-secret-123");admin.company=owner.company
 clean:=companyMission{ObjectiveID:goal,DepartmentID:dept}
 expect(t,admin.call("POST",base+"/schedules",companySchedule{companyMission:clean,Title:"Unauthorized auto",IntervalMinutes:60,MaxRuns:1,AutoQueue:true}),403)
 w=admin.call("POST",base+"/schedules",companySchedule{companyMission:clean,Title:"Admin schedule",IntervalMinutes:60,MaxRuns:1});expect(t,w,201);revoked:=readResponse[map[string]string](t,w)["id"]
 expect(t,owner.call("POST","/api/enterprise/members/"+adminID+"/role",map[string]string{"Role":"viewer"}),201)
 if _,err=e.tickSchedule(ctx);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT enabled,runs FROM ac_schedules WHERE company_id=$1 AND id=$2",owner.company,revoked).Scan(&enabled,&runs);err!=nil||enabled||runs!=0{t.Fatal("revoked schedule still executed")}
 expect(t,admin.call("GET",base,nil),403)
}
