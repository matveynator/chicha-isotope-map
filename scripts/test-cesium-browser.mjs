import {spawn} from 'node:child_process';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import assert from 'node:assert/strict';
const delay = ms => new Promise(resolve => setTimeout(resolve,ms));
const dir = await mkdtemp(join(tmpdir(),'pelora-cesium-cdp-'));
const browserCandidates = [process.env.CHROME_BIN, 'google-chrome', 'chromium', 'chromium-browser'].filter(Boolean);
const browser = browserCandidates[0];
let chromeStderr = '';
const chrome = spawn(browser,
  ['--headless','--no-sandbox','--disable-dev-shm-usage','--enable-unsafe-swiftshader','--use-angle=swiftshader','--disable-backgrounding-occluded-windows','--disable-renderer-backgrounding','--disable-background-timer-throttling','--remote-debugging-port=0','--window-size=960,720','--user-data-dir='+dir,'about:blank'],{stdio:['ignore','ignore','pipe']});
chrome.stderr?.on('data', chunk => { chromeStderr = (chromeStderr + chunk).slice(-8000); });
chrome.on('error', error => { chromeStderr = (chromeStderr + '\n' + error.message).slice(-8000); });
let socket;
try {
  let port;
  for(let i=0;i<300&&!port&&chrome.exitCode===null;i++){
    try {port=(await readFile(join(dir,'DevToolsActivePort'),'utf8')).split('\n')[0]} catch {await delay(100)}
  }
  assert(port, `Chrome CDP not available (exitCode=${chrome.exitCode ?? 'running'}): ${chromeStderr.trim()}`);
  const pages=await (await fetch('http://127.0.0.1:'+port+'/json/list')).json();
  socket=new WebSocket(pages.find(page=>page.type==='page').webSocketDebuggerUrl);
  await new Promise((resolve,reject)=>{socket.onopen=resolve;socket.onerror=reject;});
  let sequence=0;
  const waiting=new Map(), errors=[], failed=[];
  const markerRequests = [];
  socket.onmessage=function(event){
    const reply=JSON.parse(event.data), resolve=waiting.get(reply.id);
    if(resolve){waiting.delete(reply.id);resolve(reply.result||reply.error);}
    if(reply.method==='Runtime.exceptionThrown') errors.push(reply.params.exceptionDetails.exception?.description);
    if(reply.method==='Runtime.consoleAPICalled' && reply.params.type==='error') errors.push(reply.params.args.map(a=>a.description||a.value).join(' '));
    if (reply.method === 'Network.responseReceived') {
      const response = reply.params.response;
      if (response.status >= 400 && response.url.includes('127.0.0.')) failed.push(response.url + ': ' + response.status);
      if (response.url.includes('/stream_markers') || response.url.includes('/stream_filtered_markers')) {
        markerRequests.push({url:response.url, status:response.status});
      }
    }
  };
  const call=(method,params={})=>new Promise(resolve=>{const id=++sequence;waiting.set(id,resolve);socket.send(JSON.stringify({id,method,params}));});
  const run=async expression=>{
    const response=await call('Runtime.evaluate',{expression,returnByValue:true});
    return response.result?.value;
  }
  async function until(expression,message,timeout=14000){
    const ends=Date.now()+timeout;
    do {const result=await run(expression);if(result)return result;await delay(40);} while(Date.now()<ends);
    throw new Error(message+'; '+JSON.stringify({errors,failed}));
  }
  async function markerRequestFor(endpoint, startIndex = 0) {
    const ends = Date.now() + 14000;
    while (Date.now() < ends) {
      const request = markerRequests.slice(startIndex).find(entry => {
        const url = new URL(entry.url);
        return url.pathname === endpoint && url.searchParams.get('liveOnly') !== '1';
      });
      if (request) return request;
      await delay(40);
    }
    throw new Error('No request for ' + endpoint + '; ' + JSON.stringify(markerRequests));
  }
  await call('Runtime.enable');
  await call('Network.enable');
  await call('Page.enable');
  await call('Network.setBlockedURLs',{urls:['https://*']});
  const repeats = Number(process.env.PELORA_BENCH_REPEATS || 0);
  await call('Page.addScriptToEvaluateOnNewDocument',{source:`
    document.addEventListener('load', function(event) {
      if (!event.target.src?.endsWith('/Cesium.js')) return;
      const render = Cesium.Scene.prototype.render;
      Cesium.Scene.prototype.render = function(time) {
        window.testCesiumScene = this;
        return render.call(this, time);
      };
      const add = Cesium.PointPrimitiveCollection.prototype.add;
      Cesium.PointPrimitiveCollection.prototype.add = function(options) {
        const point = add.call(this, options);
        window.testCesiumPoints ||= new Map();
        window.testCesiumPoints.set(options.id.sourceMarker.id, point);
        return point;
      };
    }, true);
  `});
  const origin=process.argv[2];
  assert(origin, 'Expected application URL');
  const bounds='&minLat=49.39&maxLat=49.44&minLon=14.39&maxLon=14.45&zoom=13';
  async function open(query) {
    const previousOrigin = await run('performance.timeOrigin');
    await call('Page.navigate',{url:origin+'/?'+query+bounds});
    await until(`performance.timeOrigin !== ${previousOrigin} && document.querySelector("#sfPlane") !== null`,'Map controls missing');
  }
  if (repeats) {
    await call('Page.addScriptToEvaluateOnNewDocument', {source:`
      const startup = window.startup = {nativeOnline: navigator.onLine};
      // A Linux namespace with only loopback looks offline to Chromium even
      // while the fixture server is reachable. Keep the application online
      // and leave all actual request delays to the kernel shaper.
      Object.defineProperty(navigator, 'onLine', {get: () => true});
      addEventListener('DOMContentLoaded', function() { startup.interface = performance.now(); });
      const openEventSource = window.EventSource;
      window.EventSource = class extends openEventSource {
        constructor(...args) {
          super(...args);
          this.addEventListener('open', () => { startup.sse ??= performance.now(); }, {once: true});
          this.addEventListener('message', () => { startup.received ??= performance.now(); }, {once: true});
        }
      };
      function measureFrame() {
        if (typeof circleMarkers !== 'undefined' && Object.keys(circleMarkers).length) {
          startup.first ??= performance.now();
          if (typeof markerSettledToken !== 'undefined' && markerSettledToken === markerLoadToken) {
            startup.complete = performance.now();
            return;
          }
        }
        requestAnimationFrame(measureFrame);
      }
      requestAnimationFrame(measureFrame);
    `});
    const runs = [];
    for (let index = 0; index < repeats; index++) {
      for (const cache of ['cold', 'warm']) {
        if (cache === 'cold') {
          await call('Network.clearBrowserCache');
          await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
        }
        await open('speed=ped,car&perf=1');
        markerRequests.length = 0;
        try {
          await until('window.startup && Number.isFinite(startup.complete)', 'Visible stream timed out', 90000);
        } catch (error) {
          const browserState = await run(`({startup:window.startup, zoom:window.map?.getZoom(), settled:window.markerSettledToken,
            active:window.markerLoadToken, rendered:Object.keys(window.circleMarkers ?? {}).length,
            resources:performance.getEntriesByType('resource').map(entry => ({url:entry.name, end:entry.responseEnd})).slice(-20)})`);
          throw new Error(JSON.stringify({cache, index, markerRequests, browserState}), {cause:error});
        }
        const sample = await run(`(() => {
          const navigation = performance.getEntriesByType('navigation')[0];
          const resources = performance.getEntriesByType('resource').filter(entry => entry.name.startsWith(location.origin));
          const transfer = [navigation, ...resources];
          return { ...startup, dns:navigation.domainLookupEnd-navigation.domainLookupStart,
            tcp:(navigation.secureConnectionStart || navigation.connectEnd)-navigation.connectStart,
            tls:navigation.secureConnectionStart ? navigation.connectEnd-navigation.secureConnectionStart : 0,
            ttfb:navigation.responseStart, html:navigation.responseEnd,
            protocol:navigation.nextHopProtocol, htmlBytes:navigation.encodedBodySize,
            bytes:transfer.reduce((sum, entry) => sum + entry.transferSize, 0), requests:transfer.length,
            phases:Object.fromEntries(performance.getEntriesByType('mark').map(mark => [mark.name, mark.startTime])) };
        })()`);
        runs.push({cache, ...sample});
      }
    }
    const statistics = {};
    for (const cache of ['cold', 'warm']) {
      const samples = runs.filter(run => run.cache === cache);
      statistics[cache] = {};
      for (const metric of ['interface', 'first', 'complete', 'htmlBytes', 'bytes', 'requests']) {
        const sorted = samples.map(sample => sample[metric]).sort((a, b) => a - b);
        const midpoint = Math.floor(sorted.length / 2);
        const median = sorted.length % 2 ? sorted[midpoint] : (sorted[midpoint - 1] + sorted[midpoint]) / 2;
        statistics[cache][metric] = {median, p95: sorted[Math.ceil(sorted.length * 0.95) - 1]};
      }
    }
    console.log(JSON.stringify({runs, statistics}));
  } else {
  await call('Page.addScriptToEvaluateOnNewDocument', {
    source: 'Object.defineProperty(Document.prototype, "hasFocus", {value: () => false});'
  });
  await open('speed=ped,car&view=2d');
  assert(await run(`(() => {
    const button = document.querySelector('#shortLinkDisplay');
    return button instanceof HTMLButtonElement && button.getClientRects().length > 0 && !button.dataset.href;
  })()`), 'Short-link button should be visible before any preview');
  assert(await run(`(() => {
    const shortLink = document.querySelector('#shortLinkDisplay');
    const layerControl = document.querySelector('.leaflet-control-layers-toggle');
    const filters = document.querySelector('.speed-filter-control');
    const shortBounds = shortLink.getBoundingClientRect();
    const layerBounds = layerControl.getBoundingClientRect();
    const center = document.elementFromPoint(shortBounds.left + shortBounds.width / 2, shortBounds.top + shortBounds.height / 2);
    return shortBounds.bottom <= layerBounds.top && layerBounds.bottom <= filters.getBoundingClientRect().top && shortLink.contains(center);
  })()`), 'The layer control and transport filters should sit below the clickable short-link button');
  await until('Object.keys(circleMarkers).length > 0','No ground measurements');
  assert.equal(await run('typeof Cesium'), 'undefined', '2D loaded Cesium');
  const cesiumCredit = '.leaflet-control-attribution a[href*="cesium.com"]';
  assert.equal(await run(`document.querySelector(${JSON.stringify(cesiumCredit)}) === null`),true);
  assert.equal(await run('performance.getEntriesByType("resource").some(r=>r.name.includes("/api/cesium-terrain/"))'),false);
  await run(`document.querySelector('#sfPlane').click()`);
  await until(`Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackType === 'plane')`, '2D did not load aircraft');
  assert.equal(await run('typeof Cesium'), 'undefined', 'Aircraft filter enabled 3D');
  await run('window.pending2DRedraw = doseMarkerCanvasRenderer._redraw.bind(doseMarkerCanvasRenderer)');
  markerRequests.length = 0;
  await run(`document.querySelector('#mapViewModeButton').click()`);
  await until('window.testCesiumScene && !testCesiumScene.isDestroyed()', '3D button did not open Cesium');
  const cameraBounds = await run(`(() => {
    const bounds = testCesiumScene.camera.computeViewRectangle();
    return {
      minLat: Cesium.Math.toDegrees(bounds.south),
      minLon: Cesium.Math.toDegrees(bounds.west),
      maxLat: Cesium.Math.toDegrees(bounds.north),
      maxLon: Cesium.Math.toDegrees(bounds.east)
    };
  })()`);
  const leafletBounds = await run(`(() => {
    const bounds = map.getBounds();
    return {
      minLat: bounds.getSouthWest().lat,
      minLon: bounds.getSouthWest().lng,
      maxLat: bounds.getNorthEast().lat,
      maxLon: bounds.getNorthEast().lng
    };
  })()`);
  for (const endpoint of ['/stream_markers', '/stream_filtered_markers']) {
    const request = await markerRequestFor(endpoint);
    const params = new URL(request.url).searchParams;
    const requestBounds = {};
    for (const key of ['minLat', 'minLon', 'maxLat', 'maxLon']) {
      const minKey = key.startsWith('min') ? 'min' : 'max';
      const axis = key.endsWith('Lat') ? 'Lat' : 'Lon';
      const actual = Number(params.get(key));
      requestBounds[key] = actual;
      assert(minKey === 'min'
        ? actual >= cameraBounds['min' + axis] - 0.00001 && actual <= cameraBounds['max' + axis] + 0.00001
        : actual <= cameraBounds['max' + axis] + 0.00001 && actual >= cameraBounds['min' + axis] - 0.00001,
      endpoint + ' requested markers outside the Cesium view for ' + key);
      const visibleKey = 'visible' + minKey + axis;
      if (params.has(visibleKey)) {
        assert(Math.abs(Number(params.get(visibleKey)) - cameraBounds[key]) < 0.00001,
          endpoint + ' did not report Cesium visible bounds for ' + key);
      }
    }
    assert(['minLat', 'minLon', 'maxLat', 'maxLon'].some(key =>
      Math.abs(requestBounds[key] - leafletBounds[key]) > 0.00001),
    endpoint + ' still used hidden Leaflet bounds');
  }
  const previousRequestCount = markerRequests.length;
  await run(`(() => {
    testCesiumScene.camera.setView({
      destination: Cesium.Cartesian3.fromDegrees(14.55, 49.41, 25000),
      orientation: {heading: 0, pitch: Cesium.Math.toRadians(-50), roll: 0}
    });
    testCesiumScene.camera.moveEnd.raiseEvent();
  })()`);
  const movedBounds = await run(`(() => {
    const bounds = testCesiumScene.camera.computeViewRectangle();
    return {
      minLat: Cesium.Math.toDegrees(bounds.south),
      minLon: Cesium.Math.toDegrees(bounds.west),
      maxLat: Cesium.Math.toDegrees(bounds.north),
      maxLon: Cesium.Math.toDegrees(bounds.east)
    };
  })()`);
  for (const endpoint of ['/stream_markers', '/stream_filtered_markers']) {
    const movedRequest = await markerRequestFor(endpoint, previousRequestCount);
    const movedParams = new URL(movedRequest.url).searchParams;
    for (const key of ['minLat', 'minLon', 'maxLat', 'maxLon']) {
      const minKey = key.startsWith('min') ? 'min' : 'max';
      const axis = key.endsWith('Lat') ? 'Lat' : 'Lon';
      const actual = Number(movedParams.get(key));
      assert(minKey === 'min'
        ? actual >= movedBounds['min' + axis] - 0.00001 && actual <= movedBounds['max' + axis] + 0.00001
        : actual <= movedBounds['max' + axis] + 0.00001 && actual >= movedBounds['min' + axis] - 0.00001,
      endpoint + ' camera moveEnd requested markers outside the Cesium view for ' + key);
      const visibleKey = 'visible' + minKey + axis;
      if (movedParams.has(visibleKey)) {
        assert(Math.abs(Number(movedParams.get(visibleKey)) - movedBounds[key]) < 0.00001,
          endpoint + ' camera moveEnd did not report Cesium visible bounds for ' + key);
      }
    }
  }
  assert(await run(`(() => {
    try { window.pending2DRedraw(); return true; } catch { return false; }
  })()`), 'A queued Leaflet redraw ran against a detached canvas');
  assert(await run(`Object.values(circleMarkers).every(marker => marker.date === marker.sourceMarker?.date && marker.doseRate === marker.sourceMarker?.doseRate)`),
    'Switching renderers lost marker dates or radiation values');
  await run('window.firstScene=spatialMapSession');
  const combinations = [3,7,5,4,6,2,0,1];
  for (const mask of combinations) {
    await run(`[["#sfPed",1],["#sfCar",2],["#sfPlane",4]].forEach(([selector,bit])=>{
      const checkbox=document.querySelector(selector);
      if (checkbox.checked!==Boolean(${mask}&bit)) checkbox.click();
    })`);
    assert(await run('spatialMapSession===firstScene'),'Transport filter changed the 3D mode');
    assert.equal(await run('document.querySelectorAll(".leaflet-tile-pane img,.leaflet-overlay-pane canvas").length'),0);
    assert.equal(await run('map._handlers.filter(handler=>handler.enabled()).length'),0);
  }
  await run(`document.querySelector('#mapViewModeButton').click()`);
  await until(`!spatialMapSession && document.querySelector(${JSON.stringify(cesiumCredit)}) === null`, '3D button did not restore Leaflet');
  await open('speed=plane');
  await until(`window.testCesiumScene && !testCesiumScene.isDestroyed() &&
    Object.values(circleMarkers).some(m=>Number.isFinite(m.sourceMarker?.ellipsoidHeight))`,
    'Direct URL did not load a physical flight height');
  assert(await run(`(() => {
    const cesium = document.querySelector(${JSON.stringify(cesiumCredit)});
    const leaflet = document.querySelector('.leaflet-control-attribution a[href*="leafletjs.com"]');
    return cesium?.textContent === 'Cesium' && cesium.previousElementSibling === leaflet &&
      getComputedStyle(cesium).font === getComputedStyle(leaflet).font &&
      cesium.parentElement.textContent.includes('OpenStreetMap') &&
      !document.querySelector('.cesium-widget-credits img');
  })()`), '3D credits should use the existing attribution row');
  await until('window.testCesiumPoints && [...testCesiumPoints.values()].some(point=>Cesium.Cartographic.fromCartesian(point.position).height>1100)',
    'The renderer did not use the aircraft altitude');
  await until('performance.getEntriesByType("resource").some(r=>r.name.includes("/api/cesium-terrain/"))',
    'The browser did not request local terrain');
  await until('testCesiumScene.globe.getHeight(Cesium.Cartographic.fromDegrees(14.41,49.41))>400',
    'The scene did not load the DEM surface');
  for (const height of [400000,35786000]) {
    const picked = await call('Runtime.evaluate', {expression:`(async function() {
      const scene = testCesiumScene;
      const marker = new SpatialMarker([49.41,14.41], 10);
      const position = Cesium.Cartesian3.fromDegrees(14.41,49.41,${height});
      marker.sourceMarker = {id:-1,earthFixed:[position.x,position.y,position.z],doseRate:10,date:1700030000};
      testCesiumPoints.delete(-1);
      marker.addTo(map);
      try {
        scene.camera.lookAt(position,new Cesium.HeadingPitchRange(0,-Math.PI/2,Math.max(500000,${height}*0.25)));
        for (let frame=0; frame<10 && !testCesiumPoints.has(-1); frame++) {
          await new Promise(requestAnimationFrame);
        }
        scene.requestRender();
        await new Promise(resolve => scene.postRender.addEventListener(function rendered() {
          scene.postRender.removeEventListener(rendered);
          resolve();
        }));
        const point = testCesiumPoints.get(-1);
        if (!point) return false;
        const windowPoint = Cesium.SceneTransforms.worldToWindowCoordinates(scene, point.position);
        return scene.pick(windowPoint)?.id === marker &&
          Math.abs(Cesium.Cartographic.fromCartesian(point.position).height-${height})<1;
      } finally { map.removeLayer(marker); }
    })()`, awaitPromise:true,returnByValue:true});
    assert(picked.result?.value, 'Failed to render and pick ECEF position at '+height+' m');
  }
  await run(`(() => {
    const scene = testCesiumScene;
    scene.camera.setView({
      destination: Cesium.Cartesian3.fromDegrees(14.41, 49.41, 12000),
      orientation: {heading: Cesium.Math.toRadians(123), pitch: Cesium.Math.toRadians(-47), roll: Cesium.Math.toRadians(9)}
    });
    scene.camera.moveEnd.raiseEvent();
  })()`);
  await until(`new URLSearchParams(location.search).has('camera')`, 'Camera did not reach the URL');
  const sharedCamera = await run(`new URLSearchParams(location.search).get('camera').split(',').map(Number)`);
  assert(Math.abs(sharedCamera[3] - 123) < 0.0001 && Math.abs(sharedCamera[4] + 47) < 0.0001 && Math.abs(sharedCamera[5] - 9) < 0.0001,
    'Camera URL did not capture heading, pitch and roll');
  await run(`document.querySelector('#shortLinkDisplay').click()`);
  await until(`document.querySelector('#shortLinkDisplay').dataset.persisted === 'true'`, 'Camera short link was not persisted by the button');
  const shortLink = await run(`document.querySelector('#shortLinkDisplay').dataset.href`);
  assert(shortLink?.startsWith(origin + '/s/'), 'Button did not create a short URL');
  const previousNavigation = await run('performance.timeOrigin');
  await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
  await call('Page.navigate',{url:shortLink});
  await until(`performance.timeOrigin !== ${previousNavigation} && typeof spatialMapSession !== 'undefined' && !!spatialMapSession`,
    'Short link did not open a 3D scene in a fresh document');
  const restoredCamera = await run('spatialMapSession.view.cameraState()');
  for (let index = 0; index < sharedCamera.length; index++) {
    const tolerance = index === 2 ? 0.01 : 0.0001;
    assert(Math.abs(restoredCamera[index] - sharedCamera[index]) < tolerance,
      'Camera coordinate '+index+' changed after opening the short link');
  }
  await run(`document.querySelector('#mapViewModeButton').click()`);
  await until(`!spatialMapSession && !new URLSearchParams(location.search).has('camera')`, '2D URL retained the 3D camera');
  assert(await run(`document.querySelector('#sfPlane').checked`), 'Switching to 2D disabled the aircraft filter');
  const trackNavigation = await run('performance.timeOrigin');
  await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
  await call('Page.navigate', {url:origin+'/trackid/plane'});
  await until(`performance.timeOrigin !== ${trackNavigation} && typeof spatialMapSession !== 'undefined' && !!spatialMapSession &&
    Object.values(circleMarkers).some(marker => Number.isFinite(marker.sourceMarker?.ellipsoidHeight))`,
    'A direct aircraft track did not open in 3D with its real height');
  await run(`document.querySelector('#mapViewModeButton').click()`);
  await until(`!spatialMapSession && new URLSearchParams(location.search).get('view') === '2d' &&
    Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackID === 'plane')`, 'Switching the aircraft track to 2D lost its markers');
  const flatTrack = await run('location.href');
  const flatNavigation = await run('performance.timeOrigin');
  await call('Page.navigate', {url:flatTrack});
  await until(`performance.timeOrigin !== ${flatNavigation} && typeof circleMarkers !== 'undefined' &&
    Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackID === 'plane')`, 'Explicit 2D aircraft link lost its track');
  assert.equal(await run('typeof Cesium'), 'undefined', 'Explicit 2D aircraft link loaded Cesium');
  assert(!errors.length && !failed.length, JSON.stringify({errors,failed}));
  console.log('Cesium full page: all filter combinations, 3D terrain, airborne and orbital-height primitives passed');
  }
} finally {
  if(socket)socket.close();
  chrome.kill();
  await delay(400);
  await rm(dir,{recursive:true,force:true,maxRetries:5,retryDelay:200});
}
