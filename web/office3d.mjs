import {statusOf,STATUS,PAGE_SIZE} from './office-layout.mjs';
const $=id=>document.getElementById(id);
const company=sessionStorage.getItem('ac-company')||'';
let page=1,department='',snapshot=null,selected='',engine=null,loading=false,generation=0,stopped=false,timer=null,failed=false;
const reduced=matchMedia('(prefers-reduced-motion: reduce)').matches;
function el(tag,text,cls){const n=document.createElement(tag);if(text!==undefined)n.textContent=text;if(cls)n.className=cls;return n}
function setConnection(state,text){$('connection').dataset.state=state;$('connection-label').textContent=text}
function failRender(reason){failed=true;engine?.destroy();engine=null;$('fallback').hidden=false;$('fallback-reason').textContent=reason;$('zoom-in').disabled=$('zoom-out').disabled=$('reset').disabled=$('quality').disabled=true;$('focus').hidden=true}
function dot(status){return el('span',undefined,'dot '+status)}
function chip(status){const n=el('span',undefined,'status-chip');n.append(dot(status),el('span',STATUS[status].label));return n}
function select(id,focus=false){selected=id;engine?.select(id,focus);renderAgents();renderSelected()}
function renderSelected(){
 const a=snapshot?.agents.find(x=>x.id===selected);
 $('selected-status').replaceChildren();$('selected-details').replaceChildren();
 if(!a){$('selected-name').textContent='Select an employee';$('selected-role').textContent='Click an avatar or workforce row.';$('focus').hidden=true;return}
 $('selected-name').textContent=a.name;$('selected-role').textContent=a.role+' · '+a.department;$('selected-status').append(chip(statusOf(a)));
 for(const [title,key] of [['Working missions','working'],['Planning','planning'],['Parallel collaboration','collaborating'],['AI meetings','meeting'],['Pending approvals','approval'],['Queued work','queued'],['Running tools','executing']])$('selected-details').append(el('dt',title),el('dd',a[key]||0));
 $('focus').hidden=!engine;
}
function renderAgents(){
 const list=$('agents');list.replaceChildren();
 for(const a of snapshot?.agents||[]){
  const button=el('button',undefined,'agent');button.type='button';button.dataset.agentId=a.id;button.dataset.status=statusOf(a);button.setAttribute('aria-pressed',String(a.id===selected));button.setAttribute('aria-label',a.name+' · '+STATUS[statusOf(a)].label);
  const initials=el('span',a.name.slice(0,2).toUpperCase(),'initial'),meta=el('span',undefined,'agent-meta');meta.append(el('strong',a.name),el('small',a.department+' · '+STATUS[statusOf(a)].label));
  button.append(initials,meta,dot(statusOf(a)));button.onclick=()=>select(a.id);list.append(button);
 }
 if(!list.children.length)list.append(el('p','No enabled employees on this page.','empty'));
}
function render(data){
 const prior=snapshot;snapshot=data;
 $('company').textContent=data.company+' · '+(data.mode==='enterprise'?'Enterprise workspace':data.mode==='demo'?'Local demo · scripted':'Local model-backed workspace');
 $('updated').textContent=new Date(data.updated_at).toLocaleTimeString();
 const options=$('department');const previous=department;
 const signature=JSON.stringify(data.departments);
 if(options.dataset.signature!==signature){
  options.replaceChildren(el('option','All departments'));
  options.firstChild.value='';
  for(const d of data.departments){const o=el('option',d.name+' ('+d.agents+')');o.value=d.id;options.append(o)}
  options.dataset.signature=signature;
  options.value=previous;
  // The selector lists at most 100 departments; an active selection may disappear.
  if(previous&&!Array.from(options.options).some(o=>o.value===previous)){department='';page=1;generation++;return}
 }
 $('page').textContent='Page '+page+' of '+Math.max(1,Math.ceil(data.total/(data.page_size||PAGE_SIZE)))+' · '+data.total+' employees';
 $('prev').disabled=page<=1;$('next').disabled=page*(data.page_size||PAGE_SIZE)>=data.total;
 const metrics=$('metrics');metrics.replaceChildren();
 for(const [name,key] of [['Employees','agents'],['Active missions','running'],['Queued missions','queued'],['Approvals','approvals'],['Running tools','tools_running'],['Shared missions','collaborations'],['AI meetings','meetings']]){
  const metric=el('div',undefined,'metric');metric.append(el('span',name),el('strong',data.summary[key]||0));metrics.append(metric)
 }
 if(selected&&!data.agents.some(a=>a.id===selected))selected='';
 engine?.setAgents(data.agents);engine?.select(selected);
 // Avoid replacing keyboard focus on every identical poll.
 if(!prior||JSON.stringify(prior.agents)!==JSON.stringify(data.agents))renderAgents();
 renderSelected();
}
async function refresh(){
 if(loading||stopped||document.hidden)return;
 loading=true;const g=generation;
 try{
  const query=new URLSearchParams({page:String(page),department});
  const response=await fetch('/api/office?'+query,{headers:{'X-Company-ID':company},cache:'no-store',signal:AbortSignal.timeout(8000)});
  if(response.status===401||response.status===403){stopped=true;location.replace('/enterprise.html');return}
  if(!response.ok)throw Error('Office API returned '+response.status);
  const data=await response.json();if(g!==generation)return;
  if(!Array.isArray(data.agents)||!Array.isArray(data.departments)||!data.summary)throw Error('Invalid office snapshot');
  if(page>1&&page>Math.max(1,Math.ceil(data.total/(data.page_size||PAGE_SIZE)))){page=Math.max(1,Math.ceil(data.total/(data.page_size||PAGE_SIZE)));generation++;return}
  render(data);setConnection('live','Live · polling');
 }catch(e){if(g===generation)setConnection(snapshot?'stale':'error',snapshot?'Stale data':'Connection failed');}
 finally{loading=false;if(g!==generation&&!stopped)queueMicrotask(refresh)}
}
$('department').onchange=()=>{department=$('department').value;page=1;generation++;refresh()};
$('prev').onclick=()=>{if(page>1){page--;generation++;refresh()}};
$('next').onclick=()=>{if(snapshot&&page*(snapshot.page_size||PAGE_SIZE)<snapshot.total){page++;generation++;refresh()}};
$('reset').onclick=()=>engine?.reset();$('zoom-in').onclick=()=>engine?.zoomBy(1.2);$('zoom-out').onclick=()=>engine?.zoomBy(1/1.2);$('quality').onchange=()=>engine?.setQuality($('quality').value);$('focus').onclick=()=>engine?.select(selected,true);
for(const [key,s] of Object.entries(STATUS)){const item=el('span',undefined,'legend-item');item.append(dot(key),el('span',s.label));$('legend').append(item)}
async function startRenderer(){
 try{const {createOfficeScene}=await import('./office-scene.mjs');if(stopped)return;engine=createOfficeScene($('scene'),{onSelect:id=>select(id),onFailure:failRender,reducedMotion:reduced});if(snapshot){engine.setAgents(snapshot.agents);engine.select(selected);renderSelected()}}
 catch(e){failRender('Build the local 3D assets with npm ci and npm run build:office, or use a browser with WebGL 2 support.')}
}
function cleanup(){stopped=true;clearInterval(timer);engine?.destroy();engine=null}
window.addEventListener('pagehide',cleanup,{once:true});window.addEventListener('pageshow',e=>{if(e.persisted)location.reload()});
document.addEventListener('visibilitychange',()=>{if(!document.hidden)refresh()});
refresh();startRenderer();timer=setInterval(refresh,2000);
