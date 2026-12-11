'use strict';
const $=id=>document.getElementById(id),company=sessionStorage.getItem('ac-company')||'';
let busy=false;
function el(tag,text,cls){const n=document.createElement(tag);if(text!==undefined)n.textContent=text;if(cls)n.className=cls;return n}
async function api(path){const r=await fetch(path,{headers:{'X-Company-ID':company},cache:'no-store'});if(r.status===401){location.replace('/enterprise.html');throw Error('Sign in required')}const d=await r.json();if(!r.ok)throw Error(d.error||'Request failed');return d}
async function refresh(){if(busy)return;busy=true;$('refresh').disabled=true;try{
 const [companies,d]=await Promise.all([api('/api/companies'),api('/api/billing')]);const c=companies.find(x=>x.id===company);if(!c)throw Error('Company unavailable');
 $('name').textContent=c.name;$('workspace').hidden=false;$('enforced').textContent=d.enforced?'Prepaid credit enforcement enabled':'Local preview — credits are not enforced';
 const ent=d.entitlement;const rows=[['Plan',ent?.plan||'Not provisioned'],['Status',ent?.status||'Inactive'],['Credits',ent?.credits??0],['Valid until',ent?new Date(ent.valid_until).toLocaleString():'—'],['Model budget enforcement',d.model_budget_enforced?'Enabled':'Off'],['Model reservation balance',d.model_budget?'];
 $('metrics').replaceChildren(...rows.map(([title,value])=>{const n=el('div',undefined,'billing-metric');n.append(el('span',title),el('strong',value));return n}));
 $('ledger').replaceChildren(...d.usage.map(u=>{const tr=el('tr');for(const value of [new Date(u.created_at).toLocaleString(),u.kind,u.status,u.reported_tokens,'])tr.append(el('td',value,u.status==='uncertain'&&value===u.status?'unknown':undefined));return tr}));
 if(!d.usage.length){const row=el('tr'),cell=el('td','No recorded dispatches');cell.colSpan=6;row.append(cell);$('ledger').append(row)}
 $('notice').textContent='';
 }catch(e){$('notice').textContent=e.message}finally{busy=false;$('refresh').disabled=false}}
$('refresh').onclick=refresh;if(!company)location.replace('/enterprise.html');else refresh();
+(d.model_budget.remaining_microusd/1000000).toFixed(6):'Not provisioned']];
 $('metrics').replaceChildren(...rows.map(([title,value])=>{const n=el('div',undefined,'billing-metric');n.append(el('span',title),el('strong',value));return n}));
 $('ledger').replaceChildren(...d.usage.map(u=>{const tr=el('tr');for(const value of [new Date(u.created_at).toLocaleString(),u.kind,u.status,u.reported_tokens,u.reference])tr.append(el('td',value,u.status==='uncertain'&&value===u.status?'unknown':undefined));return tr}));
 if(!d.usage.length){const row=el('tr'),cell=el('td','No recorded dispatches');cell.colSpan=5;row.append(cell);$('ledger').append(row)}
 $('notice').textContent='';
 }catch(e){$('notice').textContent=e.message}finally{busy=false;$('refresh').disabled=false}}
$('refresh').onclick=refresh;if(!company)location.replace('/enterprise.html');else refresh();
+((u.reserved_microusd||0)/1000000).toFixed(6),u.reference])tr.append(el('td',value,u.status==='uncertain'&&value===u.status?'unknown':undefined));return tr}));
 if(!d.usage.length){const row=el('tr'),cell=el('td','No recorded dispatches');cell.colSpan=5;row.append(cell);$('ledger').append(row)}
 $('notice').textContent='';
 }catch(e){$('notice').textContent=e.message}finally{busy=false;$('refresh').disabled=false}}
$('refresh').onclick=refresh;if(!company)location.replace('/enterprise.html');else refresh();
+(d.model_budget.remaining_microusd/1000000).toFixed(6):'Not provisioned']];
 $('metrics').replaceChildren(...rows.map(([title,value])=>{const n=el('div',undefined,'billing-metric');n.append(el('span',title),el('strong',value));return n}));
 $('ledger').replaceChildren(...d.usage.map(u=>{const tr=el('tr');for(const value of [new Date(u.created_at).toLocaleString(),u.kind,u.status,u.reported_tokens,u.reference])tr.append(el('td',value,u.status==='uncertain'&&value===u.status?'unknown':undefined));return tr}));
 if(!d.usage.length){const row=el('tr'),cell=el('td','No recorded dispatches');cell.colSpan=5;row.append(cell);$('ledger').append(row)}
 $('notice').textContent='';
 }catch(e){$('notice').textContent=e.message}finally{busy=false;$('refresh').disabled=false}}
$('refresh').onclick=refresh;if(!company)location.replace('/enterprise.html');else refresh();
