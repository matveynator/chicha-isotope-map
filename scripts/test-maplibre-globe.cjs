// Regression checks for the optional MapLibre renderer. Node built-ins only.
const fs = require('node:fs');
const assert = require('node:assert/strict');
const {performance} = require('node:perf_hooks');
const html = fs.readFileSync('public_html/map.html','utf8');
const start = html.indexOf('let activeGlobeSession');
const end = html.indexOf('function browserSupportsOSMVectorMap',start);
assert(start >= 0 && end > start);
const source = html.slice(start,end);
const fn = new Function('window','getGradientColor','markerLayerEnabled',source + '\nreturn {globeAirHeight,writeGlobeAirVertex,globeFilterKey,globeLayerVisible,createGlobeAirLayer};');
const {globeAirHeight,writeGlobeAirVertex,globeFilterKey,globeLayerVisible,createGlobeAirLayer} = fn({
  maplibregl:{MercatorCoordinate:{fromLngLat:([lon,lat],h)=>({x:(lon+180)/360,y:0.4,z:h/(40075016.68557849*Math.cos(lat*Math.PI/180))})}},
  devicePixelRatio:1
},()=> 'rgb(12, 128, 250)',(name,state)=>!!state[name]);
const marker = (type,msl,agl) => ({trackType:type,lon:12,lat:48,doseRate:0.1,popupAltitude:{seaLevel:msl,aboveGround:agl}});
assert.equal(globeAirHeight(marker('plane',10500,10000)),10500);
assert.equal(globeAirHeight(marker('plane',503,3)),503);
assert.equal(globeAirHeight(marker('plane',500,0)),null);
assert.equal(globeAirHeight(marker('plane',500,-1)),null);
assert.equal(globeAirHeight(marker('plane',10500,undefined)),10500);
assert.equal(globeAirHeight(marker('plane',undefined,1000)),null);
assert.equal(globeAirHeight(marker('ped',500,2)),null);
assert.equal(globeAirHeight(marker('car',500,5)),null);
const all = {plane:true,ped:true,car:true,live:false};
for (const category of ['plane','ped','car']) assert(globeLayerVisible({layerGroupName:category},all));
assert(!globeLayerVisible({layerGroupName:'car'},{...all,car:false}));
assert(globeLayerVisible({layerGroupName:'plane'},{...all,car:false}));
assert(globeLayerVisible({layerGroupName:'ped'},{...all,car:false}));
assert.notEqual(globeFilterKey(all),globeFilterKey({...all,ped:false}));
const vertices = new Float32Array(14);
writeGlobeAirVertex(vertices,0,marker('plane',10500,10000),10500);
writeGlobeAirVertex(vertices,1,marker('plane',503,3),503);
assert.equal(vertices[2],10500);
assert.equal(vertices[9],503);
assert(vertices[3] > vertices[10] && vertices[3] < 0.001);
assert(Math.abs(vertices[5]-128/255) < 1e-6);
const shaderSources=[];
const uploads=[];
const draws=[];
const gl = new Proxy({
  VERTEX_SHADER:1,FRAGMENT_SHADER:2,COMPILE_STATUS:3,LINK_STATUS:4,ARRAY_BUFFER:5,DYNAMIC_DRAW:6,FLOAT:7,POINTS:8,
  createShader:()=>({}),createProgram:()=>({}),createBuffer:()=>({}),createVertexArray:()=>({}),
  shaderSource:(_,s)=>shaderSources.push(s),getShaderParameter:()=>true,getProgramParameter:()=>true,
  getUniformLocation:(_,s)=>s,bufferData:(_,data)=>uploads.push(data),drawArrays:(_,start,count)=>draws.push(count),
},{get:(obj,key)=>obj[key] ?? (()=>{})});
const layer = createGlobeAirLayer({triggerRepaint(){}},error=>{throw error});
layer.onAdd(null,gl);
layer.setVertices(vertices);
const matrix=new Float32Array(16);
const opts={shaderData:{variantName:'globe',vertexShaderPrelude:'',define:'#define GLOBE'},defaultProjectionData:{mainMatrix:matrix,fallbackMatrix:matrix,tileMercatorCoords:[0,0,1,1],clippingPlane:[0,0,0,0],projectionTransition:1}};
layer.render(gl,opts);
layer.render(gl,opts);
assert.equal(uploads.length,1,'unchanged vertices must not be reuploaded every frame');
assert.deepEqual(draws,[2,2]);
assert.equal(uploads[0][2],10500);
assert(shaderSources[0].includes('a_position.z/GLOBE_RADIUS'));
assert(shaderSources[0].includes('projectTileFor3D(a_position.xy,a_position.w)'));
layer.onRemove(null,gl);
const n=25000, data=new Float32Array(n*7), flight=marker('plane',10500,10000);
const t=performance.now();
for(let i=0;i<n;i++) writeGlobeAirVertex(data,i,flight,10500);
console.log('PASS: physical height, low drone, independent filters, one GPU upload per revision.');
console.log('Synthetic '+n+' airborne vertices: '+(performance.now()-t).toFixed(2)+' ms (CPU only, not a network or browser benchmark).');
