import {spawn} from 'node:child_process';
import {createHash} from 'node:crypto';
import {mkdtemp,readFile,rm,writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import assert from 'node:assert/strict';
const delay = ms => new Promise(resolve => setTimeout(resolve,ms));
const dir = await mkdtemp(join(tmpdir(),'pelora-cesium-cdp-'));
const browserCandidates = [process.env.CHROME_BIN, 'google-chrome', 'chromium', 'chromium-browser'].filter(Boolean);
const browser = browserCandidates[0];
let chromeStderr = '';
const chrome = spawn(browser,
  ['--headless','--no-sandbox','--disable-dev-shm-usage','--disable-background-networking','--enable-unsafe-swiftshader','--use-angle=swiftshader','--disable-backgrounding-occluded-windows','--disable-renderer-backgrounding','--disable-background-timer-throttling','--enable-precise-memory-info','--remote-debugging-port=0','--window-size=960,720','--user-data-dir='+dir,'about:blank'],{stdio:['ignore','ignore','pipe']});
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
  const markerRegionRoute = '/api/marker-regions/stream';
  const markerStreamRoutes = ['/stream_markers', '/stream_filtered_markers', markerRegionRoute];
  const markerResponses = [];
  const measurementRequests = [];
  let markerHTTPRequests = 0;
  let markerTraffic = null;
  let onRequestPaused = null;
  const markerPacketBinding = 'testRecordMarkerPacket';
  function recordMarkerPacket(markers) {
    if (!markerTraffic) return;
    for (const marker of markers) {
      const {id, trackID, zoom, date, lat, lon, doseRate, countRate, speed, popupAltitude} = marker;
      const key = JSON.stringify([trackID, zoom, id, date, lat, lon, doseRate, countRate, speed, popupAltitude]);
      markerTraffic.received++;
      if (markerTraffic.keys.has(key)) {
        markerTraffic.repeated++;
        markerTraffic.repeatedJSONBytes += Buffer.byteLength(JSON.stringify(marker));
      }
      markerTraffic.keys.add(key);
    }
  }
  socket.onmessage=function(event){
    const reply=JSON.parse(event.data), resolve=waiting.get(reply.id);
    if(resolve){waiting.delete(reply.id);resolve(reply.result||reply.error);}
    if(reply.method==='Runtime.exceptionThrown') errors.push(reply.params.exceptionDetails.exception?.description);
    if(reply.method==='Runtime.consoleAPICalled' && reply.params.type==='error') errors.push(reply.params.args.map(a=>a.description||a.value).join(' '));
    if (reply.method === 'Fetch.requestPaused') onRequestPaused?.(reply.params.requestId);
    if (reply.method === 'Network.requestWillBeSent') {
      const request = reply.params.request;
      const url = new URL(request.url);
      if (markerStreamRoutes.includes(url.pathname)) {
        markerHTTPRequests++;
        if (url.pathname === markerRegionRoute) {
          const postBody = request.postData ?? request.postDataEntries?.map(part =>
            Buffer.from(part.bytes, 'base64').toString('utf8')).join('');
          assert(postBody, 'CDP did not capture the marker region POST body');
          for (const region of JSON.parse(postBody)) {
            measurementRequests.push(new URLSearchParams(region.query));
          }
        } else {
          measurementRequests.push(url.searchParams);
        }
      }
    }
    if (markerTraffic && reply.method === 'Network.eventSourceMessageReceived' &&
        (reply.params.eventName === 'message' || reply.params.eventName === 'markers')) {
      const decoded = JSON.parse(reply.params.data);
      recordMarkerPacket(Array.isArray(decoded) ? decoded : [decoded]);
    }
    if (markerTraffic && reply.method === 'Runtime.bindingCalled' && reply.params.name === markerPacketBinding) {
      recordMarkerPacket(JSON.parse(reply.params.payload));
    }
    if (reply.method === 'Network.responseReceived') {
      const response = reply.params.response;
      if (response.status >= 400 && response.url.includes('127.0.0.')) failed.push(response.url + ': ' + response.status);
      if (markerStreamRoutes.includes(new URL(response.url).pathname)) {
        markerResponses.push({url:response.url, status:response.status});
      }
    }
  };
  const call=(method,params={})=>new Promise(resolve=>{const id=++sequence;waiting.set(id,resolve);socket.send(JSON.stringify({id,method,params}));});
  const run=async expression=>{
    const response=await call('Runtime.evaluate',{expression,returnByValue:true});
    return response.result?.value;
  }
  async function until(condition,message,timeout=14000){
    const ends=Date.now()+timeout;
    do {
      const result = typeof condition === 'function' ? condition() : await run(condition);
      if (result) return result;
      await delay(40);
    } while (Date.now() < ends);
    throw new Error(message+'; '+JSON.stringify({errors,failed}));
  }
  await call('Runtime.enable');
  await call('Network.enable', {maxPostDataSize:65536});
  await call('Page.enable');
  await call('Network.setBlockedURLs',{urls:['https://*']});
  await call('Runtime.addBinding', {name:markerPacketBinding});
  async function startMarkerTraffic() {
    markerTraffic = {keys: new Set(), received: 0, repeated: 0, repeatedJSONBytes: 0};
    // CDP observes native EventSource packets. Multiplexed packets are
    // decoded by fetch and delivered as synthetic events in the page.
    const script = await call('Page.addScriptToEvaluateOnNewDocument', {source:`{
      const dispatch = EventTarget.prototype.dispatchEvent;
      window.testRestoreMarkerDispatch = () => { EventTarget.prototype.dispatchEvent = dispatch; };
      EventTarget.prototype.dispatchEvent = function(event) {
        if (event.type === 'markers' && Array.isArray(event.data?.records)) {
          window.${markerPacketBinding}(JSON.stringify(event.data.records));
        }
        return dispatch.call(this, event);
      };
    }`});
    return async function stopMarkerTraffic() {
      const recordedTraffic = markerTraffic;
      markerTraffic = null;
      await call('Page.removeScriptToEvaluateOnNewDocument', {identifier:script.identifier});
      await run('window.testRestoreMarkerDispatch?.()');
      return recordedTraffic;
    };
  }
  const measureGPUUploads = process.env.PELORA_BENCH_GPU === '1';
  if (measureGPUUploads) {
    await call('Page.addScriptToEvaluateOnNewDocument', {source:`
      window.testGPUUploads = {calls:0, bytes:0, bufferAllocationBytes:0, submissionMS:0};
      for (const contextType of [window.WebGLRenderingContext, window.WebGL2RenderingContext]) {
        if (!contextType) continue;
        for (const method of ['bufferData', 'bufferSubData']) {
          if (!Object.hasOwn(contextType.prototype, method)) continue;
          const original = contextType.prototype[method];
          contextType.prototype[method] = function(...args) {
            const started = performance.now();
            const result = original.apply(this, args);
            const counters = window.testGPUUploads;
            counters.calls++;
            counters.submissionMS += performance.now() - started;
            const source = args[method === 'bufferData' ? 1 : 2];
            if (typeof source === 'number') {
              counters.bufferAllocationBytes += source;
            } else if (source) {
              const offset = args[3] || 0;
              const elementBytes = source.BYTES_PER_ELEMENT || 1;
              counters.bytes += args[4] ? args[4] * elementBytes : source.byteLength - offset * elementBytes;
            }
            return result;
          };
        }
      }
    `});
  }
  const repeats = Number(process.env.PELORA_BENCH_REPEATS || 0);
  await call('Page.addScriptToEvaluateOnNewDocument',{source:`
    document.addEventListener('load', function(event) {
      if (!event.target.src?.endsWith('/Cesium.js')) return;
      const render = Cesium.Scene.prototype.render;
      Cesium.Scene.prototype.render = function(time) {
        window.testCesiumScene = this;
        return render.call(this, time);
      };
      const addBillboard = Cesium.BillboardCollection.prototype.add;
      Cesium.BillboardCollection.prototype.add = function(options) {
        const billboard = addBillboard.call(this, options);
        if (options?.id?.sourceMarker) {
          window.testGroundBillboards ||= new Map();
          window.testGroundBillboards.set(options.id.sourceMarker.trackID, billboard);
          window.testGroundMarkerTexture = options.image;
        }
        return billboard;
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
  if (process.argv[3] === 'space') {
    await call('Page.navigate', {url: origin + '/?view=3d&speed=orbit&zoom=3&minLat=-40&maxLat=60&minLon=-85&maxLon=20'});
    await until(`window.testCesiumPoints && [...testCesiumPoints.values()].some(point =>
      point.id?.sourceMarker?.trackID === 'browser-orbit') && typeof window.__toggleMapPlayback === 'function'`,
      'The orbital overview and playback control did not load');
    assert(await run(`(() => {
      const point = [...testCesiumPoints.values()].find(point => point.id?.sourceMarker?.trackID === 'browser-orbit').id.sourceMarker;
      const view = spatialMapSession.view;
      const opposite = {...point, lat: -point.lat, lon: point.lon + 180, earthFixed: undefined};
      if (!view.isOrbitalPlaybackPointVisible(point) || view.isOrbitalPlaybackPointVisible(opposite)) return false;
      window.__toggleMapPlayback();
      if (!trackPlaybackActive) return false;
      const camera = view.cameraView();
      view.setView(camera.lat, camera.lon + 10, camera.zoom);
      useSpatialViewport(view.cameraView());
      return !trackPlaybackActive && !!spatialMapSession;
    })()`), 'Orbital playback should reject the far side and release the stream on a camera change');
    await call('Page.navigate', {url: origin + '/trackid/browser-space-altitude?view=3d&speed=orbit'});
    await until(`window.testCesiumPoints && [...testCesiumPoints.values()].some(point =>
      point.id.sourceMarker?.trackID === 'browser-space-altitude' &&
      point.id.sourceMarker?.speed === 0 &&
      Math.abs(Cesium.Cartographic.fromCartesian(point.position).height - 2200000) < 1)`,
      'The measured space altitude should render without orbital speed');
    await call('Page.navigate', {url: origin + '/trackid/browser-atomfast?view=3d&speed=plane'});
    await until(`window.testCesiumPoints && [...testCesiumPoints.values()].some(point =>
      point.id.sourceMarker?.trackID === 'browser-atomfast' &&
      point.id.sourceMarker?.popupAltitude?.recordedDatumUnknown &&
      Math.abs(Cesium.Cartographic.fromCartesian(point.position).height - 8450) < 1)`,
      'The AtomCloud aircraft lost its estimated display height');
    await call('Page.navigate', {url: origin + '/space'});
    await until(`document.getElementById('spacecraft')?.value === 'Orion'`, 'The archive should list spacecraft without coordinates');
    await run("document.getElementById('space-plot').click()");
    await until(`!document.getElementById('space-chart')?.hidden && document.getElementById('space-status')?.textContent.includes('µGy/h')`,
      'The archive did not chart the Orion reading');
    assert(!errors.length && !failed.length, JSON.stringify({errors, failed}));
    console.log('Cesium space track, AtomCloud height and RadLab archive passed');
  } else if (repeats) {
    const simulatedRTT = Number(process.env.PELORA_BENCH_CDP_RTT || 0);
    if (simulatedRTT) {
      const throughput = Number(process.env.PELORA_BENCH_CDP_MBPS || 20) * 125000;
      await call('Network.emulateNetworkConditions', {
        offline:false, latency:simulatedRTT, downloadThroughput:throughput, uploadThroughput:throughput
      });
    }
    await call('Page.addScriptToEvaluateOnNewDocument', {source:`
      const startup = window.startup = {nativeOnline: navigator.onLine, frames: 0, longTaskMilliseconds: 0};
      const spatial = new URLSearchParams(location.search).get('view') === '3d';
      new PerformanceObserver(entries => {
        for (const entry of entries.getEntries()) startup.longTaskMilliseconds += entry.duration;
      }).observe({type:'longtask', buffered:true});
      // A Linux namespace with only loopback looks offline to Chromium even
      // while the fixture server is reachable. Keep the application online
      // and leave all actual request delays to the kernel shaper.
      Object.defineProperty(navigator, 'onLine', {get: () => true});
      addEventListener('DOMContentLoaded', function() { startup.interface = performance.now(); });
      function measureFrame() {
        startup.sse ??= performance.getEntriesByName('sse-open')[0]?.startTime;
        startup.received ??= performance.getEntriesByName('marker-received')[0]?.startTime;
        if (!startup.first) {
          if (spatial) startup.first = performance.getEntriesByName('cesium-marker-frame')[0]?.startTime;
          else if (typeof circleMarkers !== 'undefined' && Object.keys(circleMarkers).length) startup.first = performance.now();
        }
        if (startup.first) {
          startup.frames++;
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
    const selectedView = process.env.PELORA_BENCH_VIEW || 'both';
    const views = selectedView === 'both' ? ['2d', '3d'] : [selectedView];
    assert(views.every(view => view === '2d' || view === '3d'), 'Invalid benchmark view');
    for (const view of views) {
      for (let index = 0; index < repeats; index++) {
        for (const cache of ['cold', 'warm']) {
          if (cache === 'cold') {
            await call('Network.clearBrowserCache');
            await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
          }
          const camera = view === '3d' ? '&camera=14.42,49.41,6000,0,-89,0' : '';
          const requestStart = markerHTTPRequests;
          markerResponses.length = 0;
          await open('speed=ped,car&perf=1&view='+view+camera);
          try {
            await until('window.startup && Number.isFinite(startup.complete)', 'Visible stream timed out', 90000);
          } catch (error) {
            const browserState = await run(`({startup:window.startup, zoom:window.map?.getZoom(), settled:window.markerSettledToken,
              active:window.markerLoadToken, rendered:Object.keys(window.circleMarkers ?? {}).length,
              resources:performance.getEntriesByType('resource').map(entry => ({url:entry.name, end:entry.responseEnd})).slice(-20)})`);
            throw new Error(JSON.stringify({cache, index, markerResponses, browserState}), {cause:error});
          }
          const sample = await run(`(() => {
            const navigation = performance.getEntriesByType('navigation')[0];
            const resources = performance.getEntriesByType('resource').filter(entry => entry.name.startsWith(location.origin));
            const transfer = [navigation, ...resources];
            return { ...startup, frameRate:(startup.frames - 1) * 1000 / Math.max(1, startup.complete - startup.first),
              heapBytes:performance.memory?.usedJSHeapSize, dns:navigation.domainLookupEnd-navigation.domainLookupStart,
              tcp:(navigation.secureConnectionStart || navigation.connectEnd)-navigation.connectStart,
              tls:navigation.secureConnectionStart ? navigation.connectEnd-navigation.secureConnectionStart : 0,
              ttfb:navigation.responseStart, html:navigation.responseEnd,
              protocol:navigation.nextHopProtocol, htmlBytes:navigation.encodedBodySize,
              bytes:transfer.reduce((sum, entry) => sum + entry.transferSize, 0), requests:transfer.length,
              phases:Object.fromEntries(performance.getEntriesByType('mark').map(mark => [mark.name, mark.startTime])) };
          })()`);
          runs.push({view, cache, markerRequests:markerHTTPRequests - requestStart, ...sample});
          const screenshotDirectory = process.env.PELORA_BENCH_SCREENSHOT_DIRECTORY;
          if (screenshotDirectory && index === 0) {
            if (view === '3d') {
              await until(`(() => {
                const scene = window.testCesiumScene;
                if (!scene?.globe.tilesLoaded) return false;
                const rendered = new Set();
                for (let batchIndex = 0; batchIndex < scene.primitives.length; batchIndex++) {
                  const batch = scene.primitives.get(batchIndex);
                  if (!(batch instanceof Cesium.PointPrimitiveCollection || batch instanceof Cesium.BillboardCollection)) continue;
                  for (let pointIndex = 0; pointIndex < batch.length; pointIndex++) {
                    rendered.add(batch.get(pointIndex).id);
                  }
                }
                return Object.values(circleMarkers).every(marker => !marker.sourceMarker || rendered.has(marker));
              })()`, 'The globe and radiation primitives did not finish drawing', 30000);
            }
            await call('Runtime.evaluate', {
              expression:'new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))',
              awaitPromise:true
            });
            const screenshot = await call('Page.captureScreenshot', {format:'png'});
            await writeFile(join(screenshotDirectory, view + '-' + cache + '.png'), Buffer.from(screenshot.data, 'base64'));
            const displayed = await run(`(() => {
              const {bounds} = visibleMeasurementViewport();
              const points = Object.values(circleMarkers).filter(marker =>
                marker.sourceMarker && boundsContainPoint(bounds, marker.markerLat, marker.markerLon)
              ).map(marker => {
                const {id, trackID, zoom, date, lat, lon, doseRate, countRate, speed, popupAltitude} = marker.sourceMarker;
                const {radius, color, fillColor, opacity, fillOpacity, weight} = marker.options;
                return JSON.stringify([trackID, zoom, id, date, lat, lon, doseRate, countRate, speed, popupAltitude,
                  radius, color, fillColor, opacity, fillOpacity, weight]);
              });
              return {points, zoom:map.getZoom(), center:map.getCenter(), camera:spatialMapSession?.view.cameraState()};
            })()`);
            const digest = createHash('sha256');
            for (const point of displayed.points.sort()) digest.update(point).update('\n');
            const {points, ...camera} = displayed;
            await writeFile(join(screenshotDirectory, view + '-' + cache + '.ndjson'), points.join('\n') + '\n');
            console.log(JSON.stringify({screenshot:view, cache, points:points.length, digest:digest.digest('hex'), ...camera}));
          }
        }
      }
    }
    const statistics = {};
    for (const view of views) {
      statistics[view] = {};
      for (const cache of ['cold', 'warm']) {
        const samples = runs.filter(run => run.cache === cache && run.view === view);
        const metrics = statistics[view][cache] = {};
        for (const metric of ['interface', 'first', 'complete', 'htmlBytes', 'bytes', 'requests', 'markerRequests', 'frameRate',
          'longTaskMilliseconds', 'heapBytes']) {
          const sorted = samples.map(sample => sample[metric]).filter(Number.isFinite).sort((a, b) => a - b);
          if (!sorted.length) continue;
          const midpoint = Math.floor(sorted.length / 2);
          const median = sorted.length % 2 ? sorted[midpoint] : (sorted[midpoint - 1] + sorted[midpoint]) / 2;
          metrics[metric] = {median, p95: sorted[Math.ceil(sorted.length * 0.95) - 1]};
        }
      }
    }
    if (process.env.PELORA_BENCH_PAN === '1') {
      for (const view of views) {
        await call('Network.clearBrowserCache');
        await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
        const camera = view === '3d' ? '&camera=14.42,49.41,6000,0,-89,0' : '';
        const requestStart = markerHTTPRequests;
        const stopMarkerTraffic = await startMarkerTraffic();
        await open('speed=ped,car&perf=1&view='+view+camera);
        await until('window.startup && Number.isFinite(startup.received)', 'No first measurement for the pan benchmark', 30000);
        const loadBeforePan = await run('markerLoadToken');
        const pose = await run(view === '3d' ?
          'spatialMapSession.view.cameraState()' : '({lat:map.getCenter().lat,lon:map.getCenter().lng,zoom:map.getZoom()})');
        const move = view === '3d' ?
          'testCesiumScene.camera.moveRight(250);testCesiumScene.camera.moveEnd.raiseEvent();' :
          'map.panBy([55,0],{animate:false});';
        await run(move);
        await until(`markerLoadToken > ${loadBeforePan} && markerSettledToken === markerLoadToken`,
          'The pan did not settle', 90000);
        const loadAfterPan = await run('markerLoadToken');
        const requestsAfterPan = markerHTTPRequests;
        const moveBack = view === '3d' ?
          `spatialMapSession.view.restoreCamera(${JSON.stringify(pose)});
            testCesiumScene.camera.moveEnd.raiseEvent();` :
          `map.setView([${pose.lat},${pose.lon}],${pose.zoom},{animate:false});`;
        await run(moveBack);
        await until(`markerLoadToken > ${loadAfterPan} && markerSettledToken === markerLoadToken`,
          'The return pan did not settle', 90000);
        const {keys, ...transfer} = await stopMarkerTraffic();
        assert(transfer.received > 0, 'No measurement packets were recorded');
        const digest = createHash('sha256');
        for (const key of [...keys].sort()) digest.update(key).update('\n');
        console.log(JSON.stringify({pan: view, requests: markerHTTPRequests-requestStart,
          returnRequests:markerHTTPRequests-requestsAfterPan, unique:keys.size,
          measurementDigest: digest.digest('hex'), ...transfer}));
      }
    }
    if (process.env.PELORA_BENCH_RESUME === '1') {
      await call('Network.clearBrowserCache');
      await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
      const requestStart = measurementRequests.length;
      const httpRequestStart = markerHTTPRequests;
      const stopMarkerTraffic = await startMarkerTraffic();
      await open('speed=ped,car&perf=1&view=2d');
      const loadingDownload = `[...markerDownloads.values()].find(download =>
        download.query.layerName === 'ped' && download.cursor && download.state === 'loading')`;
      await until(`Boolean(${loadingDownload})`, 'No partial response available for simulated interruption');
      const cursor = await run(`(() => {
        const download = ${loadingDownload};
        const cursor = download?.cursor;
        if (cursor) download.source.dispatchEvent(new Event('error'));
        return cursor;
      })()`);
      assert(cursor, 'The stream completed before the simulated interruption');
      await until('markerSettledToken === markerLoadToken', 'The interrupted viewport did not finish');
      const resumes = measurementRequests.slice(requestStart).filter(request => request.has('resume'));
      assert.equal(resumes.length, 1, 'Expected one request to resume the interrupted stream');
      assert.equal(resumes[0].get('resume'), cursor);
      const resumedTraffic = await stopMarkerTraffic();
      assert(resumedTraffic.received > 0, 'No measurement packets were recorded');
      assert.equal(resumedTraffic.repeated, 0, 'Resuming resent measurements already received by the browser');
      console.log(JSON.stringify({resume:true, requests:markerHTTPRequests-httpRequestStart,
        unique:resumedTraffic.keys.size, repeated:resumedTraffic.repeated}));
    }
    if (process.env.PELORA_TEST_VIEWPORT_IMPORT === '1') {
      await call('Network.clearBrowserCache');
      await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
      await open('speed=ped,car&perf=1&view=2d');
      await until('window.startup && Number.isFinite(startup.complete)', 'The viewport did not load before import', 90000);
      const fixture = {lat:49.4123, lon:14.44, timeUnix:1700030050, speedMS:2, doseRateMicroSvH:.7712345};
      const markerVisible = `Object.values(circleMarkers).some(marker =>
        marker.sourceMarker?.lat === ${fixture.lat} && marker.sourceMarker?.lon === ${fixture.lon} &&
        marker.sourceMarker?.date === ${fixture.timeUnix} && marker.sourceMarker?.doseRate === ${fixture.doseRateMicroSvH})`;
      assert.equal(await run(markerVisible), false, 'The fixture is already visible before upload');
      const upload = new FormData();
      upload.append('files[]', new Blob([JSON.stringify({format:'chicha-track-json', markers:[fixture]})]), 'viewport-import.json');
      const response = await fetch(origin + '/upload', {method:'POST', body:upload});
      const result = await response.text();
      assert.equal(response.status, 200, result);
      assert.equal(JSON.parse(result).status, 'success', result);
      await run('updateMarkers(true)');
      await until(`(${markerVisible}) && markerSettledToken === markerLoadToken`,
        'The open viewport did not pick up an imported measurement', 90000);
      console.log('The open viewport loaded the imported ID and exact measurement without navigation');
    }
    console.log(JSON.stringify({runs, statistics}));
  } else {
  await call('Page.addScriptToEvaluateOnNewDocument', {
    source: 'Object.defineProperty(Document.prototype, "hasFocus", {value: () => false});'
  });
  await open('view=2d');
  assert(await run(`(() => {
    const popup = document.createElement('div');
    const markers = [{deviceName: 'Unknown'}, {deviceName: 'Unknown', detector: 'AtomSwift'}];
    popup.innerHTML = markers.map(marker =>
      renderMarkerDetector(markerDetectorName(marker), 'atomfast-78', true, 'live_marker_detector')
    ).join('');
    const [unknown, known] = popup.querySelectorAll('.marker-detector-row');
    return unknown.querySelector('.marker-detector-name').textContent === translate('marker_detector_unknown') &&
      !unknown.querySelector('a') && known.querySelector('.marker-detector-name').textContent === 'AtomSwift' &&
      known.querySelector('.marker-detector-store') !== null;
  })()`), 'Only a known AtomCloud detector should be linked to a model');
  assert(await run(`(() => {
    const filters = Array.from(document.querySelectorAll('.speed-filter-control input'));
    const expected = window.safecastRealtimeEnabled ? ['sfLive', 'sfPed', 'sfCar', 'sfPlane', 'sfOrbit'] : ['sfPed', 'sfCar', 'sfPlane', 'sfOrbit'];
    return filters.map(input => input.id).join(',') === expected.join(',') &&
      filters.every(input => input.checked === (input.id === 'sfPed' || input.id === 'sfCar')) &&
      (!window.safecastRealtimeEnabled || document.querySelector('#sfLive').closest('label').getClientRects().length > 0);
  })()`), 'Fresh filter order and defaults must match the toolbar');
  assert(await run(`(() => {
    const button = document.querySelector('#shortLinkDisplay');
    return button instanceof HTMLButtonElement && button.getClientRects().length > 0 && !button.dataset.href;
  })()`), 'Short-link button should be visible before any preview');
  assert(await run(`(() => {
    const selectors = ['.leaflet-control-zoom', '.speed-filter-control'];
    const rightSelectors = ['.upload-btn', '#locateButton', '.map-base-layer-control', '#mapViewModeButton', '#qrButton', '#shortLinkDisplay'];
    const bounds = list => list.map(selector => document.querySelector(selector).getBoundingClientRect());
    const left = bounds(selectors), right = bounds(rightSelectors);
    const ordered = column => column.every((rect, i) => i === 0 || column[i - 1].bottom <= rect.top + 1);
    const short = right[right.length - 1], button = document.querySelector('#shortLinkDisplay');
    const center = document.elementFromPoint(short.left + short.width / 2, short.top + short.height / 2);
    return ordered(left) && ordered(right) && left.every(r => r.right < innerWidth / 2) &&
      right.every(r => r.left > innerWidth / 2 && Math.abs(r.right - short.right) <= 1) &&
      left[1].top - left[0].bottom <= 16 && button.contains(center) &&
      rightSelectors.every(selector => {
        const node = document.querySelector(selector);
        const rect = node.getBoundingClientRect();
        return node.contains(document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2));
      });
  })()`), 'Desktop controls should form two ordered, clickable columns');
  assert(await run(`(() => {
    const layer = document.querySelector('.map-base-layer-control');
    const toggle = layer.querySelector('.leaflet-control-layers-toggle');
    const locate = document.querySelector('#locateButton');
    const reference = locate.getBoundingClientRect();
    const bounds = layer.getBoundingClientRect();
    const icon = locate.querySelector('img').getBoundingClientRect();
    return Math.abs(bounds.width - reference.width) <= 1 &&
      Math.abs(bounds.height - reference.height) <= 1 &&
      getComputedStyle(layer).padding === '0px' &&
      getComputedStyle(layer).borderRadius === getComputedStyle(locate).borderRadius &&
      getComputedStyle(toggle).backgroundSize === icon.width + 'px ' + icon.height + 'px';
  })()`), 'Base map switch must match the circle and icon size of other desktop controls');
  // Simulate a ready preview without contacting the short-link service.
  // Stop background preview updates while checking this artificial URL.
  await run(`(() => {
    window.removeEventListener('focus', handleShortLinkFocus);
    handleShortLinkBlur();
    if (shortLinkAbort) { shortLinkAbort.abort(); shortLinkAbort = null; }
    pendingShortLinkFull = '';
    resetShortLinkPreview();
  })()`);
  const collapsedLink = await run(`(() => {
    const link = document.querySelector('#shortLinkDisplay');
    const initial = link.getBoundingClientRect();
    applyShortLink({short: 'https://example.test/12345', target: location.href + '#test-preview'});
    return {left: initial.left, right: initial.right, x: initial.left + initial.width / 2, y: initial.top + initial.height / 2};
  })()`);
  assert(collapsedLink, 'Could not initialise short-link preview');
  await call('Input.dispatchMouseEvent', {type:'mouseMoved', x:collapsedLink.x, y:collapsedLink.y});
  const shortLinkGeometry = `(() => {
    const button = document.querySelector('#shortLinkDisplay');
    const link = button.getBoundingClientRect();
    const qr = document.querySelector('#qrButton').getBoundingClientRect();
    const initial = ${JSON.stringify(collapsedLink)};
    return {ok: Math.abs(initial.right - qr.right) <= 1 &&
      Math.abs(link.right - qr.right) <= 1 &&
      link.left < initial.left - 20 && link.top >= qr.bottom - 1,
      link: link.toJSON(), qr: qr.toJSON(), hover: button.matches(':hover'),
      width: getComputedStyle(button).width, preview: button.dataset.href};
  })()`;
  let linkGeometry;
  await until(async () => {
    linkGeometry = await run(shortLinkGeometry);
    return linkGeometry?.ok;
  }, 'The short link should expand to the left without moving its right edge')
    .catch(error => { throw new Error(error.message + '; geometry=' + JSON.stringify(linkGeometry)); });
  await until(`(() => {
    const tip = document.querySelector('.control-tooltip--visible');
    const link = document.querySelector('#shortLinkDisplay').getBoundingClientRect();
    return tip && tip.getBoundingClientRect().right <= link.left;
  })()`, 'The short-link tooltip should appear to the left');
  await call('Input.dispatchMouseEvent', {type:'mouseMoved', x:1, y:1});
  await run(`(() => {
    document.querySelector('#shortLinkDisplay').blur();
    resetShortLinkPreview();
    window.addEventListener('focus', handleShortLinkFocus);
  })()`);
  for (const selector of ['.upload-btn', '#locateButton', '.leaflet-control-layers-toggle', '#mapViewModeButton', '#qrButton']) {
    await run(`document.querySelector(${JSON.stringify(selector)}).dispatchEvent(new MouseEvent('mouseenter'))`);
    await until(`(() => {
      const target = document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect();
      const tip = document.querySelector('.control-tooltip--visible');
      return tip && tip.getBoundingClientRect().right <= target.left;
    })()`, 'Desktop tooltip should appear to the left of ' + selector);
    await run(`document.querySelector(${JSON.stringify(selector)}).dispatchEvent(new MouseEvent('mouseleave'))`);
  }
  // Cache metrics and attribution can move the legend during startup.
  await until('markerSettledToken === markerLoadToken && Object.keys(circleMarkers).length > 0',
    'Initial measurements did not settle before testing the legend');
  const requestsBeforePalette = markerHTTPRequests;
  const legendShape = await run(`(() => {
    const legend = document.getElementById('legend');
    const read = () => ({
      dots: Array.from(legend.querySelectorAll('.legend-dot'), node => node.style.backgroundColor),
      rows: legend.querySelectorAll('.legend-panel-row').length,
      height: legend.getBoundingClientRect().height,
    });
    const alara = read();
    const entries = Object.entries(circleMarkers).filter(([, marker]) => !marker.isRealtime);
    const before = entries.map(([, marker]) => marker.options.fillColor);
    const loadToken = markerLoadToken;
    const renderer = doseMarkerCanvasRenderer;
    document.getElementById('legendSchemeToggle').click();
    const safecast = read();
    const unchanged = loadToken === markerLoadToken && renderer === doseMarkerCanvasRenderer &&
      entries.every(([key, marker]) => circleMarkers[key] === marker &&
        marker.options.fillColor === getGradientColor(marker.doseRate));
    return {alara, safecast, unchanged, changed:entries.some(([,marker], index) => marker.options.fillColor !== before[index])};
  })()`);
  assert(legendShape.unchanged && legendShape.changed, 'Palette toggle must recolor the same 2D markers without requesting a new load');
  await until('!doseMarkerCanvasRenderer._redrawRequest', 'Canvas did not finish its palette redraw');
  assert.equal(markerHTTPRequests, requestsBeforePalette, 'Changing the palette requested measurements');
  assert.equal(legendShape.alara.dots.length, 4);
  assert.deepEqual(legendShape.safecast.dots, ['rgb(255, 255, 0)', 'rgb(255, 20, 147)', 'rgb(0, 255, 255)', 'rgb(0, 0, 139)']);
  assert.equal(legendShape.safecast.rows, 15, 'Expanded Safecast legend must keep every palette stop');
  assert.equal(legendShape.safecast.height, legendShape.alara.height, 'Compact legends must have the same size');
  // Hover the current location, not a stale coordinate captured before a
  // cache status update. Check real hit testing and the complete panel.
  let legendHover;
  await until(async () => {
    const position = await run(`(() => {
      const legend = document.getElementById('legend');
      const rect = legend.getBoundingClientRect();
      const x = rect.left + rect.width / 2, y = rect.top + rect.height / 2;
      const hit = document.elementFromPoint(x, y);
      return {x, y, hit: legend.contains(hit), target: hit?.id || hit?.className};
    })()`);
    if (!position?.hit) { legendHover = position; return false; }
    await call('Input.dispatchMouseEvent', {type:'mouseMoved', x:position.x, y:position.y});
    legendHover = await run(`(() => {
      const legend = document.getElementById('legend');
      const panel = legend.querySelector('.legend-panel-body');
      const style = getComputedStyle(panel);
      const rect = legend.getBoundingClientRect(), expanded = panel.getBoundingClientRect();
      const rows = panel.querySelectorAll('.legend-panel-row').length;
      return {hover:legend.matches(':hover'), visibility:style.visibility, opacity:Number(style.opacity),
        legend:rect.toJSON(), panel:expanded.toJSON(), rows,
        ok:legend.matches(':hover') && style.visibility === 'visible' && Number(style.opacity) > 0.99 &&
          expanded.right < rect.left && rows === 15};
    })()`);
    return legendHover?.ok;
  }, 'Hover must reveal the full Safecast palette to the left of the compact legend')
    .catch(error => { throw new Error(error.message + '; geometry=' + JSON.stringify(legendHover)); });
  await call('Input.dispatchMouseEvent', {type:'mouseMoved', x:1, y:1});
  await run("document.getElementById('legendSchemeToggle').click()");
  assert(await run(`(() => {
    const orbit = document.getElementById('sfOrbit');
    orbit.click();
    const switched = orbit.checked && currentLegendScheme === 'safecast' &&
      document.getElementById('legend').dataset.legendScheme === 'safecast' &&
      new URLSearchParams(location.search).get('legend') === 'safecast';
    orbit.click();
    const retained = !orbit.checked && currentLegendScheme === 'safecast';
    setLegendScheme('default');
    return switched && retained;
  })()`), 'Entering orbit must immediately select Safecast without forcing a reset on exit');
  await until('Object.keys(circleMarkers).length > 0','No ground measurements');
  assert.equal(await run('typeof Cesium'), 'undefined', '2D loaded Cesium');
  assert.equal(await run('performance.getEntriesByType("resource").some(r=>r.name.endsWith("/Cesium.js"))'),false,
    '2D preloaded an unused Cesium bundle');
  const cesiumCredit = '.leaflet-control-attribution a[href*="cesium.com"]';
  assert.equal(await run(`document.querySelector(${JSON.stringify(cesiumCredit)}) === null`),true);
  assert.equal(await run('performance.getEntriesByType("resource").some(r=>r.name.includes("/api/cesium-terrain/"))'),false);
  await run(`document.querySelector('#sfPlane').click()`);
  await until(`Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackType === 'plane')`, '2D did not load aircraft');
  assert.equal(await run('typeof Cesium'), 'undefined', 'Aircraft filter enabled 3D');
  const flatZoomBeforeSwitch = await run('map.getZoom()');
  await run('window.pending2DRedraw = doseMarkerCanvasRenderer._redraw.bind(doseMarkerCanvasRenderer)');
  async function clickMapViewMode(expectedLabel) {
    const target = await run(`(() => {
      const button = document.querySelector('#mapViewModeButton');
      const bounds = button.getBoundingClientRect();
      const x = bounds.left + bounds.width / 2;
      const y = bounds.top + bounds.height / 2;
      return {x, y, label: button.textContent, hit: button.contains(document.elementFromPoint(x, y))};
    })()`);
    assert.equal(target.label, expectedLabel, 'View button labels the target mode');
    assert.equal(target.hit, true, 'View button is covered');
    await call('Input.dispatchMouseEvent', {type:'mousePressed', x:target.x, y:target.y, button:'left', clickCount:1});
    await call('Input.dispatchMouseEvent', {type:'mouseReleased', x:target.x, y:target.y, button:'left', clickCount:1});
  }
  await clickMapViewMode('3D');
  await until('window.testCesiumScene && !testCesiumScene.isDestroyed() && !spatialMapSession.surface.hasAttribute("aria-busy")',
    '3D button did not present a frame without moving the map');
  assert.equal(await run('spatialMapSession.view.cameraView().zoom'), flatZoomBeforeSwitch, '3D changed the geographic scale');
  assert.equal(await run('spatialMapSession.viewport.zoom'), flatZoomBeforeSwitch,
    '3D changed the base measurement level at the same scale');
  assert(await run(`(() => {
    try { window.pending2DRedraw(); return true; } catch { return false; }
  })()`), 'A queued Leaflet redraw ran against a detached canvas');
  assert(await run(`Object.values(circleMarkers).every(marker => marker.date === marker.sourceMarker?.date && marker.doseRate === marker.sourceMarker?.doseRate)`),
    'Switching renderers lost marker dates or radiation values');
  // The public legend button must update existing Cesium primitives as well.
  await until(`markerSettledToken === markerLoadToken &&
    window.testGroundBillboards && Array.from(testGroundBillboards.values()).some(p => Object.values(circleMarkers).includes(p.id)) &&
    window.testCesiumPoints && Array.from(testCesiumPoints.values()).some(p => Object.values(circleMarkers).includes(p.id))`,
    'Expected loaded ground and elevated primitives before changing the palette');
  assert(await run(`(() => {
    const visibleMarkers = new Set(Object.values(circleMarkers));
    const primitives = [...testGroundBillboards.values(), ...testCesiumPoints.values()].filter(p => visibleMarkers.has(p.id));
    const colors = primitives.map(p => Cesium.Color.clone(p.color));
    const token = markerLoadToken;
    const session = spatialMapSession;
    document.getElementById('legendSchemeToggle').click();
    const changed = primitives.some((p,i) => !Cesium.Color.equals(p.color, colors[i]));
    const allMatch = primitives.every(p => Cesium.Color.equals(p.color,
      Cesium.Color.fromCssColorString(getGradientColor(p.id.sourceMarker.doseRate)).withAlpha(p.color.alpha)));
    const same = token === markerLoadToken && session === spatialMapSession &&
      primitives.every(p => Object.values(circleMarkers).includes(p.id));
    document.getElementById('legendSchemeToggle').click();
    return changed && allMatch && same && token === markerLoadToken &&
      primitives.every((p,i) => Cesium.Color.equals(p.color, colors[i]));
  })()`), '3D legend toggle must recolor existing primitives and restore their original colors without a measurement reload');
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
  await clickMapViewMode('2D');
  await until(`!spatialMapSession && document.querySelector(${JSON.stringify(cesiumCredit)}) === null`, '3D button did not restore Leaflet');
  const held2DStreamScript = await call('Page.addScriptToEvaluateOnNewDocument', {source:`
    Object.defineProperty(navigator, 'connection', {value: {saveData: true}});
    const originalFetch = window.fetch;
    let firstRegionRequest = true;
    window.fetch = async function(resource, options) {
      const responsePromise = originalFetch.call(this, resource, options);
      if (!firstRegionRequest || resource !== '${markerRegionRoute}') return responsePromise;
      firstRegionRequest = false;
      const response = await responsePromise;
      const heldBody = response.body.pipeThrough(new TransformStream({
        flush() {
          return new Promise(resolve => { window.releaseFirstMarkerResponse = resolve; });
        }
      }));
      return new Response(heldBody, {status: response.status, headers: response.headers});
    };
  `});
  try {
    const initialRequestStart = measurementRequests.length;
    await open('view=2d&speed=ped&layer=OpenStreetMap&from=1699999990&to=1700030001');
    await until(`window.releaseFirstMarkerResponse && initialMeasurementsPending &&
      Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackID === 'walking')`,
      'An individual point did not render before the first measurement response ended');
    assert(await run('map.hasLayer(osmLayer) && document.querySelector(".leaflet-tile-pane img") !== null'),
      'Leaflet did not start its base tiles while measurements were still loading');

    const [initialRegion] = measurementRequests.slice(initialRequestStart);
    assert(initialRegion, 'The map did not start a region request');
    const beforePan = measurementRequests.length;
    await run(`(() => {
      window.markerBeforePendingPan = Object.values(circleMarkers).find(marker => marker.sourceMarker?.trackID === 'walking');
      window.previousMapLoad = markerLoadToken;
      map.panBy([24, 0], {animate:false});
    })()`);
    await until('markerLoadToken > window.previousMapLoad', 'A pan did not update the unfinished viewport');
    assert(await run('circleMarkers[markerBeforePendingPan.markerKey] === markerBeforePendingPan'),
      'Moving the map discarded an overlapping marker from the unfinished response');
    await until(() => measurementRequests.length > beforePan, 'A pan did not request its newly visible edge');
    const panRegions = measurementRequests.slice(beforePan);
    assert(panRegions.every(region => Number(region.get('minLon')) >= Number(initialRegion.get('maxLon')) - 1e-8),
      'A pan requested measurements already supplied by the unfinished response');
    await run('window.releaseFirstMarkerResponse()');
    await until('markerSettledToken === markerLoadToken && !initialMeasurementsPending',
      'The new viewport did not finish after releasing the overlapping stream');
    console.log('2D base tiles started during measurements; a pan kept its marker and requested only the new strip');
  } finally {
    await run('window.releaseFirstMarkerResponse?.()');
    await call('Page.removeScriptToEvaluateOnNewDocument', {identifier: held2DStreamScript.identifier});
  }

  await call('Fetch.enable', {patterns:[
    {urlPattern:'*/stream_markers?*', requestStage:'Request'},
    {urlPattern:'*'+markerRegionRoute, requestStage:'Request'}
  ]});
  await open('view=3d&speed=ped&from=1750000000&to=1750000100');
  await until('spatialMapSession && !spatialMapSession.surface.hasAttribute("aria-busy")',
    'The direct link waited for the measurement stream before rendering');
  await until(`[...markerDownloads.values()].some(download => download.state === 'loading')`,
    'The direct link did not start its measurement stream');
  assert(await run('initialMeasurementsPending && spatialMapSession.imageryMounted'),
    'The visible globe and its imagery must start while measurements are pending');
  await call('Fetch.disable');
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
  assert(await run('[...testCesiumPoints.values()].every(point => point.outlineWidth === 0)'),
    '3D aircraft markers still have an outline');
  await until('performance.getEntriesByType("resource").some(r=>r.name.includes("/api/cesium-terrain/"))',
    'The browser did not request local terrain');
  await until('testCesiumScene.globe.getHeight(Cesium.Cartographic.fromDegrees(14.41,49.41))>400',
    'The scene did not load the DEM surface');
  const terrainCamera = await run('spatialMapSession.view.cameraState()');
  await run(`(() => {
    window.testCollisionFloor = testCesiumScene.globe.getHeight(Cesium.Cartographic.fromDegrees(14.41,49.41));
    spatialMapSession.view.restoreCamera([14.41,49.41,testCollisionFloor+10,0,-90,0]);
    document.querySelector('.leaflet-control-zoom-in').click();
  })()`);
  await until('testCesiumScene.camera.positionCartographic.height < testCollisionFloor+8',
    'The zoom control did not approach the loaded surface');
  assert(await run('testCesiumScene.camera.positionCartographic.height >= testCollisionFloor+2'),
    'The zoom control crossed the loaded terrain clearance');
  await run(`spatialMapSession.view.restoreCamera(${JSON.stringify(terrainCamera)})`);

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
        return scene.pick(windowPoint)?.id === marker && point.outlineWidth === 0 && point.pixelSize === 22 &&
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
  const sharedViewport = await run('spatialMapSession.viewport');
  await run(`(() => {
    setBaseLayer('Google Satellite');
    saveForcedThemePreference('dark');
    document.documentElement.dataset.theme = 'dark';
    setLegendScheme('safecast');
    saveDateRangeState([1700030001,1700030021]);
    saveDateRangeMode('month');
    updateUrl();
  })()`);
  await run(`document.querySelector('#shortLinkDisplay').click()`);
  await until(`document.querySelector('#shortLinkDisplay').dataset.persisted === 'true'`, 'Camera short link was not persisted by the button');
  const shortLink = await run(`document.querySelector('#shortLinkDisplay').dataset.href`);
  assert(shortLink?.startsWith(origin + '/s/'), 'Button did not create a short URL');
  const previousNavigation = await run('performance.timeOrigin');
  await call('Storage.clearDataForOrigin', {origin, storageTypes:'all'});
  await call('Emulation.setDeviceMetricsOverride', {width:860,height:820,deviceScaleFactor:1,mobile:false});
  await call('Page.navigate',{url:shortLink});
  await until(`performance.timeOrigin !== ${previousNavigation} && typeof spatialMapSession !== 'undefined' && !!spatialMapSession`,
    'Short link did not open a 3D scene in a fresh document');
  const restoredCamera = await run('spatialMapSession.view.cameraState()');
  for (let index = 0; index < sharedCamera.length; index++) {
    const tolerance = index === 2 ? 0.01 : 0.0001;
    assert(Math.abs(restoredCamera[index] - sharedCamera[index]) < tolerance,
      'Camera coordinate '+index+' changed after opening the short link');
  }
  const restoredViewport = await run('spatialMapSession.viewport');
  assert.equal(restoredViewport.zoom, sharedViewport.zoom, 'Short link changed the requested detail');
  for (const boundary of ['minLat', 'minLon', 'maxLat', 'maxLon']) {
    assert(Math.abs(restoredViewport.bounds[boundary] - sharedViewport.bounds[boundary]) < 0.00001,
      'Short link changed the footprint on a different screen shape');
  }
  const restoredOptions = await run(`Object.fromEntries(new URLSearchParams(location.search))`);
  for (const [option, expected] of Object.entries({
    layer:'Google Satellite', theme:'dark', legend:'safecast', speed:'plane',
    from:'1700030001', to:'1700030021', dateMode:'month'
  })) assert.equal(restoredOptions[option], expected, 'Short link lost '+option);
  await call('Emulation.clearDeviceMetricsOverride');
  const originalPose = await run('spatialMapSession.view.cameraState()');
  await run("document.querySelector('.leaflet-control-zoom-in').click()");
  await until(`spatialMapSession.view.cameraState()[2] < ${originalPose[2]} - 500`,
    'Zoom in did not move along the oblique camera ray');
  const lowerPose = await run('spatialMapSession.view.cameraState()');
  await run("document.querySelector('.leaflet-control-zoom-out').click()");
  await until(`spatialMapSession.view.cameraState()[2] > ${lowerPose[2]} + 300`,
    'Zoom out did not reverse the oblique camera motion');
  for (const pose of [lowerPose, await run('spatialMapSession.view.cameraState()')]) {
    assert(pose[2] > 500, 'Flight crossed terrain');
    for (const angle of [3,4,5]) {
      assert(Math.abs(pose[angle] - originalPose[angle]) < 0.001, 'Zoom button changed camera orientation');
    }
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
  await until('markerSettledToken === markerLoadToken && !isTrackViewReloadSuppressed()',
    'The flat aircraft track did not settle');
  // The first flat viewport update may legitimately change the track download scope.
  const beforeFlatUpdate = await run('markerLoadToken');
  await run('updateMarkers()');
  await until(`markerLoadToken > ${beforeFlatUpdate} && markerSettledToken === markerLoadToken &&
    trackViewMarkersReady && !isTrackViewReloadSuppressed()`,
    'The initial flat track viewport update did not settle');
  const fullTrackRequests = measurementRequests.filter(request => request.get('trackID') === 'plane').length;
  const beforeTrackViewport = await run('({zoom:map.getZoom(), key:activeTrackDownloadKey, width:innerWidth})');
  const beforeTrackPan = await run('markerLoadToken');
  await run('map.panBy([15, 0], {animate:false})');
  await until(`markerLoadToken > ${beforeTrackPan} && markerSettledToken === markerLoadToken`,
    'The full track did not settle after a same-zoom pan');
  const trackRequests = measurementRequests.filter(request => request.get('trackID') === 'plane');
  assert.equal(trackRequests.length, fullTrackRequests,
    'A same-zoom pan downloaded the whole track again: ' + JSON.stringify({
      before:beforeTrackViewport, after:await run('({zoom:map.getZoom(), key:activeTrackDownloadKey, width:innerWidth})'),
      requests:trackRequests.map(String)
    }));
  const flatTrack = await run('location.href');
  const flatNavigation = await run('performance.timeOrigin');
  await call('Page.navigate', {url:flatTrack});
  await until(`performance.timeOrigin !== ${flatNavigation} && typeof circleMarkers !== 'undefined' &&
    Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackID === 'plane')`, 'Explicit 2D aircraft link lost its track');
  assert.equal(await run('typeof Cesium'), 'undefined', 'Explicit 2D aircraft link loaded Cesium');
  const uploadedFlight = origin + '/trackid/browser-uploaded-flight?minLat=38.92&minLon=-77.56&maxLat=51.99&maxLon=3.16&zoom=14';
  for (const [width, height] of [[960,720], [430,780]]) {
    await call('Emulation.setDeviceMetricsOverride', {width,height,deviceScaleFactor:1,mobile:false});
    const navigation = await run('performance.timeOrigin');
    await call('Page.navigate', {url:uploadedFlight});
    await until(`performance.timeOrigin !== ${navigation} && window.testCesiumPoints && spatialMapSession?.view.cameraState()[2] > 11712.2 && (() => {
      const scene = window.testCesiumScene;
      const endpoints = [...testCesiumPoints.values()].filter(point =>
        point.id?.sourceMarker?.trackID === 'browser-uploaded-flight');
      return endpoints.length >= 2 && endpoints.every(point => {
        const pixel = Cesium.SceneTransforms.worldToWindowCoordinates(scene, point.position);
        return pixel && pixel.x > 0 && pixel.x < scene.canvas.clientWidth &&
          pixel.y > 0 && pixel.y < scene.canvas.clientHeight;
      });
    })()`, 'The uploaded flight was not framed above altitude with both endpoints on screen');
  }
  await call('Emulation.clearDeviceMetricsOverride');
  const seamCamera = '179.999,0.06,20000,0,-90,0';
  const seamDate = '&from=1700030000&to=1700030003&dateMode=month';
  const seamQuery = 'view=3d&speed=ped&theme=dark&camera='+seamCamera+seamDate;
  // Measure foreground requests here. The margin has a separate scenario.
  const seamConnection = await call('Page.addScriptToEvaluateOnNewDocument', {source:`
    Object.defineProperty(navigator, 'connection', {value: {saveData: true}});
  `});
  const beforeCameraRequests = measurementRequests.length;
  await open(seamQuery);
  await until(`spatialMapSession?.viewport && markerSettledToken === markerLoadToken &&
    Object.keys(circleMarkers).length === 2`, 'The antimeridian view did not load both sides');
  const coldRequests = measurementRequests.slice(beforeCameraRequests);
  assert.equal(coldRequests.length, 1, 'The direct link should request only the Cesium camera region');
  const [coldBounds] = coldRequests;
  assert(Number(coldBounds.get('minLon')) > Number(coldBounds.get('maxLon')), 'The stream did not cross the antimeridian');
  assert.equal(coldBounds.get('dateTo'), '1700030003');
  assert(await run(`Object.values(circleMarkers).every(marker => marker.date < 1700030004)`),
    'The later cell winner hid a reading from the selected dates');
  await until(`testGroundBillboards?.get('walking-east')?.heightReference === Cesium.HeightReference.CLAMP_TO_TERRAIN`,
    'Ground marker was not clamped to terrain');
  assert(await run(`testGroundBillboards.get('walking-east').width === 2 * Object.values(circleMarkers)[0].options.radius`),
    '3D magnification did not preserve the ground marker diameter');
  assert(await run(`(() => {
    const texture = testGroundMarkerTexture;
    const pixels = texture.getContext('2d').getImageData(0, 0, texture.width, texture.height).data;
    return pixels.every((channel, index) => index % 4 === 3 || pixels[index - index % 4 + 3] < 128 || channel > 240);
  })()`), 'The 3D ground marker texture still has a dark outline');
  const cachedSeam = await call('Runtime.evaluate', {expression:
    `loadCachedMarkerRegions(parseMarkerStreamQueryParams(new URLSearchParams(${JSON.stringify(coldBounds.toString())}), 'ped'),
      unwrapMarkerBounds(parseMarkerStreamQueryParams(new URLSearchParams(${JSON.stringify(coldBounds.toString())}), 'ped')), false)
      .then(entries => entries.some(entry => entry.markers.length === 2))`, awaitPromise:true, returnByValue:true});
  assert(cachedSeam.result?.value, 'IndexedDB did not store the completed stream');
  const warmRequestStart = measurementRequests.length;
  await open(seamQuery);
  await until(`spatialMapSession?.viewport && markerSettledToken === markerLoadToken &&
    Object.keys(circleMarkers).length === 2`, 'The warm viewport did not restore cached measurements');
  assert.equal(measurementRequests.length, warmRequestStart, 'The warm viewport fetched already cached coverage');
  const previousFootprint = await run('spatialMapSession.viewport');
  const overlappingRequestStart = measurementRequests.length;
  await run(`(() => {
    const scene = testCesiumScene;
    scene.camera.setView({destination: Cesium.Cartesian3.fromDegrees(-179.94, 0.06, 14000),
      orientation: {heading: 0, pitch: -Math.PI / 2, roll: 0}});
    scene.camera.moveEnd.raiseEvent();
  })()`);
  await until(`spatialMapSession.viewport.bounds.minLon !== ${previousFootprint.bounds.minLon} &&
    markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken`,
    'The overlapping pan did not finish loading');
  const panRequests = measurementRequests.slice(overlappingRequestStart);
  assert.equal(panRequests.length, 1, 'The overlapping pan should request one missing strip');
  const [panBounds] = panRequests;
  assert(Number(panBounds.get('minLon')) >= Number(coldBounds.get('maxLon')) - 1e-8,
    'The overlapping pan requested already loaded measurements');

  const staleCacheWrite = await call('Runtime.evaluate', {expression:
    `(async () => {
      const query = parseMarkerStreamQueryParams(new URLSearchParams(${JSON.stringify(coldBounds.toString())}), 'ped');
      const key = markerDownloadKey(query);
      const entry = await offlineCacheStorage.readMarkerStream(key);
      if (!entry?.markers?.length) return false;
      // Storage protects newer snapshots by timestamp. Obsolete revisions
      // make this snapshot stale without making the fixture write older.
      entry.savedAt = Date.now();
      entry.head = 'obsolete-test-head';
      entry.revision = 'obsolete-test-region';
      entry.markers.push({...entry.markers[0], id: -200, aggregateKey: 'removed-marker'});
      entry.markerCount++;
      await offlineCacheStorage.saveMarkerStream(entry);
      const saved = await offlineCacheStorage.readMarkerStream(key);
      return saved?.revision === entry.revision && saved.markers.some(marker => marker.id === -200);
    })()`, awaitPromise:true, returnByValue:true});
  assert(staleCacheWrite.result?.value, 'Could not store the obsolete viewport revision in IndexedDB');
  await call('Fetch.enable', {patterns:[{urlPattern:'*'+markerRegionRoute, requestStage:'Request'}]});
  let pausedRefresh = null;
  onRequestPaused = requestID => { pausedRefresh = requestID; };
  const staleRequestStart = measurementRequests.length;
  try {
    await open(seamQuery);
    await until(`Object.values(circleMarkers).some(marker => marker.sourceMarker?.id === -200 && marker.provisionalCache)`,
      'The obsolete snapshot was not displayed while the refresh was pending');
    const requestId = await until(() => pausedRefresh, 'The viewport refresh did not start');
    const continuation = await call('Fetch.continueRequest', {requestId});
    assert(!continuation?.message, continuation?.message);
  } finally {
    onRequestPaused = null;
    await call('Fetch.disable');
  }
  await until(`markerSettledToken === markerLoadToken && Object.keys(circleMarkers).length === 2 &&
    Object.values(circleMarkers).every(marker => marker.sourceMarker?.id !== -200)`,
    'The refresh left a removed cached measurement in the scene');
  assert.equal(measurementRequests.length - staleRequestStart, 1, 'Expired viewport was not revalidated once');
  assert.equal(measurementRequests[staleRequestStart].get('validate'), 'obsolete-test-region');

  const staleDiskManifest = await call('Runtime.evaluate', {expression:
    `(async () => {
      const query = parseMarkerStreamQueryParams(new URLSearchParams(${JSON.stringify(coldBounds.toString())}), 'ped');
      const entry = await offlineCacheStorage.readMarkerStream(markerDownloadKey(query));
      if (!entry?.markers?.length) return false;
      const generation = newMarkerPartGeneration();
      await offlineCacheStorage.writeMarkerPart(generation, 0, entry.markers);
      const database = await openOfflineCacheDatabase();
      const transaction = database.transaction([offlineCacheStoreMarkerStreams], 'readwrite');
      const manifest = {...entry, generation, partCount:1, head:'', revision:'', cursor:'v2.invalid',
        savedAt:Date.now() - markerCacheFreshMilliseconds - 1000, complete:true};
      delete manifest.markers;
      transaction.objectStore(offlineCacheStoreMarkerStreams).put(manifest);
      await new Promise((resolve, reject) => {
        transaction.oncomplete = resolve;
        transaction.onabort = () => reject(transaction.error);
      });
      return true;
    })()`, awaitPromise:true, returnByValue:true});
  assert(staleDiskManifest.result?.value, 'Could not store a stale multipart marker manifest');
  await open(seamQuery);
  await until(`markerSettledToken === markerLoadToken && markerLayerState.ped.loaded &&
    Object.keys(circleMarkers).length === 2`, 'The stale multipart manifest stopped the marker layer from refreshing');

  const emptyCacheWrite = await call('Runtime.evaluate', {expression:
    `(async () => {
      const query = parseMarkerStreamQueryParams(new URLSearchParams(${JSON.stringify(coldBounds.toString())}), 'ped');
      query.dateFrom = '1710030000';
      query.dateTo = '1710030003';
      query.visibleMinLat = '0.02';
      await offlineCacheStorage.saveMarkerStream({
        key:'regression-empty-window', scope:markerCacheScope(query), query,
        markers:[], summary:null, byteSize:0, markerCount:0, savedAt:Date.now()
      });
      return true;
    })()`, awaitPromise:true, returnByValue:true});
  assert(emptyCacheWrite.result?.value, 'Could not prepare empty date-filtered cached coverage');
  const emptyRequestStart = measurementRequests.length;
  await open(seamQuery.replace('1700030000', '1710030000').replace('1700030003', '1710030003'));
  await until(`spatialMapSession?.viewport && markerSettledToken === markerLoadToken && Object.keys(circleMarkers).length === 0`,
    'The empty date-filtered viewport did not settle');
  assert.equal(measurementRequests.length, emptyRequestStart, 'The empty snapshot should reuse its cached coverage');
  assert.deepEqual(await run('loadDateRangeState()'), [1710030000,1710030003], 'An empty cached viewport cleared the date filter');
  await call('Page.removeScriptToEvaluateOnNewDocument', {identifier:seamConnection.identifier});

  const cacheOverflow = await run(`(() => {
    const active = {state:'loading', byteSize:0, listeners:new Set(), markers:new Map()};
    markerDownloads.set('test-cache-active', active);
    for (let index = 0; index < 5; index++) {
      markerDownloads.set('test-cache-'+index, {
        state:'ready', byteSize:markerCacheMaxResponseBytes, listeners:new Set(), markers:new Map()
      });
    }
    pruneMarkerDownloads();
    const result = {
      activeRetained:markerDownloads.get('test-cache-active') === active,
      oldestEvicted:!markerDownloads.has('test-cache-0'),
      latestRetained:markerDownloads.has('test-cache-4')
    };
    for (const key of markerDownloads.keys()) if (key.startsWith('test-cache-')) markerDownloads.delete(key);
    return result;
  })()`);
  assert.deepEqual(cacheOverflow, {activeRetained:true, oldestEvicted:true, latestRetained:true});

  await run(`(() => {
    const subscriptions = [];
    const requests = [];
    const originalEventSource = window.EventSource;
    const regionTransportAvailable = markerRegionTransportAvailable;
    markerRegionTransportAvailable = false;
    const params = new URLSearchParams({
      zoom:'13', minLat:'40', maxLat:'41', minLon:'10', maxLon:'11', dateFrom:'1770000000', realtime:'0'
    });
    const key = markerDownloadKey(parseMarkerStreamQueryParams(params, 'ped'));
    window.EventSource = function(url, options) {
      if (!url.includes('dateFrom=1770000000')) return new originalEventSource(url, options);
      const source = new EventTarget();
      source.close = () => {};
      requests.push({url, source});
      return source;
    };
    window.oversizeStreamTest = {
      requests, subscriptions,
      get download() { return markerDownloads.get(key); },
      start() {
        const subscription = {markers: [], done: false};
        subscriptions.push(subscription);
        startMarkerLayerStream('ped', params, 'oversize-test', {
          onMarker: marker => subscription.markers.push(marker.id),
          onDone: () => { subscription.done = true; },
          onError: () => { subscription.done = 'error'; }
        });
      },
      send(request, id, padding = '') {
        const marker = {id, lat:40.5, lon:10.5, padding};
        requests[request].source.dispatchEvent(new MessageEvent('markers', {
          data:JSON.stringify([marker]), lastEventId:id + '.' + 'a'.repeat(64)
        }));
      },
      finish(request) {
        requests[request].source.dispatchEvent(new MessageEvent('done', {data:'end'}));
      },
      restore() {
        window.EventSource = originalEventSource;
        markerRegionTransportAvailable = regionTransportAvailable;
      }
    };
    oversizeStreamTest.start();
  })()`);
  try {
    await until('oversizeStreamTest.requests.length === 1', 'The large marker stream did not start');
    await run(`oversizeStreamTest.send(0, 1);
      oversizeStreamTest.send(0, 2, 'x'.repeat(markerCacheMaxResponseBytes))`);
    assert.equal(await run('oversizeStreamTest.download.cacheable'), false, 'The fixture did not exceed the cache limit');
    await run('oversizeStreamTest.start()');
    await until('oversizeStreamTest.requests.length === 2',
      'A second viewport reused a stream whose prefix was discarded', 5000);
    assert.equal(await run("new URL(oversizeStreamTest.requests[1].url, location.href).searchParams.has('resume')"), false);
    const subscriptions = await run(`(() => {
      oversizeStreamTest.send(0, 3);
      oversizeStreamTest.finish(0);
      for (const id of [1, 2, 3]) oversizeStreamTest.send(1, id);
      oversizeStreamTest.finish(1);
      return oversizeStreamTest.subscriptions;
    })()`);
    assert.deepEqual(subscriptions, [
      {markers:[1, 2, 3], done:true},
      {markers:[1, 2, 3], done:true}
    ], 'Each viewport must receive the complete stream');
  } finally {
    await run('oversizeStreamTest.restore()');
  }

  const views = await run(`(() => {
    const scene = testCesiumScene;
    const footprint = (lon, lat, height, heading, pitch) => {
      scene.camera.setView({destination: Cesium.Cartesian3.fromDegrees(lon, lat, height),
        orientation: {heading: Cesium.Math.toRadians(heading), pitch: Cesium.Math.toRadians(pitch), roll: 0}});
      return spatialMapSession.view.cameraView();
    };
    return {
      nadir: footprint(14.41, 49.41, 15000, 0, -89),
      horizon: footprint(14.41, 49.41, 15000, 123, -3),
      high: footprint(14.41, 49.41, 1000000, 0, -89),
      pole: footprint(20, 89.95, 250000, 20, -89),
      sky: footprint(14.41, 49.41, 15000, 0, 80)
    };
  })()`);
  const footprintArea = view => (view.bounds.maxLat - view.bounds.minLat) * (view.bounds.maxLon - view.bounds.minLon);
  assert(footprintArea(views.horizon) > 10 * footprintArea(views.nadir), 'Horizon-facing camera did not widen its queries');
  assert(views.horizon.measurementZoom < views.nadir.measurementZoom &&
    views.high.measurementZoom < views.nadir.measurementZoom, 'Camera footprint did not reduce detail with distance');
  assert.equal(views.pole.bounds.maxLat, 90, 'The visible north pole was omitted');
  assert.equal(views.pole.bounds.maxLon - views.pole.bounds.minLon, 360, 'Polar footprint omitted longitudes');
  assert.equal(views.sky, null, 'A skyward camera should not query world measurements');
  const tiltRequestStart = measurementRequests.length;
  await open('view=3d&speed=ped&camera=14.41,49.41,8000,0,-3,0&from=1700050000&to=1700050010');
  await until(`spatialMapSession?.viewport && markerSettledToken === markerLoadToken &&
    Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackID === 'tilt-near')`,
    'A shallow camera did not load a measurement 32 km ahead');
  assert(await run(`Object.values(circleMarkers).every(marker => marker.sourceMarker?.trackID !== 'tilt-distant')`),
    'A shallow camera loaded a measurement beyond 125 km');
  const tiltRequests = measurementRequests.slice(tiltRequestStart);
  const tiltZooms = tiltRequests.map(request => Number(request.get('zoom')));
  const tiltMaxLatitude = Math.max(...tiltRequests.map(request => Number(request.get('maxLat'))));
  assert(new Set(tiltZooms).size > 1 && tiltRequests.length <= 13, 'The shallow view did not split foreground and background: '+tiltZooms.join(','));
  assert(tiltZooms[0] > Math.min(...tiltZooms), 'The foreground request should start before the overview');
  assert(tiltMaxLatitude >= 49.70 && tiltMaxLatitude < 50.10, 'The request did not bound the far edge');
  await until(`testGroundBillboards?.get('tilt-near')?.distanceDisplayCondition?.far > 50000 &&
    testGroundBillboards.get('tilt-near').distanceDisplayCondition.far < 80000`,
    'The renderer did not apply the ground marker distance limit');


  const approachingRequestsStart = measurementRequests.length;
  await run(`(() => {
    const scene = testCesiumScene;
    scene.camera.setView({destination: Cesium.Cartesian3.fromDegrees(14.41,49.41,2200),
      orientation: {heading: 0, pitch: Cesium.Math.toRadians(-12), roll: 0}});
    scene.camera.moveEnd.raiseEvent();
  })()`);
  await until(`markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken &&
    Object.values(circleMarkers).filter(marker => marker.sourceMarker?.trackID === 'tilt-detail').length === 5`,
    'Lowering the camera did not load the missing foreground samples');
  const approachingRequests = measurementRequests.slice(approachingRequestsStart);
  assert(approachingRequests.some(request => request.get('resolution') === 'raw'),
    'The foreground did not request original measurements');
  const approachingZooms = approachingRequests.map(request => Number(request.get('zoom')));
  assert(Math.max(...approachingZooms) > Math.max(...tiltZooms), 'Moving closer did not request a higher-detail marker layer');
  console.log('Tilt viewport: '+tiltZooms.join(',')+' -> '+approachingZooms.join(',')+'; north edge '+tiltMaxLatitude+'°');

  await run(`(() => {
    const scene = testCesiumScene;
    scene.camera.setView({destination: Cesium.Cartesian3.fromDegrees(14.23,49.70,4500),
      orientation: {heading: 0, pitch: Cesium.Math.toRadians(-26), roll: 0}});
    scene.camera.moveEnd.raiseEvent();
  })()`);
  await until(`testCesiumScene.globe.getHeight(Cesium.Cartographic.fromDegrees(14.23,49.75)) > 1500`,
    'The mountain fixture did not load from the DEM');
  const relief = await run(`(() => {
    const globe = testCesiumScene.globe;
    const view = spatialMapSession.view;
    const started = performance.now();
    const mountain = view.cameraView();
    const terrainMS = performance.now() - started;
    const pick = globe.pick;
    try {
      globe.pick = () => undefined;
      const reference = view.cameraView();
      return {terrainMS, mountain: mountain.details, reference: reference.details};
    } finally {
      globe.pick = pick;
    }
  })()`);
  assert(relief.mountain.length && JSON.stringify(relief.mountain) !== JSON.stringify(relief.reference),
    'Loaded mountain relief did not influence the 3D detail bands');
  console.log('Mountain viewport: loaded DEM changed the detail bands in ' + relief.terrainMS.toFixed(1) + ' ms');

  const prefetchConnection = await call('Page.addScriptToEvaluateOnNewDocument', {source:`
    Object.defineProperty(navigator, 'connection', {value: {rtt: 250, downlink: 10, saveData: false}});
  `});
  const stopMarkerTraffic = await startMarkerTraffic();
  await open('view=2d&speed=ped&from=1700029999&to=1700030001');
  await call('Page.removeScriptToEvaluateOnNewDocument', {identifier:prefetchConnection.identifier});
  await run('map.setView([49.41, 14.41], 18, {animate:false})');
  const walkingMarker = `Object.values(circleMarkers).some(marker => marker.sourceMarker?.trackID === 'walking' &&
    marker.options.stroke && marker.options.color === '#000000' && marker.options.weight === 0.5)`;
  await until(`(${walkingMarker}) && markerSettledToken === markerLoadToken &&
    markerRequestViewportKey === measurementRequestKey() &&
    [...markerDownloads.values()].some(download => download.state === 'ready' && download.query.zoom === 18 &&
      [...download.markers.values()].some(marker => marker.trackID === 'walking'))`, 'The close 2D viewport did not cache its measurement');
  const cachedCloseView = await run(`[...markerDownloads.values()].find(download =>
    download.state === 'ready' && download.query.zoom === 18 &&
    [...download.markers.values()].some(marker => marker.trackID === 'walking')).query`);
  const flatFocus = await run('map.getCenter()');
  await run("document.querySelector('#mapViewModeButton').click()");
  await until(`spatialMapSession && window.testCesiumScene?.globe.getHeight(Cesium.Cartographic.fromDegrees(14.41, 49.41)) > 400`,
    'The close 3D viewport did not load the local terrain');
  await run(`(() => {
    const groundPoint = Cesium.Cartographic.fromDegrees(14.41, 49.41);
    groundPoint.height = testCesiumScene.globe.getHeight(groundPoint);
    window.closeTerrainTarget = testCesiumScene.globe.ellipsoid.cartographicToCartesian(groundPoint);
  })()`);
  const lookAtCloseTerrain = `(() => {
    const camera = testCesiumScene.camera;
    camera.lookAt(closeTerrainTarget, new Cesium.HeadingPitchRange(0, Cesium.Math.toRadians(-3), 400));
    camera.lookAtTransform(Cesium.Matrix4.IDENTITY);
    camera.moveEnd.raiseEvent();
  })()`;
  await run(lookAtCloseTerrain);
  const terrainFocus = 'spatialMapSession.viewport && boundsContainPoint(spatialMapSession.viewport.bounds, 49.41, 14.41)';
  const walkingBillboard = `testGroundBillboards?.get('walking')?.show &&
    Object.values(circleMarkers).includes(testGroundBillboards.get('walking').id)`;
  assert(await run(terrainFocus), 'The near-horizon viewport omitted the actual point under the camera crosshair');
  const tiltPose = await run('spatialMapSession.view.cameraState()');
  await until(`(${walkingBillboard}) && markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken`,
    'The marker was not ready before rotating');
  await until(`(() => {
    const viewport = spatialMapSession.viewport;
    const {bounds, zoom} = viewport;
    const visible = snapMarkerCoverage(bounds, zoom);
    const buffer = snapMarkerCoverage(expandBoundsSnapshot(bounds, 0.5, true), zoom);
    const margin = spatialMeasurementMargin(viewport, visible, buffer, mapMeasurementRegions(viewport, visible));
    if (!margin.some(region => region.raw || region.zoom > zoom)) return false;
    return margin.every(region => {
      let remaining = [region.bounds];
      for (const download of markerDownloads.values()) {
        if (download.state === 'ready' && download.query.layerName === 'ped' &&
            download.query.zoom === region.zoom && (download.query.resolution === 'raw') === Boolean(region.raw)) {
          remaining = subtractMarkerCoverage(remaining, unwrapMarkerBounds(download.query));
        }
      }
      return remaining.length === 0;
    });
  })()`, '3D did not cache the overview and detail margins in advance');
  await run(`window.walkingBillboardBeforeTurn = testGroundBillboards.get('walking')`);
  const oppositePose = tiltPose.slice(0, 6);
  oppositePose[3] = (oppositePose[3] + 180) % 360;
  await run(`spatialMapSession.view.restoreCamera(${JSON.stringify(oppositePose)}); testCesiumScene.camera.moveEnd.raiseEvent()`);
  await until(`!(${terrainFocus}) && !(${walkingBillboard}) &&
    markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken`,
    'Rotating away did not hide the marker behind the camera');
  assert(markerTraffic.received > 0, 'No measurement packets were recorded');
  const requestsBeforeTurnBack = markerHTTPRequests;
  markerTraffic.received = markerTraffic.repeated = markerTraffic.repeatedJSONBytes = 0;
  await run(lookAtCloseTerrain);
  await until(`(${terrainFocus}) && (${walkingBillboard}) &&
    markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken`,
    'Rotating back did not restore the cached marker');
  assert(await run(`testGroundBillboards.get('walking') === walkingBillboardBeforeTurn`),
    'Rotating back recreated the existing Cesium marker');
  const revolutionRequests = [];
  for (let revolution = 0; revolution < 2; revolution++) {
    const requestsBeforeRevolution = markerHTTPRequests;
    for (const headingOffset of [90, 180, 270, 360]) {
      const direction = tiltPose.slice(0, 6);
      direction[3] = (direction[3] + headingOffset) % 360;
      const previousLoad = await run('markerLoadToken');
      await run(headingOffset === 360 ? lookAtCloseTerrain :
        `spatialMapSession.view.restoreCamera(${JSON.stringify(direction)}); testCesiumScene.camera.moveEnd.raiseEvent()`);
      await until(`markerLoadToken > ${previousLoad} && markerSettledToken === markerLoadToken`,
        'The rotated viewport did not settle');
    }
    await until(`(${walkingBillboard}) && testGroundBillboards.get('walking') === walkingBillboardBeforeTurn`,
      'A full revolution lost or recreated the cached Cesium marker');
    revolutionRequests.push(markerHTTPRequests - requestsBeforeRevolution);
  }
  const turnBackTraffic = await stopMarkerTraffic();
  assert.equal(turnBackTraffic.repeated, 0, 'Repeated turns downloaded measurements already received by the browser');
  console.log('3D rotation: overview and detail margins cached, two full revolutions kept the same marker; ' +
    revolutionRequests.join(' then ') + ' requests per revolution, ' +
    (markerHTTPRequests - requestsBeforeTurnBack) + ' total, ' + turnBackTraffic.received + ' measurements received');
  await run("document.querySelector('.leaflet-control-zoom-out').click()");
  await until(`spatialMapSession.view.cameraState()[2] > ${tiltPose[2]} + 15 &&
    markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken`,
    'Zooming out from the horizon did not settle');
  await until(`(${terrainFocus}) && (${walkingBillboard})`, 'The nearby marker disappeared after zooming out');
  await run("document.querySelector('.leaflet-control-zoom-in').click()");
  await until(`Math.abs(spatialMapSession.view.cameraState()[2] - ${tiltPose[2]}) < 10 &&
    markerRequestViewportKey === measurementRequestKey() && markerSettledToken === markerLoadToken`,
    'Zooming back in toward the original point did not settle');
  await until(`(${terrainFocus}) && (${walkingBillboard})`, 'The nearby marker disappeared after zooming back in');
  const cachedCloseMeasurement = await call('Runtime.evaluate', {
    expression:`(async () => {
      const query = ${JSON.stringify(cachedCloseView)};
      const entries = await loadCachedMarkerRegions(query, unwrapMarkerBounds(query), false);
      return entries.some(entry => entry.markers.some(marker => marker.trackID === 'walking'));
    })()`, awaitPromise:true, returnByValue:true
  });
  assert(cachedCloseMeasurement.result?.value, 'The close 2D measurement was lost from IndexedDB');
  await run("document.querySelector('#mapViewModeButton').click()");
  await until(`!spatialMapSession && markerSettledToken === markerLoadToken && (${walkingMarker})`,
    'Returning to 2D lost the nearby marker');
  const roundTripDistance = await run(`map.distance(map.getCenter(), ${JSON.stringify(flatFocus)})`);
  assert(roundTripDistance < 75, 'The return to 2D moved toward the horizon by ' + roundTripDistance + ' m');
  console.log('Close 2D → tilted 3D → 2D: marker retained, camera return was ' + roundTripDistance.toFixed(2) + ' m');

  assert(!errors.length && !failed.length, JSON.stringify({errors,failed}));
  if (measureGPUUploads) {
    console.log(JSON.stringify({gpuBufferUploads: await run('window.testGPUUploads')}));
  }
  await call('Page.navigate', {url: origin + '/trackid/browser-orbit?view=3d&speed=plane'});
  await until(`window.testCesiumPoints && [...testCesiumPoints.values()].some(point =>
    point.id.sourceMarker?.trackID === 'browser-orbit' &&
    point.id.sourceMarker?.speed === 7658 &&
    Math.abs(Cesium.Cartographic.fromCartesian(point.position).height - 420000) < 1)`,
    'The orbital track did not reach Cesium at its stored height');
  console.log('Cesium full page: all filter combinations, 3D terrain, airborne and orbital-height primitives passed');

  // Exercise the real mobile dock with the same server fixture, both with
  // and without realtime controls. No live network request is needed.
  for (const realtimeEnabled of [false, true]) {
    const mobileSetup = await call('Page.addScriptToEvaluateOnNewDocument', {source:
      `document.addEventListener('DOMContentLoaded', () => {
        window.safecastRealtimeEnabled = ${realtimeEnabled};
        window.safecastRealtimeDefault = false;
      }, {once:true});`
    });
    await call('Emulation.setDeviceMetricsOverride', {width:320,height:680,deviceScaleFactor:1,mobile:false});
    await open('view=2d&speed=ped,car');
    await call('Page.removeScriptToEvaluateOnNewDocument', {identifier:mobileSetup.identifier});
    for (const width of [320,390]) {
      await call('Emulation.setDeviceMetricsOverride', {width,height:680,deviceScaleFactor:1,mobile:false});
      await run(`document.querySelector('#mobileControlDock [data-mobile-panel="layers"]').click()`);
      await until(`(() => {
        const panel = document.querySelector('.mobile-dock-panel');
        const selectors = ${JSON.stringify([...(realtimeEnabled ? ['#sfLive'] : []),'#sfPed','#sfCar','#sfPlane','#sfOrbit','.leaflet-control-layers-toggle'])};
        const items = selectors.map(selector => {
          const element = panel.querySelector(selector);
          return element?.closest('.speed-filter-row') || element;
        });
        if (items.some(item => !item)) return false;
        const bounds = panel.getBoundingClientRect();
        const rects = items.map(item => item.getBoundingClientRect());
        return rects.every((rect, i) => {
          const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2);
          return rect.width > 0 && rect.height > 0 &&
            rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1 &&
            rect.top >= bounds.top - 1 && rect.bottom <= bounds.bottom + 1 &&
            (i === 0 || rect.left >= rects[i-1].right - 1) && items[i].contains(hit);
        });
      })()`, 'Mobile filters must fit in one clickable row: width=' + width + ', live=' + realtimeEnabled);
      await run(`document.querySelector('#mobileControlDock [data-mobile-panel="layers"]').click()`);
    }
  }
  await call('Emulation.clearDeviceMetricsOverride');
  }
} finally {
  if(socket)socket.close();
  chrome.kill();
  await delay(400);
  await rm(dir,{recursive:true,force:true,maxRetries:5,retryDelay:200});
}
