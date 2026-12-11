import {chromium} from 'playwright';
import assert from 'node:assert/strict';
import {mkdir} from 'node:fs/promises';
const base=process.env.AGENTCORP_BROWSER_URL||'http://localhost:18080';
await mkdir('test-results',{recursive:true});
const browser=await chromium.launch({headless:true,args:['--use-angle=swiftshader','--enable-unsafe-swiftshader','--disable-dev-shm-usage']});
try{
 const page=await browser.newPage({viewport:{width:1440,height:950},reducedMotion:'reduce'});
 const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.goto(base+'/office3d.html');
 await page.locator('#connection[data-state=live]').waitFor();
 await page.locator('#scene canvas[data-renderer=webgl]').waitFor({timeout:30000});
 await page.waitForFunction(()=>Number(document.querySelector('#scene canvas')?.dataset.frames)>2);
 assert.equal(await page.locator('.agent').count(),4);
 assert.equal(await page.locator('#fallback').isVisible(),false);
 assert.equal(await page.locator('#scene canvas').evaluate(c=>!!c.getContext('webgl2')),true);
 await page.locator('.agent').first().click();
 assert.notEqual(await page.locator('#selected-name').textContent(),'Select an employee');
 await page.locator('#focus').click();
 await page.locator('#zoom-out').click();await page.locator('#reset').click();
 await page.screenshot({path:'test-results/office-desktop.png',fullPage:true});
 // Fixture-driven animation/status transition, without requiring a paid model.
 const real=await (await page.request.get(base+'/api/office')).json();
 const a=real.agents[0];let fixture={...real,agents:real.agents.map((x,i)=>({...x,working:i===1?1:0,collaborating:0,executing:i===0?1:0,approval:i===2?1:0})),summary:{...real.summary,tools_running:1,running:1,approvals:1}};
 let disconnected=false;
 await page.route('**/api/office?*',async route=>{
  if(disconnected){await route.abort();return}
  const url=new URL(route.request().url());
  const dept=url.searchParams.get('department');
  const agents=dept?fixture.agents.filter(x=>x.department_id===dept):fixture.agents;
  await route.fulfill({json:{...fixture,agents,total:agents.length}});
 });
 await page.locator('.agent[data-status=executing]').waitFor({timeout:12000});
 await page.locator('.agent[data-status=executing]').click();
 assert.match(await page.locator('#selected-status').textContent(),/Executing tool/);
 await page.locator('#department').selectOption(a.department_id);
 await page.locator('.agent[data-status=approval]').waitFor();
 await page.screenshot({path:'test-results/office-activity.png',fullPage:true});
 disconnected=true;
 await page.locator('#connection[data-state=stale]').waitFor({timeout:12000});
 assert.equal(await page.locator('.agent').count(),4);
 disconnected=false;
 await page.locator('#connection[data-state=live]').waitFor({timeout:12000});
 await page.setViewportSize({width:390,height:844});
 await page.screenshot({path:'test-results/office-mobile.png',fullPage:true});
 assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+2),'mobile horizontal overflow');
 assert.deepEqual(errors,[]);
 const fallback=await browser.newPage({viewport:{width:900,height:700}});
 await fallback.route('**/office-scene.mjs',r=>r.abort());
 await fallback.goto(base+'/office3d.html');
 await fallback.locator('#fallback').waitFor();
 await fallback.locator('.agent').first().click();
 assert.notEqual(await fallback.locator('#selected-name').textContent(),'Select an employee');
 await fallback.close();await page.close();
 console.log('Browser verified: real WebGL2 render, live API, selection, camera, state transitions, stale data, mobile layout and renderer fallback.');
}finally{await browser.close()}
