package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

const officePageSize = 16

// A bounded, read-only projection. Never includes tool arguments, credentials,
// generated content, mission goals, memory, or provider secrets.
const officeSQL = `WITH eligible AS (
 SELECT a.id,a.name,left(a.role,180) AS role,a.color,a.department_id,d.name AS department
 FROM ac_agents a JOIN ac_departments d ON (d.company_id,d.id)=(a.company_id,a.department_id)
 WHERE a.company_id=$1 AND a.enabled AND ($2='' OR a.department_id=$2)
), page AS (
 SELECT * FROM eligible ORDER BY department,id LIMIT 16 OFFSET $3
), active_tasks AS (
 SELECT id,status,steps,advanced,updated_at,kind FROM ac_tasks
 WHERE company_id=$1 AND status IN ('awaiting_approval','queued','running','waiting_tools')
), step_work AS (
 SELECT t.id,t.status,s->>'agent' AS agent,s->>'status' AS step_status
 FROM active_tasks t CROSS JOIN LATERAL jsonb_array_elements(t.steps) s
 UNION ALL
 SELECT t.id,t.status,t.advanced->'options'->>'planner',
 CASE WHEN t.status='running' THEN 'planning' ELSE 'pending' END
 FROM active_tasks t WHERE t.advanced IS NOT NULL AND jsonb_array_length(t.steps)=0
), shared AS (
 SELECT id FROM step_work WHERE status='running' AND step_status='running'
 GROUP BY id HAVING count(DISTINCT agent)>1
), agent_work AS (
 SELECT p.id,
 count(DISTINCT w.id) FILTER (WHERE w.status='running' AND w.step_status='running') AS working,
 count(DISTINCT w.id) FILTER (WHERE w.status='running' AND w.step_status='planning') AS planning,
 count(DISTINCT w.id) FILTER (WHERE w.status='queued' OR (w.status='running' AND w.step_status='pending')) AS queued,
 count(DISTINCT w.id) FILTER (WHERE w.status='awaiting_approval') AS approval,
 count(DISTINCT w.id) FILTER (WHERE w.step_status='running' AND w.id IN (SELECT id FROM shared)) AS collaborating
 FROM page p LEFT JOIN step_work w ON w.agent=p.id GROUP BY p.id
), meeting_work AS (
 SELECT p.id,count(DISTINCT t.id) AS meetings FROM page p
 JOIN ac_meetings m ON m.company_id=$1 AND m.participants ? p.id
 JOIN active_tasks t ON t.id=m.task_id AND t.kind='meeting' AND t.status='running'
 GROUP BY p.id
), tool_work AS (
 SELECT c.agent_id,
 count(*) FILTER (WHERE c.status='running') AS executing,
 count(*) FILTER (WHERE c.status='pending') AS approval,
 count(*) FILTER (WHERE c.status='queued') AS queued
 FROM ac_tool_calls c JOIN page p ON p.id=c.agent_id
 WHERE c.company_id=$1 AND c.status IN ('pending','queued','running') GROUP BY c.agent_id
)
SELECT jsonb_build_object(
 'mode','enterprise','company',(SELECT name FROM ac_companies WHERE id=$1),
 'role',$4::text,'updated_at',now(),'page',$5::int,'page_size',16,
 'total',(SELECT count(*) FROM eligible),
 'departments',COALESCE((SELECT jsonb_agg(to_jsonb(d) ORDER BY d.name,d.id)
 FROM (SELECT d.id,d.name,count(a.id) AS agents FROM ac_departments d
 LEFT JOIN ac_agents a ON (a.company_id,a.department_id)=(d.company_id,d.id) AND a.enabled
 WHERE d.company_id=$1 GROUP BY d.id,d.name ORDER BY d.name,d.id LIMIT 100) d),'[]'),
 'agents',COALESCE((SELECT jsonb_agg(jsonb_build_object(
 'id',p.id,'name',p.name,'role',p.role,'color',p.color,'department_id',p.department_id,'department',p.department,
 'working',w.working,'planning',w.planning,'queued',w.queued+COALESCE(t.queued,0),
 'approval',w.approval+COALESCE(t.approval,0),'collaborating',w.collaborating,
 'executing',COALESCE(t.executing,0),'meeting',COALESCE(m.meetings,0)) ORDER BY p.department,p.id)
 FROM page p JOIN agent_work w ON p.id=w.id LEFT JOIN tool_work t ON t.agent_id=p.id LEFT JOIN meeting_work m ON m.id=p.id),'[]'),
 'summary',jsonb_build_object(
 'agents',(SELECT count(*) FROM ac_agents WHERE company_id=$1 AND enabled),
 'running',(SELECT count(*) FROM active_tasks WHERE status='running'),
 'queued',(SELECT count(*) FROM active_tasks WHERE status='queued'),
 'approvals',(SELECT count(*) FROM active_tasks WHERE status='awaiting_approval')+
 (SELECT count(*) FROM ac_tool_calls WHERE company_id=$1 AND status='pending'),
 'tools_running',(SELECT count(*) FROM ac_tool_calls WHERE company_id=$1 AND status='running'),
 'collaborations',(SELECT count(*) FROM shared),'meetings',(SELECT count(*) FROM active_tasks WHERE kind='meeting' AND status='running')))`

func officePage(r *http.Request) (int, string, error) {
	p := 1
	if s := r.URL.Query().Get("page"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 10000 {
			return 0, "", reject(400, "Invalid office page")
		}
		p = n
	}
	dept := r.URL.Query().Get("department")
	if dept != "" && (len(dept) != 64 || strings.ContainsAny(dept, " \t\r\n")) {
		return 0, "", reject(400, "Invalid department")
	}
	return p, dept, nil
}
func (e *enterprise) officeRoutes(tenant tenantRoute) {
	tenant("GET /api/office", "read", func(w http.ResponseWriter, r *http.Request, i identity) error {
		p, dept, err := officePage(r)
		if err != nil {
			return err
		}
		return e.read(r.Context(), w, officeSQL, i.company, dept, (p-1)*officePageSize, i.role, p)
	})
}

type officeAgent struct {
	Agent
	DepartmentID  string `json:"department_id"`
	Department    string `json:"department"`
	Working       int    `json:"working"`
	Planning      int    `json:"planning"`
	Queued        int    `json:"queued"`
	Approval      int    `json:"approval"`
	Collaborating int    `json:"collaborating"`
	Executing     int    `json:"executing"`
	Meeting int `json:"meeting"`
}

func (e *Engine) officeSnapshot(w http.ResponseWriter, r *http.Request) {
	// Local legacy mode is intentionally limited to the original workforce.
	if e.provider == nil {
		apiError(w, 404, "Office unavailable")
		return
	}
	p := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 10000 {
			apiError(w, 400, "Invalid office page")
			return
		}
		p = n
	}
	snapshot := e.snapshot()
	out := make([]officeAgent, 0, len(agents))
	summary := map[string]int{"agents": len(agents), "running": 0, "queued": 0, "approvals": 0, "tools_running": 0, "collaborations": 0}
	for _, t := range snapshot.Tasks {
		switch t.Status {
		case "running":
			summary["running"]++
		case "queued":
			summary["queued"]++
		case "awaiting_approval":
			summary["approvals"]++
		}
	}
	for _, a := range agents {
		v := officeAgent{Agent: a, DepartmentID: "operations", Department: "Operations"}
		for _, t := range snapshot.Tasks {
			for _, s := range t.Steps {
				if s.Agent != a.ID {
					continue
				}
				if t.Status == "running" && s.Status == "running" {
					v.Working++
				}
				if t.Status == "queued" || (t.Status == "running" && s.Status == "pending") {
					v.Queued++
				}
				if t.Status == "awaiting_approval" {
					v.Approval++
				}
			}
		}
		out = append(out, v)
	}
	if dept := r.URL.Query().Get("department"); dept != "" && dept != "operations" {
		out = []officeAgent{}
	}
	total := len(out)
	if p != 1 {
		out = []officeAgent{}
	}
	jsonResponse(w, 200, map[string]any{"mode": e.provider.Mode(), "company": "Local workspace", "role": "owner", "updated_at": time.Now().UTC(), "page": p, "page_size": officePageSize, "total": total, "agents": out, "departments": []map[string]any{{"id": "operations", "name": "Operations", "agents": len(agents)}}, "summary": summary})
}
