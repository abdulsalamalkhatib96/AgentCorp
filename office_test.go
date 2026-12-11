package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testOffice struct {
	Mode        string         `json:"mode"`
	Company     string         `json:"company"`
	Page        int            `json:"page"`
	Total       int            `json:"total"`
	Agents      []officeAgent  `json:"agents"`
	Summary     map[string]int `json:"summary"`
	Departments []struct {
		ID, Name string
		Agents   int
	} `json:"departments"`
}

func TestOfficeLegacyProjection(t *testing.T) {
	e, err := newEngine(t.TempDir()+"/state.json", DemoProvider{})
	if err != nil {
		t.Fatal(err)
	}
	task, err := e.create("Private mission text must not be in office projection")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "http://localhost/api/office", nil)
	w := httptest.NewRecorder()
	e.handler().ServeHTTP(w, req)
	expect(t, w, 200)
	data := readResponse[testOffice](t, w)
	if data.Mode != "demo" || len(data.Agents) != 4 || data.Summary["approvals"] != 1 || data.Agents[0].Approval != 1 {
		t.Fatalf("bad projection: %+v", data)
	}
	if strings.Contains(w.Body.String(), task.Goal) {
		t.Fatal("goal leaked")
	}
}
func TestOfficeEnterpriseProjection(t *testing.T) {
	e := testEnterprise(t)
	anonymous := enterpriseClient{h: e.handler()}
	expect(t, anonymous.call("GET", "/api/office", nil), 401)
	owner := signIn(t, anonymous, "owner@example.test", "owner-secret-123")
	companies := readResponse[[]struct{ ID string }](t, owner.call("GET", "/api/companies", nil))
	owner.company = companies[0].ID
	get := func(c enterpriseClient, path string) testOffice {
		t.Helper()
		w := c.call("GET", path, nil)
		expect(t, w, 200)
		return readResponse[testOffice](t, w)
	}
	data := get(owner, "/api/office")
	if data.Total != 4 || len(data.Agents) != 4 || len(data.Departments) != 1 || data.Mode != "enterprise" {
		t.Fatalf("wrong baseline: %+v", data)
	}
	dept := data.Departments[0].ID
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	w := owner.call("POST", "/api/tasks", map[string]string{"goal": "Private goal for office test"})
	expect(t, w, 201)
	taskID := readResponse[map[string]string](t, w)["id"]
	expect(t, owner.call("POST", "/api/tasks/"+taskID+"/approve", map[string]string{}), 201)
	job, err := e.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	job.Steps[0].Status = "running"
	job.Steps[0].Output = "private-output-marker"
	job.Steps[1].Status = "running"
	if err = e.checkpoint(ctx, job, "running", ""); err != nil {
		t.Fatal(err)
	}
	data = get(owner, "/api/office")
	if data.Summary["running"] != 1 || data.Summary["collaborations"] != 1 {
		t.Fatalf("wrong active summary: %+v", data.Summary)
	}
	for _, id := range []string{job.Steps[0].Agent, job.Steps[1].Agent} {
		found := false
		for _, a := range data.Agents {
			if a.ID == id {
				found = true
				if a.Working != 1 || a.Collaborating != 1 {
					t.Fatalf("wrong collaboration state: %+v", a)
				}
			}
		}
		if !found {
			t.Fatal("agent missing")
		}
	}
	// Durable tool status, independent of mission output.
	agent := job.Steps[0].Agent
	expect(t, owner.call("POST", "/api/enterprise/tools/grants", map[string]any{"AgentID": agent, "ConnectionID": "builtin", "Tool": artifactTool, "Enabled": true}), 201)
	w = owner.call("POST", "/api/enterprise/tools/calls", map[string]any{"agent_id": agent, "request": map[string]any{"connection_id": "builtin", "tool": artifactTool, "arguments": map[string]string{"name": "private-tool-name", "content": "private-tool-argument-marker"}}})
	expect(t, w, 201)
	callID := readResponse[map[string]string](t, w)["id"]
	data = get(owner, "/api/office")
	if data.Summary["approvals"] != 1 {
		t.Fatal("missing approval")
	}
	expect(t, owner.call("POST", "/api/enterprise/tools/calls/"+callID+"/approve", map[string]string{}), 201)
	if _, err = e.claimTool(ctx); err != nil {
		t.Fatal(err)
	}
	w = owner.call("GET", "/api/office", nil)
	expect(t, w, 200)
	data = readResponse[testOffice](t, w)
	if data.Summary["tools_running"] != 1 {
		t.Fatal("tool execution not projected")
	}
	for _, a := range data.Agents {
		if a.ID == agent && a.Executing != 1 {
			t.Fatal("employee execution not projected")
		}
	}
	for _, secret := range []string{"Private goal for office test", "private-output-marker", "private-tool-name", "private-tool-argument-marker", "arguments", "encrypted_token", "provider_id"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("office data leaked %s", secret)
		}
	}
	// More than the old four agents, bounded pages and actual department filter.
	for k := 0; k < 15; k++ {
		if _, err = e.db.ExecContext(ctx, "INSERT INTO ac_agents(company_id,id,department_id,name,role,color,position) VALUES($1,$2,$3,$4,'Test role','#68a9ff',50)", owner.company, randomID(), dept, "Extra employee"); err != nil {
			t.Fatal(err)
		}
	}
	data = get(owner, "/api/office?page=1&department="+dept)
	if data.Total != 19 || len(data.Agents) != 16 {
		t.Fatalf("page one: %d %d", data.Total, len(data.Agents))
	}
	second := get(owner, "/api/office?page=2&department="+dept)
	if len(second.Agents) != 3 || second.Page != 2 {
		t.Fatal("wrong second page")
	}
	seen := map[string]bool{}
	for _, a := range data.Agents {
		seen[a.ID] = true
	}
	for _, a := range second.Agents {
		if seen[a.ID] {
			t.Fatal("duplicate across pages")
		}
	}
	expect(t, owner.call("GET", "/api/office?page=-1", nil), 400)
	expect(t, owner.call("GET", "/api/office?department=wrong", nil), 400)
	// Company membership check and tenant isolation.
	w = owner.call("POST", "/api/companies", map[string]string{"Name": "Other office"})
	expect(t, w, 201)
	other := owner
	other.company = readResponse[map[string]string](t, w)["id"]
	data = get(other, "/api/office")
	if data.Total != 4 || data.Summary["running"] != 0 || data.Summary["tools_running"] != 0 {
		t.Fatal("foreign work leaked")
	}
	if data = get(other, "/api/office?department="+dept); data.Total != 0 || len(data.Agents) != 0 {
		t.Fatal("foreign department exposed")
	}
	w = owner.call("POST", "/api/enterprise/members", map[string]string{"Email": "office-viewer@example.test", "Password": "viewer-secret-123", "Role": "viewer"})
	expect(t, w, 201)
	viewer := signIn(t, anonymous, "office-viewer@example.test", "viewer-secret-123")
	viewer.company = owner.company
	expect(t, viewer.call("GET", "/api/office", nil), 200)
	viewer.company = other.company
	expect(t, viewer.call("GET", "/api/office", nil), 403)
	// JSON encodes an empty array, not null.
	b, err := json.Marshal(get(other, "/api/office?page=2"))
	if err != nil || strings.Contains(string(b), `"agents":null`) {
		t.Fatal("empty projection invalid")
	}
}
