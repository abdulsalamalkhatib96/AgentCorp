package main
import(
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "strconv"
)
func lockStripeCharge(ctx context.Context,tx *sql.Tx,live bool,charge string)error{
 _,err:=tx.ExecContext(ctx,"SELECT pg_advisory_xact_lock(hashtextextended($1,42010011))",strconv.FormatBool(live)+":"+charge);return err
}
func suspendStripePayment(ctx context.Context,tx *sql.Tx,company,event string)error{
 // Never guess how many purchased credits have already been consumed. Suspend
 // all further metered dispatch; the operator reconciles the remaining balance.
 if _,err:=tx.ExecContext(ctx,"UPDATE ac_entitlements SET status='suspended',updated_at=now() WHERE company_id=$1 AND status<>'suspended'",company);err!=nil{return err}
 if err:=audit(ctx,tx,identity{company:company},"stripe.payment_hold",event);err!=nil{return err};return tx.Commit()
}
func(e *enterprise) stripePaymentHold(ctx context.Context,v stripeEvent)error{
 var obj struct{
  ID string `json:"id"`
  Object string `json:"object"`
  Charge string `json:"charge"`
  Invoice string `json:"invoice"`
  Customer string `json:"customer"`
  Refunded int64 `json:"amount_refunded"`
  Live bool `json:"livemode"`
 }
 if json.Unmarshal(v.Data.Object,&obj)!=nil||obj.Live!=v.Live{return reject(422,"Payment hold event mismatch")}
 charge:=obj.Charge
 if v.Type=="charge.refunded"{
  if obj.Object!="charge"||obj.Refunded<=0{return reject(422,"Refund event requires reconciliation")};charge=obj.ID
 }else if obj.Object!="dispute"||!stripeID(obj.ID,"dp_"){return reject(422,"Dispute event requires reconciliation")}
 if !stripeID(charge,"ch_"){return reject(422,"Invalid charge")}
 tx,err:=e.db.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
 if err=lockStripeCharge(ctx,tx,v.Live,charge);err!=nil{return err}
 // Store before lookup so refund/dispute before invoice delivery is not lost.
 res,err:=tx.ExecContext(ctx,"INSERT INTO ac_stripe_payment_holds(live,charge_id,event_id,kind) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING",v.Live,charge,v.ID,v.Type)
 if err!=nil{return err};n,err:=res.RowsAffected();if err!=nil{return err};if n==0{return tx.Commit()}
 var company string
 err=tx.QueryRowContext(ctx,`SELECT b.company_id FROM ac_stripe_invoices i JOIN ac_stripe_bindings b ON b.subscription_id=i.subscription_id
 WHERE b.live=$1 AND (i.charge_id=$2 OR (i.charge_id IS NULL AND i.invoice_id=$3 AND b.customer_id=$4)) FOR UPDATE OF b`,v.Live,charge,obj.Invoice,obj.Customer).Scan(&company)
 if errors.Is(err,sql.ErrNoRows){return tx.Commit()};if err!=nil{return err}
 return suspendStripePayment(ctx,tx,company,v.ID)
}
