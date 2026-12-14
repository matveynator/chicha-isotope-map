import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import {runInNewContext} from 'node:vm';

const source=readFileSync(new URL('../pkg/profiler/capture_clock.js',import.meta.url),'utf8');
const Clock=runInNewContext(source+'\nPeloraCaptureClock');
const local=1797246150000;

for(const offset of [60000,-60000,0]){
  test('30-second capture with server offset '+offset+'ms retains browser navigation',()=>{
    const clock=new Clock();
    // Deliberately asymmetric slow VPN: outbound 20ms, inbound 900ms.
    clock.observe(local+offset+20,local,local+920);
    const start=local+1000, end=start+30000;
    let bounds=clock.window(start+offset,end+offset,end+1000);
    assert(bounds.start<=start);
    assert(bounds.end>=end);
    // Browser PerformanceEntry times are relative to navigation timeOrigin.
    const timeOrigin=start+5, first=20, last=29980;
    assert(first>=bounds.start-timeOrigin);
    assert(last<=bounds.end-timeOrigin);
    // A faster poll tightens bounds; a later slow poll cannot widen them.
    clock.observe(local+offset+2005,local+2000,local+2015);
    const tight=clock.estimate().uncertaintyMS;
    clock.observe(local+offset+4005,local+3000,local+5000);
    assert(clock.estimate().uncertaintyMS<=tight);
    bounds=clock.window(start+offset,end+offset,end+1000);
    assert(bounds.start<=start);
    assert(bounds.end>=end);
    assert(bounds.end-bounds.start<30100);
    assert(Math.abs(clock.estimate().offsetMS-offset)<=clock.estimate().uncertaintyMS);
  });
}
test('live capture ends at browser time and rejects unavailable clock sample',()=>{
  const clock=new Clock();
  assert.equal(clock.window(local,null,local+1000),null);
  clock.observe(NaN,local,local+10);
  assert.equal(clock.estimate(),null);
  clock.observe(local+60010,local,local+20);
  assert.equal(clock.window(local+60000,null,local+1000).end,local+1000);
});
test('disjoint clock observation resets stale offset',()=>{
  const clock=new Clock();
  clock.observe(local+60010,local,local+20);
  clock.observe(local-59990+1000,local+1000,local+1020);
  assert.equal(clock.estimate().resets,1);
  assert.equal(clock.estimate().offsetMS,-60000);
});
