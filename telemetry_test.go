package main
import(
 "context"
 "encoding/json"
 "io"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"
)
func TestOTLPExport(t *testing.T){
 received:=make(chan []byte,1)
 srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){if r.URL.Path!="/v1/traces"||r.Header.Get("Content-Type")!="application/json"{t.Error("invalid OTLP request")};b,_:=io.ReadAll(r.Body);received<-b;w.Write([]byte("{}"))}));defer srv.Close()
 t.Setenv("AGENTCORP_OTLP_TRACES_ENDPOINT",srv.URL+"/v1/traces")
 sink,err:=configuredTraceSink();if err!=nil{t.Fatal(err)}
 sink.record("mission.execute","private-id",5,time.Now(),false);sink.record("tool.execute","private-id",5,time.Now(),true)
 first,second:=<-sink.queue,<-sink.queue
 if first.TraceID!=second.TraceID||first.SpanID==second.SpanID||len(first.TraceID)!=32||len(first.SpanID)!=16{t.Fatal("correlation failure")}
 if err=sink.export(context.Background(),[]traceRecord{first,second});err!=nil{t.Fatal(err)}
 b:=<-received;if !json.Valid(b)||strings.Contains(string(b),"private-id")||!strings.Contains(string(b),"resourceSpans"){t.Fatal("invalid or sensitive trace")}
 for k:=0;k<300;k++{sink.record("test","",1,time.Now(),false)};if sink.dropped.Load()!=44{t.Fatal("unbounded trace queue")}
 for _,endpoint:=range []string{"http://example.com/v1/traces","https://user:pass@example.com/v1/traces","https://example.com/other"}{if _,err:=traceEndpoint(endpoint);err==nil{t.Fatal("unsafe endpoint accepted")}}
}
func TestBoundedConcurrentMissionLoad(t *testing.T){
 e:=testEnterprise(t);owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));owner.company=companies[0].ID
 ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second);defer cancel()
 start:=time.Now()
 var ok,full,failed atomic.Int64;var wg sync.WaitGroup
 for k:=0;k<8;k++{wg.Add(1);go func(){defer wg.Done();for i:=0;i<15;i++{w:=owner.call("POST","/api/tasks",map[string]string{"goal":"Concurrent load smoke mission"});switch w.Code{case 201:ok.Add(1);case 409:full.Add(1);default:failed.Add(1);t.Errorf("unexpected load response %d",w.Code)}}}()};wg.Wait()
 if ok.Load()!=100||full.Load()!=20||failed.Load()!=0{t.Fatalf("queue cap failed: %d/%d/%d",ok.Load(),full.Load(),failed.Load())}
 var count int;if err:=e.db.QueryRowContext(ctx,"SELECT count(*) FROM ac_tasks WHERE company_id=$1",owner.company).Scan(&count);err!=nil||count!=100{t.Fatalf("stored load %d %v",count,err)}
 t.Logf("120 concurrent submissions, elapsed %s; smoke test only, not production capacity benchmark",time.Since(start))
}
