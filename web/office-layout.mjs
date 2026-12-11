export const PAGE_SIZE=16;
export const STATUS={
 executing:{label:'Executing tool',color:0xfbbf24,zone:'execution'},
 meeting:{label:'In AI meeting',color:0x818cf8,zone:'collaboration'},
 working:{label:'Working',color:0x34d399,zone:'desk'},
 collaborating:{label:'Parallel collaboration',color:0x60a5fa,zone:'collaboration'},
 planning:{label:'Planning',color:0xa78bfa,zone:'desk'},
 approval:{label:'Awaiting approval',color:0xf59e0b,zone:'review'},
 queued:{label:'Queued',color:0x94a3b8,zone:'desk'},
 idle:{label:'Available',color:0x718096,zone:'desk'}
};
export function statusOf(a){
 if(a.executing>0)return 'executing';
 if(a.meeting>0)return 'meeting';
 if(a.collaborating>0&&a.working>0)return 'collaborating';
 if(a.working>0)return 'working';
 if(a.planning>0)return 'planning';
 if(a.approval>0)return 'approval';
 if(a.queued>0)return 'queued';
 return 'idle';
}
export function buildLayout(agents){
 const groups=new Map();
 for(const a of agents.slice(0,PAGE_SIZE)){
  const id=a.department_id||'operations';
  if(!groups.has(id))groups.set(id,{id,name:a.department||'Operations',agents:[]});
  groups.get(id).agents.push(a);
 }
 const pods=[];
 for(const g of groups.values())for(let i=0;i<g.agents.length;i+=4)
  pods.push({id:g.id+':'+i,name:g.name,agents:g.agents.slice(i,i+4)});
 const cols=Math.max(1,Math.min(3,Math.ceil(Math.sqrt(pods.length||1))));
 const rows=Math.max(1,Math.ceil(pods.length/cols));
 const width=Math.max(22,cols*9+2),depth=rows*8+12;
 const desks=new Map(),zones=[];
 pods.forEach((pod,i)=>{
  const x=(i%cols-(cols-1)/2)*9,z=-depth/2+5+Math.floor(i/cols)*8;
  zones.push({...pod,x,z});
  pod.agents.forEach((a,k)=>{
   const dx=x+(k%2===0?-2:2),dz=z+(k<2?-1.6:1.6);
   desks.set(a.id,{x:dx,z:dz+0.6,deskX:dx,deskZ:dz-0.55,pod:pod.id});
  });
 });
 const hubZ=depth/2-4.3;
 return {width,depth,zones,desks,hubZ,rooms:[
  {name:'Review lounge',zone:'review',x:-width/3,z:hubZ},
  {name:'Collaboration room',zone:'collaboration',x:0,z:hubZ},
  {name:'Execution hub',zone:'execution',x:width/3,z:hubZ}
 ]};
}
export function locationFor(layout,agent,index){
 const desk=layout.desks.get(agent.id);if(!desk)return {x:0,z:0};
 const status=statusOf(agent),zone=STATUS[status].zone;
 if(zone==='desk')return {x:desk.x,z:desk.z};
 const room=layout.rooms.find(r=>r.zone===zone);
 const angle=(index%16)*Math.PI*2/16;
 const radius=zone==='collaboration'?2.45:1.9;
 return {x:room.x+Math.cos(angle)*radius,z:room.z+Math.sin(angle)*radius};
}
export function layoutKey(agents){return JSON.stringify(agents.map(a=>[a.id,a.name,a.color,a.department_id,a.department]));}
