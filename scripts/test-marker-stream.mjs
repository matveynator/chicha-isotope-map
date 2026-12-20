import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';

const mapSource = readFileSync(new URL('../public_html/map.js', import.meta.url), 'utf8');
const streamStart = mapSource.indexOf('function openMarkerRegionStreams(');
const streamEnd = mapSource.indexOf('function newMarkerPartGeneration(', streamStart);
const streamSource = mapSource.slice(streamStart, streamEnd);
const encoder = new TextEncoder();
const markerFrame = 'event: region\ndata: {"regionID":0,"event":"","cursor":"v2.last-accepted","payload":{"id":42}}\n\n';
const doneFrame = 'event: region\ndata: {"regionID":0,"event":"done","payload":"end"}\n\n';

function openTestStream() {
  let responseBody;
  let abortSignal;
  let markerSource;
  let settle;
  let acknowledgeMarker;
  const done = new Promise(resolve => { settle = resolve; });
  const firstMarker = new Promise(resolve => { acknowledgeMarker = resolve; });
  const received = [];
  const terminal = [];
  const errors = [];
  const transport = new ReadableStream({start(controller) { responseBody = controller; }});
  const run = runInNewContext('let activeMarkerRegionRequests = 0;\n' + streamSource + '\nopenMarkerRegionStreams', {
    AbortController, Event, EventTarget, MessageEvent, TextDecoder, performance,
    console: {warn() {}},
    window: {
      peloraProfilerID: () => 'fixture',
      peloraProfilerEvent(name, detail) {
        if (name === 'sse-close') settle(detail.outcome);
      }
    },
    scheduleMarkerDownloads() {},
    markerDownloadReason: () => 'foreground',
    markerDownloadParams: () => '',
    markerPacketBytes: text => text.length,
    startMarkerDownload(download, source) {
      markerSource = source;
      source.onmessage = event => {
        received.push([event.data.records.id, event.lastEventId]);
        acknowledgeMarker();
      };
      source.addEventListener('done', event => {
        terminal.push(event.data);
        source.close();
      });
      source.onerror = () => { errors.push('transport'); source.close(); };
    },
    fetch(route, request) {
      abortSignal = request.signal;
      abortSignal.addEventListener('abort', () => {
        try {
          responseBody.error(new Error('aborted'));
        } catch {
          // A completed body has already released transport ownership.
        }
      }, {once: true});
      return new Response(transport, {headers: {'Content-Type': 'text/event-stream'}});
    }
  });
  run([{query: {layerName: 'ped'}}]);
  return {
    done, firstMarker, received, terminal, errors,
    write: text => responseBody.enqueue(encoder.encode(text)),
    writeBytes: bytes => responseBody.enqueue(bytes),
    end: () => responseBody.close(),
    fail: () => responseBody.error(new Error('invalid gzip trailer')),
    cancel: () => markerSource.close(),
    aborted: () => abortSignal.aborted
  };
}

test('the terminal frame is only committed after successful HTTP EOF', async () => {
  const stream = openTestStream();
  stream.write(markerFrame + doneFrame);
  await stream.firstMarker;
  assert.deepEqual(stream.terminal, []);
  stream.end();
  assert.equal(await stream.done, 'done');
  assert.deepEqual(stream.terminal, ['end']);
});

for (const failure of ['truncated frame', 'missing terminal', 'invalid UTF-8', 'invalid gzip trailer']) {
  test(failure + ' preserves the last accepted cursor without completing the region', async () => {
    const stream = openTestStream();
    stream.write(markerFrame);
    await stream.firstMarker;
    if (failure === 'invalid gzip trailer') {
      stream.write(doneFrame);
      await new Promise(resolve => setImmediate(resolve));
      stream.fail();
    } else {
      if (failure === 'truncated frame') stream.write(doneFrame.slice(0, -3));
      if (failure === 'invalid UTF-8') stream.writeBytes(Uint8Array.of(0xff));
      stream.end();
    }
    assert.equal(await stream.done, 'error');
    assert.deepEqual(stream.received, [[42, 'v2.last-accepted']]);
    assert.deepEqual(stream.terminal, []);
    assert.deepEqual(stream.errors, ['transport']);
  });
}

test('a cancelled region releases the HTTP reader without completing', async () => {
  const stream = openTestStream();
  stream.write(markerFrame);
  await stream.firstMarker;
  stream.cancel();
  assert.equal(await stream.done, 'cancelled');
  assert.deepEqual(stream.terminal, []);
  assert.equal(stream.aborted(), true);
});

test('a finished strip frees its slot while the other strips share an open response', async () => {
  const schedulerSource = mapSource.slice(mapSource.indexOf('const markerDownloads = new Map();'), streamEnd);
  const downloaderSource = mapSource.slice(mapSource.indexOf('function markerDownloadReason('),
    mapSource.indexOf('function markerPacketBytes('));
  const scheduled = [];
  const responses = [];
  const completions = [];
  const scheduler = runInNewContext(schedulerSource + downloaderSource + `
    ({
      queue(index) {
        markerDownloads.set(index, {
          key: index,
          state: 'queued',
          query: {layerName: 'ped'},
          params: new URLSearchParams({strip: index}),
          listeners: new Set([{done: success => completions.push([index, success])}]),
          markers: new Map(),
          cacheable: true,
          cursor: ''
        });
        scheduleMarkerDownloads();
      },
      state(index) { return markerDownloads.get(index).state; }
    })
  `, {
    AbortController, Event, EventTarget, MessageEvent, ReadableStream, TextDecoder, URLSearchParams, performance,
    window: {desktopWebViewMode: true}, console: {warn() {}}, completions,
    markerLayerNames: ['ped', 'car', 'plane'], measureMapStartup: false,
    markerCacheMaxBytes: Infinity, markerCacheMaxEntries: Infinity, markerMemoryMaxPoints: Infinity,
    markMapStartup() {}, rememberMarkerStreamHead() {},
    setTimeout: callback => scheduled.push(callback),
    fetch(route, request) {
      const stripIDs = JSON.parse(request.body).map(region => Number(new URLSearchParams(region.query).get('strip')));
      return new Response(new ReadableStream({start(controller) {
        responses.push({
          stripIDs,
          terminal(regionID) {
            controller.enqueue(encoder.encode('event: region\ndata: ' +
              JSON.stringify({regionID, event: 'done', payload: 'end'}) + '\n\n'));
          },
          end() { controller.close(); }
        });
      }}), {headers: {'Content-Type': 'text/event-stream'}});
    }
  });
  async function drainScheduled() {
    await new Promise(resolve => setImmediate(resolve));
    for (const callback of scheduled.splice(0)) callback();
  }

  for (let index = 0; index < 6; index++) scheduler.queue(index);
  await drainScheduled();
  assert.deepEqual(responses.map(response => response.stripIDs), [[0, 1, 2, 3]]);
  responses[0].terminal(0);
  responses[0].terminal(1);
  await drainScheduled();
  assert.deepEqual(responses.map(response => response.stripIDs), [[0, 1, 2, 3], [4, 5]]);
  assert.equal(scheduler.state(0), 'loading');
  assert.deepEqual(completions, []);

  responses[1].terminal(0);
  responses[1].terminal(1);
  responses[1].end();
  await drainScheduled();
  assert.deepEqual(completions.map(completion => [...completion]), [[4, true], [5, true]]);
  responses[0].terminal(2);
  responses[0].terminal(3);
  responses[0].end();
  await drainScheduled();
  assert.deepEqual(completions.map(completion => [...completion]), [
    [4, true], [5, true], [0, true], [1, true], [2, true], [3, true]
  ]);
});

test('reopening a disk-backed track replays all parts and refetches an evicted part', async () => {
  const trackStart = mapSource.indexOf('  function openTrackDownload()');
  const trackEnd = mapSource.indexOf('\n}', trackStart);
  const trackSource = mapSource.slice(trackStart, trackEnd);
  for (const missingPart of [false, true]) {
    const received = [];
    let complete;
    const finished = new Promise(resolve => { complete = resolve; });
    const recent = {state:'ready', savedAt:Date.now(), diskManifest:{generation:'fixture', partCount:2},
      markers:new Map(), cacheable:true, cursor:'previous-track-end'};
    runInNewContext('(function() {\n' + trackSource + '\n})()', {
      trackDownloadKey:'track', forceReload:false, markerCacheFreshMilliseconds:300000,
      needsTrackBounds:false,
      markerDownloads:new Map([['track', recent]]), markerStreamSource:null,
      window:{indexedDB:{}}, navigator:{onLine:true}, isActiveLoad:() => true,
      receiveTrackMarker:marker => received.push(marker.id),
      finishTrack:() => complete('cache'),
      resetTrackDownload:() => { received.length = 0; },
      useTrackViewport() {},
      offlineCacheStorage:{
        async readMarkerStream() { return {...recent.diskManifest, savedAt:recent.savedAt}; },
        async readMarkerPart(_generation, index) {
          return missingPart && index === 1 ? null : [{id:index + 1}];
        }
      },
      markerCacheScope:() => 'track', trackQuery:{}, trackParams:{},
      receiveTrackBounds() {}, failTrack:() => complete('error'),
      attachMarkerDownload(download) { assert.equal(download.cursor, ''); complete('network'); return () => {}; }
    });
    assert.equal(await finished, missingPart ? 'network' : 'cache');
    assert.deepEqual(received, missingPart ? [] : [1, 2]);
  }
});
