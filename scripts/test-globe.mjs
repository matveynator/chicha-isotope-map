// Test the production renderer without npm packages or external map tiles.
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {createServer} from 'node:http';
import {spawn} from 'node:child_process';
import {join} from 'node:path';
import {tmpdir} from 'node:os';
import {setTimeout as delay} from 'node:timers/promises';

const html = await readFile('public_html/map.html','utf8');
function section(start,end) {
  const a=html.indexOf(start), b=html.indexOf(end,a);
  assert(a>=0&&b>a,'Cannot find '+start);
  return html.slice(a,b);
}
const mode=section('function globeFilterKey(', 'function openMapLibreGlobe(');
const layer=section('function globeAirHeight(', 'function browserSupportsOSMVectorMap(');

function filterTests() {
  let globeStyleFactory=()=>{},globeUnavailable=false,globeErrorNotice=null,activeGlobeSession=null;
  let opened=0,closed=0,updates=0;
  function markerLayerEnabled(name,state){return !!state[name];}
  function openMapLibreGlobe(){
    opened++;
    activeGlobeSession={cleanup(){closed++;activeGlobeSession=null;},filtersChanged(){updates++;}};
  }
  // The production functions are inserted into this function's lexical scope.
  for(const plane of [false,true]) {
    for(const ped of [false,true]) {
      for(const car of [false,true]) {
        const state={plane,ped,car};
        syncAviationGlobe(state);
        if(!!activeGlobeSession!==plane)throw Error('Incorrect dimensional mode');
        for(const name of ['plane','car','ped']){
          if(globeLayerVisible({layerGroupName:name},state)!==state[name])throw Error('Incorrect layer visibility');
        }
      }
    }
  }
  if(opened!==1||updates!==3)throw Error('Ground filters recreated the renderer');
  syncAviationGlobe({plane:false,ped:true,car:true});
  if(closed!==1||activeGlobeSession)throw Error('3D resources not released');
}
new Function('('+filterTests.toString().replace('// The production functions are inserted into this function\'s lexical scope.',mode)+')();')();
console.log('All eight filter combinations passed.');

const maplibre=await readFile('public_html/maplibre-gl.js');
const css=await readFile('public_html/maplibre-gl.css');
// Synthetic 100 m Terrarium tile, no downloaded DEM necessary.
const terrain=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAIAAAACACAIAAABMXPacAAABLklEQVR4nO3RQQ0AIBDAMEDrCUE6MvpgVbBk+84KdHTA7xqANQBrANYArAFYA7AGYA3AGoA1AGsA1gCsAVgDsAZgDcAagDUAawDWAKwBWAOwBmANwBqANQBrANYArAFYA7AGYA3AGoA1AGsA1gCsAVgDsAZgDcAagDUAawDWAKwBWAOwBmANwBqANQBrANYArAFYA7AGYA3AGoA1AGsA1gCsAVgDsAZgDcAagDUAawDWAKwBWAOwBmANwBqANQBrANYArAFYA7AGYA3AGoA1AGsA1gCsAVgDsAZgDcAagDUAawDWAKwBWAOwBmANwBqANQBrANYArAFYA7AGYA3AGoA1AGsA1gCsAVgDsAZgDcAagDUAawDWAKwBWAOwBmANwBqANQBrANYArAFYA7AHgOwB5GFvpPoAAAAASUVORK5CYII=','base64');

async function browserTest() {
  const check=(ok,message)=>{if(!ok)throw Error(message);};
  const errors=[];
  const native=new maplibregl.Map({
    container:'map',center:[0,0],zoom:9,pitch:50,fadeDuration:0,
    canvasContextAttributes:{contextType:'webgl2',preserveDrawingBuffer:true},
    attributionControl:false,
    style:{version:8,sources:{},layers:[{id:'background',type:'background',paint:{'background-color':'#101010'}}]}
  });
  native.on('error',e=>errors.push(String(e.error||e)));
  const event=name=>new Promise((resolve,reject)=>{
    const timer=setTimeout(()=>reject(Error('Timeout: '+name)),20000);
    native.once(name,()=>{clearTimeout(timer);resolve();});
  });
  try {
    await event('load');
    native.setProjection({type:'globe'});
    native.addSource('pelora-dem',{type:'raster-dem',encoding:'terrarium',tileSize:128,maxzoom:13,tiles:[location.origin+'/terrain/{z}/{x}/{y}.png']});
    native.setTerrain({source:'pelora-dem',exaggeration:1});
    const air=createGlobeAirLayer(native,e=>errors.push(String(e)));
    native.addLayer(air);
    await event('idle');
    const gl=native.getCanvas().getContext('webgl2');
    check(gl,'WebGL2 missing');
    async function pixelHeight(height) {
      const v=new Float32Array(7);
      writeGlobeAirVertex(v,0,{lon:0,lat:0,doseRate:0.1},height);
      check(v[2]===height,'Height lost before GPU upload');
      const frame=event('render');
      air.setVertices(v);
      await frame;
      await new Promise(resolve=>requestAnimationFrame(resolve));
      check(!errors.length,errors.join('\n'));
      const w=gl.drawingBufferWidth,h=gl.drawingBufferHeight;
      const pixels=new Uint8Array(w*h*4);
      gl.readPixels(0,0,w,h,gl.RGBA,gl.UNSIGNED_BYTE,pixels);
      let n=0,y=0;
      for(let i=0;i<pixels.length;i+=4) {
        if(pixels[i]>220&&pixels[i+1]<50&&pixels[i+2]<50){n++;y+=Math.floor(i/4/w);}
      }
      check(n>0,'Air point not visible at '+height+' m');
      return y/n;
    }
    const ground=await pixelHeight(150), plane=await pixelHeight(11000);
    check(plane>ground+5,'Aircraft altitude did not change rendered pixel position');
    const idle=event('idle');
    native.jumpTo({zoom:15,pitch:50,center:[0,0]});
    await idle;
    const droneLow=await pixelHeight(110), droneHigh=await pixelHeight(150);
    check(droneHigh>droneLow+2,'Drone altitude did not change rendered pixel position');
    check(globeAirHeight({trackType:'plane',popupAltitude:{seaLevel:105,aboveGround:5,groundEstimated:false}})===105,'Explicit low drone altitude lost');
    check(globeAirHeight({trackType:'plane',popupAltitude:{recorded:1000}})===null,'Unknown datum invented');
    const vertices=new Float32Array(25000*7);
    const marker={lon:0,lat:0,doseRate:0.1};
    const before=performance.now();
    for(let i=0;i<25000;i++)writeGlobeAirVertex(vertices,i,marker,11000);
    return {aircraftRisePixels:plane-ground,droneRisePixels:droneHigh-droneLow,
      vertexPreparationMs:performance.now()-before,vertices:25000,version:maplibregl.getVersion()};
  } finally {native.remove();}
}
const page='<!doctype html><html><head><meta charset="utf-8"><link rel="stylesheet" href="/maplibre.css"><style>html,body,#map{width:100%;height:100%;margin:0}</style></head><body><div id="map"></div><script src="/maplibre.js"></script><script>const getGradientColor=()=> "rgb(255,0,0)";\n'+layer+'\nwindow.globeTest=('+browserTest.toString()+')();window.globeTest.catch(()=>{});</script></body></html>';
const server=createServer((req,res)=>{
  if(req.url==='/maplibre.js'){res.setHeader('Content-Type','text/javascript');res.end(maplibre);}
  else if(req.url==='/maplibre.css'){res.setHeader('Content-Type','text/css');res.end(css);}
  else if(req.url.startsWith('/terrain/')){res.setHeader('Content-Type','image/png');res.end(terrain);}
  else if(req.url==='/'){res.setHeader('Content-Type','text/html');res.end(page);}
  else {res.statusCode=404;res.end();}
});
await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
const profile=await mkdtemp(join(tmpdir(),'pelora-globe-'));
const chrome=spawn(process.env.CHROME_BIN||'google-chrome',[
  '--headless=new','--no-sandbox','--disable-dev-shm-usage','--use-gl=angle','--use-angle=swiftshader',
  '--enable-unsafe-swiftshader','--window-size=900,700','--remote-debugging-port=0','--user-data-dir='+profile,'about:blank'
],{stdio:'ignore'});
let launchError,socket;
chrome.on('error',e=>{launchError=e;});
const timeout=setTimeout(()=>{console.error('Browser test timed out');chrome.kill();process.exit(1);},90000);
try {
  let port;
  for(let i=0;i<100&&!port;i++){
    if(launchError)throw launchError;
    try{port=(await readFile(join(profile,'DevToolsActivePort'),'utf8')).split('\n')[0];}catch{await delay(100);}
  }
  assert(port,'Chrome debugging port unavailable');
  const tabs=await (await fetch('http://127.0.0.1:'+port+'/json/list')).json();
  const tab=tabs.find(t=>t.type==='page');
  assert(tab,'Chrome page unavailable');
  socket=new WebSocket(tab.webSocketDebuggerUrl);
  await new Promise((resolve,reject)=>{socket.addEventListener('open',resolve,{once:true});socket.addEventListener('error',reject,{once:true});});
  let seq=0;
  const pending=new Map();
  socket.addEventListener('message',event=>{
    const reply=JSON.parse(event.data);
    if(!pending.has(reply.id))return;
    const {resolve,reject}=pending.get(reply.id);pending.delete(reply.id);
    if(reply.error)reject(Error(JSON.stringify(reply.error)));else resolve(reply.result);
  });
  const call=(method,params={})=>new Promise((resolve,reject)=>{
    const id=++seq;pending.set(id,{resolve,reject});socket.send(JSON.stringify({id,method,params}));
  });
  await call('Page.navigate',{url:'http://127.0.0.1:'+server.address().port+'/'});
  let ready=false;
  for(let i=0;i<100&&!ready;i++){
    const r=await call('Runtime.evaluate',{expression:'typeof window.globeTest !== "undefined"',returnByValue:true});
    ready=r.result.value===true;if(!ready)await delay(100);
  }
  assert(ready,'Browser fixture did not initialize');
  const r=await call('Runtime.evaluate',{expression:'window.globeTest',awaitPromise:true,returnByValue:true});
  assert(!r.exceptionDetails,r.exceptionDetails?.exception?.description||JSON.stringify(r.exceptionDetails));
  assert(r.result.value,'Missing browser results');
  console.log(JSON.stringify(r.result.value,null,2));
} finally {
  clearTimeout(timeout);
  if(socket)socket.close();
  chrome.kill();
  server.close();
  await rm(profile,{recursive:true,force:true,maxRetries:5,retryDelay:200});
}
