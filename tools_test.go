package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolSchema(t *testing.T) {
	schema, _, err := parseToolSchema([]byte(artifactSchema))
	if err != nil {
		t.Fatal(err)
	}
	if err = validateToolArgs(schema, []byte(`{"name":"report","content":"result"}`)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`{"name":"report"}`, `{"name":1,"content":"x"}`, `{"name":"r","content":"x","extra":true}`, `{"name":"","content":"x"}`, "null", "{} {}"} {
		if validateToolArgs(schema, []byte(s)) == nil {
			t.Fatalf("accepted %s", s)
		}
	}
	for _, s := range []string{`{"type":"object","additionalProperties":true}`, `{"type":"object","properties":{"x":{"type":"string","pattern":"^safe"}}}`, `{"type":"object","required":["missing"]}`, `{"type":"object","properties":{"x":{"type":"string","minLength":4,"maxLength":2}}}`} {
		if _, _, err = parseToolSchema([]byte(s)); err == nil {
			t.Fatalf("accepted unsupported schema %s", s)
		}
	}
}
func TestMCPNetworkAndRPC(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.2", "169.254.169.254", "100.100.100.200", "192.168.1.1", "192.0.2.1", "198.18.0.1", "224.0.0.1", "::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1"} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Fatalf("accepted %s", s)
		}
	}
	if !publicIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public IPv4 rejected")
	}
	for _, u := range []string{"http://example.com/mcp", "https://127.0.0.1/mcp", "https://user:pass@example.com/mcp", "https://example.com:8443/mcp", "https://localhost/mcp", "https://example.com/mcp?secret=x", "https://example.com/mcp#frag"} {
		if validMCPEndpoint(u) {
			t.Fatalf("accepted endpoint %s", u)
		}
	}
	if !validMCPEndpoint("https://example.com/mcp") {
		t.Fatal("valid endpoint rejected")
	}
	s := "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":7,\"result\":{\"ok\":true}}\n\n"
	if r, err := readRPC(strings.NewReader(s), "text/event-stream", 7); err != nil || !strings.Contains(string(r), "true") {
		t.Fatalf("SSE %s %v", r, err)
	}
	if _, err := readRPC(strings.NewReader(`{"jsonrpc":"2.0","id":2,"result":{}}`), "application/json", 1); err == nil {
		t.Fatal("wrong RPC ID accepted")
	}
	if _, err := readRPC(strings.NewReader("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"sampling/createMessage\"}\n\n"), "text/event-stream", 1); err == nil {
		t.Fatal("server callback accepted")
	}
}

type proposalProvider struct{ agent string }

func (proposalProvider) Mode() string { return "fake" }
func (p proposalProvider) Run(_ context.Context, a Agent, _ string, _ []Step) (string, int, error) {
	if strings.HasPrefix(a.Role, "Workflow planner.") {
		return encodeJSON(graphPlan{Nodes: []graphNode{{ID: "propose", AgentID: p.agent, Instruction: "Write approved report", OutputType: "tool_request"}}}), 10, nil
	}
	return `{"connection_id":"builtin","tool":"workspace.write_artifact","arguments":{"name":"Agent report","content":"Created by approved tool"}}`, 10, nil
}
func TestToolExecutionAndMCP(t *testing.T) {
	e := testEnterprise(t)
	owner := signIn(t, enterpriseClient{h: e.handler()}, "owner@example.test", "owner-secret-123")
	companies := readResponse[[]struct{ ID string }](t, owner.call("GET", "/api/companies", nil))
	owner.company = companies[0].ID
	workers := readResponse[[]struct{ ID string }](t, owner.call("GET", "/api/enterprise/agents", nil))
	agent := workers[0].ID
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	const base = "/api/enterprise/tools"
	grant := func(connection, name string, enabled bool) {
		t.Helper()
		expect(t, owner.call("POST", base+"/grants", map[string]any{"AgentID": agent, "ConnectionID": connection, "Tool": name, "Enabled": enabled}), 201)
	}
	propose := func(connection, name string, args any, code int) string {
		t.Helper()
		w := owner.call("POST", base+"/calls", map[string]any{"agent_id": agent, "request": map[string]any{"connection_id": connection, "tool": name, "arguments": args}})
		expect(t, w, code)
		if code != 201 {
			return ""
		}
		return readResponse[map[string]string](t, w)["id"]
	}
	state := func(id string) string {
		t.Helper()
		var s string
		if err := e.db.QueryRowContext(ctx, "SELECT status FROM ac_tool_calls WHERE company_id=$1 AND id=$2", owner.company, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	approve := func(id string) {
		t.Helper()
		expect(t, owner.call("POST", base+"/calls/"+id+"/approve", map[string]string{}), 201)
	}
	run := func(id string) {
		t.Helper()
		j, err := e.claimTool(ctx)
		if err != nil || j.ID != id {
			t.Fatalf("claim: %s %v", j.ID, err)
		}
		e.executeTool(ctx, j)
	}
	args := map[string]string{"name": "Final report", "content": "Stored durable artifact"}
	propose("builtin", artifactTool, args, 403)
	grant("builtin", artifactTool, true)
	propose("builtin", artifactTool, map[string]string{"name": "incomplete"}, 400)
	id := propose("builtin", artifactTool, args, 201)
	if _, err := e.claimTool(ctx); err == nil {
		t.Fatal("unapproved tool claim")
	}
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- owner.call("POST", base+"/calls/"+id+"/approve", map[string]string{}).Code
		}()
	}
	wg.Wait()
	close(codes)
	counts := map[int]int{}
	for c := range codes {
		counts[c]++
	}
	if counts[201] != 1 || counts[409] != 1 {
		t.Fatalf("approval race: %v", counts)
	}
	run(id)
	if state(id) != "succeeded" {
		t.Fatal("builtin failed")
	}
	var content string
	if err := e.db.QueryRowContext(ctx, "SELECT content FROM ac_artifacts WHERE company_id=$1 AND call_id=$2", owner.company, id).Scan(&content); err != nil || content != args["content"] {
		t.Fatalf("artifact missing: %s %v", content, err)
	}
	id = propose("builtin", artifactTool, args, 201)
	approve(id)
	grant("builtin", artifactTool, false)
	run(id)
	if state(id) != "failed" {
		t.Fatal("revocation not enforced")
	}
	grant("builtin", artifactTool, true)
	// A model-generated proposal is persisted but cannot execute before separate approval.
	w := owner.call("POST", "/api/tasks", map[string]any{"goal": "Prepare a company report", "advanced": map[string]any{"tools": true, "max_calls": 4}})
	expect(t, w, 201)
	task := readResponse[map[string]string](t, w)["id"]
	expect(t, owner.call("POST", "/api/tasks/"+task+"/approve", map[string]string{}), 201)
	mission, err := e.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	e.advancedJob(ctx, mission, func(context.Context, string, string) (Provider, error) { return proposalProvider{agent}, nil })
	if err = e.db.QueryRowContext(ctx, "SELECT id FROM ac_tool_calls WHERE company_id=$1 AND task_id=$2 AND node_id='propose'", owner.company, task).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if state(id) != "pending" {
		t.Fatal("model bypassed approval")
	}
	approve(id)
	run(id)
	if state(id) != "succeeded" {
		t.Fatal("proposed call failed")
	}
	// Remote MCP handshake, authorization, catalog, actual HTTP call, drift and ambiguous outcome.
	t.Setenv("AGENTCORP_MCP_ENDPOINTS", `{"test":"https://example.com/mcp"}`)
	var called atomic.Int32
	var drift, uncertain atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-test-token" {
			w.WriteHeader(401)
			return
		}
		var req struct {
			ID     int
			Method string
			Params json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(400)
			return
		}
		if req.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") != "test-session" || r.Header.Get("MCP-Protocol-Version") != "2025-11-25") {
			w.WriteHeader(400)
			return
		}
		if req.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "test-session")
			result = map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			schema := `{"type":"object","properties":{"query":{"type":"string"}},"required":["query"],"additionalProperties":false}`
			if drift.Load() {
				schema = `{"type":"object","properties":{"query":{"type":"string","maxLength":3}},"required":["query"],"additionalProperties":false}`
			}
			result = map[string]any{"tools": []any{map[string]any{"name": "lookup", "inputSchema": json.RawMessage(schema)}}}
		case "tools/call":
			called.Add(1)
			if uncertain.Load() {
				w.WriteHeader(503)
				return
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "real HTTP response"}}}
		default:
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()
	e.mcpFactory = func(_, token string) *mcpClient {
		return &mcpClient{endpoint: server.URL, token: token, http: server.Client()}
	}
	w = owner.call("POST", base+"/connections", map[string]string{"Name": "Test MCP", "Alias": "test", "Token": "private-test-token"})
	expect(t, w, 201)
	connection := readResponse[map[string]string](t, w)["id"]
	w = owner.call("GET", base, nil)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), "private-test-token") || strings.Contains(w.Body.String(), "encrypted_token") {
		t.Fatal("credentials disclosed")
	}
	grant(connection, "lookup", true)
	id = propose(connection, "lookup", map[string]string{"query": "test"}, 201)
	approve(id)
	run(id)
	if state(id) != "succeeded" || called.Load() != 1 {
		t.Fatalf("MCP failed: %s calls=%d", state(id), called.Load())
	}
	id = propose(connection, "lookup", map[string]string{"query": "test"}, 201)
	approve(id)
	drift.Store(true)
	run(id)
	if state(id) != "failed" || called.Load() != 1 {
		t.Fatal("schema drift dispatched")
	}
	drift.Store(false)
	uncertain.Store(true)
	id = propose(connection, "lookup", map[string]string{"query": "test"}, 201)
	approve(id)
	run(id)
	if state(id) != "unknown" || called.Load() != 2 {
		t.Fatal("ambiguous remote outcome not preserved")
	}
	expect(t, owner.call("POST", base+"/calls/"+id+"/approve", map[string]string{}), 409)
	if _, err = e.claimTool(ctx); err == nil {
		t.Fatal("unknown outcome automatically replayed")
	}
	id = propose("builtin", artifactTool, args, 201)
	approve(id)
	j, err := e.claimTool(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.db.ExecContext(ctx, "UPDATE ac_tool_calls SET lease_until=now()-interval '1 second' WHERE company_id=$1 AND id=$2", j.Company, j.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.expireTools(ctx); err != nil || state(id) != "unknown" {
		t.Fatal("tool lease expiry not recovered")
	}
	if err = e.finishTool(ctx, j, "succeeded", "", json.RawMessage("{}")); err == nil {
		t.Fatal("stale worker accepted")
	}
	// A second tenant cannot approve or read the first tenant's requests.
	w = owner.call("POST", "/api/companies", map[string]string{"Name": "Other company"})
	expect(t, w, 201)
	other := owner
	other.company = readResponse[map[string]string](t, w)["id"]
	expect(t, other.call("POST", base+"/calls/"+id+"/approve", map[string]string{}), 404)
	w = other.call("GET", base, nil)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), connection) || strings.Contains(w.Body.String(), args["content"]) {
		t.Fatal("tool history leaked")
	}
	if called.Load() != 2 {
		t.Fatal(fmt.Sprintf("unexpected remote calls %d", called.Load()))
	}
}
