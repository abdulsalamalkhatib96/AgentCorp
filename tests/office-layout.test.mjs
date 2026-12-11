import test from 'node:test';
import assert from 'node:assert/strict';
import {buildLayout,layoutKey,locationFor,statusOf,PAGE_SIZE} from '../web/office-layout.mjs';
const agent=(id,department_id='d',props={})=>({id,name:id,department_id,department:department_id,color:'#68a9ff',...props});
test('status precedence is derived only from observed activity',()=>{
 assert.equal(statusOf(agent('a')),'idle');
 assert.equal(statusOf(agent('a','d',{queued:1})),'queued');
 assert.equal(statusOf(agent('a','d',{approval:1,queued:1})),'approval');
 assert.equal(statusOf(agent('a','d',{planning:1,approval:1})),'planning');
 assert.equal(statusOf(agent('a','d',{working:1,planning:1})),'working');
 assert.equal(statusOf(agent('a','d',{working:1,collaborating:1})),'collaborating');
 assert.equal(statusOf(agent('a','d',{meeting:1,working:1})),'meeting');
 assert.equal(statusOf(agent('a','d',{executing:1,meeting:1,working:1,collaborating:1})),'executing');
});
test('department pods are bounded, nonoverlapping and stable',()=>{
 const agents=Array.from({length:PAGE_SIZE},(_,i)=>agent('a'+i,'d'+Math.floor(i/5)));
 const layout=buildLayout(agents);
 assert.equal(layout.desks.size,PAGE_SIZE);
 assert.equal(new Set([...layout.desks.values()].map(x=>x.x+','+x.z)).size,PAGE_SIZE);
 assert.ok(layout.zones.every(z=>z.agents.every(a=>a.department_id===z.agents[0].department_id)));
 assert.deepEqual(buildLayout(agents).desks,layout.desks);
 assert.equal(buildLayout([...agents,agent('overflow')]).desks.size,PAGE_SIZE);
 assert.equal(layoutKey(agents),layoutKey(agents.map(a=>({...a,working:1}))));
 assert.notEqual(layoutKey(agents),layoutKey(agents.map(a=>({...a,department_id:'new'}))));
});
test('movement targets represent actual work states and distinct seats',()=>{
 const a=agent('a'),b=agent('b');const l=buildLayout([a,b]);
 assert.deepEqual(locationFor(l,a,0),{x:l.desks.get('a').x,z:l.desks.get('a').z});
 const tool=locationFor(l,{...a,executing:1},0);
 assert.ok(tool.x>0);assert.notDeepEqual(tool,locationFor(l,{...b,executing:1},1));
 assert.ok(locationFor(l,{...a,approval:1},0).x<0);
 assert.equal(locationFor(l,{...a,working:1,collaborating:1},0).z,l.hubZ);
});
