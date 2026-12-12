// Real WebGL smoke test using the bundled MapLibre and an offline DEM tile.
// No npm packages or external map/terrain services are required.
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const {spawn} = require('node:child_process');
const assert = require('node:assert/strict');
const html = fs.readFileSync('public_html/map.html','utf8');
const start = html.indexOf('let activeGlobeSession');
const end = html.indexOf('function browserSupportsOSMVectorMap',start);
assert(start >= 0 && end > start);
const moduleSource = html.slice(start,end);
const maplibre = fs.readFileSync('public_html/maplibre-gl.js');
const leaflet = fs.readFileSync('public_html/leaflet.js');
const leafletCSS = fs.readFileSync('public_html/leaflet.css');
const maplibreCSS = fs.readFileSync('public_html/maplibre-gl.css');
const assetSource = html.slice(html.indexOf('function loadMapAsset('),html.indexOf('let dateSliderAssets;'));
const globeCSS = html.slice(html.indexOf('.pelora-globe-surface {'),html.indexOf('/* The raster layer is only a compatibility fallback'));
const browserCode = async function() {
  const report = async (data) => fetch('/result',{method:'POST',body:JSON.stringify(data)});
  const delay = (ms) => new Promise(resolve=>setTimeout(resolve,ms));
  try {
    window.getGradientColor = ()=>'#ff0000';
    const tile = document.createElement('canvas');
    tile.width=tile.height=128;
    const ctx=tile.getContext('2d');
    ctx.fillStyle='rgb(129,244,0)'; // Terrarium: exactly 500 metres MSL.
    ctx.fillRect(0,0,128,128);
    await fetch('/dem',{method:'POST',body:await new Promise(resolve=>tile.toBlob(resolve,'image/png'))});
    const center=[12,48];
    const map = new maplibregl.Map({
      container:'map', center, zoom:12, pitch:55, maxPitch:80,
      attributionControl:false, fadeDuration:0, renderWorldCopies:false,
      canvasContextAttributes:{preserveDrawingBuffer:true,contextType:'webgl2'},
      style:{version:8,projection:{type:'globe'},sources:{
        dem:{type:'raster-dem',encoding:'terrarium',tileSize:128,maxzoom:13,
          tiles:[location.origin+'/terrain/{z}/{x}/{y}.png']}
      },layers:[{id:'background',type:'background',paint:{'background-color':'#233344'}}],
      terrain:{source:'dem',exaggeration:1}}
    });
    let failure=null;
    map.on('error',event=>{ failure=event.error || event; });
    await new Promise(resolve=>map.once('load',resolve));
    const layer=createGlobeAirLayer(map,error=>{failure=error;});
    map.addLayer(layer);
    const canvas=map.getCanvas(), gl=canvas.getContext('webgl2');
    if (!gl) throw Error('WebGL2 unavailable');
    function readRed() {
      const pixels=new Uint8Array(canvas.width*canvas.height*4);
      gl.readPixels(0,0,canvas.width,canvas.height,gl.RGBA,gl.UNSIGNED_BYTE,pixels);
      let x=0,y=0,n=0;
      for(let i=0;i<pixels.length;i+=4) {
        if(pixels[i]>180 && pixels[i+1]<60 && pixels[i+2]<60) {
          const p=i/4; x+=p%canvas.width; y+=Math.floor(p/canvas.width); n++;
        }
      }
      return n>0 ? {x:x/n,y:y/n,count:n} : null;
    }
    async function point(height) {
      const vertices=new Float32Array(7);
      const marker={lon:center[0],lat:center[1],doseRate:0.2,trackType:'plane',
        popupAltitude:{seaLevel:height,aboveGround:height-500}};
      const h=globeAirHeight(marker);
      if (h!==height) throw Error('physical height discarded');
      writeGlobeAirVertex(vertices,0,marker,h);
      const rendered = new Promise(resolve=>map.once('render',resolve));
      layer.setVertices(vertices);
      await rendered;
      for(let i=0;i<80;i++) {
        await delay(50);
        if(failure) throw failure;
        if(!map.areTilesLoaded()) continue;
        const p=readRed();
        if(p && p.count>=4) return p;
      }
      throw Error('no airborne marker pixels at altitude '+height);
    }
    const lower=await point(600);
    const upper=await point(1500);
    const displacement=Math.hypot(upper.x-lower.x,upper.y-lower.y);
    if(displacement<10) throw Error('aircraft height did not visibly change projection: '+displacement);
    // Verify the distant globe projection as well, with a synthetic larger
    // altitude difference to exceed pixel quantization at planetary scale.
    map.jumpTo({center,zoom:4,pitch:45,bearing:0});
    await delay(1500);
    const near=await point(5000);
    const far=await point(200000);
    const globeDisplacement=Math.hypot(far.x-near.x,far.y-near.y);
    if(globeDisplacement<1) throw Error('globe height did not visibly change projection');
    map.remove();

    // Exercise the real activation path on a Leaflet map with an HTTP origin,
    // a broken remote vector style, and the actual production globe CSS.
    window.map=L.map('map',{center:[48.591,11.838],zoom:8,zoomControl:false,attributionControl:false});
    window.circleMarkers={};
    window.globeMarkerRevision=0;
    window.currentLegendScheme='test';
    window.trackPlaybackActive=false;
    window.trackViewPlaybackActive=false;
    window.currentAppLocale=()=> 'en';
    window.markerLayerEnabled=(name,state)=>!!state[name];
    window.translate=key=>key;
    window.osmRasterTileURL=location.origin+'/terrain/{z}/{x}/{y}.png';
    window.osmAttributionHTML='Test terrain';
    const state={plane:false,ped:true,car:true};
    window.loadSpeedFilterState=()=>({...state});
    globeStyleFactory=()=>location.origin+'/broken-style.json';
    const filter=document.createElement('input');
    filter.id='sfPlane';filter.type='checkbox';
    filter.addEventListener('change',()=>{state.plane=filter.checked;syncAviationGlobe(state);});
    document.body.appendChild(filter);
    filter.click();
    for(let i=0;i<200 && !activeGlobeSession?.ready && !globeUnavailable;i++) await delay(50);
    if(!activeGlobeSession?.ready) throw Error('Aviation activation failed: '+(globeErrorNotice?.title||'timeout'));
    const session=activeGlobeSession;
    const surface=document.querySelector('.pelora-globe-surface');
    if(!surface || getComputedStyle(surface).opacity!=='1' || session.native.getPitch()<40 ||
       !session.native.getTerrain() || !window.map.getContainer().classList.contains('pelora-globe-active')) {
      throw Error('3D surface was not visible after aviation activation');
    }
    state.car=false;syncAviationGlobe(state);
    state.ped=false;syncAviationGlobe(state);
    if(activeGlobeSession!==session) throw Error('Ground filters recreated 3D');
    filter.click();
    if(activeGlobeSession || document.querySelector('.pelora-globe-surface') ||
       window.map.getContainer().classList.contains('pelora-globe-active')) throw Error('2D was not restored');
    // Simulate the shared URL's already-enabled aviation state before activation.
    state.plane=true;syncAviationGlobe(state);
    for(let i=0;i<200 && !activeGlobeSession?.ready && !globeUnavailable;i++) await delay(50);
    if(!activeGlobeSession?.ready) throw Error('Saved aviation state did not activate 3D');
    state.plane=false;syncAviationGlobe(state);
    window.map.remove();
    await report({ok:true,mercatorPixels:displacement,globePixels:globeDisplacement,activation:true});
  } catch(error) {
    await report({ok:false,error:String(error && (error.stack || error.message) || error)});
  }
};
const page='<!doctype html><meta charset="utf-8"><link rel="stylesheet" href="/leaflet.css"><style>html,body,#map{margin:0;width:100%;height:100%;overflow:hidden}'+globeCSS+'</style><div id="map"></div><script src="/leaflet.js"></script><script src="/maplibre.js"></script><script>'+assetSource+'\n'+moduleSource+'\n('+browserCode.toString()+')();</script>';
const dir=fs.mkdtempSync(path.join(os.tmpdir(),'pelora-globe-'));
let dem=null, finish;
const result=new Promise(resolve=>{finish=resolve;});
const server=http.createServer((req,res)=>{
  if(req.method==='POST' && (req.url==='/result'||req.url==='/dem')) {
    const chunks=[]; req.on('data',c=>chunks.push(c)); req.on('end',()=>{
      const data=Buffer.concat(chunks);
      if(req.url==='/dem') dem=data;
      res.end('ok');
      if(req.url==='/result') finish(JSON.parse(data.toString()));
    }); return;
  }
  if(req.url==='/maplibre.js'||req.url==='/static/maplibre-gl.js'){res.setHeader('Content-Type','text/javascript');res.end(maplibre);return;}
  if(req.url==='/leaflet.js'){res.setHeader('Content-Type','text/javascript');res.end(leaflet);return;}
  if(req.url==='/leaflet.css'){res.setHeader('Content-Type','text/css');res.end(leafletCSS);return;}
  if(req.url==='/static/maplibre-gl.css'){res.setHeader('Content-Type','text/css');res.end(maplibreCSS);return;}
  if(req.url.startsWith('/terrain/')&&dem){res.setHeader('Content-Type','image/png');res.end(dem);return;}
  if(req.url==='/'){res.setHeader('Content-Type','text/html');res.end(page);return;}
  res.writeHead(404).end();
});
(async()=>{
  let chrome,timer;
  try {
    await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
    chrome=spawn(process.env.CHROME_BIN||'google-chrome',[
      '--headless','--no-sandbox','--disable-dev-shm-usage','--use-angle=swiftshader',
      '--enable-unsafe-swiftshader','--window-size=800,600','--user-data-dir='+dir,
      'http://127.0.0.1:'+server.address().port
    ],{stdio:'ignore'});
    chrome.on('error',error=>finish({ok:false,error:String(error)}));
    chrome.on('exit',code=>finish({ok:false,error:'Chrome exited: '+code}));
    timer=setTimeout(()=>finish({ok:false,error:'WebGL test timed out'}),45000);
    const output=await result;
    assert(output.ok,output.error);
    assert(output.activation,'Missing aviation activation check');
    console.log('PASS: rendered altitude displacement (local / globe):',output.mercatorPixels.toFixed(2),output.globePixels.toFixed(2),'pixels; aviation checkbox, raster fallback, independent filters and saved state');
  } catch(error) {
    console.error(error);process.exitCode=1;
  } finally {
    clearTimeout(timer);if(chrome) chrome.kill();
    server.closeAllConnections();server.close();
    try{fs.rmSync(dir,{recursive:true,force:true});}catch{}
  }
})();
