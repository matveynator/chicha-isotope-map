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
  const run = runInNewContext(streamSource + '\nopenMarkerRegionStreams', {
    AbortController, Event, EventTarget, MessageEvent, TextDecoder, performance,
    console: {warn() {}},
    window: {
      peloraProfilerID: () => 'fixture',
      peloraProfilerEvent(name, detail) {
        if (name === 'sse-close') settle(detail.outcome);
      }
    },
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
