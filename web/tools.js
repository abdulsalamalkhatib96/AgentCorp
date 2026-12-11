'use strict';
const $=id=>document.getElementById(id);
const company=sessionStorage.getItem('ac-company')||'';
const base='/api/enterprise/tools';
let workspace={connections:[],catalog:[],grants:[],calls:[],artifacts:[]},agents=[],compensations=[],busy=false;
function el(tag,text){const n=document.createElement(tag);if(text!==undefined)n.textContent=text;return n}
function option(value,label){const n=el('option',label);n.value=value;return n}
function notice(s){$('notice').textContent=s}
function toolKey(connection,tool){return JSON.stringify([connection,tool])}
function name(agent){return agents.find(a=>a.id===agent)?.name||agent}
function connectionName(id){return workspace.connections.find(c=>c.id===id)?.name||id}
async function api(path,body){
 const headers={'X-Company-ID':company};if(body!==undefined)headers['Content-Type']='application/json';
 const r=await fetch(path,body===undefined?{headers}:{method:'POST',headers,body:JSON.stringify(body)});
 if(r.status===401){location.replace('/enterprise.html');throw Error('Sign in required')}
 const data=await r.json();if(!r.ok)throw Error(data.error||'Request failed');return data
}
function entry(title,detail){const d=el('article');d.className='tool-entry';d.append(el('strong',title));if(detail)d.append(el('p',detail));return d}
function btn(label,fn){const b=el('button',label);b.type='button';b.onclick=async()=>{b.disabled=true;try{await fn();await refresh();notice('Saved')}catch(e){notice(e.message)}finally{b.disabled=false}};return b}
function pre(data){return el('pre',typeof data==='string'?data:JSON.stringify(data,null,2))}
function fill(id,children){$(id).replaceChildren(...(children.length?children:[el('p','No entries')]))}
function enabledTools(){return workspace.catalog.filter(t=>t.enabled&&workspace.connections.some(c=>c.id===t.connection_id&&c.enabled))}
function renderCallOptions(){
 const id=$('call-agent').value,prev=$('call-tool').value;
 const options=enabledTools().filter(t=>workspace.grants.some(g=>g.agent_id===id&&g.connection_id===t.connection_id&&g.tool_name===t.name));
 $('call-tool').replaceChildren(...options.map(t=>option(toolKey(t.connection_id,t.name),connectionName(t.connection_id)+' · '+t.name)));
 if(options.some(t=>toolKey(t.connection_id,t.name)===prev))$('call-tool').value=prev;
 renderSchema();
}
function renderCompOptions(){
 const id=$('comp-agent').value;
 $('comp-tool').replaceChildren(...enabledTools().filter(t=>workspace.grants.some(g=>g.agent_id===id&&g.connection_id===t.connection_id&&g.tool_name===t.name)).map(t=>option(toolKey(t.connection_id,t.name),connectionName(t.connection_id)+' · '+t.name)));
}
function renderSchema(){const t=enabledTools().find(t=>toolKey(t.connection_id,t.name)===$('call-tool').value);$('selected-schema').textContent=t?JSON.stringify(t.schema,null,2):'Select an employee with a granted tool.'}
async function refresh(){
 if(busy)return;busy=true;$('workspace').inert=true;
 try{
  const [companies,list,data,comp]=await Promise.all([api('/api/companies'),api('/api/enterprise/agents'),api(base),api(base+'/compensations')]);compensations=comp;
  const c=companies.find(c=>c.id===company);if(!c||!['owner','admin'].includes(c.role))throw Error('Management permission required');
  $('company-name').textContent=c.name;agents=list;workspace=data.workspace;
  $('workspace').hidden=false;
  $('aliases').replaceChildren(...data.aliases.map(a=>option(a,a)));
  $('connection-form').querySelector('button').disabled=!data.aliases.length;
  fill('connections',workspace.connections.map(c=>{const d=entry(c.name,c.kind+' · '+(c.enabled?'enabled':'disabled'));if(c.enabled&&c.kind==='mcp')d.append(btn('Disable',async()=>{if(confirm('Disable this connection and prevent new dispatches?'))await api(base+'/connections/'+c.id+'/disable',{})}));return d}));
  fill('catalog',workspace.catalog.map(t=>{const d=entry(t.name,connectionName(t.connection_id));const details=el('details');details.append(el('summary','Input schema'),pre(t.schema));d.append(details);return d}));
  for(const id of ['grant-agent','call-agent','comp-agent']){const prev=$(id).value;$(id).replaceChildren(...agents.filter(a=>a.enabled).map(a=>option(a.id,a.name)));if(agents.some(a=>a.id===prev&&a.enabled))$(id).value=prev}
  $('grant-tool').replaceChildren(...enabledTools().map(t=>option(toolKey(t.connection_id,t.name),connectionName(t.connection_id)+' · '+t.name)));
  fill('grants',workspace.grants.map(g=>{const d=entry(name(g.agent_id),connectionName(g.connection_id)+' · '+g.tool_name);d.append(btn('Revoke',()=>api(base+'/grants',{AgentID:g.agent_id,ConnectionID:g.connection_id,Tool:g.tool_name,Enabled:false})));return d}));
  renderCallOptions();renderCompOptions();
  const excluded=new Set(compensations.flatMap(c=>[c.original_id,c.inverse_id]));
  $('comp-original').replaceChildren(...workspace.calls.filter(c=>c.status==='succeeded'&&!excluded.has(c.id)).map(c=>option(c.id,c.tool_name+' · '+c.id.slice(0,12))));
  fill('compensations',compensations.map(c=>entry(c.status,'Original '+c.original_id.slice(0,12)+' · inverse '+c.inverse_id.slice(0,12)+(c.saga_task_id?' · saga '+c.saga_task_id.slice(0,12)+' · position '+c.saga_position:''))));
  fill('calls',workspace.calls.map(c=>{const d=entry(c.tool_name,c.status+' · '+name(c.agent_id)+' · '+connectionName(c.connection_id));if(c.task_id)d.append(el('p','Mission '+c.task_id+' / '+c.node_id));d.append(el('small','Exact arguments'),pre(c.arguments));if(c.error)d.append(el('p',c.error));if(c.result!==null&&c.result!==undefined)d.append(el('small','Result'),pre(c.result));if(c.status==='pending')d.append(btn('Approve exact call',async()=>{if(confirm('Approve the exact tool call and arguments shown? This may have real external effects.'))await api(base+'/calls/'+c.id+'/approve',{})}));if(['pending','queued'].includes(c.status))d.append(btn('Reject',()=>api(base+'/calls/'+c.id+'/reject',{})));return d}));
  fill('artifacts',workspace.artifacts.map(a=>{const d=entry(a.name,new Date(a.created_at).toLocaleString());d.append(pre(a.content));return d}));
 }catch(e){notice(e.message)}finally{busy=false;$('workspace').inert=false}
}
function submit(id,fn){$(id).onsubmit=async event=>{event.preventDefault();const b=event.submitter;b.disabled=true;try{await fn();notice('Saved');await refresh()}catch(e){notice(e.message)}finally{b.disabled=false}}}
submit('connection-form',async()=>{const f=$('connection-form');try{await api(base+'/connections',Object.fromEntries(new FormData(f)))}finally{f.elements.Token.value=''}});
submit('grant-form',async()=>{const [connection,tool]=JSON.parse($('grant-tool').value);await api(base+'/grants',{AgentID:$('grant-agent').value,ConnectionID:connection,Tool:tool,Enabled:true})});
submit('call-form',async()=>{const [connection,tool]=JSON.parse($('call-tool').value);await api(base+'/calls',{agent_id:$('call-agent').value,request:{connection_id:connection,tool,arguments:JSON.parse($('args').value)}});$('args').value='{}'});
submit('compensation-form',async()=>{const [connection,tool]=JSON.parse($('comp-tool').value);await api(base+'/compensations/'+$('comp-original').value,{agent_id:$('comp-agent').value,request:{connection_id:connection,tool,arguments:JSON.parse($('comp-args').value)}});$('comp-args').value='{}'});
submit('saga-form',async()=>{const inverses=JSON.parse($('saga-inverses').value);if(!Array.isArray(inverses))throw Error('Expected inverse array');await api(base+'/compensations/mission/'+encodeURIComponent($('saga-task').value.trim()),{inverses});$('saga-inverses').value='[]'});
$('comp-agent').onchange=renderCompOptions;
$('call-agent').onchange=renderCallOptions;$('call-tool').onchange=renderSchema;$('refresh').onclick=refresh;
if(!company)location.replace('/enterprise.html');else refresh();
