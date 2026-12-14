/* Correlate browser and server time without assuming synchronized wall clocks.
 * ServerNow is produced between the browser's send and receive timestamps.
 * Bounds are expressed as server time minus browser time in milliseconds.
 */
'use strict';
class PeloraCaptureClock {
  constructor() {
    this.lower = null;
    this.upper = null;
    this.samples = 0;
    this.resets = 0;
  }
  observe(serverNow, sent, received) {
    if (![serverNow, sent, received].every(Number.isFinite) || received < sent) return;
    // Allow timestamp rounding to the nearest millisecond.
    const lower = serverNow - received - 1;
    const upper = serverNow - sent + 1;
    if (this.lower === null || lower > this.upper || upper < this.lower) {
      // A disjoint interval means the clock relation changed, or earlier
      // bounds are no longer reliable. Do not retain an invalid offset.
      if (this.lower !== null) this.resets++;
      this.lower = lower;
      this.upper = upper;
      this.samples = 1;
    } else {
      this.lower = Math.max(this.lower, lower);
      this.upper = Math.min(this.upper, upper);
      this.samples++;
    }
  }
  estimate() {
    if (this.lower === null) return null;
    return {
      offsetMS: (this.lower + this.upper) / 2,
      uncertaintyMS: (this.upper - this.lower) / 2,
      lowerOffsetMS: this.lower,
      upperOffsetMS: this.upper,
      samples: this.samples,
      resets: this.resets
    };
  }
  window(serverStart, serverEnd, now) {
    const clockAlignment = this.estimate();
    if (!clockAlignment || !Number.isFinite(serverStart) || !Number.isFinite(now)) return null;
    if (serverEnd !== null && (!Number.isFinite(serverEnd) || serverEnd < serverStart)) return null;
    // Use the entire plausible interval instead of a potentially biased
    // midpoint. Edge samples may be outside the exact server interval, but
    // events near the beginning/end are not silently excluded.
    const start = serverStart - clockAlignment.upperOffsetMS;
    const end = serverEnd === null ? now : serverEnd - clockAlignment.lowerOffsetMS;
    if (end < start) return null;
    return {start, end, clockAlignment};
  }
}
