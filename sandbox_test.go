package main

import(
 "context"
 "encoding/json"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"
)
type sandboxFake struct{calls atomic.Int64}
func(s *sandboxFake)Run(_ context.Context,id,code string)(sandboxOutput,error){
 s.calls.Add(1);return sandboxOutput{Stdout:"calculated: "+code},nil
}
func TestSandboxPolicy(t *testing.T){
 c:=sandboxConfig{binary:"/usr/bin/docker",socket:"/run/user/1000/docker.sock",image:"python@sha256:"+strings.Repeat("a",64)}
 joined:=strings.Join(c.args("ac-sandbox-"+strings.Repeat("b",64))," ")
 for _,flag:=range []string{"--network=none","--ipc=none","--read-only","--cap-drop=ALL","--security-opt=no-new-privileges:true","--user=65534:65534","--memory=128m","--memory-swap=128m","--cpus=0.5","--pids-limit=32","--pull=never","--log-driver=none","--entrypoint=/usr/local/bin/python3"}{if !strings.Contains(joined,flag){t.Fatal("missing "+flag)}}
 for _,flag:=range []string{"--privileged","--volume","--mount","--network=host","--env","--pid=host"}{if strings.Contains(joined,flag){t.Fatal("unsafe "+flag)}}
 t.Setenv("OPENAI_API_KEY","test-secret-not-forwarded")
 if strings.Contains(strings.Join(c.command(context.Background(),"info").Env," "),"test-secret-not-forwarded"){t.Fatal("secret inherited")}
 w:=&cappedOutput{max:4};n,err:=w.Write([]byte("123456"));if err!=nil||n!=6||string(w.b)!="1234"||!w.truncated{t.Fatal("output limit failed")}
 t.Setenv("AGENTCORP_SANDBOX_ENABLED","1");t.Setenv("AGENTCORP_PROCESS","all")
 if _,err:=sandboxFromEnv();err==nil{t.Fatal("sandbox allowed in HTTP process")}
 t.Setenv("AGENTCORP_PROCESS","worker");t.Setenv("AGENTCORP_SANDBOX_DOCKER","/usr/bin/docker");t.Setenv("AGENTCORP_SANDBOX_SOCKET","/var/run/docker.sock");t.Setenv("AGENTCORP_SANDBOX_IMAGE",c.image)
 if _,err:=sandboxFromEnv();err==nil{t.Fatal("rootful socket accepted")}
 t.Setenv("AGENTCORP_SANDBOX_SOCKET",c.socket);t.Setenv("AGENTCORP_SANDBOX_IMAGE","python:latest")
 if _,err:=sandboxFromEnv();err==nil{t.Fatal("unpinned image accepted")}
 t.Setenv("AGENTCORP_SANDBOX_IMAGE",c.image);if _,err:=sandboxFromEnv();err!=nil{t.Fatal(err)}
}
func TestSandboxAndCompensation(t *testing.T){
 e:=testEnterprise(t);owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 agents:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/enterprise/agents",nil));agent:=agents[0].ID
 ctx,cancel:=context.WithTimeout(context.Background(),40*time.Second);defer cancel()
 base:="/api/enterprise/tools"
 grant:=func(name string){t.Helper();expect(t,owner.call("POST",base+"/grants",map[string]any{"AgentID":agent,"ConnectionID":"builtin","Tool":name,"Enabled":true}),201)}
 request:=func(name string,args any)map[string]any{return map[string]any{"agent_id":agent,"request":map[string]any{"connection_id":"builtin","tool":name,"arguments":args}}}
 create:=func(name string,args any)string{t.Helper();w:=owner.call("POST",base+"/calls",request(name,args));expect(t,w,201);return readResponse[map[string]string](t,w)["id"]}
 approve:=func(id string){t.Helper();expect(t,owner.call("POST",base+"/calls/"+id+"/approve",map[string]string{}),201)}
 run:=func(id string){t.Helper();j,err:=e.claimTool(ctx);if err!=nil||j.ID!=id{t.Fatalf("claim %s %v",j.ID,err)};e.executeTool(ctx,j)}
 grant(sandboxTool);grant(artifactTool)
 id:=create(sandboxTool,map[string]string{"code":"print(6*7)"});approve(id)
 if _,err:=e.claimTool(ctx);err==nil{t.Fatal("ordinary worker claimed sandbox")}
 fake:=&sandboxFake{};e.sandbox=fake
 if err:=e.grantCredits(ctx,entitlementGrant{Company:owner.company,Operation:"sandbox-credits",Plan:"starter",Status:"active",Credits:1,Until:time.Now().UTC().Add(time.Hour)});err!=nil{t.Fatal(err)}
 e.deploy.credits=true;run(id)
 var state string;var result []byte
 if err:=e.db.QueryRowContext(ctx,"SELECT status,result FROM ac_tool_calls WHERE company_id=$1 AND id=$2",owner.company,id).Scan(&state,&result);err!=nil||state!="succeeded"{t.Fatalf("sandbox status %s %v",state,err)}
 var out sandboxOutput;if json.Unmarshal(result,&out)!=nil||!strings.Contains(out.Stdout,"6*7"){t.Fatal("output missing")}
 denied:=create(sandboxTool,map[string]string{"code":"print(1)"});approve(denied);run(denied)
 if fake.calls.Load()!=1{t.Fatal("unfunded sandbox invoked")}
 // Existing tools are reused as explicit inverse calls, never automatic retries.
 orig:=create(artifactTool,map[string]string{"name":"original","content":"original value"});approve(orig);run(orig)
 inverseReq:=request(artifactTool,map[string]string{"name":"correction","content":"operator-selected compensating record"})
 var wg sync.WaitGroup;codes:=make(chan int,2)
 for k:=0;k<2;k++{wg.Add(1);go func(){defer wg.Done();codes<-owner.call("POST",base+"/compensations/"+orig,inverseReq).Code}()};wg.Wait();close(codes)
 counts:=map[int]int{};for code:=range codes{counts[code]++};if counts[201]!=1||counts[409]!=1{t.Fatalf("compensation race %v",counts)}
 var inverse string;if err:=e.db.QueryRowContext(ctx,"SELECT inverse_id FROM ac_compensations WHERE company_id=$1 AND original_id=$2",owner.company,orig).Scan(&inverse);err!=nil{t.Fatal(err)}
 if _,err:=e.claimTool(ctx);err==nil{t.Fatal("unapproved compensation claimed")}
 approve(inverse);run(inverse)
 expect(t,owner.call("GET",base+"/compensations",nil),200)
 expect(t,owner.call("POST",base+"/compensations/"+inverse,inverseReq),409)
 expect(t,owner.call("POST",base+"/compensations/"+denied,inverseReq),409)
 w:=owner.call("POST","/api/companies",map[string]string{"Name":"Other sandbox company"});expect(t,w,201);other:=owner;other.company=readResponse[map[string]string](t,w)["id"]
 expect(t,other.call("POST",base+"/compensations/"+orig,inverseReq),404)
}
