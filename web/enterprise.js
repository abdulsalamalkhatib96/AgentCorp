'use strict';
const $=id=>document.getElementById(id);
let companies=[], active=null, generation=0;
const selected=()=>sessionStorage.getItem('ac-company')||'';
function message(s){$('message').textContent=s;$('message').hidden=!s}
async function api(path,body){
 const headers={'X-Company-ID':selected()};if(body!==undefined)headers['Content-Type']='application/json';
 const r=await fetch(path,body===undefined?{headers}:{method:'POST',headers,body:JSON.stringify(body)});
 const d=await r.json();if(!r.ok){const e=Error(d.error||'Request failed');e.status=r.status;throw e}return d;
}
function node(tag,text){const el=document.createElement(tag);el.textContent=text;return el}
function option(value,name){const o=node('option',name);o.value=value;return o}
function action(text,fn){const b=node('button',text);b.type='button';b.onclick=async()=>{b.disabled=true;try{await fn();message('Saved');await refresh()}catch(e){message(e.message)}finally{b.disabled=false}};return b}
function rows(id,items,format,controls){const p=$(id);p.replaceChildren();if(!items.length)p.append(node('p','No entries'));for(const x of items){const row=node('div','');row.className='entry';row.append(node('span',format(x)));if(controls){const c=controls(x);if(c)row.append(c)}p.append(row)}}
function showLogin(){generation++;active=null;sessionStorage.removeItem('ac-company');$('workspace').hidden=true;$('signin').hidden=false}
async function refresh(){
 const version=++generation;
 $('workspace').inert=true;
 try{
  const list=await api('/api/companies');if(version!==generation)return;
  companies=list;let company=companies.find(c=>c.id===selected())||companies[0];if(!company){showLogin();message('No company membership. Contact your administrator.');return}
  active=company;sessionStorage.setItem('ac-company',company.id);
  $('company').replaceChildren(...companies.map(c=>option(c.id,c.name)));$('company').value=company.id;$('role').textContent='Role: '+company.role;
  $('workspace').hidden=false;$('signin').hidden=true;$('create-company').hidden=!companies.some(c=>c.role==='owner');
  const admin=['owner','admin'].includes(company.role);document.querySelectorAll('[data-admin]').forEach(n=>n.hidden=!admin);document.querySelectorAll('[data-owner]').forEach(n=>n.hidden=company.role!=='owner');
  const [deps,agents,providers,members,audit,memory]=await Promise.all([api('/api/enterprise/departments'),api('/api/enterprise/agents'),admin?api('/api/enterprise/providers'):[],admin?api('/api/enterprise/members'):[],admin?api('/api/enterprise/audit'):[],admin?api('/api/enterprise/memory'):[]]);
  if(version!==generation)return;
  rows('departments',deps,x=>x.name);rows('agents',agents,x=>x.name+' · '+x.role+' · '+x.position+(x.enabled?' · enabled':' · disabled'),admin?x=>action(x.enabled?'Disable':'Enable',()=>api('/api/enterprise/agents/'+x.id+'/enabled',{Enabled:!x.enabled})):null);
  $('agent-department').replaceChildren(...deps.map(x=>option(x.id,x.name)));$('agent-provider').replaceChildren(option('','Demo · scripted'),...providers.map(x=>option(x.id,x.name+' · '+x.model)));
  rows('providers',providers,x=>x.name+' · '+x.model);rows('members',members,x=>x.email+' · '+x.role,company.role==='owner'?x=>{
   if(x.role==='owner')return null;const c=node('div','');const select=node('select','');select.append(...['admin','member','viewer'].map(r=>option(r,r)));select.value=x.role;c.append(select,action('Save role',()=>api('/api/enterprise/members/'+x.id+'/role',{Role:select.value})),action('Remove',async()=>{if(confirm('Remove this company membership?'))await api('/api/enterprise/members/'+x.id+'/remove',{})}));return c
  }:null);rows('memory',memory,x=>(agents.find(a=>a.id===x.agent_id)?.name||x.agent_id)+' · '+x.content);rows('audit',audit,x=>new Date(x.created_at).toLocaleString()+' · '+x.action+' · '+x.target_id.slice(0,12));
 }catch(e){if(version!==generation)return;if(e.status===401){showLogin();return}message(e.message||'Enterprise mode is not enabled. Configure DATABASE_URL and restart.')}finally{if(version===generation)$('workspace').inert=false}
}
function bind(form,fn){form.onsubmit=async event=>{event.preventDefault();const submit=event.submitter;submit.disabled=true;try{const d=Object.fromEntries(new FormData(form));if('Position'in d)d.Position=Number(d.Position);await fn(d);form.reset();message('Saved');await refresh()}catch(e){message(e.message)}finally{submit.disabled=false}}}
bind($('login'),d=>api('/api/auth/login',d));bind($('create-company'),async d=>{const c=await api('/api/companies',d);sessionStorage.setItem('ac-company',c.id)});bind($('password'),d=>api('/api/auth/password',d));
document.querySelectorAll('form[data-resource]').forEach(f=>bind(f,d=>api('/api/enterprise/'+f.dataset.resource,d)));
$('company').onchange=()=>{sessionStorage.setItem('ac-company',$('company').value);refresh()};
$('logout').onclick=async()=>{try{await api('/api/auth/logout',{});showLogin();message('Signed out')}catch(e){message(e.message)}};
$('clear-memory').onclick=async()=>{if(!confirm('Clear saved agent memory for this company?'))return;try{await api('/api/enterprise/memory/clear',{});message('Memory cleared');await refresh()}catch(e){message(e.message)}};
refresh();
