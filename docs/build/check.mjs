// Opens docs/index.html in a browser and checks tabs, links, keys, copying, print and the orb.
// Needs Node 22 or newer and Chrome or Chromium, and takes a few minutes. From the repository:
//
//   CHROME=/path/to/chrome node docs/build/check.mjs
//   CHROME=/path/to/chrome node docs/build/check.mjs DIR    # only pictures of the page, into DIR
import {spawn} from 'node:child_process'; import http from 'node:http'; import os from 'node:os'; import fs from 'node:fs';
const root=import.meta.dirname+'/..', here=os.tmpdir();
const types={html:'text/html',json:'application/json',woff2:'font/woff2',txt:'text/plain'};
const server=http.createServer((q,r)=>{let p=new URL(q.url,'http://x').pathname;if(!p.startsWith('/orbchestra/')){r.writeHead(404).end();return}
 p=p.slice(11);if(p.endsWith('/'))p+='index.html';try{const b=fs.readFileSync(root+p);r.writeHead(200,{'content-type':types[p.split('.').pop()]||'text/plain'}).end(b)}catch{missing.push(p);r.writeHead(404).end()}});
const missing=[];
await new Promise(r=>server.listen(0,'127.0.0.1',r));
const base=`http://127.0.0.1:${server.address().port}/orbchestra/`;
async function browser(...flags){
 const dir=fs.mkdtempSync(here+'/docs-check-');
 const p=spawn(process.env.CHROME,['--headless=new','--no-first-run','--user-data-dir='+dir,'--remote-debugging-port=0','--hide-scrollbars',...flags,'about:blank'],{stdio:['ignore','ignore','pipe']});
 const ws=await new Promise(r=>{let s='';p.stderr.on('data',d=>{s+=d;const m=s.match(/ws:\/\/\S+/);if(m)r(m[0])})});
 const s=new WebSocket(ws);await new Promise(r=>s.onopen=r);let n=0;const wait=new Map();
 s.onmessage=e=>{const m=JSON.parse(e.data);if(m.id){const[a,b]=wait.get(m.id);wait.delete(m.id);m.error?b(new Error(m.error.message)):a(m.result)}};
 const send=(method,params={},sessionId)=>new Promise((a,b)=>{wait.set(++n,[a,b]);s.send(JSON.stringify({id:n,method,params,sessionId}))});
 return {close:async()=>{s.close();p.kill();await new Promise(r=>p.once('exit',r));fs.rmSync(dir,{recursive:true,force:true,maxRetries:5,retryDelay:200})},
 page:async(url,w,h,{dark=false,reduce=false,js=true,media=''}={})=>{
  const {targetId}=await send('Target.createTarget',{url:'about:blank'});const {sessionId}=await send('Target.attachToTarget',{targetId,flatten:true});
  const c=(m,p)=>send(m,p,sessionId);
  await c('Page.enable');await c('Emulation.setDeviceMetricsOverride',{width:w,height:h,deviceScaleFactor:1,mobile:w<500});
  await c('Emulation.setEmulatedMedia',{media,features:[{name:'prefers-color-scheme',value:dark?'dark':'light'},{name:'prefers-reduced-motion',value:reduce?'reduce':'no-preference'}]});
  if(!js)await c('Emulation.setScriptExecutionDisabled',{value:true});
  await c('Page.navigate',{url});await sleep(1200);
  return {c,ev:async x=>{const r=await c('Runtime.evaluate',{expression:x,awaitPromise:true,returnByValue:true});if(r.exceptionDetails)throw new Error(JSON.stringify(r.exceptionDetails).slice(0,500));return r.result.value},
   shot:async(f,clip)=>fs.writeFileSync(f,Buffer.from((await c('Page.captureScreenshot',{format:'png',...(clip?{clip:{...clip,scale:clip.scale||1}}:{})})).data,'base64')),
   key:async k=>{for(const type of['keyDown','keyUp'])await c('Input.dispatchKeyEvent',{type,key:k,code:k,windowsVirtualKeyCode:{ArrowRight:39,ArrowLeft:37,ArrowDown:40,ArrowUp:38,Home:36,End:35,Enter:13,Tab:9}[k],...(k==='Enter'?{text:'\r'}:{})})},
   close:()=>send('Target.closeTarget',{targetId})}}}}
const sleep=t=>new Promise(r=>setTimeout(r,t));
if(process.argv[2]){const b=await browser();fs.mkdirSync(process.argv[2],{recursive:true});
 for(const [w,h] of [[1280,800],[1440,900],[375,800]])for(const dark of [false,true])for(const a of ['start','mac','own','who','post-orbs','linear','rexinstall','reach']){
  const p=await b.page(base+'#'+a,w,h,{dark});await p.shot(`${process.argv[2]}/${a}-${w}${dark?'-dark':''}.png`);await p.close()}
 await b.close();server.close();process.exit()}
const ORB=String.raw`(async()=>{const out={frames:0};const ball=document.querySelector(".ball");out.hidden=ball.hidden;out.hits=[];out.at=[];
const tx=[];for(const e of document.querySelectorAll("main h1,main h2,main h3,main p,main li,main dt,main dd,main h4,main summary,main .row,main .snippet,main .wide,main .demo")){const rs=[],w=document.createTreeWalker(e,4);if(e.matches(".snippet,.wide,.demo,.row"))rs.push(e.getBoundingClientRect());else while(w.nextNode()){const r=document.createRange();r.selectNodeContents(w.currentNode);rs.push(...r.getClientRects())}if(!e.closest("[hidden],details:not([open])>.more"))for(const b of rs)if(b.width)tx.push([b.left,b.top+scrollY,b.right,b.bottom+scrollY,e.tagName+":"+e.textContent.slice(0,25)])}
const H=document.documentElement.scrollHeight;out.H=H;out.sw=document.documentElement.scrollWidth;out.iw=innerWidth;
const raf=()=>new Promise(r=>requestAnimationFrame(r));
let vis=0,cost=0;
const chk=()=>{const b=ball.getBoundingClientRect(),y=scrollY;out.frames++;if(b.bottom>0&&b.top<innerHeight)vis++;if(b.right>innerWidth||b.left<0)out.hits.push("out");
const cx=(b.left+b.right)/2,cy=(b.top+b.bottom)/2+y,rx=b.width/2,ry=b.height/2;
for(const q of tx){const dx=(cx-Math.max(q[0],Math.min(cx,q[2])))/rx,dy=(cy-Math.max(q[1],Math.min(cy,q[3])))/ry;if(dx*dx+dy*dy<.95)out.hits.push([Math.round(cx),Math.round(cy),q[4]])}};
for(const sp of [60,300,-60,-300]){let y=sp>0?0:H;scrollTo(0,y);for(let i=0;i<20;i++){await raf();chk()}
 while(sp>0?y<H-innerHeight:y>0){y+=sp;scrollTo(0,y);await raf();chk()}
 for(let i=0;i<120;i++){await raf();chk()}
 const a=ball.style.transform;for(let i=0;i<5;i++)await raf();out["rest"+sp]=a===ball.style.transform}
out.vis=+(vis/out.frames).toFixed(3);out.n=out.hits.length;out.stops=document.querySelectorAll(".ball").length;out.hits=out.hits.slice(0,8);
return out})()`;
const b=await browser(); const ok=(n,v,x='')=>{if(!v)process.exitCode=1;console.log(v?'PASS':'FAIL',n,x)};
const sel=`[...document.querySelectorAll('.tabs.live')].map(g=>g.dataset.set+':'+[...g.children].find(e=>e.matches('.tab')&&!e.hasAttribute('hidden')).dataset.key)`;
let p=await b.page(base,1280,800);
ok('first visit is Mac',(await p.ev(sel)).filter(x=>x.startsWith('os:')).every(x=>x=='os:mac'));
ok('no sideways scroll 1280',await p.ev('document.documentElement.scrollWidth<=innerWidth'));
await p.ev(`document.querySelector('#mac').parentElement.querySelector('.row').scrollIntoView({block:'center'})`);await sleep(600);
const top=()=>p.ev(`document.querySelector('#mac').parentElement.querySelector('.row').getBoundingClientRect().top`);
let t=await top();await p.ev(`document.querySelector('#tab-mac').focus()`);await p.key('ArrowRight');await sleep(400);
let s=await p.ev(sel);ok('arrow key switches all os groups',s.filter(x=>x.startsWith('os:')).every(x=>x=='os:linux'),s.filter(x=>x.startsWith('os:')).join());
ok('row does not jump',Math.abs(await top()-t)<1,[t,await top()].join());
ok('focus follows, address has anchor',await p.ev(`document.activeElement.getAttribute('aria-selected')=='true'&&location.hash=='#'+document.activeElement.getAttribute('aria-controls')`),await p.ev('location.hash'));
// a lower group with things above changing
await p.ev(`history.replaceState(null,'','#');document.querySelector('#tab-flake-orbstack, #tab-base-orbstack').scrollIntoView({block:'center'})`);
await p.ev(`document.querySelector('#tab-base-orbstack').scrollIntoView({block:'center'})`);await sleep(300);
const low=()=>p.ev(`document.querySelector('#tab-base-orbstack').getBoundingClientRect().top`);t=await low();await p.ev(`document.querySelector('#tab-base-orbstack').click()`);await sleep(300);
ok('lower group does not jump',Math.abs(await low()-t)<1.5,[t,await low()].join());
await p.ev(`document.querySelector('#tab-base-incus').click()`);
await p.c('Page.reload');await sleep(1200);ok('remembered',(await p.ev(sel)).includes('os:linux'));
for(const a of ['mac-flake','byblock','post-orbs-name-priority','type-orb','key-names','own-flake','rex-profile','nix-env']){await p.ev(`location.hash='#${a}'`);await sleep(500);
 const r=await p.ev(`(()=>{const e=document.getElementById('${a}'),q=e.matches('.tab')?e.parentElement:e,b=q.getBoundingClientRect();return [b.top,e.checkVisibility(),e.closest('details')?.open??true]})()`);ok('link to '+a,r[0]>-5&&r[0]<200&&r[1]&&r[2],r.join());}
await p.ev(`scrollTo(0,0)`);await p.ev(`document.querySelector('.pool a').focus()`);await p.key('ArrowDown');ok('stack arrow down',await p.ev(`document.activeElement.hash`)=='#install');
await p.ev(`location.hash='#pool'`);await sleep(600);
const g=()=>p.ev(`[...document.querySelectorAll('.pool a')].map(a=>Math.round(a.getBoundingClientRect().height)).join()`);
ok('stack fits',await p.ev(`document.querySelector('.pool').scrollHeight<=innerHeight`));
await p.ev('scrollBy(0,500)');await sleep(300);
// find in page into hidden text
await p.ev(`location.hash='#start'`);
ok('hidden variants are until-found',await p.ev(`[...document.querySelectorAll('.tab[hidden]')].every(t=>t.getAttribute('hidden')=='until-found')`));
// copy
await p.ev(`navigator.clipboard.writeText=t=>{window.copied=t;return Promise.resolve()};document.querySelector('#generated').closest('.part').querySelector('.snippet button').click()`);
ok('Copy leaves the prompt out',await p.ev('window.copied')=='orbs create\norbs create --pattern "bug-{noun}"');
await p.close();
for(const w of [375,768,1440]){p=await b.page(base,w,800);ok('no sideways scroll '+w,await p.ev('document.documentElement.scrollWidth<=innerWidth'),await p.ev('document.documentElement.scrollWidth'));await p.close()}
p=await b.page(base,1280,800,{reduce:true});t=await p.ev(`document.querySelector('.ball').style.transform`);await p.ev('scrollTo(0,5000)');await sleep(700);ok('reduced motion: orb still, rows equal',t==await p.ev(`document.querySelector('.ball').style.transform`)&&new Set((await p.ev(`[...document.querySelectorAll('.pool a')].map(a=>Math.round(a.getBoundingClientRect().height)).join()`)).split(',')).size<=2);await p.close();

p=await b.page(base,900,1200,{media:'print'});await p.ev(`dispatchEvent(new Event('beforeprint'))`);ok('print has everything and no orb',await p.ev(`getComputedStyle(document.querySelector('.ball')).display=='none'&&[...document.querySelectorAll('.tab')].every(t=>t.checkVisibility())&&[...document.querySelectorAll('.call')].every(c=>c.open)`));await p.close();
// The orb, in each frame of scrolling down and up at two speeds.
for(const w of [1280,375]){p=await b.page(base,w,800);const o=await p.ev(ORB);ok('orb touches no text or box, '+w,!o.hidden&&!o.n,o.frames+' frames '+JSON.stringify(o.hits));ok('orb comes to rest, '+w,o.rest60&&o.rest300&&o['rest-60']&&o['rest-300']);await p.close()}
await b.close();server.close();ok('no missing files',!missing.filter(m=>!/favicon/.test(m)).length,missing.join());
