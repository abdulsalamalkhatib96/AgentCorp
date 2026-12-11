import * as THREE from './vendor/three.module.js';
import {OrbitControls} from './vendor/OrbitControls.js';
import {buildLayout,layoutKey,locationFor,statusOf,STATUS} from './office-layout.mjs';

const C={floor:0x24344b,edge:0x121c2d,carpet:0x334965,desk:0xe0e7ed,wood:0xb78b64,dark:0x182638,screen:0x1b2d44,glass:0x6f94b8,white:0xeef2f8};
const clamp=(v,a,b)=>Math.min(b,Math.max(a,v));
export function createOfficeScene(host,{onSelect=()=>{},onFailure=()=>{},reducedMotion=false}={}){
 const renderer=new THREE.WebGLRenderer({antialias:true,alpha:false,powerPreference:'default'});
 renderer.setPixelRatio(Math.min(window.devicePixelRatio||1,1.5));
 renderer.outputColorSpace=THREE.SRGBColorSpace;
 renderer.toneMapping=THREE.ACESFilmicToneMapping;
 renderer.toneMappingExposure=1.16;
 renderer.shadowMap.enabled=false;
 renderer.domElement.setAttribute('aria-label','Interactive three-dimensional office');
 renderer.domElement.setAttribute('role','img');
 renderer.domElement.dataset.renderer='webgl';
 host.append(renderer.domElement);
 const scene=new THREE.Scene();scene.background=new THREE.Color(0x101a2b);scene.fog=new THREE.Fog(0x101a2b,90,150);
 const camera=new THREE.OrthographicCamera(-20,20,20,-20,.1,250);
 const controls=new OrbitControls(camera,renderer.domElement);
 controls.enableDamping=!reducedMotion;controls.dampingFactor=.09;controls.enablePan=true;
 controls.minPolarAngle=.20;controls.maxPolarAngle=Math.PI/2-.13;
 controls.minZoom=.45;controls.maxZoom=3.5;
 scene.add(new THREE.HemisphereLight(0xe9f3ff,0x5e627b,2.1));
 const sun=new THREE.DirectionalLight(0xfff3dc,3.0);sun.position.set(-15,26,18);scene.add(sun);
 const fill=new THREE.DirectionalLight(0x829cff,1.2);fill.position.set(12,13,-18);scene.add(fill);
 const geometry={box:new THREE.BoxGeometry(1,1,1),sphere:new THREE.SphereGeometry(1,12,8),cylinder:new THREE.CylinderGeometry(1,1,1,16),ring:new THREE.RingGeometry(.75,1,28)};
 const materials=new Map(),labels=new Set(),avatars=new Map();
 let root=new THREE.Group(),layout=buildLayout([]),key='',selected='',quality='balanced',frame=0,disposed=false,last=0;
 scene.add(root);
 function mat(color,metalness=0,roughness=.75){
  const key=color+':'+metalness+':'+roughness;
  if(!materials.has(key))materials.set(key,new THREE.MeshStandardMaterial({color,metalness,roughness}));
  return materials.get(key);
 }
 function shape(parent,g,x,y,z,sx,sy,sz,color,metalness=0,roughness=.75){
  const mesh=new THREE.Mesh(geometry[g],mat(color,metalness,roughness));
  mesh.position.set(x,y,z);mesh.scale.set(sx,sy,sz);parent.add(mesh);return mesh;
 }
 const box=(p,x,y,z,w,h,d,c)=>shape(p,'box',x,y,z,w,h,d,c);
 function textSprite(text,{width=4,height=.72,bg='#152238',fg='#f4f7fd',size=32}={}){
  const canvas=document.createElement('canvas');canvas.width=512;canvas.height=96;
  const ctx=canvas.getContext('2d');if(!ctx)throw Error('Canvas label unavailable');
  ctx.fillStyle=bg;ctx.beginPath();ctx.roundRect(0,0,512,96,14);ctx.fill();
  ctx.font='600 '+size+'px system-ui, sans-serif';ctx.fillStyle=fg;ctx.textAlign='center';ctx.textBaseline='middle';
  let label=String(text);while(label.length>1&&ctx.measureText(label).width>480)label=label.slice(0,-2)+'…';
  ctx.fillText(label,256,48,480);
  const tex=new THREE.CanvasTexture(canvas);tex.colorSpace=THREE.SRGBColorSpace;
  const material=new THREE.SpriteMaterial({map:tex,transparent:true,depthTest:false,depthWrite:false});
  const sprite=new THREE.Sprite(material);sprite.scale.set(width,height,1);sprite.renderOrder=20;labels.add(material);return sprite;
 }
 function labelAt(text,x,y,z,options){const sprite=textSprite(text,options);sprite.position.set(x,y,z);root.add(sprite);return sprite}
 function plant(x,z){
  box(root,x,.25,z,.65,.5,.65,0x62738b);
  shape(root,'cylinder',x,.65,z,.075,.55,.075,0x725941);
  shape(root,'sphere',x,1.05,z,.48,.58,.48,0x45a77d);
  shape(root,'sphere',x+.25,.9,z,.30,.35,.32,0x5ec494);
 }
 function desk(d){
  const {deskX:x,deskZ:z}=d;
  box(root,x,.84,z,2.5,.16,1.25,C.desk);
  for(const dx of [-1.03,1.03])box(root,x+dx,.41,z,.13,.82,1.08,0x65758b);
  box(root,x,1.01,z-.37,.19,.22,.18,C.dark);
  box(root,x,1.36,z-.37,1.22,.67,.10,C.dark);
  box(root,x,1.36,z-.31,1.10,.54,.025,0x4384b6);
  for(let i=0;i<3;i++)box(root,x-.32+i*.16,1.35+(i%2)*.09,z-.29,.10,.10,.015,0x89dccd);
  box(root,x,.95,z+.20,.82,.045,.27,0x8e9caf);
  box(root,x+.64,.96,z+.19,.17,.07,.25,0x465970);
  box(root,x-.92,1.02,z+.22,.22,.23,.22,0x8e85c7);
  // Chair and base behind each desk, below the avatar.
  box(root,x,.18,d.z,.62,.10,.62,C.dark);
  shape(root,'cylinder',x,.37,d.z,.08,.36,.08,0x8391a1);
  box(root,x,.61,d.z,.72,.15,.73,0x596e89);
  box(root,x,.92,d.z+.32,.72,.57,.13,0x53667f);
 }
 function room(r){
  const {x,z,zone}=r;
  const floor=zone==='collaboration'?0x354663:zone==='execution'?0x243d54:0x403b58;
  box(root,x,.025,z,6.8,.05,6.4,floor);
  // Low perimeter walls leave an open dollhouse view.
  box(root,x,.35,z-3.08,6.8,.70,.14,0x6e829a);
  box(root,x-3.32,.35,z,.14,.70,6.1,0x5b708b);
  if(zone==='collaboration'){
   shape(root,'cylinder',x,.48,z,.24,.96,.24,0x526984);
   shape(root,'cylinder',x,1.02,z,1.65,.14,1.65,C.wood);
   box(root,x,1.12,z,.82,.07,.62,0x1e344d);
   for(let j=0;j<8;j++){
    const a=j*Math.PI/4;const chair=box(root,x+Math.cos(a)*2.12,.43,z+Math.sin(a)*2.12,.56,.65,.56,0x597496);
    chair.rotation.y=-a;
   }
  }else if(zone==='execution'){
   for(let j=0;j<3;j++){
    const px=x-1.8+j*1.8;box(root,px,1.05,z-1.95,1.38,2.1,.82,C.dark);
    for(let k=0;k<5;k++){box(root,px,.37+k*.30,z-1.52,1.12,.21,.04,0x526b89);box(root,px-.39,.37+k*.30,z-1.49,.12,.08,.04,0x50d3a0)}
   }
  }else{
   box(root,x,.40,z-1.8,4.4,.80,.75,0x8b85a9);
   box(root,x,.87,z-2.12,4.4,.75,.16,0x8b85a9);
   box(root,x,.54,z+.16,2.2,.14,1.0,C.wood);
   for(const dx of [-.8,.8])box(root,x+dx,.25,z+.16,.13,.5,.65,0x7e8794);
  }
  labelAt(r.name,x,2.9,z-2.6,{width:5,height:.83,bg:'#19273b',size:30});
 }
 function avatar(a,index){
  const d=layout.desks.get(a.id);if(!d)return;
  const g=new THREE.Group();g.userData.agent=a.id;
  const tint=/^#[0-9a-f]{6}$/i.test(a.color||'')?a.color:'#8ea9d8';
  const body=new THREE.Group();g.add(body);
  // Low-poly robot avatar: two feet, articulated legs/arms, torso and visor.
  const legs=[],arms=[];
  for(const side of [-1,1]){
   const leg=new THREE.Group();leg.position.set(side*.17,.49,0);body.add(leg);
   box(leg,0,-.23,0,.23,.46,.26,0x52647c);
   box(leg,0,-.48,-.05,.27,.14,.38,0x22334a);legs.push(leg);
   const arm=new THREE.Group();arm.position.set(side*.40,1.0,0);body.add(arm);
   box(arm,0,-.20,0,.20,.44,.24,tint);box(arm,0,-.46,0,.22,.18,.22,0xe5edf6);arms.push(arm);
  }
  box(body,0,.83,0,.65,.62,.42,tint);
  box(body,0,.84,-.22,.28,.20,.035,0x22334a);
  box(body,0,1.18,0,.25,.14,.25,0x72869e);
  const head=shape(body,'sphere',0,1.48,0,.37,.34,.34,0xe4ebf3);
  box(body,0,1.49,-.275,.56,.27,.15,0x15273d);
  for(const x of [-.12,.12])box(body,x,1.50,-.355,.095,.09,.035,0x80d9fd);
  box(body,0,1.82,0,.055,.18,.055,0x94a9bb);
  shape(body,'sphere',0,1.93,0,.085,.085,.085,tint);
  const ring=new THREE.Mesh(geometry.ring,new THREE.MeshBasicMaterial({color:STATUS.idle.color,side:THREE.DoubleSide,transparent:true,opacity:.8}));
  ring.rotation.x=-Math.PI/2;ring.position.y=.035;ring.scale.setScalar(.65);g.add(ring);
  const name=textSprite(a.name,{width:2.6,height:.52,size:35});name.position.set(0,2.29,0);g.add(name);
  const loc=locationFor(layout,a,index);g.position.set(loc.x,0,loc.z);root.add(g);
  const v={g,body,arms,legs,ring,head,agent:a,target:new THREE.Vector3(loc.x,0,loc.z),status:statusOf(a)};
  avatars.set(a.id,v);return v;
 }
 function disposeRoot(){
  for(const a of avatars.values())a.ring.material.dispose();
  for(const m of labels){m.map?.dispose();m.dispose()}labels.clear();avatars.clear();
  scene.remove(root);root.clear();root=new THREE.Group();scene.add(root);
 }
 function reset(){
  const span=Math.max(layout.width,layout.depth);
  controls.target.set(0,.2,0);camera.position.set(span*.83,span*.77,span*.94);
  camera.zoom=1;resize();controls.update();controls.saveState();
 }
 function resize(){
  if(disposed)return;
  const w=Math.max(1,host.clientWidth),h=Math.max(1,host.clientHeight);
  const aspect=w/h,span=Math.max(layout.depth*.62,layout.width*.62/Math.max(.4,aspect),12);
  camera.left=-span*aspect;camera.right=span*aspect;camera.top=span;camera.bottom=-span;
  camera.updateProjectionMatrix();renderer.setSize(w,h,false);
 }
 function rebuild(agents){
  disposeRoot();layout=buildLayout(agents);
  box(root,0,-.25,0,layout.width+.5,.5,layout.depth+.5,C.edge);
  box(root,0,-.025,0,layout.width,.05,layout.depth,C.floor);
  for(const pod of layout.zones){
   box(root,pod.x,.02,pod.z,8.2,.04,6.9,C.carpet);
   box(root,pod.x,.32,pod.z-3.4,8.2,.64,.16,0x70859d);
   box(root,pod.x-4.02,.32,pod.z,.16,.64,6.8,0x657d97);
   labelAt(pod.name,pod.x,2.7,pod.z-3.05,{width:4.7,height:.75,bg:'#233751',size:32});
   for(const a of pod.agents)desk(layout.desks.get(a.id));
   plant(pod.x+3.3,pod.z-2.65);
  }
  for(const r of layout.rooms)room(r);
  agents.forEach(avatar);
  reset();
 }
 function setAgents(agents){
  if(disposed)return;
  const next=layoutKey(agents);
  if(next!==key){key=next;rebuild(agents)}
  agents.forEach((a,i)=>{
   const v=avatars.get(a.id);if(!v)return;v.agent=a;v.status=statusOf(a);
   const p=locationFor(layout,a,i);v.target.set(p.x,0,p.z);
   v.ring.material.color.set(STATUS[v.status].color);
   if(reducedMotion)v.g.position.copy(v.target);
  });
  select(selected,false);
 }
 function select(id,focus=false){
  selected=id||'';
  for(const [k,v] of avatars)v.ring.scale.setScalar(k===selected ? .95 : .65);
  const v=avatars.get(selected);
  if(focus&&v){
   const delta=v.g.position.clone().sub(controls.target);
   controls.target.add(delta);camera.position.add(delta);camera.zoom=Math.max(camera.zoom,1.65);camera.updateProjectionMatrix();controls.update();
  }
 }
 function setQuality(value){
  quality=value;renderer.setPixelRatio(value==='low'?1:Math.min(window.devicePixelRatio||1,1.75));resize();
 }
 function zoomBy(amount){camera.zoom=clamp(camera.zoom*amount,controls.minZoom,controls.maxZoom);camera.updateProjectionMatrix()}
 function animate(t){
  if(disposed)return;
  frame=requestAnimationFrame(animate);
  if(document.hidden){last=t;return}
  if(quality==='low'&&t-last<32)return;
  const dt=Math.min(.05,(t-last)/1000||.016);last=t;
  for(const v of avatars.values()){
   const delta=v.target.clone().sub(v.g.position);const distance=delta.length();
   if(distance>.02&&!reducedMotion){
    const speed=Math.min(distance,dt*4);v.g.position.addScaledVector(delta,speed/distance);
    v.g.rotation.y=Math.atan2(-delta.x,-delta.z);
    const swing=Math.sin(t*.011)*.38;
    v.legs[0].rotation.x=swing;v.legs[1].rotation.x=-swing;v.arms[0].rotation.x=-swing;v.arms[1].rotation.x=swing;
    v.body.position.y=Math.abs(Math.sin(t*.011))*.035;
   }else{
    v.g.position.copy(v.target);v.body.position.y=0;
    for(const limb of [...v.legs,...v.arms])limb.rotation.x=0;
    if(STATUS[v.status].zone==='desk')v.g.rotation.y=0;
    if(!reducedMotion&&['working','planning','executing'].includes(v.status)){
     v.arms[0].rotation.x=-.22+Math.sin(t*.007)*.08;v.arms[1].rotation.x=-.22-Math.sin(t*.007)*.08;
    }
   }
  }
  controls.update();renderer.render(scene,camera);
  renderer.domElement.dataset.frames=String(renderer.info.render.frame);
 }
 const ray=new THREE.Raycaster(),pointer=new THREE.Vector2();let down=null;
 const onDown=e=>{down={x:e.clientX,y:e.clientY}};
 const onUp=e=>{
  if(!down||Math.hypot(e.clientX-down.x,e.clientY-down.y)>7){down=null;return}down=null;
  const r=renderer.domElement.getBoundingClientRect();pointer.set((e.clientX-r.left)/r.width*2-1,-(e.clientY-r.top)/r.height*2+1);ray.setFromCamera(pointer,camera);
  const hits=ray.intersectObjects([...avatars.values()].map(a=>a.g),true);
  for(const h of hits){let node=h.object;while(node&&!node.userData.agent)node=node.parent;if(node?.userData.agent){onSelect(node.userData.agent);break}}
 };
 const onLost=e=>{e.preventDefault();destroy();onFailure('WebGL context lost. Use the accessible workforce list or classic office.')};
 renderer.domElement.addEventListener('pointerdown',onDown);
 renderer.domElement.addEventListener('pointerup',onUp);
 renderer.domElement.addEventListener('webglcontextlost',onLost);
 const observer=new ResizeObserver(resize);observer.observe(host);
 function destroy(){
  if(disposed)return;disposed=true;cancelAnimationFrame(frame);observer.disconnect();
  controls.dispose();renderer.domElement.removeEventListener('pointerdown',onDown);renderer.domElement.removeEventListener('pointerup',onUp);renderer.domElement.removeEventListener('webglcontextlost',onLost);
  disposeRoot();for(const g of Object.values(geometry))g.dispose();for(const m of materials.values())m.dispose();renderer.dispose();renderer.domElement.remove();
 }
 rebuild([]);frame=requestAnimationFrame(animate);
 return {setAgents,select,reset,zoomBy,setQuality,destroy};
}
