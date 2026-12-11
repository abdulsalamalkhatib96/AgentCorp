package main

import (
 "context"
 "database/sql"
 "errors"
 "os"
 "strings"
 "time"
)
const maxBudgetMicros int64=1000000000000
type modelRateCeiling struct{
 MaxInputTokens int64 `json:"max_input_tokens"`
 InputMicrosPerMillion int64 `json:"input_microusd_per_million"`
 OutputMicrosPerMillion int64 `json:"output_microusd_per_million"`
}
func(r modelRateCeiling)reservation()(int64,error){
 if r.MaxInputTokens<1||r.MaxInputTokens>10000000||r.InputMicrosPerMillion<1||r.InputMicrosPerMillion>1000000000||r.OutputMicrosPerMillion<1||r.OutputMicrosPerMillion>1000000000{return 0,errors.New("Invalid model price ceiling")}
 return (r.MaxInputTokens*r.InputMicrosPerMillion+1200*r.OutputMicrosPerMillion+999999)/1000000,nil
}
func loadRateCeilings()(map[string]modelRateCeiling,error){
 var rates map[string]modelRateCeiling
 raw:=os.Getenv("AGENTCORP_MODEL_RATE_CEILINGS")
 if len(raw)==0||len(raw)>32768||decodeStrict([]byte(raw),&rates)!=nil||len(rates)==0||len(rates)>100{return nil,errors.New("Model budget mode requires operator price catalog")}
 for model,r:=range rates{if !validText(model,1,100)||strings.TrimSpace(model)!=model{return nil,errors.New("Invalid model ID")};if _,err:=r.reservation();err!=nil{return nil,err}}
 return rates,nil
}
var errModelBudget=errors.New("Model cost reservation unavailable")
func(e *enterprise) modelReservation(model string)(int64,error){
 if !e.deploy.modelBudget{return 0,nil}
 r,ok:=e.deploy.modelRates[model];if !ok{return 0,errModelBudget};return r.reservation()
}
func reserveModelFunds(ctx context.Context,tx *sql.Tx,company string,cost int64)error{
 if cost<1||cost>maxBudgetMicros{return errModelBudget}
 var left int64
 err:=tx.QueryRowContext(ctx,"UPDATE ac_model_budgets SET remaining_microusd=remaining_microusd-$2,updated_at=now() WHERE company_id=$1 AND valid_until>now() AND remaining_microusd>=$2 RETURNING remaining_microusd",company,cost).Scan(&left)
 if errors.Is(err,sql.ErrNoRows){return errModelBudget};return err
}
type modelBudgetGrant struct{Company,Operation string;Micros int64;Until time.Time}
func(e *enterprise) grantModelBudget(ctx context.Context,g modelBudgetGrant)error{
 if !companyID(g.Company)||!validText(g.Operation,3,120)||g.Micros<0||g.Micros>maxBudgetMicros||g.Until.IsZero(){return errors.New("Invalid model budget grant")}
 tx,err:=e.beginBillingTx(ctx);if err!=nil{return err};defer tx.Rollback()
 res,err:=tx.ExecContext(ctx,"INSERT INTO ac_model_budget_grants(company_id,id,microusd,valid_until) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",g.Company,g.Operation,g.Micros,g.Until)
 if err!=nil{return err};n,err:=res.RowsAffected();if err!=nil{return err}
 if n==0{var same bool;if err=tx.QueryRowContext(ctx,"SELECT microusd=$3 AND valid_until=$4 FROM ac_model_budget_grants WHERE company_id=$1 AND id=$2",g.Company,g.Operation,g.Micros,g.Until).Scan(&same);err!=nil{return err};if !same{return errors.New("Budget operation reused with different parameters")};return tx.Commit()}
 if _,err=tx.ExecContext(ctx,`INSERT INTO ac_model_budgets(company_id,remaining_microusd,valid_until) VALUES($1,$2,$3)
 ON CONFLICT(company_id) DO UPDATE SET remaining_microusd=ac_model_budgets.remaining_microusd+EXCLUDED.remaining_microusd,valid_until=EXCLUDED.valid_until,updated_at=now()`,g.Company,g.Micros,g.Until);err!=nil{return err}
 if err=audit(ctx,tx,identity{company:g.Company},"model_budget.granted",g.Operation);err!=nil{return err};return tx.Commit()
}

func loadMCPCeilings()(map[string]map[string]int64,error){
 raw:=os.Getenv("AGENTCORP_MCP_COST_CEILINGS")
 if raw==""{return map[string]map[string]int64{},nil}
 var rates map[string]map[string]int64
 if len(raw)>32768||decodeStrict([]byte(raw),&rates)!=nil||rates==nil||len(rates)>64{return nil,errors.New("Invalid MCP cost ceilings")}
 for alias,entries:=range rates{
  if !validText(alias,1,100)||strings.TrimSpace(alias)!=alias||len(entries)>256{return nil,errors.New("Invalid MCP price alias")}
  for tool,cost:=range entries{if !validText(tool,1,128)||cost<1||cost>maxBudgetMicros{return nil,errors.New("Invalid MCP tool cost ceiling")}}
 }
 return rates,nil
}
func(e *enterprise) mcpReservation(alias,tool string)(int64,error){
 if !e.deploy.modelBudget{return 0,nil}
 cost,ok:=e.deploy.mcpRates[alias][tool];if !ok||cost<1||cost>maxBudgetMicros{return 0,errModelBudget};return cost,nil
}
