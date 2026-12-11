'use strict';
const $=id=>document.getElementById(id),company=sessionStorage.getItem('ac-company')||'',base='/api/company';
let data=null,agents=[],departments=[],role='',busy=false;
function el(tag,text){const n=document.createElement(tag);if(text!==undefined)n.textContent=text;return n}
function notice(s){$('notice').textContent=s}
async function api(path,body){
 const headers={'X-Company-ID':company};if(body!==undefined)headers['Content-Type']='application/json';
 const r=await fetch(path,body===undefined?{headers}:{method:'POST',headers,body:JSON.stringify(body)});
 if(r.status===401){location.replace('/enterprise.html');throw Error('Sign in required')}
 const d=await r.json();if(!r.ok)throw Error(d.error||'Request failed');return d;
}
const employee=id=>agents.find(a=>a.id===id)?.name||id;
const dept=id=>departments.find(d=>d.id===id)?.name||id;
const objective=id=>data.objectives.find(o=>o.id===id)?.title||id;
function selected(id){return [...$(id).selectedOptions].map(o=>o.value)}
function options(id,items,{blank=null}={}){
 const select=$(id),previous=new Set(selected(id));select.replaceChildren();
 if(blank!==null){const o=el('option',blank);o.value='';select.append(o)}
 for(const [value,label] of items){const o=el('option',label);o.value=value;o.selected=previous.has(value);select.append(o)}
 if(!select.multiple&&!Array.from(select.options).some(o=>previous.has(o.value)))select.selectedIndex=0;
}
function item(title,detail){const n=el('article');n.className='entry';n.append(el('strong',title));if(detail)n.append(el('p',detail));return n}
function fill(id,items){$(id).replaceChildren(...(items.length?items:[el('p','No entries')]))}
function action(label,fn){const b=el('button',label);b.type='button';b.onclick=async()=>{b.disabled=true;try{await fn();await refresh();notice('Saved')}catch(e){notice(e.message)}finally{b.disabled=false}};return b}
function post(path,body={}){return api(base+path,body)}
function bind(id,fn){$(id).onsubmit=async e=>{e.preventDefault();const b=e.submitter;b.disabled=true;try{await fn(Object.fromEntries(new FormData(e.currentTarget)));notice('Saved');await refresh()}catch(error){notice(error.message)}finally{b.disabled=false}}}
function orgOptions(){
 const scope=$('scope').value,eligible=agents.filter(a=>a.enabled&&(scope==='executive'||a.department_id===scope));
 options('org-agent',eligible.map(a=>[a.id,a.name]),{blank:'Unassigned'});
 const assigned=data?.organization.find(x=>x.scope===scope);$('org-agent').value=assigned&&eligible.some(a=>a.id===assigned.agent_id)?assigned.agent_id:'';
}
function chairOptions(){const ids=selected('participants'),executive=data?.organization.find(x=>x.scope==='executive'&&x.enabled)?.agent_id;options('chair',agents.filter(a=>ids.includes(a.id)).map(a=>[a.id,a.name]));if(ids.includes(executive)&&!ids.includes($('chair').value))$('chair').value=executive}
async function meetingDetail(m){
 try{const detail=await api(base+'/meetings/'+m.id);$('meeting-title').textContent=detail.title;$('meeting-detail').replaceChildren(el('p','Status: '+detail.status));for(const [i,s] of (detail.steps||[]).entries()){$('meeting-detail').append(el('h3',String(i+1)+'. '+employee(s.agent)+' · '+s.status),el('pre',s.output||'No contribution yet'))}if(detail.minutes)$('meeting-detail').append(el('h3','Minutes'),el('pre',JSON.stringify(detail.minutes,null,2)));if(!$('meeting-dialog').open)$('meeting-dialog').showModal()}catch(e){notice(e.message)}
}
function render(){
 $('summary').textContent=data.objectives.filter(o=>!o.archived).length+' objectives · '+data.meetings.length+' recent meetings · '+data.schedules.filter(s=>s.enabled).length+' active schedules';
 options('scope',[['executive','Executive'],...departments.map(d=>[d.id,'Manager · '+d.name])]);orgOptions();
 fill('organization',[item('Executive',data.organization.find(x=>x.scope==='executive')?.name||'Unassigned'),...departments.map(d=>{const x=data.organization.find(x=>x.scope===d.id);return item(d.name,x?x.name+(x.enabled?'':' · disabled'):'Unassigned')})]);
 fill('objectives',data.objectives.map(o=>{const n=item(o.title+(o.archived?' · archived':''),o.goal);const p=el('progress');p.max=o.target;p.value=Math.min(o.target,o.completed);n.append(el('small',o.completed+' / '+o.target+' completed · '+o.active+' active'),p);if(!o.archived)n.append(action('Archive',()=>post('/objectives/'+o.id+'/archive')));return n}));
 fill('knowledge',data.knowledge.map(k=>{const n=item(k.title+(k.archived?' · archived':''),k.content);if(!k.archived)n.append(action('Archive',()=>post('/knowledge/'+k.id+'/archive')));return n}));
 const objectives=data.objectives.filter(o=>!o.archived).map(o=>[o.id,o.title]),managed=departments.filter(d=>data.organization.some(x=>x.scope===d.id&&x.enabled)).map(d=>[d.id,d.name]),notes=data.knowledge.filter(k=>!k.archived).map(k=>[k.id,k.title]);
 for(const id of ['delegate-objective','schedule-objective'])options(id,objectives);
 for(const id of ['delegate-department','schedule-department'])options(id,managed);
 for(const id of ['delegate-knowledge','schedule-knowledge','meeting-knowledge'])options(id,notes);
 options('participants',agents.filter(a=>a.enabled).map(a=>[a.id,a.name+' · '+dept(a.department_id)]));chairOptions();
 fill('meetings',data.meetings.map(m=>{const n=item(m.title,m.status+' · chair: '+employee(m.chair_id)+' · '+m.participants.length+' participants');if(m.summary)n.append(el('p',m.summary));n.append(action('View transcript',()=>meetingDetail(m)));if(m.status==='awaiting_approval')n.append(action('Approve meeting',async()=>{if(confirm('Approve this meeting and its model requests?'))await api('/api/tasks/'+m.task_id+'/approve',{})}));if(['awaiting_approval','queued'].includes(m.status))n.append(action('Cancel meeting',()=>api('/api/tasks/'+m.task_id+'/cancel',{})));return n}));
 fill('decisions',data.decisions.map(d=>{const n=item(d.title,d.status+' · '+dept(d.department_id)+'\n'+d.goal);if(d.status==='pending')n.append(action('Delegate',()=>post('/decisions/'+d.id+'/delegate')),action('Reject',()=>post('/decisions/'+d.id+'/reject')));if(d.task_id)n.append(el('small','Follow-up mission: '+d.task_id));return n}));
 fill('schedules',data.schedules.map(s=>{const n=item(s.title,(s.enabled?'Enabled':'Disabled')+' · '+s.runs+'/'+s.max_runs+' runs · every '+s.interval_minutes+' minutes · '+(s.auto_queue?'automatic model execution':'approval required'));n.append(el('small',objective(s.objective_id)+' · '+dept(s.department_id)),el('small','Next: '+new Date(s.next_run).toLocaleString()));if(s.reason)n.append(el('p',s.reason));if(s.enabled)n.append(action('Disable future runs',()=>post('/schedules/'+s.id+'/disable')));return n}));
 fill('schedule-runs',data.schedule_runs.map(r=>item(r.status,new Date(r.scheduled_for).toLocaleString()+' · '+r.task_id)));
 $('auto-queue').disabled=role!=='owner';if(role!=='owner')$('auto-queue').checked=false;
}
async function refresh(){if(busy)return;busy=true;$('workspace').inert=true;try{
 const [companies,a,d,s]=await Promise.all([api('/api/companies'),api('/api/enterprise/agents'),api('/api/enterprise/departments'),api(base)]);
 const c=companies.find(c=>c.id===company);if(!c||!['owner','admin'].includes(c.role))throw Error('Management permission required');
 role=c.role;agents=a;departments=d;data=s;$('company-name').textContent=c.name;$('workspace').hidden=false;render();notice('');
 }catch(e){notice(e.message)}finally{busy=false;$('workspace').inert=false}}
bind('organization-form',()=>post('/organization',{scope:$('scope').value,agent_id:$('org-agent').value}));
bind('objective-form',d=>post('/objectives',{...d,target:Number(d.target)}));
bind('knowledge-form',d=>post('/knowledge',d));
bind('delegate-form',()=>post('/delegate',{objective_id:$('delegate-objective').value,department_id:$('delegate-department').value,knowledge_ids:selected('delegate-knowledge')}));
bind('meeting-form',d=>post('/meetings',{...d,chair:$('chair').value,participants:selected('participants'),knowledge_ids:selected('meeting-knowledge')}));
bind('schedule-form',d=>{const value=$('start-at').value;if($('auto-queue').checked&&!confirm('Authorize recurring model requests within the displayed run limits? Provider charges may apply.'))throw Error('Schedule creation cancelled');return post('/schedules',{...d,interval_minutes:Number(d.interval_minutes),max_runs:Number(d.max_runs),objective_id:$('schedule-objective').value,department_id:$('schedule-department').value,knowledge_ids:selected('schedule-knowledge'),auto_queue:$('auto-queue').checked,start_at:value?new Date(value).toISOString():''})});
$('scope').onchange=orgOptions;$('participants').onchange=chairOptions;$('refresh').onclick=refresh;$('close-meeting').onclick=()=>$('meeting-dialog').close();
if(!company)location.replace('/enterprise.html');else refresh();
