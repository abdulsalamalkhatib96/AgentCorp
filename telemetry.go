package main
import(
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "io"
 "net/http"
 "net/url"
 "os"
 "strconv"
 "sync/atomic"
 "time"
)
type traceSink struct{
 endpoint string
 client *http.Client
 queue chan traceRecord
 dropped atomic.Uint64
}
type traceRecord struct{
 TraceID string `json:"traceId"`
 SpanID string `json:"spanId"`
 Name string `json:"name"`
 Kind int `json:"kind"`
 Start string `json:"startTimeUnixNano"`
 End string `json:"endTimeUnixNano"`
 Status map[string]int `json:"status"`
}
func traceEndpoint(raw string)(string,error){
 if raw==""{return "",nil}
 u,err:=url.Parse(raw)
 if err!=nil||u.Hostname()==""||u.User!=nil||u.RawQuery!=""||u.Fragment!=""||u.Path!="/v1/traces"||u.Opaque!=""{return "",errors.New("Invalid OTLP trace endpoint")}
 if u.Scheme!="https"&&!(u.Scheme=="http"&&(u.Hostname()=="localhost"||u.Hostname()=="127.0.0.1"||u.Hostname()=="::1")){return "",errors.New("OTLP requires HTTPS or loopback HTTP")}
 return u.String(),nil
}
func configuredTraceSink()(*traceSink,error){
 endpoint,err:=traceEndpoint(os.Getenv("AGENTCORP_OTLP_TRACES_ENDPOINT"));if err!=nil||endpoint==""{return nil,err}
 return &traceSink{endpoint:endpoint,client:&http.Client{Timeout:2*time.Second,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}},queue:make(chan traceRecord,256)},nil
}
func(s *traceSink) record(name,correlation string,kind int,start time.Time,failed bool){
 if s==nil{return}
 id:=randomID()
 // Stable correlation across the durable mission/tool lifecycle without
 // including tenant IDs, goal text, prompts, arguments, or result content.
 if correlation!=""{id=digest("agentcorp-trace:"+correlation)}
 status:=0;if failed{status=2}
 r:=traceRecord{TraceID:id[:32],SpanID:randomID()[:16],Name:name,Kind:kind,Start:strconv.FormatInt(start.UnixNano(),10),End:strconv.FormatInt(time.Now().UnixNano(),10),Status:map[string]int{"code":status}}
 select{case s.queue<-r:default:s.dropped.Add(1)}
}
func(s *traceSink) export(ctx context.Context,records []traceRecord)error{
 body,err:=json.Marshal(map[string]any{"resourceSpans":[]any{map[string]any{"resource":map[string]any{"attributes":[]any{map[string]any{"key":"service.name","value":map[string]string{"stringValue":"agentcorp"}}}},"scopeSpans":[]any{map[string]any{"scope":map[string]string{"name":"agentcorp.runtime"},"spans":records}}}}})
 if err!=nil{return err}
 req,err:=http.NewRequestWithContext(ctx,"POST",s.endpoint,bytes.NewReader(body));if err!=nil{return err}
 req.Header.Set("Content-Type","application/json")
 resp,err:=s.client.Do(req);if err!=nil{return err};defer resp.Body.Close()
 if resp.StatusCode!=200{return errors.New("OTLP collector rejected export")}
 raw,err:=io.ReadAll(io.LimitReader(resp.Body,8192));if err!=nil{return err}
 var result struct{PartialSuccess struct{Rejected json.RawMessage `json:"rejectedSpans"`} `json:"partialSuccess"`}
 if len(raw)>0&&json.Unmarshal(raw,&result)!=nil{return errors.New("Invalid collector response")}
 if v:=string(result.PartialSuccess.Rejected);v!=""&&v!="0"&&v!="\"0\""&&v!="null"{return errors.New("Collector partially rejected spans")}
 return nil
}
func(s *traceSink) run(ctx context.Context){
 if s==nil{return}
 ticker:=time.NewTicker(time.Second);defer ticker.Stop()
 batch:=make([]traceRecord,0,32)
 flush:=func(){if len(batch)==0{return};call,cancel:=context.WithTimeout(context.Background(),2*time.Second);defer cancel();if s.export(call,batch)!=nil{s.dropped.Add(uint64(len(batch)))};batch=batch[:0]}
 for{
  select{
  case r:=<-s.queue:batch=append(batch,r);if len(batch)==32{flush()}
  case <-ticker.C:flush()
  case <-ctx.Done():flush();s.dropped.Add(uint64(len(s.queue)));return
  }
 }
}
