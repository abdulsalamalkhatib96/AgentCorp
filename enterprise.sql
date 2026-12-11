CREATE TABLE IF NOT EXISTS ac_schema_version (version integer PRIMARY KEY, installed_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS ac_users (
 id text PRIMARY KEY, email text NOT NULL UNIQUE CHECK (email=lower(email)), password_hash text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ac_companies (
 id text PRIMARY KEY, name text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ac_memberships (
 company_id text NOT NULL REFERENCES ac_companies(id), user_id text NOT NULL REFERENCES ac_users(id),
 role text NOT NULL CHECK (role IN ('owner','admin','member','viewer')), PRIMARY KEY(company_id,user_id)
);
CREATE TABLE IF NOT EXISTS ac_sessions (
 token_hash text PRIMARY KEY, user_id text NOT NULL REFERENCES ac_users(id) ON DELETE CASCADE, expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS ac_sessions_expiry ON ac_sessions(expires_at);
CREATE TABLE IF NOT EXISTS ac_departments (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, name text NOT NULL, PRIMARY KEY(company_id,id), UNIQUE(company_id,name)
);
CREATE TABLE IF NOT EXISTS ac_providers (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, name text NOT NULL, model text NOT NULL, encrypted_key bytea NOT NULL,
 PRIMARY KEY(company_id,id), UNIQUE(company_id,name)
);
CREATE TABLE IF NOT EXISTS ac_agents (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, department_id text NOT NULL, provider_id text,
 name text NOT NULL, role text NOT NULL, color text NOT NULL, position integer NOT NULL CHECK(position BETWEEN 1 AND 1000), enabled boolean NOT NULL DEFAULT true,
 PRIMARY KEY(company_id,id), FOREIGN KEY(company_id,department_id) REFERENCES ac_departments(company_id,id),
 FOREIGN KEY(company_id,provider_id) REFERENCES ac_providers(company_id,id)
);
CREATE INDEX IF NOT EXISTS ac_agents_order ON ac_agents(company_id,position,id);
CREATE TABLE IF NOT EXISTS ac_tasks (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, created_by text NOT NULL REFERENCES ac_users(id),
 goal text NOT NULL, status text NOT NULL CHECK(status IN ('awaiting_approval','queued','running','completed','failed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 plan jsonb NOT NULL, steps jsonb NOT NULL, error text NOT NULL DEFAULT '', lease_token text, lease_until timestamptz,
 PRIMARY KEY(company_id,id), CHECK((status='running')=(lease_token IS NOT NULL AND lease_until IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS ac_tasks_company ON ac_tasks(company_id,created_at DESC);
CREATE INDEX IF NOT EXISTS ac_tasks_queue ON ac_tasks(created_at,id) WHERE status='queued';
CREATE INDEX IF NOT EXISTS ac_tasks_leases ON ac_tasks(lease_until) WHERE status='running';
CREATE TABLE IF NOT EXISTS ac_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, company_id text NOT NULL REFERENCES ac_companies(id), actor_id text REFERENCES ac_users(id),
 action text NOT NULL, target_id text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ac_audit_company ON ac_audit(company_id,id DESC);
INSERT INTO ac_schema_version(version) VALUES(1) ON CONFLICT DO NOTHING;

ALTER TABLE ac_tasks ADD COLUMN IF NOT EXISTS advanced jsonb;
CREATE TABLE IF NOT EXISTS ac_agent_memory (
 company_id text NOT NULL, agent_id text NOT NULL, task_id text NOT NULL, node_id text NOT NULL,
 content text NOT NULL CHECK(octet_length(content)<=1500), created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,agent_id,task_id,node_id),
 FOREIGN KEY(company_id,agent_id) REFERENCES ac_agents(company_id,id),
 FOREIGN KEY(company_id,task_id) REFERENCES ac_tasks(company_id,id)
);
CREATE INDEX IF NOT EXISTS ac_memory_latest ON ac_agent_memory(company_id,agent_id,created_at DESC);
INSERT INTO ac_schema_version(version) VALUES(2) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS ac_tool_connections (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, name text NOT NULL,
 kind text NOT NULL CHECK(kind IN ('builtin','mcp')), alias text NOT NULL DEFAULT '', endpoint text NOT NULL DEFAULT '',
 encrypted_token bytea NOT NULL, enabled boolean NOT NULL DEFAULT true, PRIMARY KEY(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_tool_catalog (
 company_id text NOT NULL, connection_id text NOT NULL, name text NOT NULL, schema jsonb NOT NULL,
 schema_hash text NOT NULL, enabled boolean NOT NULL DEFAULT true,
 PRIMARY KEY(company_id,connection_id,name),
 FOREIGN KEY(company_id,connection_id) REFERENCES ac_tool_connections(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_tool_grants (
 company_id text NOT NULL, agent_id text NOT NULL, connection_id text NOT NULL, tool_name text NOT NULL,
 PRIMARY KEY(company_id,agent_id,connection_id,tool_name),
 FOREIGN KEY(company_id,agent_id) REFERENCES ac_agents(company_id,id),
 FOREIGN KEY(company_id,connection_id,tool_name) REFERENCES ac_tool_catalog(company_id,connection_id,name)
);
CREATE TABLE IF NOT EXISTS ac_tool_calls (
 company_id text NOT NULL, id text NOT NULL, agent_id text NOT NULL, connection_id text NOT NULL, tool_name text NOT NULL,
 task_id text, node_id text, arguments jsonb NOT NULL, schema_hash text NOT NULL,
 status text NOT NULL CHECK(status IN ('pending','queued','running','succeeded','failed','unknown','rejected')),
 approved_by text REFERENCES ac_users(id), lease_token text, lease_until timestamptz, result jsonb,
 error text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,id), UNIQUE(company_id,task_id,node_id),
 FOREIGN KEY(company_id,agent_id) REFERENCES ac_agents(company_id,id),
 FOREIGN KEY(company_id,connection_id,tool_name) REFERENCES ac_tool_catalog(company_id,connection_id,name),
 FOREIGN KEY(company_id,task_id) REFERENCES ac_tasks(company_id,id),
 CHECK((status='running')=(lease_token IS NOT NULL AND lease_until IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS ac_tool_calls_queue ON ac_tool_calls(created_at,id) WHERE status='queued';
CREATE INDEX IF NOT EXISTS ac_tool_calls_lease ON ac_tool_calls(lease_until) WHERE status='running';
CREATE INDEX IF NOT EXISTS ac_tool_calls_company ON ac_tool_calls(company_id,created_at DESC);
CREATE TABLE IF NOT EXISTS ac_artifacts (
 company_id text NOT NULL, id text NOT NULL, call_id text NOT NULL, name text NOT NULL, content text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(company_id,id), UNIQUE(company_id,call_id),
 FOREIGN KEY(company_id,call_id) REFERENCES ac_tool_calls(company_id,id)
);
INSERT INTO ac_schema_version(version) VALUES(3) ON CONFLICT DO NOTHING;

CREATE INDEX IF NOT EXISTS ac_tasks_office_active ON ac_tasks(company_id,status) WHERE status IN ('awaiting_approval','queued','running');
CREATE INDEX IF NOT EXISTS ac_tool_calls_office_active ON ac_tool_calls(company_id,agent_id,status) WHERE status IN ('pending','queued','running');
CREATE INDEX IF NOT EXISTS ac_agents_office ON ac_agents(company_id,department_id,id) WHERE enabled;
INSERT INTO ac_schema_version(version) VALUES(4) ON CONFLICT DO NOTHING;

ALTER TABLE ac_tasks ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'mission' CHECK(kind IN ('mission','meeting'));
CREATE TABLE IF NOT EXISTS ac_org_roles (
 company_id text NOT NULL REFERENCES ac_companies(id), scope text NOT NULL, agent_id text NOT NULL,
 PRIMARY KEY(company_id,scope), FOREIGN KEY(company_id,agent_id) REFERENCES ac_agents(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_objectives (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, title text NOT NULL, goal text NOT NULL,
 target integer NOT NULL CHECK(target BETWEEN 1 AND 1000), created_at timestamptz NOT NULL DEFAULT now(), archived boolean NOT NULL DEFAULT false,
 PRIMARY KEY(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_knowledge (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, title text NOT NULL, content text NOT NULL,
 archived boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_goal_tasks (
 company_id text NOT NULL, objective_id text NOT NULL, task_id text NOT NULL,
 PRIMARY KEY(company_id,task_id), FOREIGN KEY(company_id,objective_id) REFERENCES ac_objectives(company_id,id),
 FOREIGN KEY(company_id,task_id) REFERENCES ac_tasks(company_id,id)
);
CREATE INDEX IF NOT EXISTS ac_goal_tasks_objective ON ac_goal_tasks(company_id,objective_id);
CREATE TABLE IF NOT EXISTS ac_meetings (
 company_id text NOT NULL, id text NOT NULL, task_id text NOT NULL, title text NOT NULL, chair_id text NOT NULL,
 participants jsonb NOT NULL, minutes jsonb, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,id), UNIQUE(company_id,task_id),
 FOREIGN KEY(company_id,task_id) REFERENCES ac_tasks(company_id,id),
 FOREIGN KEY(company_id,chair_id) REFERENCES ac_agents(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_decisions (
 company_id text NOT NULL, id text NOT NULL, meeting_id text NOT NULL, department_id text NOT NULL, title text NOT NULL, goal text NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','delegated','rejected')), task_id text,
 PRIMARY KEY(company_id,id), FOREIGN KEY(company_id,meeting_id) REFERENCES ac_meetings(company_id,id),
 FOREIGN KEY(company_id,department_id) REFERENCES ac_departments(company_id,id),
 FOREIGN KEY(company_id,task_id) REFERENCES ac_tasks(company_id,id),
 CHECK((status='delegated')=(task_id IS NOT NULL))
);
CREATE TABLE IF NOT EXISTS ac_schedules (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, created_by text NOT NULL REFERENCES ac_users(id),
 objective_id text NOT NULL, department_id text NOT NULL, title text NOT NULL, knowledge_ids jsonb NOT NULL,
 interval_minutes integer NOT NULL CHECK(interval_minutes BETWEEN 60 AND 43200),
 max_runs integer NOT NULL CHECK(max_runs BETWEEN 1 AND 30), runs integer NOT NULL DEFAULT 0 CHECK(runs>=0 AND runs<=max_runs),
 auto_queue boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true, next_run timestamptz NOT NULL,
 reason text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,id), FOREIGN KEY(company_id,objective_id) REFERENCES ac_objectives(company_id,id),
 FOREIGN KEY(company_id,department_id) REFERENCES ac_departments(company_id,id)
);
CREATE INDEX IF NOT EXISTS ac_schedules_due ON ac_schedules(next_run,id) WHERE enabled;
CREATE TABLE IF NOT EXISTS ac_schedule_runs (
 company_id text NOT NULL, schedule_id text NOT NULL, scheduled_for timestamptz NOT NULL, task_id text NOT NULL,
 PRIMARY KEY(company_id,schedule_id,scheduled_for), UNIQUE(company_id,task_id),
 FOREIGN KEY(company_id,schedule_id) REFERENCES ac_schedules(company_id,id),
 FOREIGN KEY(company_id,task_id) REFERENCES ac_tasks(company_id,id)
);
INSERT INTO ac_schema_version(version) VALUES(5) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS ac_entitlements (
 company_id text PRIMARY KEY REFERENCES ac_companies(id), plan text NOT NULL CHECK(plan IN ('trial','starter','business','enterprise')),
 status text NOT NULL CHECK(status IN ('active','suspended')), credits bigint NOT NULL DEFAULT 0 CHECK(credits BETWEEN 0 AND 1000000000),
 valid_until timestamptz NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ac_credit_grants (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, credits bigint NOT NULL CHECK(credits BETWEEN 0 AND 1000000),
 plan text NOT NULL, status text NOT NULL, valid_until timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,id)
);
CREATE TABLE IF NOT EXISTS ac_usage_ledger (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, kind text NOT NULL CHECK(kind IN ('model','mcp')),
 reference text NOT NULL, status text NOT NULL CHECK(status IN ('reserved','succeeded','uncertain')),
 reported_tokens integer NOT NULL DEFAULT 0 CHECK(reported_tokens>=0), created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,id)
);
CREATE INDEX IF NOT EXISTS ac_usage_recent ON ac_usage_ledger(company_id,created_at DESC);
CREATE TABLE IF NOT EXISTS ac_rate_windows (
 scope text NOT NULL, bucket bigint NOT NULL, hits integer NOT NULL CHECK(hits>0), PRIMARY KEY(scope,bucket)
);
CREATE INDEX IF NOT EXISTS ac_rate_windows_bucket ON ac_rate_windows(bucket);
INSERT INTO ac_schema_version(version) VALUES(6) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS ac_model_budgets (
 company_id text PRIMARY KEY REFERENCES ac_companies(id), remaining_microusd bigint NOT NULL CHECK(remaining_microusd BETWEEN 0 AND 1000000000000),
 valid_until timestamptz NOT NULL, updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ac_model_budget_grants (
 company_id text NOT NULL REFERENCES ac_companies(id), id text NOT NULL, microusd bigint NOT NULL CHECK(microusd BETWEEN 0 AND 1000000000000),
 valid_until timestamptz NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(company_id,id)
);
ALTER TABLE ac_usage_ledger ADD COLUMN IF NOT EXISTS reserved_microusd bigint NOT NULL DEFAULT 0 CHECK(reserved_microusd>=0);
INSERT INTO ac_schema_version(version) VALUES(8) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS ac_compensations (
 company_id text NOT NULL, original_id text NOT NULL, inverse_id text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(company_id,original_id), UNIQUE(company_id,inverse_id),
 FOREIGN KEY(company_id,original_id) REFERENCES ac_tool_calls(company_id,id),
 FOREIGN KEY(company_id,inverse_id) REFERENCES ac_tool_calls(company_id,id),
 CHECK(original_id<>inverse_id)
);

CREATE TABLE IF NOT EXISTS ac_stripe_bindings (
 company_id text NOT NULL UNIQUE REFERENCES ac_companies(id), subscription_id text PRIMARY KEY,
 customer_id text NOT NULL UNIQUE, price_id text NOT NULL, plan text NOT NULL CHECK(plan IN ('starter','business','enterprise')),
 currency text NOT NULL CHECK(currency='usd'), credits bigint NOT NULL CHECK(credits BETWEEN 1 AND 1000000),
 minimum_paid bigint NOT NULL CHECK(minimum_paid>0), live boolean NOT NULL, closed boolean NOT NULL DEFAULT false,
 paid_through timestamptz NOT NULL DEFAULT '1970-01-01T00:00:00Z', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS ac_stripe_invoices (
 invoice_id text PRIMARY KEY, subscription_id text NOT NULL REFERENCES ac_stripe_bindings(subscription_id), event_id text NOT NULL UNIQUE,
 period_start timestamptz NOT NULL, period_end timestamptz NOT NULL, UNIQUE(subscription_id,period_start), CHECK(period_end>period_start)
);
INSERT INTO ac_schema_version(version) VALUES(10) ON CONFLICT DO NOTHING;

ALTER TABLE ac_stripe_invoices ADD COLUMN IF NOT EXISTS charge_id text;
CREATE UNIQUE INDEX IF NOT EXISTS ac_stripe_invoice_charge ON ac_stripe_invoices(charge_id) WHERE charge_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS ac_stripe_payment_holds (
 live boolean NOT NULL, charge_id text NOT NULL, event_id text NOT NULL UNIQUE, kind text NOT NULL CHECK(kind IN ('charge.refunded','charge.dispute.created')),
 created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(live,charge_id)
);
INSERT INTO ac_schema_version(version) VALUES(11) ON CONFLICT DO NOTHING;
