package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGraphValidation(t *testing.T) {
	workforce := []plannedAgent{{Agent: Agent{ID: "a"}}, {Agent: Agent{ID: "b"}}}
	valid := graphPlan{Nodes: []graphNode{{ID: "root", AgentID: "a", Instruction: "Plan work", OutputType: "text"}, {ID: "review", AgentID: "b", Instruction: "Review work", OutputType: "report", Inputs: []graphEdge{{"root", "text"}}}}}
	if err := validateGraph(valid, workforce, 12); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*graphPlan){
		"cycle":          func(g *graphPlan) { g.Nodes[0].Inputs = []graphEdge{{"review", "report"}} },
		"unknown agent":  func(g *graphPlan) { g.Nodes[0].AgentID = "foreign" },
		"wrong type":     func(g *graphPlan) { g.Nodes[1].Inputs[0].Type = "report" },
		"missing source": func(g *graphPlan) { g.Nodes[1].Inputs[0].Node = "missing" },
		"duplicate ID":   func(g *graphPlan) { g.Nodes[1].ID = "root" },
		"duplicate edge": func(g *graphPlan) { g.Nodes[1].Inputs = append(g.Nodes[1].Inputs, g.Nodes[1].Inputs[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			var g graphPlan
			_ = json.Unmarshal([]byte(encodeJSON(valid)), &g)
			mutate(&g)
			if validateGraph(g, workforce, 12) == nil {
				t.Fatal("invalid graph accepted")
			}
		})
	}
	if validateGraph(valid, workforce, 1) == nil {
		t.Fatal("node cap ignored")
	}
}
func TestArtifactValidation(t *testing.T) {
	for _, s := range []string{`{"summary":"ok","decision":"unknown","feedback":""}`, `{"summary":"ok","decision":"revise","feedback":""}`, `{"summary":"ok","decision":"accept","feedback":"","extra":true}`, "{} {}", ""} {
		if _, _, err := parseArtifact("report", s); err == nil {
			t.Fatalf("invalid report: %s", s)
		}
	}
	if _, _, err := parseArtifact("report", `{"summary":"draft","decision":"revise","feedback":"fix issue"}`); err != nil {
		t.Fatal(err)
	}
}

type graphFake struct {
	mu                         sync.Mutex
	graph                      graphPlan
	active, peak, calls, usage int
	repair, bad, sawRepair     bool
}

func (*graphFake) Mode() string { return "fake" }
func (p *graphFake) Run(ctx context.Context, a Agent, goal string, previous []Step) (string, int, error) {
	p.mu.Lock()
	p.calls++
	p.active++
	if p.active > p.peak {
		p.peak = p.active
	}
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.active--; p.mu.Unlock() }()
	if strings.HasPrefix(a.Role, "Workflow planner.") {
		return encodeJSON(p.graph), p.usage, nil
	}
	select {
	case <-ctx.Done():
		return "", 0, ctx.Err()
	case <-time.After(80 * time.Millisecond):
	}
	var in struct{ Instruction string }
	if err := json.Unmarshal([]byte(goal), &in); err != nil {
		return "", 0, err
	}
	if in.Instruction == "Review outputs" && p.repair {
		return `{"summary":"draft","decision":"revise","feedback":"fix issue"}`, p.usage, nil
	}
	if strings.HasPrefix(in.Instruction, "Revise the source") {
		if len(previous) != 1 || previous[0].Node != "review" {
			return "", 0, errors.New("repair lost source")
		}
		return `{"summary":"fixed","decision":"accept","feedback":""}`, p.usage, nil
	}
	if in.Instruction == "Deliver output" {
		if len(previous) != 1 {
			return "", 0, errors.New("unexpected input")
		}
		p.mu.Lock()
		p.sawRepair = previous[0].Node == "repair-1"
		p.mu.Unlock()
	}
	if p.bad {
		return "", p.usage, errors.New("provider failure")
	}
	return "typed text", p.usage, nil
}
func TestAdvancedExecution(t *testing.T) {
	e := testEnterprise(t)
	owner := signIn(t, enterpriseClient{h: e.handler()}, "owner@example.test", "owner-secret-123")
	companies := readResponse[[]struct{ ID string }](t, owner.call("GET", "/api/companies", nil))
	owner.company = companies[0].ID
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	create := func(options advancedOptions) enterpriseJob {
		t.Helper()
		w := owner.call("POST", "/api/tasks", map[string]any{"goal": "Test advanced workflow", "advanced": options})
		expect(t, w, 201)
		id := readResponse[map[string]string](t, w)["id"]
		expect(t, owner.call("POST", "/api/tasks/"+id+"/approve", map[string]string{}), 201)
		j, err := e.claim(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if j.ID != id || j.Advanced == nil {
			t.Fatal("advanced options lost")
		}
		return j
	}
	read := func(j enterpriseJob) (string, advancedRun, []Step) {
		t.Helper()
		var status string
		var b, s []byte
		var r advancedRun
		var steps []Step
		if err := e.db.QueryRowContext(ctx, "SELECT status,advanced,steps FROM ac_tasks WHERE company_id=$1 AND id=$2", j.Company, j.ID).Scan(&status, &b, &s); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(b, &r) != nil || json.Unmarshal(s, &steps) != nil {
			t.Fatal("invalid checkpoint")
		}
		return status, r, steps
	}
	graph := func(j enterpriseJob) graphPlan {
		return graphPlan{Nodes: []graphNode{
			{ID: "left", AgentID: j.Plan[0].ID, Instruction: "Analyze left", OutputType: "text"},
			{ID: "right", AgentID: j.Plan[1].ID, Instruction: "Analyze right", OutputType: "text"},
			{ID: "review", AgentID: j.Plan[2].ID, Instruction: "Review outputs", OutputType: "report", Inputs: []graphEdge{{"left", "text"}, {"right", "text"}}},
			{ID: "deliver", AgentID: j.Plan[3].ID, Instruction: "Deliver output", OutputType: "text", Inputs: []graphEdge{{"review", "report"}}},
		}}
	}
	run := func(j enterpriseJob, p *graphFake) {
		e.advancedJob(ctx, j, func(context.Context, string, string) (Provider, error) { return p, nil })
	}
	j := create(advancedOptions{MaxCalls: 8, Parallelism: 2, Memory: true})
	p := &graphFake{graph: graph(j), repair: true, usage: 100}
	run(j, p)
	status, r, steps := read(j)
	if status != "completed" || r.Repairs != 1 || r.Calls != 6 || r.Tokens != 600 || len(steps) != 5 || p.peak != 2 || !p.sawRepair {
		t.Fatalf("execution mismatch: status=%s calls=%d tokens=%d repairs=%d steps=%d peak=%d rewired=%v", status, r.Calls, r.Tokens, r.Repairs, len(steps), p.peak, p.sawRepair)
	}
	mem, err := e.memory(ctx, owner.company, j.Plan[0].ID)
	if err != nil || len(mem) != 1 {
		t.Fatalf("memory missing: %v %v", mem, err)
	}
	foreign, err := e.memory(ctx, randomID(), j.Plan[0].ID)
	if err != nil || len(foreign) != 0 {
		t.Fatal("memory leaked")
	}
	expect(t, owner.call("GET", "/api/enterprise/memory", nil), 200)
	expect(t, owner.call("POST", "/api/enterprise/memory/clear", map[string]string{}), 201)
	mem, err = e.memory(ctx, owner.company, j.Plan[0].ID)
	if err != nil || len(mem) != 0 {
		t.Fatal("memory not cleared")
	}
	j = create(advancedOptions{MaxCalls: 5, Parallelism: 2, TokenThreshold: 1000})
	p = &graphFake{graph: graph(j), usage: 1000}
	run(j, p)
	status, r, _ = read(j)
	if status != "failed" || r.Calls != 1 || p.calls != 1 {
		t.Fatal("reported token threshold ignored")
	}
	j = create(advancedOptions{MaxCalls: 5, Parallelism: 2})
	p = &graphFake{graph: graph(j), repair: true, usage: 100}
	run(j, p)
	status, r, _ = read(j)
	if status != "failed" || r.Calls != 5 || p.calls != 5 {
		t.Fatal("request cap not enforced")
	}
	j = create(advancedOptions{MaxCalls: 8, Parallelism: 2})
	p = &graphFake{graph: graph(j), bad: true, usage: 100}
	run(j, p)
	status, r, _ = read(j)
	if status != "failed" || r.Calls != 3 || p.calls != 3 {
		t.Fatal("failure replay or downstream execution")
	}
	j = create(advancedOptions{MaxCalls: 6, Parallelism: 2})
	e.executeJob(ctx, j)
	status, r, _ = read(j)
	if status != "completed" || r.Calls != 5 {
		t.Fatalf("demo execution: %s %d", status, r.Calls)
	}
	j = create(advancedOptions{MaxCalls: 6, Parallelism: 2})
	if _, err = e.db.ExecContext(ctx, "UPDATE ac_tasks SET lease_until=now()-interval '1 second' WHERE company_id=$1 AND id=$2", j.Company, j.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.expire(ctx); err != nil {
		t.Fatal(err)
	}
	status, _, steps = read(j)
	if status != "failed" || len(steps) != 0 {
		t.Fatal("planner expiry not recovered")
	}
}
