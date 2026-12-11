package main
import(
 "context"
 "errors"
 "sync"
 "sync/atomic"
 "testing"
 "time"
)
func TestModelBudgetReservation(t *testing.T){
 rate:=modelRateCeiling{MaxInputTokens:100000,InputMicrosPerMillion:1000000,OutputMicrosPerMillion:2000000}
 cost,err:=rate.reservation();if err!=nil||cost!=102400{t.Fatalf("reservation %d %v",cost,err)}
 e:=testEnterprise(t);owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));company:=companies[0].ID
 e.deploy.modelBudget=true;e.deploy.modelRates=map[string]modelRateCeiling{"pinned-model":rate}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 expiry:=time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
 if err=e.grantCredits(ctx,entitlementGrant{Company:company,Operation:"credits-test",Plan:"business",Status:"active",Credits:20,Until:expiry});err!=nil{t.Fatal(err)}
 grant:=modelBudgetGrant{Company:company,Operation:"budget-test",Micros:2*cost,Until:expiry}
 if err=e.grantModelBudget(ctx,grant);err!=nil{t.Fatal(err)}
 p:=&meterFake{};meter:=meteredProvider{Provider:p,e:e,company:company,provider:"test",model:"pinned-model"}
 var wg sync.WaitGroup;var success,denied atomic.Int64
 for k:=0;k<10;k++{wg.Add(1);go func(){defer wg.Done();_,_,err:=meter.Run(ctx,Agent{ID:"employee"},"goal",nil);if err==nil{success.Add(1)}else if errors.Is(err,errModelBudget){denied.Add(1)}else{t.Error(err)}}()};wg.Wait()
 if success.Load()!=2||denied.Load()!=8||p.calls.Load()!=2{t.Fatal("model budget overspend")}
 var credits,remaining,sum int64
 if err=e.db.QueryRowContext(ctx,"SELECT credits FROM ac_entitlements WHERE company_id=$1",company).Scan(&credits);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT remaining_microusd FROM ac_model_budgets WHERE company_id=$1",company).Scan(&remaining);err!=nil{t.Fatal(err)}
 if err=e.db.QueryRowContext(ctx,"SELECT COALESCE(sum(reserved_microusd),0) FROM ac_usage_ledger WHERE company_id=$1",company).Scan(&sum);err!=nil{t.Fatal(err)}
 if credits!=18||remaining!=0||sum!=2*cost{t.Fatalf("atomic funds mismatch %d %d %d",credits,remaining,sum)}
 if err=e.grantModelBudget(ctx,grant);err!=nil{t.Fatal(err)}
 if _,_,err=meter.Run(ctx,Agent{ID:"employee"},"goal",nil);!errors.Is(err,errModelBudget){t.Fatal("replayed grant replenished funds")}
 meter.model="unpriced-model";if _,_,err=meter.Run(ctx,Agent{ID:"employee"},"goal",nil);!errors.Is(err,errModelBudget){t.Fatal("unpriced model dispatched")}
 e.deploy.mcpRates=map[string]map[string]int64{"approved": {"write": 1000}}
 if _,err=e.mcpReservation("unknown","write");!errors.Is(err,errModelBudget){t.Fatal("unpriced MCP alias accepted")}
 mcpCost,err:=e.mcpReservation("approved","write");if err!=nil||mcpCost!=1000{t.Fatal("MCP cost unavailable")}
 if _,err=e.reservePricedCredit(ctx,company,"mcp","call-1",mcpCost);!errors.Is(err,errModelBudget){t.Fatal("MCP overspent shared cost budget")}
 if err=e.grantModelBudget(ctx,modelBudgetGrant{Company:company,Operation:"mcp-test",Micros:1000,Until:expiry});err!=nil{t.Fatal(err)}
 if _,err=e.reservePricedCredit(ctx,company,"mcp","call-2",mcpCost);err!=nil{t.Fatal(err)}
 if _,err=e.reservePricedCredit(ctx,company,"mcp","call-3",mcpCost);!errors.Is(err,errModelBudget){t.Fatal("MCP reserve exceeded")}
 owner.company=company;expect(t,owner.call("GET","/api/billing",nil),200)
}
