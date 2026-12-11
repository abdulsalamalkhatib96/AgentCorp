package main

import (
 "bytes"
 "context"
 "crypto/hmac"
 "crypto/sha256"
 "encoding/hex"
 "net/http/httptest"
 "strconv"
 "strings"
 "sync"
 "testing"
 "time"
)
func signedStripe(raw []byte,secret string,at time.Time)string{
 stamp:=strconv.FormatInt(at.Unix(),10);mac:=hmac.New(sha256.New,[]byte(secret));mac.Write([]byte(stamp+"."));mac.Write(raw)
 return "t="+stamp+",v1="+hex.EncodeToString(mac.Sum(nil))
}
func TestStripeSignature(t *testing.T){
 secret:="whsec_test_secret_not_real";now:=time.Now();raw:=[]byte("test payload")
 sig:=signedStripe(raw,secret,now)
 if !stripeSignature(raw,sig,secret,now){t.Fatal("valid signature rejected")}
 if stripeSignature([]byte("tampered"),sig,secret,now)||stripeSignature(raw,sig,secret+"wrong",now)||stripeSignature(raw,signedStripe(raw,secret,now.Add(-301*time.Second)),secret,now)||stripeSignature(raw,signedStripe(raw,secret,now.Add(301*time.Second)),secret,now){t.Fatal("invalid signature accepted")}
 if stripeSignature(raw,sig+",t=0",secret,now){t.Fatal("ambiguous timestamp accepted")}
}
func TestStripeSubscriptionReconciliation(t *testing.T){
 e:=testEnterprise(t);owner:=signIn(t,enterpriseClient{h:e.handler()},"owner@example.test","owner-secret-123")
 companies:=readResponse[[]struct{ID string}](t,owner.call("GET","/api/companies",nil));company:=companies[0].ID
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);defer cancel()
 b:=stripeBinding{Company:company,Subscription:"sub_testone",Customer:"cus_testone",Price:"price_testone",Plan:"starter",Currency:"usd",Credits:10,MinimumPaid:2500}
 if err:=e.bindStripe(ctx,b);err!=nil{t.Fatal(err)}
 e.deploy.stripeSecret="whsec_test_secret_not_real";e.deploy.credits=true
 h:=e.handler()
 event:=func(id,kind string,obj any,live bool,version string)[]byte{return []byte(encodeJSON(map[string]any{"id":id,"type":kind,"api_version":version,"livemode":live,"data":map[string]any{"object":obj}}))}
 start:=time.Now().UTC().Truncate(time.Second);end:=start.Add(30*24*time.Hour)
 invoice:=func(id,customer,price string,s,e time.Time)map[string]any{return map[string]any{"id":id,"object":"invoice","charge":"ch_"+id,"customer":customer,"subscription":b.Subscription,"status":"paid","currency":"usd","billing_reason":"subscription_cycle","amount_paid":2500,"paid_out_of_band":false,"livemode":false,"lines":map[string]any{"has_more":false,"data":[]any{map[string]any{"type":"subscription","subscription":b.Subscription,"currency":"usd","proration":false,"quantity":1,"amount":2500,"price":map[string]string{"id":price},"period":map[string]int64{"start":s.Unix(),"end":e.Unix()}}}}}}
 send:=func(raw []byte,signature string)int{
  req:=httptest.NewRequest("POST","http://localhost/api/billing/stripe/webhook",bytes.NewReader(raw));req.Header.Set("Content-Type","application/json");req.Header.Set("Stripe-Signature",signature)
  w:=httptest.NewRecorder();h.ServeHTTP(w,req);return w.Code
 }
 signed:=func(raw []byte)int{return send(raw,signedStripe(raw,e.deploy.stripeSecret,time.Now()))}
 good:=event("evt_invoice_one","invoice.payment_succeeded",invoice("in_invoice_one",b.Customer,b.Price,start,end),false,stripeVersion)
 if send(good,"t=0,v1=bad")!=400{t.Fatal("invalid signature accepted")}
 if signed(event("evt_wrong_version","invoice.payment_succeeded",invoice("in_invoice_one",b.Customer,b.Price,start,end),false,"wrong"))!=422{t.Fatal("wrong API version accepted")}
 if signed(event("evt_wrong_mode","invoice.payment_succeeded",invoice("in_invoice_one",b.Customer,b.Price,start,end),true,stripeVersion))!=422{t.Fatal("wrong mode accepted")}
 if signed(event("evt_wrong_customer","invoice.payment_succeeded",invoice("in_invoice_wrong","cus_other",b.Price,start,end),false,stripeVersion))!=422{t.Fatal("wrong customer accepted")}
 if signed(event("evt_wrong_price","invoice.payment_succeeded",invoice("in_invoice_wrong",b.Customer,"price_other",start,end),false,stripeVersion))!=422{t.Fatal("wrong price accepted")}
 var wg sync.WaitGroup
 for k:=0;k<8;k++{wg.Add(1);go func(){defer wg.Done();if code:=signed(good);code!=200{t.Errorf("duplicate invoice HTTP %d",code)}}()};wg.Wait()
 balance:=func()int64{t.Helper();var n int64;if err:=e.db.QueryRowContext(ctx,"SELECT credits FROM ac_entitlements WHERE company_id=$1",company).Scan(&n);err!=nil{t.Fatal(err)};return n}
 if balance()!=10{t.Fatal("duplicate webhook double-granted credits")}
 if signed(event("evt_same_period","invoice.payment_succeeded",invoice("in_other_same_period",b.Customer,b.Price,start,end),false,stripeVersion))!=200||balance()!=10{t.Fatal("overlapping period double-granted credits")}
 // Refund received before invoice delivery is retained and blocks that invoice.
 early:=event("evt_refund_early","charge.refunded",map[string]any{"id":"ch_in_invoice_early","object":"charge","livemode":false,"amount_refunded":2500},false,stripeVersion)
 if signed(early)!=200{t.Fatal("early refund not stored")}
 blocked:=event("evt_invoice_early","invoice.payment_succeeded",invoice("in_invoice_early",b.Customer,b.Price,end,end.Add(30*24*time.Hour)),false,stripeVersion)
 if signed(blocked)!=200||balance()!=10{t.Fatal("refunded invoice granted credits")}
 var holdState string
 if err:=e.db.QueryRowContext(ctx,"SELECT status FROM ac_entitlements WHERE company_id=$1",company).Scan(&holdState);err!=nil||holdState!="suspended"{t.Fatal("early refund did not suspend")}
 // Explicit operator review restores the entitlement; ordinary renewals cannot.
 if err:=e.grantCredits(ctx,entitlementGrant{Company:company,Operation:"manual-review",Plan:"starter",Status:"active",Credits:0,Until:end});err!=nil{t.Fatal(err)}
 second:=event("evt_invoice_two","invoice.payment_succeeded",invoice("in_invoice_two",b.Customer,b.Price,end,end.Add(30*24*time.Hour)),false,stripeVersion)
 if signed(second)!=200||balance()!=20{t.Fatal("paid renewal not applied")}
 if signed(good)!=200||balance()!=20{t.Fatal("stale event altered entitlement")}
 dispute:=event("evt_dispute_one","charge.dispute.created",map[string]any{"id":"dp_testone","object":"dispute","charge":"ch_in_invoice_two","livemode":false},false,stripeVersion)
 if signed(dispute)!=200||signed(dispute)!=200||balance()!=20{t.Fatal("dispute reconciliation failed")}
 if _,err:=e.reserveCredit(ctx,company,"model","after-dispute");err==nil{t.Fatal("disputed account dispatched")}
 // Cancellation is terminal for this binding. A delayed invoice never reopens it.
 deletion:=event("evt_deleted","customer.subscription.deleted",map[string]any{"id":b.Subscription,"object":"subscription","customer":b.Customer,"status":"canceled","livemode":false},false,stripeVersion)
 if signed(deletion)!=200{t.Fatal("cancellation rejected")}
 third:=event("evt_invoice_three","invoice.payment_succeeded",invoice("in_invoice_three",b.Customer,b.Price,end.Add(30*24*time.Hour),end.Add(60*24*time.Hour)),false,stripeVersion)
 if signed(third)!=200||balance()!=20{t.Fatal("late payment reactivated cancellation")}
 var state string
 if err:=e.db.QueryRowContext(ctx,"SELECT status FROM ac_entitlements WHERE company_id=$1",company).Scan(&state);err!=nil||state!="suspended"{t.Fatalf("cancellation status %s %v",state,err)}
 if _,err:=e.reserveCredit(ctx,company,"model","after-cancellation");err==nil{t.Fatal("cancelled company dispatched")}
 owner.company=company;w:=owner.call("GET","/api/billing",nil);expect(t,w,200)
 if strings.Contains(w.Body.String(),e.deploy.stripeSecret){t.Fatal("webhook secret disclosed")}
}
