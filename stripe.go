package main

import (
 "context"
 "crypto/hmac"
 "crypto/sha256"
 "database/sql"
 "encoding/hex"
 "encoding/json"
 "errors"
 "io"
 "net/http"
 "regexp"
 "strconv"
 "strings"
 "time"
)

const stripeVersion="2024-10-28.acacia"
var stripeIDPattern=regexp.MustCompile("^[A-Za-z0-9_]{4,120}$")
func stripeID(s,prefix string)bool{return strings.HasPrefix(s,prefix)&&stripeIDPattern.MatchString(s)}
type stripeBinding struct{Company,Subscription,Customer,Price,Plan,Currency string;Credits,MinimumPaid int64;Live bool}
func(e *enterprise) bindStripe(ctx context.Context,b stripeBinding)error{
 if !companyID(b.Company)||!stripeID(b.Subscription,"sub_")||!stripeID(b.Customer,"cus_")||!stripeID(b.Price,"price_")||(b.Plan!="starter"&&b.Plan!="business"&&b.Plan!="enterprise")||b.Currency!="usd"||b.Credits<1||b.Credits>1000000||b.MinimumPaid<1||b.MinimumPaid>1000000000{return errors.New("Invalid Stripe binding")}
 tx,err:=e.beginBillingTx(ctx);if err!=nil{return err};defer tx.Rollback()
 if _,err=tx.ExecContext(ctx,`INSERT INTO ac_stripe_bindings(company_id,subscription_id,customer_id,price_id,plan,currency,credits,minimum_paid,live)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,b.Company,b.Subscription,b.Customer,b.Price,b.Plan,b.Currency,b.Credits,b.MinimumPaid,b.Live);err!=nil{return err}
 if err=audit(ctx,tx,identity{company:b.Company},"stripe.bound",b.Subscription);err!=nil{return err};return tx.Commit()
}
func stripeSignature(raw []byte,header,secret string,now time.Time)bool{
 if len(header)>4096||len(secret)<20{return false}
 var timestamp string;var signatures [][]byte
 for _,part:=range strings.Split(header,","){
  k,v,ok:=strings.Cut(strings.TrimSpace(part),"=");if !ok{continue}
  if k=="t"{if timestamp!=""{return false};timestamp=v}
  if k=="v1"{if b,err:=hex.DecodeString(v);err==nil&&len(b)==sha256.Size{signatures=append(signatures,b)}}
 }
 sec,err:=strconv.ParseInt(timestamp,10,64);if err!=nil||sec<now.Unix()-300||sec>now.Unix()+300{return false}
 mac:=hmac.New(sha256.New,[]byte(secret));mac.Write([]byte(timestamp+"."));mac.Write(raw);want:=mac.Sum(nil)
 for _,sig:=range signatures{if hmac.Equal(sig,want){return true}};return false
}
type stripeEvent struct{
 ID string `json:"id"`
 Type string `json:"type"`
 APIVersion string `json:"api_version"`
 Account string `json:"account"`
 Live bool `json:"livemode"`
 Data struct{Object json.RawMessage `json:"object"`} `json:"data"`
}
type stripeInvoice struct{
 ID string `json:"id"`
 Object string `json:"object"`
 Customer string `json:"customer"`
 Subscription string `json:"subscription"`
 Status string `json:"status"`
 Currency string `json:"currency"`
 Reason string `json:"billing_reason"`
 Paid int64 `json:"amount_paid"`
 Charge string `json:"charge"`
 OutOfBand bool `json:"paid_out_of_band"`
 Live bool `json:"livemode"`
 Lines struct{
  More bool `json:"has_more"`
  Data []struct{
   Type string `json:"type"`
   Subscription string `json:"subscription"`
   Currency string `json:"currency"`
   Proration bool `json:"proration"`
   Quantity int64 `json:"quantity"`
   Amount int64 `json:"amount"`
   Price struct{ID string `json:"id"`} `json:"price"`
   Period struct{Start,End int64} `json:"period"`
  } `json:"data"`
 } `json:"lines"`
}
type stripeSubscription struct{
 ID string `json:"id"`
 Object string `json:"object"`
 Customer string `json:"customer"`
 Status string `json:"status"`
 Live bool `json:"livemode"`
}
func stripeEventObject(raw []byte,live bool)(stripeEvent,error){
 var v stripeEvent
 if json.Unmarshal(raw,&v)!=nil||!stripeID(v.ID,"evt_")||v.APIVersion!=stripeVersion||v.Account!=""||v.Live!=live{return v,errors.New("Unsupported Stripe event version or account")}
 return v,nil
}
func(e *enterprise) stripeApply(ctx context.Context,v stripeEvent)error{
 var invoice stripeInvoice;var deleted stripeSubscription;var subscription,customer string
 switch v.Type{
 case "charge.refunded","charge.dispute.created":return e.stripePaymentHold(ctx,v)
 case "invoice.payment_succeeded":
  if json.Unmarshal(v.Data.Object,&invoice)!=nil||invoice.Object!="invoice"||!stripeID(invoice.ID,"in_")||invoice.Live!=v.Live||invoice.Status!="paid"||invoice.OutOfBand||invoice.Paid<1||!stripeID(invoice.Charge,"ch_")||(invoice.Reason!="subscription_create"&&invoice.Reason!="subscription_cycle")||invoice.Lines.More||len(invoice.Lines.Data)!=1{return reject(422,"Invoice requires manual reconciliation")}
  subscription,customer=invoice.Subscription,invoice.Customer
 case "customer.subscription.deleted":
  if json.Unmarshal(v.Data.Object,&deleted)!=nil||deleted.Object!="subscription"||deleted.Live!=v.Live||deleted.Status!="canceled"{return reject(422,"Cancellation requires manual reconciliation")}
  subscription,customer=deleted.ID,deleted.Customer
 default:return nil
 }
 if !stripeID(subscription,"sub_")||!stripeID(customer,"cus_"){return reject(422,"Unrecognized subscription")}
 tx,err:=e.beginBillingTx(ctx);if err!=nil{return err};defer tx.Rollback()
 if v.Type=="invoice.payment_succeeded"{if err=lockStripeCharge(ctx,tx,v.Live,invoice.Charge);err!=nil{return err}}
 var b stripeBinding;var closed bool;var paidThrough time.Time
 err=tx.QueryRowContext(ctx,`SELECT company_id,customer_id,price_id,plan,currency,credits,minimum_paid,live,closed,paid_through
 FROM ac_stripe_bindings WHERE subscription_id=$1 FOR UPDATE`,subscription).Scan(&b.Company,&b.Customer,&b.Price,&b.Plan,&b.Currency,&b.Credits,&b.MinimumPaid,&b.Live,&closed,&paidThrough)
 if errors.Is(err,sql.ErrNoRows){return reject(409,"Subscription not bound; operator reconciliation required")};if err!=nil{return err}
 if b.Live!=v.Live||b.Customer!=customer{return reject(422,"Stripe binding mismatch")}
 if closed{return tx.Commit()} // A delayed invoice must never reopen a canceled subscription.
 if v.Type=="invoice.payment_succeeded"{var held bool;if err=tx.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM ac_stripe_payment_holds WHERE live=$1 AND charge_id=$2)",v.Live,invoice.Charge).Scan(&held);err!=nil{return err};if held{return suspendStripePayment(ctx,tx,b.Company,v.ID)}}
 if v.Type=="customer.subscription.deleted"{
  if _,err=tx.ExecContext(ctx,"UPDATE ac_stripe_bindings SET closed=true WHERE subscription_id=$1",subscription);err!=nil{return err}
  if _,err=tx.ExecContext(ctx,"UPDATE ac_entitlements SET status='suspended',updated_at=now() WHERE company_id=$1",b.Company);err!=nil{return err}
  if err=audit(ctx,tx,identity{company:b.Company},"stripe.cancelled",subscription);err!=nil{return err};return tx.Commit()
 }
 l:=invoice.Lines.Data[0]
 if invoice.Currency!=b.Currency||invoice.Paid<b.MinimumPaid||l.Currency!=b.Currency||l.Price.ID!=b.Price||l.Subscription!=subscription||l.Type!="subscription"||l.Proration||l.Quantity!=1||l.Amount<b.MinimumPaid||l.Period.Start<=0||l.Period.End<=l.Period.Start||l.Period.End-l.Period.Start>366*86400{return reject(422,"Invoice does not match the approved subscription plan")}
 start,end:=time.Unix(l.Period.Start,0).UTC(),time.Unix(l.Period.End,0).UTC()
 // Do not grant retroactive or overlapping service periods. No catch-up credit.
 if !end.After(time.Now())||start.Before(paidThrough){return tx.Commit()}
 if start.After(time.Now().Add(366*24*time.Hour)){return reject(422,"Invoice period requires manual reconciliation")}
 res,err:=tx.ExecContext(ctx,`INSERT INTO ac_stripe_invoices(invoice_id,subscription_id,event_id,period_start,period_end,charge_id)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`,invoice.ID,subscription,v.ID,start,end,invoice.Charge)
 if err!=nil{return err};n,err:=res.RowsAffected();if err!=nil{return err};if n==0{return tx.Commit()}
 // Payment does not override an operator suspension. All grants and the
 // invoice receipt commit atomically, even under duplicate event delivery.
 if _,err=tx.ExecContext(ctx,"INSERT INTO ac_credit_grants(company_id,id,credits,plan,status,valid_until) VALUES($1,$2,$3,$4,'active',$5)",b.Company,"stripe:"+invoice.ID,b.Credits,b.Plan,end);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,`INSERT INTO ac_entitlements(company_id,plan,status,credits,valid_until) VALUES($1,$2,'active',$3,$4)
 ON CONFLICT(company_id) DO UPDATE SET plan=EXCLUDED.plan,credits=ac_entitlements.credits+EXCLUDED.credits,valid_until=GREATEST(ac_entitlements.valid_until,EXCLUDED.valid_until),updated_at=now()`,b.Company,b.Plan,b.Credits,end);err!=nil{return err}
 if _,err=tx.ExecContext(ctx,"UPDATE ac_stripe_bindings SET paid_through=$2 WHERE subscription_id=$1",subscription,end);err!=nil{return err}
 if err=audit(ctx,tx,identity{company:b.Company},"stripe.invoice_paid",invoice.ID);err!=nil{return err};return tx.Commit()
}
func(e *enterprise) stripeWebhook(w http.ResponseWriter,r *http.Request)error{
 if e.deploy.stripeSecret==""{return reject(404,"Not found")}
 if strings.Split(r.Header.Get("Content-Type"),";")[0]!="application/json"{return reject(415,"JSON required")}
 raw,err:=io.ReadAll(http.MaxBytesReader(w,r.Body,256<<10));if err!=nil{return reject(400,"Invalid event body")}
 if !stripeSignature(raw,r.Header.Get("Stripe-Signature"),e.deploy.stripeSecret,time.Now()){return reject(400,"Invalid Stripe signature")}
 v,err:=stripeEventObject(raw,e.deploy.stripeLive);if err!=nil{return reject(422,"Unsupported Stripe event")}
 if err=e.stripeApply(r.Context(),v);err!=nil{return err}
 w.Header().Set("Cache-Control","no-store");jsonResponse(w,200,map[string]bool{"received":true});return nil
}
