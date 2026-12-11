package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const artifactSchema = `{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":120},"content":{"type":"string","minLength":1,"maxLength":12000}},"required":["name","content"],"additionalProperties":false}`
const artifactTool = "workspace.write_artifact"

type toolRequest struct {
	ConnectionID string          `json:"connection_id"`
	Tool         string          `json:"tool"`
	Arguments    json.RawMessage `json:"arguments"`
}
type toolSpec struct {
	ConnectionID string          `json:"connection_id"`
	Tool         string          `json:"tool"`
	Schema       json.RawMessage `json:"schema"`
}
type toolAccess struct {
	kind, alias, endpoint, hash string
	encrypted, schema           []byte
}
type queuedTool struct {
	Company, ID, Agent, Connection, Name, Hash, Approver, Lease string
	TaskID string
 Args                                                        json.RawMessage
}
type toolQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}
type tenantRoute func(string, string, func(http.ResponseWriter, *http.Request, identity) error)

func seedBuiltin(ctx context.Context, tx *sql.Tx, company string) error {
	_, hash, err := parseToolSchema([]byte(artifactSchema))
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO ac_tool_connections(company_id,id,name,kind,encrypted_token) SELECT id,'builtin','Company workspace','builtin',decode('','hex') FROM ac_companies WHERE ($1='' OR id=$1) ON CONFLICT DO NOTHING", company); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO ac_tool_catalog(company_id,connection_id,name,schema,schema_hash) SELECT id,'builtin',$2,$3::jsonb,$4 FROM ac_companies WHERE ($1='' OR id=$1) ON CONFLICT DO NOTHING", company, artifactTool, artifactSchema, hash)
 if err!=nil{return err};return seedSandbox(ctx,tx,company)
}
func (e *enterprise) clientFor(endpoint, token string) *mcpClient {
	if e.mcpFactory != nil {
		return e.mcpFactory(endpoint, token)
	}
	return &mcpClient{endpoint: endpoint, token: token, http: secureMCPClient()}
}
func accessTool(ctx context.Context, q toolQuery, company, agent, connection, name string, lock bool) (toolAccess, error) {
 return selectToolAccess(ctx,q,company,agent,connection,name,lock,true)
}
func accessToolMetadata(ctx context.Context, q toolQuery, company, agent, connection, name string, lock bool) (toolAccess,error){
 return selectToolAccess(ctx,q,company,agent,connection,name,lock,false)
}
func selectToolAccess(ctx context.Context, q toolQuery, company, agent, connection, name string, lock, secret bool) (toolAccess, error) {
	var a toolAccess
	credential:="NULL::bytea";if secret{credential="c.encrypted_token"}
 query := `SELECT c.kind,c.alias,c.endpoint,`+credential+`,t.schema,t.schema_hash
 FROM ac_tool_grants g JOIN ac_agents a ON (a.company_id,a.id)=(g.company_id,g.agent_id)
 JOIN ac_tool_catalog t ON (t.company_id,t.connection_id,t.name)=(g.company_id,g.connection_id,g.tool_name)
 JOIN ac_tool_connections c ON (c.company_id,c.id)=(g.company_id,g.connection_id)
 WHERE g.company_id=$1 AND g.agent_id=$2 AND g.connection_id=$3 AND g.tool_name=$4 AND a.enabled AND c.enabled AND t.enabled`
	if lock {
		query += " FOR SHARE OF g,a,t,c"
	}
	err := q.QueryRowContext(ctx, query, company, agent, connection, name).Scan(&a.kind, &a.alias, &a.endpoint, &a.encrypted, &a.schema, &a.hash)
	if errors.Is(err, sql.ErrNoRows) {
		return a, reject(403, "Tool is not granted to this enabled employee")
	}
	return a, err
}
func validateRequest(r toolRequest) error {
	if (r.ConnectionID != "builtin" && len(r.ConnectionID) != 64) || !toolPattern.MatchString(r.Tool) || len(r.Arguments) == 0 || len(r.Arguments) > 16384 {
		return reject(400, "Invalid tool request")
	}
	return nil
}
func (e *enterprise) proposeTool(ctx context.Context, tx *sql.Tx, i identity, id, agent, task, node string, r toolRequest) error {
	if err := validateRequest(r); err != nil {
		return err
	}
	a, err := accessToolMetadata(ctx, tx, i.company, agent, r.ConnectionID, r.Tool, true)
	if err != nil {
		return err
	}
	s, hash, err := parseToolSchema(a.schema)
	if err != nil || hash != a.hash {
		return reject(409, "Tool schema changed")
	}
	if err = validateToolArgs(s, r.Arguments); err != nil {
		return reject(400, "Arguments violate tool schema")
	}
	// Bound pending/queued work per company under a transaction-scoped lock.
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,42004001))", i.company); err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM ac_tool_calls WHERE company_id=$1 AND status IN ('pending','queued','running')", i.company).Scan(&count); err != nil {
		return err
	}
	if count >= 100 {
		return reject(409, "Company tool queue is full")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ac_tool_calls(company_id,id,agent_id,connection_id,tool_name,task_id,node_id,arguments,schema_hash,status)
 VALUES($1,$2,$3,$4,$5,NULLIF($6,''),NULLIF($7,''),$8::jsonb,$9,'pending')`, i.company, id, agent, r.ConnectionID, r.Tool, task, node, string(r.Arguments), hash)
	return err
}
func (e *enterprise) toolSpecs(ctx context.Context, company, agent string) ([]toolSpec, error) {
	tx,err:=e.beginWorkerTx(ctx,company);if err!=nil{return nil,err};defer tx.Rollback()
 rows, err := tx.QueryContext(ctx, `SELECT g.connection_id,g.tool_name,t.schema FROM ac_tool_grants g
 JOIN ac_agents a ON (a.company_id,a.id)=(g.company_id,g.agent_id)
 JOIN ac_tool_catalog t ON (t.company_id,t.connection_id,t.name)=(g.company_id,g.connection_id,g.tool_name)
 JOIN ac_tool_connections c ON (c.company_id,c.id)=(g.company_id,g.connection_id)
 WHERE g.company_id=$1 AND g.agent_id=$2 AND a.enabled AND t.enabled AND c.enabled ORDER BY g.connection_id,g.tool_name LIMIT 20`, company, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	specs := []toolSpec{}
	for rows.Next() {
		var s toolSpec
		if err = rows.Scan(&s.ConnectionID, &s.Tool, &s.Schema); err != nil {
			return nil, err
		}
		specs = append(specs, s)
	}
	return specs, rows.Err()
}
func (e *enterprise) registerMCP(w http.ResponseWriter, r *http.Request, i identity) error {
	var in struct{ Name, Alias, Token string }
	if err := decodeBody(w, r, &in); err != nil {
		return err
	}
	endpoint, ok := configuredMCP()[in.Alias]
	if !ok || !validText(in.Name, 2, 120) || len(in.Token) > 4096 || strings.ContainsAny(in.Token, "\r\n") {
		return reject(400, "Invalid connection or server alias")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	c := e.clientFor(endpoint, in.Token)
	if err := c.initialize(ctx); err != nil {
		return reject(502, "MCP initialization failed")
	}
	list, err := c.list(ctx)
	if err != nil {
		return reject(502, "MCP discovery failed")
	}
	supported := []discoveredTool{}
	for _, t := range list {
		if _, _, err = parseToolSchema(t.InputSchema); err == nil {
			supported = append(supported, t)
		}
	}
	if len(supported) == 0 {
		return reject(422, "No tools with supported strict input schemas")
	}
	id := randomID()
	encrypted, err := e.encrypt(i.company, "mcp:"+id, in.Token)
	if err != nil {
		return err
	}
	return e.write(r.Context(), w, i, "mcp.registered", id, func(tx *sql.Tx) error {
		if _, err = tx.ExecContext(r.Context(), "INSERT INTO ac_tool_connections(company_id,id,name,kind,alias,endpoint,encrypted_token) VALUES($1,$2,$3,'mcp',$4,$5,$6)", i.company, id, strings.TrimSpace(in.Name), in.Alias, endpoint, encrypted); err != nil {
			return err
		}
		for _, t := range supported {
			_, hash, err := parseToolSchema(t.InputSchema)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(r.Context(), "INSERT INTO ac_tool_catalog(company_id,connection_id,name,schema,schema_hash) VALUES($1,$2,$3,$4::jsonb,$5)", i.company, id, t.Name, string(t.InputSchema), hash); err != nil {
				return err
			}
		}
		return nil
	})
}
func (e *enterprise) grantTool(w http.ResponseWriter, r *http.Request, i identity) error {
	var in struct {
		AgentID, ConnectionID, Tool string
		Enabled                     *bool
	}
	if err := decodeBody(w, r, &in); err != nil {
		return err
	}
	if in.Enabled == nil || len(in.AgentID) != 64 || !toolPattern.MatchString(in.Tool) {
		return reject(400, "Invalid grant")
	}
	return e.write(r.Context(), w, i, "tool.grant_changed", in.AgentID, func(tx *sql.Tx) error {
		ctx := r.Context()
		if !*in.Enabled {
			_, err := tx.ExecContext(ctx, "DELETE FROM ac_tool_grants WHERE company_id=$1 AND agent_id=$2 AND connection_id=$3 AND tool_name=$4", i.company, in.AgentID, in.ConnectionID, in.Tool)
			return err
		}
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ac_agents WHERE company_id=$1 AND id=$2 AND enabled)
 AND EXISTS(SELECT 1 FROM ac_tool_catalog t JOIN ac_tool_connections c ON (c.company_id,c.id)=(t.company_id,t.connection_id) WHERE t.company_id=$1 AND t.connection_id=$3 AND t.name=$4 AND t.enabled AND c.enabled)`, i.company, in.AgentID, in.ConnectionID, in.Tool).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return reject(404, "Agent or tool not available")
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO ac_tool_grants VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", i.company, in.AgentID, in.ConnectionID, in.Tool)
		return err
	})
}
func (e *enterprise) toolAction(w http.ResponseWriter, r *http.Request, i identity) error {
	action, id := r.PathValue("action"), r.PathValue("id")
	if action != "approve" && action != "reject" {
		return reject(404, "Unknown tool action")
	}
	return e.write(r.Context(), w, i, "tool."+action, id, func(tx *sql.Tx) error {
		ctx := r.Context()
		var status, agent, connection, name, hash string
		var args []byte
		if err := tx.QueryRowContext(ctx, "SELECT status,agent_id,connection_id,tool_name,schema_hash,arguments FROM ac_tool_calls WHERE company_id=$1 AND id=$2 FOR UPDATE", i.company, id).Scan(&status, &agent, &connection, &name, &hash, &args); err != nil {
			return err
		}
		if action == "reject" && (status == "pending" || status == "queued") {
			_, err := tx.ExecContext(ctx, "UPDATE ac_tool_calls SET status='rejected',updated_at=now() WHERE company_id=$1 AND id=$2", i.company, id)
			return err
		}
		if action != "approve" || status != "pending" {
			return reject(409, "Invalid tool call state")
		}
		a, err := accessToolMetadata(ctx, tx, i.company, agent, connection, name, true)
		if err != nil {
			return err
		}
		s, current, err := parseToolSchema(a.schema)
		if err != nil || current != hash || a.hash != hash || validateToolArgs(s, args) != nil {
			return reject(409, "Tool contract changed")
		}
		_, err = tx.ExecContext(ctx, "UPDATE ac_tool_calls SET status='queued',approved_by=$3,updated_at=now() WHERE company_id=$1 AND id=$2", i.company, id, i.user)
		return err
	})
}
func (e *enterprise) toolRoutes(tenant tenantRoute) {
	tenant("GET /api/enterprise/tools", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		aliases := []string{}
		for k := range configuredMCP() {
			aliases = append(aliases, k)
		}
		sort.Strings(aliases)
		data, err := e.projection(r.Context(), `SELECT jsonb_build_object(
 'connections',COALESCE((SELECT jsonb_agg(jsonb_build_object('id',id,'name',name,'kind',kind,'alias',alias,'enabled',enabled) ORDER BY name) FROM ac_tool_connections WHERE company_id=$1),'[]'),
 'catalog',COALESCE((SELECT jsonb_agg(jsonb_build_object('connection_id',connection_id,'name',name,'schema',schema,'enabled',enabled) ORDER BY connection_id,name) FROM ac_tool_catalog WHERE company_id=$1),'[]'),
 'grants',COALESCE((SELECT jsonb_agg(jsonb_build_object('agent_id',agent_id,'connection_id',connection_id,'tool_name',tool_name)) FROM ac_tool_grants WHERE company_id=$1),'[]'),
 'calls',COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY created_at DESC) FROM (SELECT id,agent_id,connection_id,tool_name,task_id,node_id,arguments,status,result,error,approved_by,created_at,updated_at FROM ac_tool_calls WHERE company_id=$1 ORDER BY created_at DESC LIMIT 50) x),'[]'),
 'artifacts',COALESCE((SELECT jsonb_agg(to_jsonb(x) ORDER BY created_at DESC) FROM (SELECT id,name,call_id,content,created_at FROM ac_artifacts WHERE company_id=$1 ORDER BY created_at DESC LIMIT 50) x),'[]'))`, i.company)
		if err != nil {
			return err
		}
		jsonResponse(w, 200, map[string]any{"aliases": aliases, "workspace": data})
		return nil
	})
	tenant("POST /api/enterprise/tools/connections", "manage", e.registerMCP)
	tenant("POST /api/enterprise/tools/connections/{id}/disable", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		id := r.PathValue("id")
		return e.write(r.Context(), w, i, "tool.connection_disabled", id, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(r.Context(), "UPDATE ac_tool_connections SET enabled=false WHERE company_id=$1 AND id=$2", i.company, id)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return sql.ErrNoRows
			}
			return nil
		})
	})
	tenant("POST /api/enterprise/tools/grants", "manage", e.grantTool)
	tenant("POST /api/enterprise/tools/calls", "manage", func(w http.ResponseWriter, r *http.Request, i identity) error {
		var in struct {
			AgentID string      `json:"agent_id"`
			Request toolRequest `json:"request"`
		}
		if err := decodeBody(w, r, &in); err != nil {
			return err
		}
		id := randomID()
		return e.write(r.Context(), w, i, "tool.proposed", id, func(tx *sql.Tx) error { return e.proposeTool(r.Context(), tx, i, id, in.AgentID, "", "", in.Request) })
	})
	tenant("POST /api/enterprise/tools/calls/{id}/{action}", "approve", e.toolAction)
}
func (e *enterprise) claimTool(ctx context.Context) (queuedTool, error) {
	j := queuedTool{Lease: randomID()}
	tx,err:=e.beginDispatcherTx(ctx);if err!=nil{return j,err};defer tx.Rollback()
 err = tx.QueryRowContext(ctx, `WITH candidate AS (SELECT q.company_id,q.id FROM ac_tool_calls q WHERE q.status='queued' AND (q.tool_name<>'workspace.run_python' OR q.connection_id<>'builtin' OR $2::boolean)`+sagaClaimGuard+` ORDER BY q.created_at,q.id FOR UPDATE OF q SKIP LOCKED LIMIT 1)
 UPDATE ac_tool_calls t SET status='running',lease_token=$1,lease_until=now()+interval '120 seconds',updated_at=now()
 FROM candidate c WHERE (t.company_id,t.id)=(c.company_id,c.id)
 RETURNING t.company_id,t.id`,j.Lease,e.sandbox!=nil).Scan(&j.Company,&j.ID)
 if err!=nil{return j,err};if err=e.adoptWorker(ctx,tx,j.Company);err!=nil{return j,err}
 if err=tx.QueryRowContext(ctx,"SELECT agent_id,connection_id,tool_name,schema_hash,approved_by,arguments,COALESCE(task_id,'') FROM ac_tool_calls WHERE company_id=$1 AND id=$2",j.Company,j.ID).Scan(&j.Agent,&j.Connection,&j.Name,&j.Hash,&j.Approver,&j.Args,&j.TaskID);err!=nil{return j,err};return j,tx.Commit()
}
func approvedRole(ctx context.Context, q toolQuery, j queuedTool, lock bool) error {
	query := "SELECT role FROM ac_memberships WHERE company_id=$1 AND user_id=$2"
	if lock {
		query += " FOR SHARE"
	}
	var role string
	if err := q.QueryRowContext(ctx, query, j.Company, j.Approver).Scan(&role); err != nil {
		return err
	}
	if !allowed(role, "approve") {
		return errors.New("Approver no longer authorized")
	}
	return nil
}
func (e *enterprise) checkDispatch(ctx context.Context, q toolQuery, j queuedTool, lock bool) (toolAccess, error) {
 query:="SELECT id FROM ac_tool_calls WHERE company_id=$1 AND id=$2 AND status='running' AND lease_token=$3 AND lease_until>now()"
 if lock{query+=" FOR SHARE"}
 var active string
 if err:=q.QueryRowContext(ctx,query,j.Company,j.ID,j.Lease).Scan(&active);err!=nil{return toolAccess{},errors.New("Tool lease no longer valid")}
	if err := approvedRole(ctx, q, j, lock); err != nil {
		return toolAccess{}, err
	}
	a, err := accessTool(ctx, q, j.Company, j.Agent, j.Connection, j.Name, lock)
	if err != nil {
		return a, err
	}
	s, hash, err := parseToolSchema(a.schema)
	if err != nil || hash != j.Hash || a.hash != j.Hash || validateToolArgs(s, j.Args) != nil {
		return a, errors.New("Tool schema or argument mismatch")
	}
	return a, nil
}
func finishToolTx(ctx context.Context, tx *sql.Tx, j queuedTool, status, message string, result json.RawMessage) error {
	var value any
	if len(result) > 0 {
		value = string(result)
	}
	res, err := tx.ExecContext(ctx, `UPDATE ac_tool_calls SET status=$4,result=$5::jsonb,error=$6,lease_token=NULL,lease_until=NULL,updated_at=now()
 WHERE company_id=$1 AND id=$2 AND lease_token=$3 AND status='running' AND lease_until>now()`, j.Company, j.ID, j.Lease, status, value, message)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("Tool lease lost")
	}
	return audit(ctx, tx, identity{company: j.Company}, "tool."+status, j.ID)
}
func (e *enterprise) finishTool(ctx context.Context, j queuedTool, status, message string, result json.RawMessage) error {
 tx, err := e.beginWorkerTx(ctx,j.Company)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = finishToolTx(ctx, tx, j, status, message, result); err != nil {
		return err
	}
	return tx.Commit()
}
func (e *enterprise) executeBuiltin(ctx context.Context, j queuedTool) error {
 tx, err := e.beginWorkerTx(ctx,j.Company)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = e.checkDispatch(ctx, tx, j, true); err != nil {
		return err
	}
	if j.Name != artifactTool {
		return errors.New("Unknown builtin tool")
	}
	var args struct{ Name, Content string }
	if err = decodeStrict(j.Args, &args); err != nil {
		return err
	}
	id := randomID()
	if _, err = tx.ExecContext(ctx, "INSERT INTO ac_artifacts(company_id,id,call_id,name,content) VALUES($1,$2,$3,$4,$5)", j.Company, id, j.ID, args.Name, args.Content); err != nil {
		return err
	}
	result := json.RawMessage(encodeJSON(map[string]string{"artifact_id": id, "name": args.Name}))
	if err = finishToolTx(ctx, tx, j, "succeeded", "", result); err != nil {
		return err
	}
	return tx.Commit()
}
func (e *enterprise) executeTool(ctx context.Context, j queuedTool) {
	// No external call is retried; failures after dispatch are conservatively unknown.
	done := func(status, message string, result json.RawMessage) {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = e.finishTool(c, j, status, message, result)
	}
	call, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	a, err := e.scopedDispatch(call,j)
	if err != nil {
		done("failed", "Authorization or tool contract no longer valid", nil)
		return
	}
	if a.kind=="builtin"&&j.Name==sandboxTool{
  result,err:=e.executeSandbox(call,j)
  if err!=nil{if errors.Is(err,errCredits){done("failed","Execution credits unavailable",nil)}else{done("unknown","Sandbox failed or cleanup uncertain; inspect worker before retrying",nil)};return}
  done("succeeded","",result);return
 }
 if a.kind == "builtin" {
  if err = e.executeBuiltin(call, j); err != nil {
			done("failed", "Workspace transaction failed or authorization revoked", nil)
		}
		return
	}
	if a.kind != "mcp" || configuredMCP()[a.alias] != a.endpoint {
		done("failed", "MCP endpoint is no longer allowlisted", nil)
		return
	}
	token, err := e.decrypt(j.Company, "mcp:"+j.Connection, a.encrypted)
	if err != nil {
		done("failed", "MCP credentials unavailable", nil)
		return
	}
	c := e.clientFor(a.endpoint, token)
	if err = c.initialize(call); err != nil {
		done("failed", "MCP initialization failed", nil)
		return
	}
	list, err := c.list(call)
	if err != nil {
		done("failed", "MCP discovery failed", nil)
		return
	}
	matched := false
	for _, t := range list {
		if t.Name == j.Name {
			_, hash, err := parseToolSchema(t.InputSchema)
			matched = err == nil && hash == j.Hash
			break
		}
	}
	if !matched {
		done("failed", "Remote tool contract changed; register a new connection and approve a new call", nil)
		return
	}
	// Recheck live permission immediately before dispatch. A revocation cannot undo an already-dispatched request.
	if _, err = e.scopedDispatch(call,j); err != nil || configuredMCP()[a.alias] != a.endpoint {
		done("failed", "Tool permission revoked before dispatch", nil)
		return
	}
	credit:=""
 if e.deploy.credits{
  cost,priceErr:=e.mcpReservation(a.alias,j.Name)
  if priceErr!=nil{e.counters.toolDenied.Add(1);done("failed","External tool cost ceiling not configured",nil);return}
  credit,err=e.reservePricedCredit(call,j.Company,"mcp",j.ID,cost)
  if err!=nil{e.counters.toolDenied.Add(1);done("failed","Execution credit or cost reservation unavailable",nil);return}
 }
 result, err := c.call(call, j.Name, j.Args)
 if err != nil || len(result) > 65536 {
 e.settleCredit(call,j.Company,credit,false,0)
		done("unknown", "Remote outcome uncertain; inspect externally, do not retry blindly", nil)
		return
	}
	var parsed struct {
		IsError    bool              `json:"isError"`
		Content    []json.RawMessage `json:"content"`
		Structured json.RawMessage   `json:"structuredContent"`
	}
	if json.Unmarshal(result, &parsed) != nil || (parsed.Content == nil && len(parsed.Structured) == 0) {
		e.settleCredit(call,j.Company,credit,false,0)
 done("unknown", "Invalid remote result", nil)
		return
	}
	if parsed.IsError {
		e.settleCredit(call,j.Company,credit,false,0)
 done("failed", "Remote tool reported an error; side effects may still exist", result)
		return
	}
	e.settleCredit(call,j.Company,credit,true,0)
 done("succeeded", "", result)
}
func (e *enterprise) expireTools(ctx context.Context) error {
	return e.dispatchExec(ctx, `WITH expired AS (UPDATE ac_tool_calls SET status='unknown',error='Worker lease expired; inspect outcome before retrying',lease_token=NULL,lease_until=NULL,updated_at=now()
 WHERE status='running' AND lease_until<=now() RETURNING company_id,id)
 INSERT INTO ac_audit(company_id,action,target_id) SELECT company_id,'tool.lease_expired',id FROM expired`)
}
func (e *enterprise) toolWorker(ctx context.Context) {
	for ctx.Err() == nil {
		_ = e.expireTools(ctx)
  _ = e.stopBlockedCompensations(ctx)
		j, err := e.claimTool(ctx)
		if err == nil {
			start:=time.Now();e.executeTool(ctx, j);correlation:=j.TaskID;if correlation==""{correlation=j.ID};e.traces.record("tool.execute",correlation,5,start,false)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func (e *enterprise) saveMissionProposals(ctx context.Context, tx *sql.Tx, j enterpriseJob) error {
	if !j.Advanced.Options.Tools {
		return nil
	}
	for _, s := range j.Steps {
		if s.ArtifactType != "tool_request" || s.Status != "done" {
			continue
		}
		var r toolRequest
		if err := decodeStrict([]byte(s.Output), &r); err != nil {
			return err
		}
		id := randomID()
		if err := e.proposeTool(ctx, tx, identity{company: j.Company}, id, s.Agent, j.ID, s.Node, r); err != nil {
			return fmt.Errorf("tool proposal rejected: %w", err)
		}
		if err := audit(ctx, tx, identity{company: j.Company}, "tool.proposed", id); err != nil {
			return err
		}
	}
	return nil
}
