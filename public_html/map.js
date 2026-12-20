      // Cache typography tokens so dynamic canvases reuse the same styling as CSS.
      let cachedFontTokens;
      function resolveFontTokens() {
        if (cachedFontTokens) return cachedFontTokens;
        const root = document.documentElement;
        const styles = window.getComputedStyle(root);
        const fallbackFamily = 'system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif';
        const familyRaw = (styles.getPropertyValue('--font-family-base') || '').trim();
        const family = familyRaw || fallbackFamily;

        function pickSize(varName, defaultSize) {
          const value = (styles.getPropertyValue(varName) || '').trim();
          return value || defaultSize;
        }

        cachedFontTokens = {
          family: family,
          xs: pickSize('--font-size-xs', '6px'),
          sm: pickSize('--font-size-sm', '10px'),
          base: pickSize('--font-size-base', '12px'),
          lg: pickSize('--font-size-lg', '14px'),
          xl: pickSize('--font-size-xl', '20px'),
          display: pickSize('--font-size-display', '28px'),
        };
        return cachedFontTokens;
      }

const legendSchemeDefault = 'default';
const legendSchemeSafecast = 'safecast';
const legendSchemeOrder = [legendSchemeDefault, legendSchemeSafecast];
let currentLegendScheme = legendSchemeDefault;

const schemeSafecastHex = [
  { uRh: 3,    color: "#00008B" },
  { uRh: 5,    color: "#0047AB" },
  { uRh: 8,    color: "#4169E1" },
  { uRh: 12,   color: "#87CEFA" },
  { uRh: 16,   color: "#00BFFF" },
  { uRh: 23,   color: "#00FFFF" },
  { uRh: 31,   color: "#40E0D0" },
  { uRh: 43,   color: "#9370DB" },
  { uRh: 60,   color: "#BA55D3" },
  { uRh: 87,   color: "#FF00FF" },
  { uRh: 131,  color: "#FF1493" },
  { uRh: 213,  color: "#FF0000" },
  { uRh: 399,  color: "#FF4500" },
  { uRh: 1009, color: "#FFA500" },
  { uRh: 6554, color: "#FFFF00" }
];

function normalizeLegendScheme(raw) {
  const value = String(raw || '').trim().toLowerCase();
  if (value === legendSchemeSafecast) {
    return legendSchemeSafecast;
  }
  return legendSchemeDefault;
}

function legendSchemeLabel(scheme) {
  return normalizeLegendScheme(scheme) === legendSchemeSafecast ? 'safecast.org' : 'ALARA';
}

function legendToggleText(scheme) {
  var prefix = translate('legend_toggle_prefix');
  if (!prefix || prefix === 'legend_toggle_prefix') {
    prefix = 'Legend';
  }
  return prefix + ': ' + legendSchemeLabel(scheme);
}

function hexToRgbArray(color) {
  const rgb = parseColor(color);
  if (!rgb) {
    return [0, 0, 0];
  }
  return [rgb.r, rgb.g, rgb.b];
}

function getDefaultLegendColor(doseRate) {
  if (doseRate <= 0.01) return '#228B22'; // Dark green
  if (doseRate <= 0.06) return interpolateColor([34, 139, 34], [92, 232, 37], (doseRate - 0.01) / (0.06 - 0.01));
  if (doseRate <= 0.11) return interpolateColor([92, 232, 37], [173, 245, 29], (doseRate - 0.06) / (0.12 - 0.06));
  if (doseRate <= 0.20) return interpolateColor([216, 245, 29], [252, 227, 0], (doseRate - 0.12) / (0.20 - 0.12));
  if (doseRate <= 0.30) return interpolateColor([252, 227, 0], [255, 0, 0], (doseRate - 0.20) / (0.30 - 0.20));
  if (doseRate <= 0.99) return interpolateColor([255, 0, 0], [0, 0, 0], (doseRate - 0.30) / (0.99 - 0.30));
  return '#000000'; // Black for very high values
}

function getSafecastLegendColor(doseRate) {
  const microRoentgen = Math.max(0, Number(doseRate) * 100);
  if (!Number.isFinite(microRoentgen)) {
    return schemeSafecastHex[0].color;
  }
  if (microRoentgen <= schemeSafecastHex[0].uRh) {
    return schemeSafecastHex[0].color;
  }
  for (let index = 1; index < schemeSafecastHex.length; index += 1) {
    const previousStop = schemeSafecastHex[index - 1];
    const nextStop = schemeSafecastHex[index];
    if (microRoentgen <= nextStop.uRh) {
      return interpolateColor(
        hexToRgbArray(previousStop.color),
        hexToRgbArray(nextStop.color),
        (microRoentgen - previousStop.uRh) / (nextStop.uRh - previousStop.uRh)
      );
    }
  }
  return schemeSafecastHex[schemeSafecastHex.length - 1].color;
}

// Compute marker color from radiation level.
function getGradientColor(doseRate) {
  if (currentLegendScheme === legendSchemeSafecast) {
    return getSafecastLegendColor(doseRate);
  }
  return getDefaultLegendColor(doseRate);
}

// Interpolate between two colors
function interpolateColor(color1, color2, factor) {
  if (factor < 0) factor = 0;
  if (factor > 1) factor = 1;

  const r = Math.round(color1[0] + (color2[0] - color1[0]) * factor);
  const g = Math.round(color1[1] + (color2[1] - color1[1]) * factor);
  const b = Math.round(color1[2] + (color2[2] - color1[2]) * factor);

  return `rgb(${r}, ${g}, ${b})`;
}

// Calculate marker radius based on zoom level
function getRadius(doseRate, zoomLevel) {
  // previous formula: Math.pow(2, (zoomLevel-10)/2)
  const k = 1;                               // scale by ~2
  let r   = Math.pow(2, (zoomLevel - 10)/2.5) * k;
  return Math.max(r, 2);                       // prevent tiny circles
}

const MARKER_CONTRAST_RING_COLOR = '#000000';
const MARKER_CONTRAST_RING_WIDTH = 0.5;
let doseMarkerCanvasRenderer = null;

function trackMarkerTouchTolerance() {
  if (!window || !window.matchMedia) {
    return 0;
  }
  return window.matchMedia('(pointer: coarse), (max-width: 767px)').matches ? 16 : 0;
}

const DoseMarkerCanvas = L.Canvas.extend({
  _redraw: function() {
    // A redraw queued by a 2D marker can arrive after the 3D switch detaches its canvas.
    if (!this._ctx) {
      this._redrawRequest = null;
      return;
    }
    L.Canvas.prototype._redraw.call(this);
  }
});

function getDoseMarkerRenderer() {
  if (!map || !L || typeof L.canvas !== 'function') {
    return null;
  }
  if (!doseMarkerCanvasRenderer) {
    // Canvas renderer avoids thousands of SVG DOM nodes and keeps panning smooth on phones.
    doseMarkerCanvasRenderer = new DoseMarkerCanvas({ padding: 0.25, tolerance: trackMarkerTouchTolerance() });
  }
  return doseMarkerCanvasRenderer;
}

function createDoseMarkerWithContrastOutline(lat, lon, doseRate, speed, zoomLevel) {
  const markerRadius = getRadius(doseRate, zoomLevel);
  const markerFillOpacity = getFillOpacity(speed);
  const markerColor = getGradientColor(doseRate);

  if (spatialMapSession) return new SpatialMarker([lat, lon], markerRadius);

  // Keep outline on the same path as fill so sub-pixel zoom rendering
  // cannot hide the stroke on specific tile layers.
  const doseMarker = L.circleMarker([lat, lon], {
    radius: markerRadius,
    fillColor: markerColor,
    color: MARKER_CONTRAST_RING_COLOR,
    weight: MARKER_CONTRAST_RING_WIDTH,
    opacity: 1,
    fillOpacity: markerFillOpacity,
    renderer: getDoseMarkerRenderer()
  });

  // Preserve radius access pattern used by overlap-pruning logic.
  doseMarker.options.radius = markerRadius;
  return doseMarker;
}

// Live markers need decluttering at low zoom so they never stack and look like
// a single dot. We enforce a spacing that caps overlap at ~20% between equal
// circles (≈1.374 * radius in screen space).
const LIVE_MAX_OVERLAP_RATIO = 0.2;
const LIVE_MIN_SPACING_FACTOR = 1.374; // derived from equal-circle overlap math

// liveMinSpacingPx returns the minimum center-to-center distance that keeps
// two circles from overlapping more than LIVE_MAX_OVERLAP_RATIO.
function liveMinSpacingPx(radiusPx) {
  return Math.max(1, radiusPx * LIVE_MIN_SPACING_FACTOR);
}

// createLivePlacementGrid keeps realtime markers separated in pixel space.
// We use a lightweight grid + spiral search to stay deterministic and fast
// across browsers without external libraries.
function createLivePlacementGrid(mapRef, zoomLevel) {
  const baseRadius = getRadius(0, zoomLevel) * 3;
  const baseSpacing = liveMinSpacingPx(baseRadius);
  const cellSize = Math.max(baseSpacing, 1);
  const grid = new Map();

  function cellKey(point) {
    const cx = Math.floor(point.x / cellSize);
    const cy = Math.floor(point.y / cellSize);
    return `${cx}:${cy}`;
  }

  function nearbyPoints(point) {
    const cx = Math.floor(point.x / cellSize);
    const cy = Math.floor(point.y / cellSize);
    const out = [];
    for (let dx = -1; dx <= 1; dx++) {
      for (let dy = -1; dy <= 1; dy++) {
        const key = `${cx + dx}:${cy + dy}`;
        const bucket = grid.get(key);
        if (bucket) {
          out.push.apply(out, bucket);
        }
      }
    }
    return out;
  }

  function canPlace(point, spacing) {
    const peers = nearbyPoints(point);
    for (let i = 0; i < peers.length; i++) {
      const dx = point.x - peers[i].x;
      const dy = point.y - peers[i].y;
      if (Math.hypot(dx, dy) < spacing) {
        return false;
      }
    }
    return true;
  }

  function remember(point) {
    const key = cellKey(point);
    const bucket = grid.get(key) || [];
    bucket.push(point);
    grid.set(key, bucket);
  }

  function spiralCandidate(origin, index, spacing) {
    if (index === 0) return origin;
    const ring = Math.ceil(index / 6);
    const angle = index * 2.399963229728653; // golden angle in radians
    const radius = ring * spacing;
    return L.point(origin.x + Math.cos(angle) * radius, origin.y + Math.sin(angle) * radius);
  }

  return {
    place: function(latlng, radiusPx) {
      const spacing = Math.max(baseSpacing, liveMinSpacingPx(radiusPx));
      const origin = mapRef.latLngToLayerPoint(latlng);
      const maxAttempts = 48; // enough for dense clusters without heavy loops
      for (let i = 0; i < maxAttempts; i++) {
        const candidate = spiralCandidate(origin, i, spacing);
        if (canPlace(candidate, spacing)) {
          remember(candidate);
          return mapRef.layerPointToLatLng(candidate);
        }
      }
      // Fall back to the original point if we ran out of slots.
      remember(origin);
      return latlng;
    }
  };
}

// Thresholds for realtime freshness expressed in seconds so both the
// rendering loop and periodic refresh share the same rules.
const LIVE_ACTIVE_WINDOW = 5 * 60;         // 5 minutes keeps "working" sensors bright
const LIVE_RECENT_WINDOW = 24 * 60 * 60;   // 24 hours before removal

// parseColor extracts RGB components from either hex (#rrggbb) or rgb(r,g,b)
// strings.  Keeping this helper local avoids pulling external libraries while
// letting us reuse the logic for alpha blending and contrast checks.
function parseColor(color) {
  if (!color) return null;
  if (color.startsWith('#')) {
    const hex = color.slice(1);
    if (hex.length === 6) {
      return {
        r: parseInt(hex.slice(0, 2), 16),
        g: parseInt(hex.slice(2, 4), 16),
        b: parseInt(hex.slice(4, 6), 16),
      };
    }
    if (hex.length === 3) {
      return {
        r: parseInt(hex[0] + hex[0], 16),
        g: parseInt(hex[1] + hex[1], 16),
        b: parseInt(hex[2] + hex[2], 16),
      };
    }
  }
  if (color.startsWith('rgb')) {
    const parts = color.match(/\d+/g);
    if (parts && parts.length >= 3) {
      return {
        r: parseInt(parts[0], 10),
        g: parseInt(parts[1], 10),
        b: parseInt(parts[2], 10),
      };
    }
  }
  return null;
}

// colorWithAlpha returns an rgba() string using the provided alpha.  We reuse
// parseColor so realtime markers can reuse the same gradient palette while
// dimming stale sensors without affecting the text opacity.
function colorWithAlpha(color, alpha) {
  const rgb = parseColor(color);
  if (!rgb) return color;
  const a = Math.min(Math.max(alpha, 0), 1);
  return `rgba(${rgb.r}, ${rgb.g}, ${rgb.b}, ${a})`;
}

// isDarkColor estimates perceived brightness to choose a contrasting text
// color.  A simple luminance formula keeps the implementation lightweight.
function isDarkColor(color) {
  const rgb = parseColor(color);
  if (!rgb) return false;
  const luminance = 0.299 * rgb.r + 0.587 * rgb.g + 0.114 * rgb.b;
  return luminance < 140;
}

// formatMicroRoentgen converts µSv/h into µR/h text while avoiding excessive
// decimals.  Smaller values keep two decimals; larger ones are rounded to the
// nearest whole number for quick scanning on the map.
function formatMicroRoentgen(doseRate) {
  const micro = doseRate * 100;
  if (micro >= 100) return micro.toFixed(0);
  if (micro >= 10) return micro.toFixed(1);
  if (micro >= 1) return micro.toFixed(2);
  return micro.toFixed(3);
}

// formatMicroRoentgenValue keeps axis labels tidy when the charts already work
// with µR/h values.  Sharing the logic here avoids sprinkling the rounding
// heuristics through the drawing code.
function formatMicroRoentgenValue(value) {
  const abs = Math.abs(value);
  if (abs >= 100) return value.toFixed(0);
  if (abs >= 10) return value.toFixed(1);
  if (abs >= 1) return value.toFixed(2);
  return value.toFixed(3);
}

// escapeHtml protects popups against user-supplied strings like device names.
// We rely on explicit lookup tables instead of quoting " inside the regex so
// Go's html/template parser keeps the surrounding <script> in a neutral state.
const ESCAPE_HTML_RE = /[&<>\u0022\u0027]/g;
const ESCAPE_HTML_LOOKUP = {
  '&': '&amp;',
  '<': '&lt;',
  '>': '&gt;',
};
ESCAPE_HTML_LOOKUP['\u0022'] = '&quot;';
ESCAPE_HTML_LOOKUP['\u0027'] = '&#39;';
function escapeHtml(value) {
  if (value === null || value === undefined) return '';
  return String(value).replace(ESCAPE_HTML_RE, function(ch) {
    return ESCAPE_HTML_LOOKUP[ch] || ch;
  });
}

const regionNameCache = {};

function currentAppLocale() {
  const langRaw = (typeof currentLang !== 'undefined' && currentLang) ? currentLang : 'en';
  const normalized = (langRaw === 'ua' ? 'uk' : langRaw).replace('_', '-');
  try {
    new Intl.DateTimeFormat([normalized]);
    return normalized;
  } catch (err) {
    return 'en';
  }
}

function formatDateTime(ts) {
  if (!ts) return '—';
  const date = new Date(ts * 1000);
  return date.toLocaleString(currentAppLocale(), { hour12: false });
}

function approximateLocalTime(lat, lon) {
  if (typeof lon !== 'number' || !isFinite(lon)) return null;
  const offsetHours = Math.round(lon / 15);
  const offsetMs = offsetHours * 60 * 60 * 1000;
  const remote = new Date(Date.now() + offsetMs);
  const label = offsetHours === 0 ? 'UTC' : (offsetHours > 0 ? `UTC+${offsetHours}` : `UTC${offsetHours}`);
  return { text: remote.toLocaleString(currentAppLocale(), { hour12: false }), zone: label };
}

function transportLabel(transport) {
  const key = (transport || '').toLowerCase();
  if (key.includes('walk')) return translate('live_marker_transport_walk');
  if (key.includes('car') || key.includes('van')) return translate('live_marker_transport_car');
  if (key.includes('bike')) return translate('live_marker_transport_bike');
  if (key.includes('air') || key.includes('plane')) return translate('live_marker_transport_air');
  return translate('live_marker_transport_unknown');
}

function transportSentence(transport) {
  const key = (transport || '').toLowerCase();
  if (key.includes('walk')) return translate('live_marker_desc_transport_walk');
  if (key.includes('car') || key.includes('van')) return translate('live_marker_desc_transport_car');
  if (key.includes('bike')) return translate('live_marker_desc_transport_bike');
  if (key.includes('air') || key.includes('plane')) return translate('live_marker_desc_transport_air');
  return translate('live_marker_desc_transport_unknown');
}

function localizeCountry(code) {
  if (!code) return '';
  const normalized = String(code).toUpperCase();
  if (normalized === '??') return normalized;
  const locale = currentAppLocale();
  try {
    if (!regionNameCache[locale]) {
      regionNameCache[locale] = new Intl.DisplayNames([locale], { type: 'region' });
    }
    const label = regionNameCache[locale].of(normalized);
    if (label) return label;
  } catch (err) {
    // Older browsers may not support Intl.DisplayNames; fall back to the code below.
  }
  return normalized;
}

function describeLiveSensor(marker) {
  // We use bracket placeholders (e.g. [[name]]) so the Go template parser leaves
  // them untouched while still allowing readable replacement in the browser.
  const subject = marker.deviceName
    ? translate('live_marker_desc_named').replace('[[name]]', escapeHtml(marker.deviceName))
    : translate('live_marker_desc_generic');
  const placeName = marker.country ? localizeCountry(marker.country) : '';
  const place = placeName
    ? translate('live_marker_desc_location').replace('[[place]]', escapeHtml(placeName))
    : translate('live_marker_desc_location_unknown');
  const transport = transportSentence(marker.transport);
  const sensorName = marker.tube || marker.deviceName || '';
  const tube = sensorName
    ? translate('live_marker_desc_tube').replace('[[tube]]', escapeHtml(sensorName))
    : translate('live_marker_desc_no_tube');
  return [subject, place, transport, tube].join(' ');
}

function labelForExtraKey(key) {
  switch (key) {
    case 'temperature_c':
      return translate('live_marker_temperature');
    case 'temperature_f':
      return translate('live_marker_temperature_f');
    case 'humidity_percent':
      return translate('live_marker_humidity');
    case 'pressure_hpa':
      // Safecast Airnote units expose pressure alongside humidity; handling it
      // here keeps the legend consistent with the live charts.
      return translate('live_marker_pressure');
    default:
      return key.replace(/_/g, ' ').replace(/\b\w/g, function(m){ return m.toUpperCase(); });
  }
}

function formatExtraValue(key, value) {
  if (typeof value !== 'number' || !isFinite(value)) return null;
  if (key === 'temperature_c' || key === 'temperature_f') {
    return value.toFixed(1) + (key.endsWith('_f') ? ' °F' : ' °C');
  }
  if (key === 'humidity_percent') {
    return value.toFixed(0) + ' %';
  }
  if (key === 'pressure_hpa') {
    // Pressure varies slowly, so one decimal keeps the tooltip readable.
    return value.toFixed(1) + ' hPa';
  }
  return value.toFixed(2);
}

// Adding pressure keeps environmental series grouped together for clarity.
const EXTRA_SERIES_ORDER = ['temperature_c', 'temperature_f', 'humidity_percent', 'pressure_hpa'];

function extraUnitSuffix(key) {
  if (key === 'temperature_c') return '°C';
  if (key === 'temperature_f') return '°F';
  if (key === 'humidity_percent') return '%';
  if (key === 'pressure_hpa') return 'hPa';
  return '';
}

function formatExtraAxisValue(key, value) {
  if (typeof value !== 'number' || !isFinite(value)) return '';
  if (key === 'temperature_c' || key === 'temperature_f') {
    return value.toFixed(1);
  }
  if (key === 'humidity_percent') {
    return value.toFixed(0);
  }
  if (key === 'pressure_hpa') {
    return value.toFixed(1);
  }
  return value.toFixed(2);
}

function colorForExtraKey(key) {
  // Keep temperature purple and humidity blue to match the requested styling.
  if (key === 'temperature_c' || key === 'temperature_f') return '#8b5cf6';
  if (key === 'humidity_percent') return '#38bdf8';
  if (key === 'pressure_hpa') {
    // Pressure gets a calming blue to distinguish it from humidity's green.
    return '#5c6bc0';
  }
  return '#ab47bc';
}

function sortExtraKeys(keys) {
  return keys.sort(function(a, b) {
    const ai = EXTRA_SERIES_ORDER.indexOf(a);
    const bi = EXTRA_SERIES_ORDER.indexOf(b);
    const av = ai === -1 ? Number.MAX_SAFE_INTEGER : ai;
    const bv = bi === -1 ? Number.MAX_SAFE_INTEGER : bi;
    if (av === bv) return a.localeCompare(b);
    return av - bv;
  });
}

function hasExtraSeries(series) {
  if (!series || typeof series !== 'object') return false;
  return Object.keys(series).some(function(key){
    return Array.isArray(series[key]) && series[key].length;
  });
}

function renderLiveExtras(extra) {
  if (!extra || typeof extra !== 'object') return '';
  const items = [];
  Object.keys(extra).sort().forEach(function(key){
    const label = labelForExtraKey(key);
    const val = formatExtraValue(key, extra[key]);
    if (!label || !val) return;
    items.push('<li>' + label + ': ' + val + '</li>');
  });
  if (!items.length) return '';
  return '<div><strong>' + translate('live_marker_extra_intro') + ':</strong><ul class="live-extra-list">' + items.join('') + '</ul></div>';
}

function buildDeviceMeta(marker, showStoreLink = false) {
  const rows = [];
  const deviceName = markerDetectorName(marker);
  if (deviceName) {
    if (showStoreLink) {
      rows.push(renderMarkerDetector(deviceName, marker.trackID, true, 'live_marker_device_label'));
    } else {
      rows.push('<div><strong>' + translate('live_marker_device_label') + ':</strong> ' + renderDetectorName(deviceName, marker.trackID, true) + '</div>');
    }
  }
  if (marker.deviceID) {
    rows.push('<div><strong>' + translate('live_marker_device_id') + ':</strong> ' + escapeHtml(marker.deviceID) + '</div>');
  }
  if (marker.transport) {
    rows.push('<div><strong>' + translate('live_marker_transport') + ':</strong> ' + transportLabel(marker.transport) + '</div>');
  }
  if (marker.tube) {
    rows.push('<div><strong>' + translate('live_marker_detector') + ':</strong> ' + escapeHtml(marker.tube) + '</div>');
  }
  if (marker.country) {
    const localized = localizeCountry(marker.country);
    const display = localized || marker.country;
    rows.push('<div><strong>' + translate('live_marker_country') + ':</strong> ' + escapeHtml(display) + '</div>');
  }
  return rows.join('');
}

// buildRealtimeIcon returns the HTML markup and sizing data for a realtime
// marker.  It handles the three freshness buckets: active (white ring, opaque),
// recent (grey ring, half opacity), and stale (>24h, hidden).
function buildRealtimeIcon(marker, zoomLevel, nowSec) {
  const lastSeen = marker.date || 0;
  if (!lastSeen) return null;

  const ageSec = nowSec - lastSeen;
  if (ageSec > LIVE_RECENT_WINDOW) {
    return null; // drop sensors that have been silent longer than a day
  }

  const active = ageSec <= LIVE_ACTIVE_WINDOW;
  const baseColor = getGradientColor(marker.doseRate);
  const fill = active ? baseColor : colorWithAlpha(baseColor, 0.5);
  const border = active ? '#ffffff' : '#888888';
  const textColor = isDarkColor(active ? baseColor : fill) ? '#ffffff' : '#000000';

  const radius = getRadius(marker.doseRate, zoomLevel) * 3;
  const size = radius * 3.7;
  const value = formatMicroRoentgen(marker.doseRate);
  const fontSize = Math.max(Math.round(size * 0.32), 11);
  const heartSize = Math.max(Math.round(size * 0.5), 14);

  const html = `
    <div class="live-marker" style="background:${fill};border:2px solid ${border};color:${textColor};width:${size}px;height:${size}px;font-size:${fontSize}px;">
      <img class="live-marker-heart" src="${window.peloraAssetBase}images/safecast-heart-logo.png" alt="Safecast" style="width:${heartSize}px;"/>
      <div class="live-marker-value">${value}</div>
    </div>`;

  return { html, size, radius };
}


/**
 * Decide whether the marker with given speed (m/s)
 * should be displayed according to current speed-filter state.
 * In single-track view there is no filtering — show everything.
 */
const measureMapStartup = window.peloraProfilerEnabled || new URLSearchParams(location.search).get('perf') === '1';

let profilerChannel = null;
let profilerVisibilityGeneration = 0;
if (window.peloraProfilerEnabled && typeof BroadcastChannel !== 'undefined') {
  profilerChannel = new BroadcastChannel('pelora-profiler-v1');
  document.addEventListener('visibilitychange', () => { profilerVisibilityGeneration++; });
  const pageID = Math.random().toString(36).slice(2);
  const eventLimit = 16000;
  const events = [];
  const buckets = new Map();
  let sequence = 0, eventIndex = 0, lostEvents = 0, bufferFull = false;
  const observedResources = [];
  const resourceLimit = 12000;
  let resourceIndex = 0, resourceObserverActive = false;
  try {
    const resourceObserver = new PerformanceObserver(list => {
      for (const entry of list.getEntries()) {
        if (observedResources.length === resourceLimit) bufferFull = true;
        observedResources[resourceIndex] = entry;
        resourceIndex = (resourceIndex + 1) % resourceLimit;
      }
    });
    resourceObserver.observe({type:'resource', buffered:true});
    resourceObserverActive = true;
  } catch (_) { /* Optional browser metric. */ }
  let capture = null;
  const seenRequests=new Map();
  let requestSignature=0;
  let longTaskSupported = false;
  try {
    performance.setResourceTimingBufferSize(4000);
    performance.addEventListener('resourcetimingbufferfull', () => { bufferFull = true; });
    const observer = new PerformanceObserver(list => {
      for (const entry of list.getEntries()) {
        recordEvent('long-task', {durationMS:Math.round(entry.duration)}, entry.startTime);
      }
    });
    observer.observe({type:'longtask',buffered:true});
    longTaskSupported = true;
  } catch (_) { /* Optional browser metric. */ }
  function recordEvent(name, detail = {}, at = performance.now()) {
    if (events.length === eventLimit) lostEvents++;
    events[eventIndex] = {name, atMS:Math.round(at), ...detail};
    eventIndex = (eventIndex + 1) % eventLimit;
  }
  window.peloraProfilerEvent = recordEvent;
  window.peloraProfilerCount = (name, value = 1, peak = false) => {
    const second = Math.floor(performance.now()/1000);
    if (!buckets.has(second)) {
      if (buckets.size >= 330) buckets.delete(buckets.keys().next().value);
      buckets.set(second,{});
    }
    const row = buckets.get(second);
    row[name] = peak ? Math.max(row[name]||0,value) : (row[name]||0)+value;
  };
  window.peloraProfilerID = () => pageID+'-'+(++sequence);
  // Keys stay in browser memory. Export only a page-local sequence number.
  window.peloraProfilerRepeat = (kind,key) => {
    const local=kind+':'+key;
    if(seenRequests.has(local)){window.peloraProfilerCount(kind+'-repeat');return seenRequests.get(local);}
    if(seenRequests.size>=2048)seenRequests.delete(seenRequests.keys().next().value);
    const signature=++requestSignature;seenRequests.set(local,signature);return signature;
  };
  function resourceDetail(entry) {
    let name='external '+(entry.initiatorType||'resource');
    try {
      const url=new URL(entry.name,location.href);
      if(url.origin===location.origin) {
        if(url.pathname.startsWith('/static/')) name=url.pathname.split('/').pop().replace(/[^a-zA-Z0-9._-]/g,'').slice(0,100);
        else if(url.pathname.startsWith('/api/cesium-terrain/')) name='/api/cesium-terrain/*';
        else if(['/stream_markers','/stream_filtered_markers','/api/marker-regions/stream','/api/marker-revision'].includes(url.pathname))name=url.pathname;
        else name=url.pathname.startsWith('/api/')?'/api/*':'same-origin resource';
      }
    } catch (_) {}
    return {name,kind:entry.initiatorType||'other',deliveryType:entry.deliveryType||null,id:entry.serverTiming?.find(t=>t.name==='pelora')?.description||null,
      startMS:Math.round(entry.startTime),durationMS:Math.round(entry.duration),
      protocol:entry.nextHopProtocol||null,ttfbMS:entry.responseStart&&entry.requestStart?Math.round(entry.responseStart-entry.requestStart):null,
      downloadMS:entry.responseStart?Math.round(entry.responseEnd-entry.responseStart):null,
      transferBytes:entry.transferSize||null,encodedBytes:entry.encodedBodySize||null,decodedBytes:entry.decodedBodySize||null,
      status:entry.responseStatus||null};
  }
  function sendProfilerSnapshot() {
    if(!capture)return;
    const nav = performance.getEntriesByType('navigation')[0];
    const start=capture.start-performance.timeOrigin, end=capture.end-performance.timeOrigin;
    const resources = {};
    const resourceHistory = resourceObserverActive ? observedResources : performance.getEntriesByType('resource');
    const entries = resourceHistory.filter(entry=>entry.startTime<=end&&entry.responseEnd>=start);
    const details=entries.map(resourceDetail);
    for(const entry of details){
      const stat=resources[entry.kind]||={count:0,knownTransferBytes:0,unknownTransferCount:0,totalMS:0,maxMS:0};
      stat.count++;stat.knownTransferBytes+=entry.transferBytes||0;if(entry.transferBytes===null)stat.unknownTransferCount++;
      stat.totalMS+=entry.durationMS;stat.maxMS=Math.max(stat.maxMS,entry.durationMS);
    }
    const counters={};
    for(const [second,values] of buckets){if(second*1000>end||second*1000+1000<start)continue;for(const [key,value] of Object.entries(values)){counters[key]=key.endsWith('-peak')?Math.max(counters[key]||0,value):(counters[key]||0)+value;}}
    for (const resource of details) {
      if (resource.name === '/api/cesium-terrain/*' &&
          (resource.deliveryType === 'cache' || (resource.transferBytes === null && resource.decodedBytes > 0))) {
        counters['terrain-browser-cache-hits'] = (counters['terrain-browser-cache-hits'] || 0) + 1;
      }
    }
    const firstEvent = events.length === eventLimit ? eventIndex : 0;
    const timeline = events.slice(firstEvent).concat(events.slice(0, firstEvent))
      .filter(event => event.atMS >= start && event.atMS <= end);
    const marks = Object.fromEntries(performance.getEntriesByType('mark')
      .filter(entry=>mapStartupMarks.has(entry.name)).map(entry=>[entry.name,Math.round(entry.startTime)]));
    profilerChannel.postMessage({type:'browser',captureID:capture.id,pageID,timeOrigin:performance.timeOrigin,
      captureWindowMS:[Math.round(start),Math.round(end)],clockAlignment:capture.clockAlignment||null,marks,timeline,counters,lostEvents,bufferFull,longTaskSupported,
      renderPercentiles:renderSamplePercentiles(counters),
      resourceCount:details.length,resources,slowResources:details.sort((a,b)=>b.durationMS-a.durationMS).slice(0,35),
      navigation:nav?{dnsMS:nav.domainLookupEnd-nav.domainLookupStart,tcpMS:nav.connectEnd-nav.connectStart,
        tlsMS:nav.secureConnectionStart?nav.connectEnd-nav.secureConnectionStart:null,ttfbMS:nav.responseStart-nav.requestStart,
        responseMS:nav.responseEnd-nav.responseStart,domInteractiveMS:nav.domInteractive,protocol:nav.nextHopProtocol||null}:null,
      browserMemory:performance.memory?{usedJSHeapBytes:performance.memory.usedJSHeapSize,totalJSHeapBytes:performance.memory.totalJSHeapSize}:null});
  }
  profilerChannel.onmessage=event=>{
    const data=event.data;
    if(data?.type==='snapshot'&&typeof data.id==='string'&&Number.isFinite(data.start)&&Number.isFinite(data.end)){
      capture={id:data.id,start:data.start,end:data.end,clockAlignment:data.clockAlignment};
      sendProfilerSnapshot();
    }
  };
  window.addEventListener('pagehide',sendProfilerSnapshot);
  window.addEventListener('load',sendProfilerSnapshot,{once:true});
  window.peloraProfilerSnapshot=sendProfilerSnapshot;
  window.peloraProfilerCollecting = () => capture && Date.now() <= capture.end;
}

// Tag only diagnostics-enabled streams; application cache keys stay unchanged.
function openProfiledEventSource(endpoint, params, reason) {
  if (!window.peloraProfilerID) return new EventSource(endpoint+'?'+params.toString());
  const id=window.peloraProfilerID();
  const url=new URLSearchParams(params);
  const signature=window.peloraProfilerRepeat('sse',endpoint+'?'+url.toString());
  url.set('pelora_profile_id',id);
  const source=new EventSource(endpoint+'?'+url.toString());
  const started=performance.now();
  let finished=false,failed=false,first=false,closed=false;
  window.peloraProfilerEvent('sse-start',{id,route:endpoint,signature,reason});
  window.peloraProfilerCount('sse-started');
  source.addEventListener('open',()=>window.peloraProfilerEvent('sse-open',{id,elapsedMS:Math.round(performance.now()-started)}));
  const firstMarker=()=>{if(!first){first=true;window.peloraProfilerEvent('sse-first-message',{id,elapsedMS:Math.round(performance.now()-started)});}};
  source.addEventListener('message',firstMarker);
  source.addEventListener('markers',firstMarker);
  source.addEventListener('done',event=>{finished=event.data==='end';if(!finished)failed=true;});
  source.addEventListener('error',()=>{failed=true;});
  const close=source.close.bind(source);
  source.close=()=>{
    if(!closed){
      closed=true;
      const outcome=finished?'done':failed?'error':'cancelled';
      window.peloraProfilerCount('sse-'+outcome);
      window.peloraProfilerEvent('sse-close',{id,outcome,elapsedMS:Math.round(performance.now()-started)});
    }
    close();
  };
  return source;
}

const mapStartupMarks = new Set();
let firstMarkerFramePending = false;

function markMapStartup(name) {
  if (!measureMapStartup || mapStartupMarks.has(name)) return;
  mapStartupMarks.add(name);
  performance.mark(name);
  window.peloraProfilerEvent?.(name);
}

function markFirstMarkerFrame() {
  if (!measureMapStartup || firstMarkerFramePending) return;
  firstMarkerFramePending = true;
  requestAnimationFrame(function() { markMapStartup('marker-frame'); });
}

function openFilteredMarkerStream(query) {
  const events = new EventTarget();
  const endpoint = new URL('/ws/environment', window.location.href);
  endpoint.protocol = endpoint.protocol === 'https:' ? 'wss:' : 'ws:';
  endpoint.search = new URLSearchParams(query);
  const connection = new WebSocket(endpoint);
  connection.addEventListener('open', function() { markMapStartup('websocket-open'); }, {once: true});
  let settled = false;
  events.addEventListener('message', function(event) { if (events.onmessage) events.onmessage(event); });
  events.addEventListener('error', function(event) { if (events.onerror) events.onerror(event); });
  events.close = function() {
    settled = true;
    connection.close();
  };
  events.requestNext = function() {
    if (!settled && connection.readyState === WebSocket.OPEN) connection.send(JSON.stringify('next'));
  };
  connection.addEventListener('message', function(message) {
    let packet;
    try {
      packet = JSON.parse(message.data);
    } catch (error) {
      console.warn('Invalid marker stream message', error);
      events.dispatchEvent(new Event('error'));
      return;
    }
    if (packet.event === 'marker') {
      events.dispatchEvent(new MessageEvent('message', { data: JSON.stringify(packet.marker) }));
    } else if (packet.event === 'meta') {
      events.dispatchEvent(new MessageEvent('meta', { data: JSON.stringify(packet.summary) }));
    } else if (packet.event === 'more') {
      events.dispatchEvent(new Event('more'));
    } else if (packet.event === 'done') {
      settled = true;
      events.dispatchEvent(new MessageEvent('done', { data: 'end' }));
      connection.close();
    } else if (packet.event === 'error') {
      console.warn(packet.error);
      events.dispatchEvent(new Event('error'));
    }
  });
  connection.addEventListener('error', function() {
    if (!settled) events.dispatchEvent(new Event('error'));
  });
  connection.addEventListener('close', function() {
    if (!settled) {
      events.dispatchEvent(new Event('error'));
    }
  });
  return events;
}



// Compute marker fill opacity based on speed
function getFillOpacity(speed) {
  if (speed <= 7) {
    return 0.7;
  } else if (speed <= 200) {
    return 0.6;
  } else {
    return 0.2;
  }
}

// Decide a translation key for safety based on dose rate (µSv/h).
// Using legend thresholds keeps UI consistent and avoids extra strings.
function doseCategory(doseRate) {
  // Map dose rate to safety words using legend thresholds
  if (doseRate <= 0.11) return 'legend_safe';
  if (doseRate <= 0.30) return 'legend_attention';
  return 'legend_danger';
}

function defaultLegendRows() {
  return [
    { label: '>100 µR/h', color: '#000000' },
    { label: '30-100 µR/h', color: '#FF4500' },
    { label: '11-30 µR/h', color: '#FFD700' },
    { label: '0-11 µR/h', color: '#008000' }
  ];
}

function safecastLegendRows() {
  return schemeSafecastHex.slice().reverse().map(function(stop, index) {
    const isHighest = index === 0;
    const isLowest = index === schemeSafecastHex.length - 1;
    const prefix = isHighest ? '>=' : (isLowest ? '<=' : '');
    return {
      label: prefix + String(stop.uRh) + ' µR/h',
      color: stop.color
    };
  });
}

function legendRowsForScheme(scheme) {
  return normalizeLegendScheme(scheme) === legendSchemeSafecast ? safecastLegendRows() : defaultLegendRows();
}

// The compact signal samples the existing palette; the expanded legend
// and marker interpolation still use every original Safecast stop.
function compactLegendRowsForScheme(scheme) {
  if (normalizeLegendScheme(scheme) !== legendSchemeSafecast) {
    return defaultLegendRows();
  }
  const representativeStops = [6554, 131, 23, 3];
  return representativeStops.map(uRh => schemeSafecastHex.find(stop => stop.uRh === uRh));
}

function renderLegendSchemeControls() {
  const scheme = normalizeLegendScheme(currentLegendScheme);
  const label = legendSchemeLabel(scheme);
  const toggleText = legendToggleText(scheme);
  const legendNode = document.getElementById('legend');
  if (legendNode) {
    legendNode.dataset.legendScheme = scheme;
  }

  document.querySelectorAll('[data-legend-scheme-label]').forEach(function(labelNode) {
    labelNode.textContent = label;
  });

  const dotsNode = document.querySelector('#legend .legend-gradient-bar');
  if (dotsNode) {
    dotsNode.innerHTML = compactLegendRowsForScheme(scheme).map(function(row) {
      return '<span class="legend-dot" style="background:' + escapeHtml(row.color) + ';"></span>';
    }).join('');
  }

  const titleNode = document.querySelector('[data-legend-panel-title]');
  if (titleNode) {
    titleNode.textContent = translate('legend_title') + ' - ' + label;
  }

  const rowsNode = document.querySelector('[data-legend-panel-rows]');
  if (rowsNode) {
    rowsNode.innerHTML = legendRowsForScheme(scheme).map(function(row) {
      return '<div class="legend-panel-row"><span class="legend-panel-swatch" style="background:' +
        escapeHtml(row.color) + ';"></span> ' + escapeHtml(row.label) + '</div>';
    }).join('');
  }

  document.querySelectorAll('[data-legend-toggle-label]').forEach(function(toggleNode) {
    toggleNode.textContent = toggleText;
  });

  document.querySelectorAll('#legendSchemeToggle, #mobileLegendToggleButton').forEach(function(buttonNode) {
    buttonNode.setAttribute('aria-label', toggleText);
  });
}

function repaintRenderedMarkersForLegendScheme() {
  if (!map || !circleMarkers) {
    return;
  }

  // Cesium owns both visible and retained hidden primitives. Recolor its
  // existing batches without rebuilding them or touching measurement IO.
  if (spatialMapSession) {
    spatialMapSession.view.recolorMarkers();
    return;
  }

  const zoomLevel = map.getZoom();
  const nowSec = Date.now() / 1000;
  Object.keys(circleMarkers).forEach(function(markerKey) {
    const marker = circleMarkers[markerKey];
    if (!marker || typeof marker.doseRate !== 'number') {
      return;
    }

    if (marker.isRealtime && typeof marker.setIcon === 'function') {
      const realtimeSource = marker.sourceMarker || marker;
      const icon = buildRealtimeIcon(realtimeSource, zoomLevel, nowSec);
      if (!icon) return; // Normal freshness handling owns marker removal.
      marker.setIcon(L.divIcon({
        className: '',
        html: icon.html,
        iconSize: [icon.size, icon.size],
        iconAnchor: [icon.radius, icon.radius]
      }));
      return;
    }

    if (typeof marker.setStyle === 'function') {
      marker.setStyle({ fillColor: getGradientColor(marker.doseRate) });
    }
  });
}

function setLegendScheme(scheme, options) {
  const nextScheme = normalizeLegendScheme(scheme);
  if (currentLegendScheme === nextScheme) {
    renderLegendSchemeControls();
    return;
  }
  currentLegendScheme = nextScheme;
  renderLegendSchemeControls();
  // The palette is presentation state, not a measurement filter.
  // Pending measurements will use the new palette when they are rendered.
  repaintRenderedMarkersForLegendScheme();
  if (!options || !options.skipUrl) {
    updateUrl();
  }
}

function stepLegendScheme(step) {
  const currentIndex = Math.max(0, legendSchemeOrder.indexOf(normalizeLegendScheme(currentLegendScheme)));
  const nextIndex = (currentIndex + step + legendSchemeOrder.length) % legendSchemeOrder.length;
  setLegendScheme(legendSchemeOrder[nextIndex]);
}

function annualExposureLimitLabel() {
  const labels = {
    ar: 'الحد: 1000 µSv/سنة',
    cs: 'Limit: 1000 µSv/rok',
    da: 'Grænse: 1000 µSv/år',
    de: 'Grenze: 1000 µSv/Jahr',
    el: 'Όριο: 1000 µSv/έτος',
    en: 'Limit: 1000 µSv/year',
    es: 'Límite: 1000 µSv/año',
    fa: 'حد: 1000 µSv/سال',
    fi: 'Raja: 1000 µSv/vuosi',
    fr: 'Limite : 1000 µSv/an',
    he: 'מגבלה: 1000 µSv/שנה',
    hi: 'सीमा: 1000 µSv/वर्ष',
    hu: 'Határ: 1000 µSv/év',
    id: 'Batas: 1000 µSv/tahun',
    it: 'Limite: 1000 µSv/anno',
    ja: '限度: 1000 µSv/年',
    ko: '한도: 1000 µSv/년',
    ms: 'Had: 1000 µSv/tahun',
    nl: 'Limiet: 1000 µSv/jaar',
    no: 'Grense: 1000 µSv/år',
    pl: 'Limit: 1000 µSv/rok',
    pt: 'Limite: 1000 µSv/ano',
    ru: 'Предел: 1000 мкЗв/год',
    sv: 'Gräns: 1000 µSv/år',
    th: 'ขีดจำกัด: 1000 µSv/ปี',
    tr: 'Sınır: 1000 µSv/yıl',
    uk: 'Межа: 1000 мкЗв/рік',
    vi: 'Giới hạn: 1000 µSv/năm',
    zh: '限值：1000 µSv/年'
  };
  const lang = (typeof currentLang !== 'undefined' && currentLang) ? currentLang : 'en';
  return labels[lang] || labels[currentAppLocale().split('-')[0]] || labels.en;
}

function markerDateLabel() {
  const labels = {
    ar: 'التاريخ', cs: 'Datum', da: 'Dato', de: 'Datum', el: 'Ημερομηνία',
    en: 'Date', es: 'Fecha', fa: 'تاریخ', fi: 'Päiväys', fr: 'Date',
    he: 'תאריך', hi: 'दिनांक', hu: 'Dátum', id: 'Tanggal', it: 'Data',
    ja: '日付', ko: '날짜', ms: 'Tarikh', nl: 'Datum', no: 'Dato',
    pl: 'Data', pt: 'Data', ru: 'Дата', sv: 'Datum',
    th: 'วันที่', tr: 'Tarih', uk: 'Дата', vi: 'Ngày', zh: '日期'
  };
  const lang = (typeof currentLang !== 'undefined' && currentLang) ? currentLang : 'en';
  return labels[lang] || labels[currentAppLocale().split('-')[0]] || labels.en;
}

function formatMarkerMonthYear(ts) {
  if (!ts) return '';
  const date = new Date(ts * 1000);
  if (Number.isNaN(date.getTime())) return '';
  try {
    return new Intl.DateTimeFormat([currentAppLocale(), 'en'], {
      calendar: 'gregory',
      month: 'short',
      year: 'numeric'
    }).format(date);
  } catch (err) {
    return date.toLocaleDateString(undefined, { month: 'short', year: 'numeric' });
  }
}

// Normalize theme strings so URL/controls agree even if inputs drift.
function normalizeThemePreference(raw) {
  if (!raw) return '';
  const lowered = String(raw).trim().toLowerCase();
  if (lowered === 'dark' || lowered === 'night') return 'dark';
  if (lowered === 'light' || lowered === 'day') return 'light';
  return '';
}

// The automatic skin follows local daylight hours instead of the OS theme.
function getAutomaticThemeByLocalTime(now) {
  const localDate = now instanceof Date ? now : new Date();
  const hour = localDate.getHours();
  return hour >= 6 && hour < 20 ? 'light' : 'dark';
}

function loadForcedThemePreference() {
  try {
    return normalizeThemePreference(sessionStorage.getItem('themePreference'));
  } catch (err) {
    console.warn('load theme failed', err);
    return '';
  }
}

function saveForcedThemePreference(theme) {
  const normalized = normalizeThemePreference(theme);
  if (!normalized) return;
  try {
    sessionStorage.setItem('themePreference', normalized);
  } catch (err) {
    console.warn('save theme failed', err);
  }
}

// Read the active theme so shared URLs reflect the actual UI choice.
function getThemePreference() {
  const explicit = normalizeThemePreference(document.documentElement.dataset.theme);
  if (explicit) return explicit;
  const stored = loadForcedThemePreference();
  if (stored) return stored;
  return getAutomaticThemeByLocalTime(new Date());
}

function normalizeBaseLayerName(raw) {
  const layerName = String(raw || '').trim();
  if (layerName === 'Mapbox Satellite' && mapboxSatellite) return 'Mapbox Satellite';
  if (layerName === 'Google Satellite') return 'Google Satellite';
  if (layerName === 'OpenStreetMap') return 'OpenStreetMap';
  return '';
}

function loadStoredBaseLayerName() {
  try {
    const directLayer = normalizeBaseLayerName(localStorage.getItem(mapLayerStorageKey));
    if (directLayer) return directLayer;

    const storedView = loadMapViewState();
    return normalizeBaseLayerName(storedView && storedView.layer);
  } catch (err) {
    console.warn('load layer failed', err);
    return '';
  }
}

function saveStoredBaseLayerName(layerName) {
  const normalized = normalizeBaseLayerName(layerName);
  if (!normalized) return;
  try {
    localStorage.setItem(mapLayerStorageKey, normalized);
  } catch (err) {
    console.warn('save layer failed', err);
  }
}

// Speed filters are encoded as a comma-separated list for compact sharing.
function serializeSpeedFilterState(state) {
  if (!state) return '';
  const tags = [];
  if (state.live && window.safecastRealtimeEnabled) tags.push('live');
  if (state.plane) tags.push('plane');
  if (state.orbit) tags.push('orbit');
  if (state.car) tags.push('car');
  if (state.ped) tags.push('ped');
  if (tags.length === 0) return 'none';
  return tags.join(',');
}

// Ensure the speed filter payload is complete even if some toggles are missing.
function normalizeSpeedFilterState(state) {
  const base = { orbit: false, plane: false, car: false, ped: false };
  if (window.safecastRealtimeEnabled) {
    base.live = false;
  }
  if (!state || typeof state !== 'object') return base;
  const merged = Object.assign({}, base, state);
  if (!window.safecastRealtimeEnabled) {
    delete merged.live;
  }
  return merged;
}

// Parse a URL speed list into explicit toggle state for the UI.
function parseSpeedFilterParam(raw) {
  if (!raw) return null;
  const parts = String(raw)
    .split(',')
    .map(p => p.trim().toLowerCase())
    .filter(Boolean);
  if (parts.length === 1 && parts[0] === 'none') {
    return normalizeSpeedFilterState({});
  }
  const state = {
    orbit: parts.includes('orbit'),
    plane: parts.includes('plane'),
    car: parts.includes('car'),
    ped: parts.includes('ped')
  };
  if (window.safecastRealtimeEnabled) {
    state.live = parts.includes('live');
  }
  return state;
}

// Date filters travel as UNIX seconds so sharing works across locales/timezones.
function parseDateRangeParams(params) {
  if (!params) return null;
  const fromRaw = params.get('from');
  const toRaw = params.get('to');
  if (fromRaw === null || toRaw === null) return null;
  const from = Number(fromRaw);
  const to = Number(toRaw);
  if (!isFinite(from) || !isFinite(to)) return null;
  if (from <= to) return [from, to];
  return [to, from];
}

// Parse the playback flag so shared URLs can request autoplay explicitly.
function parsePlaybackParam(raw) {
  if (!raw) return false;
  const normalized = String(raw).trim().toLowerCase();
  return normalized === '1' || normalized === 'true' || normalized === 'yes' || normalized === 'play';
}

function currentUrlRequestsPlayback() {
  const params = new URLSearchParams(window.location.search);
  if (!params.has('play')) {
    return false;
  }
  const rawPlayParam = params.get('play');
  return String(rawPlayParam || '').trim() === '' || parsePlaybackParam(rawPlayParam);
}

function currentUrlIsTrackViewRoute() {
  return /^\/trackid\/([^/?#]+)/.test(window.location.pathname);
}

function currentUrlRequestsTrackViewPlayback() {
  return currentUrlIsTrackViewRoute() && currentUrlRequestsPlayback();
}

function clearTrackViewAutoplayRetryTimer() {
  if (trackViewAutoplayRetryTimer) {
    clearTimeout(trackViewAutoplayRetryTimer);
    trackViewAutoplayRetryTimer = null;
  }
}

function clearTrackViewReloadTimer() {
  if (trackViewReloadTimer) {
    clearTimeout(trackViewReloadTimer);
    trackViewReloadTimer = null;
  }
}

function suppressTrackViewReloadFor(milliseconds) {
  const duration = Number(milliseconds);
  if (!Number.isFinite(duration) || duration <= 0) {
    return;
  }
  trackViewReloadSuppressedUntil = Math.max(trackViewReloadSuppressedUntil, Date.now() + duration);
}

function isTrackViewReloadSuppressed() {
  return Date.now() < trackViewReloadSuppressedUntil;
}

function requestTrackViewAutoplayFromUrl() {
  playbackShareActive = true;
  trackViewAutoplayRequested = true;
  trackViewAutoplayDone = false;
  trackViewAutoplayFromUrl = true;
  trackViewAutoplayPendingShare = true;
  clearTrackViewAutoplayRetryTimer();
}

function syncTrackViewPlaybackShareState(isPlaying) {
  if (!isPlaying && shouldPreserveTrackViewAutoplayShareState()) {
    return;
  }
  if (isPlaying && trackViewPlaybackActive) {
    trackViewAutoplayPendingShare = false;
  }
  if (!isPlaying) {
    trackViewAutoplayPendingShare = false;
  }
  if (playbackShareActive === isPlaying) {
    return;
  }
  playbackShareActive = isPlaying;
  if (typeof updateUrl === 'function' && map) {
    updateUrl();
  }
}

function shouldPreserveTrackViewAutoplayShareState() {
  return (isTrackView || currentUrlIsTrackViewRoute()) &&
    trackViewAutoplayPendingShare &&
    trackViewAutoplayFromUrl &&
    trackViewAutoplayRequested &&
    !trackViewAutoplayDone;
}

// Helper keeps URL state in sync with the currently active base layer.
function getActiveBaseLayerName() {
  if (spatialMapSession) return spatialMapSession.layer;
  if (spatialInitialLayer) return spatialInitialLayer;
  if (mapboxSatellite && map.hasLayer(mapboxSatellite)) {
    return 'Mapbox Satellite';
  }
  if (map.hasLayer(googleSatellite)) {
    return 'Google Satellite';
  }
  return 'OpenStreetMap';
}

function resolveBaseLayerToggleIconName(layerName) {
  const themeName = currentNewIconThemeName();
  const isSatelliteLayer = layerName === 'Google Satellite' || layerName === 'Mapbox Satellite';
  if (isSatelliteLayer) {
    return themeName === 'night' ? 'map-google-night' : 'map-google-day';
  }
  return themeName === 'night' ? 'map-osm-night' : 'map-osm-day';
}

function refreshBaseLayerToggleIcon() {
  if (!document.documentElement || !map) {
    return;
  }
  const themeName = currentNewIconThemeName();
  const iconName = resolveBaseLayerToggleIconName(getActiveBaseLayerName());
  const iconURL = newIconPath(iconName, themeName);
  const variants = `image-set(url("${iconURL.replace(/\.png$/, '.webp')}") type("image/webp"), url("${iconURL}") type("image/png"))`;
  document.documentElement.style.setProperty('--map-layer-toggle-icon',
    CSS.supports('background-image', variants) ? variants : `url("${iconURL}")`);
}

function togglePrimaryBaseLayer() {
  const activeLayerName = getActiveBaseLayerName();
  const nextLayerName = activeLayerName === 'OpenStreetMap' ? 'Google Satellite' : 'OpenStreetMap';
  setBaseLayer(nextLayerName);
  refreshMapControlSelectedStates();
  refreshBaseLayerToggleIcon();
  updateUrl();
}

function initializeBaseLayerToggleButton() {
  const layerToggleNode = document.querySelector('.leaflet-control-layers:not(.speed-filter-control):not(.date-slider-box):not(.track-playback-control) .leaflet-control-layers-toggle');
  if (!layerToggleNode) {
    return;
  }
  layerToggleNode.setAttribute('role', 'button');
  layerToggleNode.setAttribute('aria-label', 'Toggle map layer');
  layerToggleNode.addEventListener('click', function(event) {
    event.preventDefault();
    event.stopImmediatePropagation();
    event.stopPropagation();
    togglePrimaryBaseLayer();
  }, true);
  layerToggleNode.addEventListener('keydown', function(event) {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      event.stopImmediatePropagation();
      event.stopPropagation();
      togglePrimaryBaseLayer();
    }
  }, true);
  if (typeof MutationObserver === 'function') {
    const themeObserver = new MutationObserver(function() {
      refreshBaseLayerToggleIcon();
    });
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  }
}

// Leaflet bounds support flat-map links. The 3D camera owns its footprint.
function parseSharedCamera(rawCamera) {
  if (!rawCamera || rawCamera.length > 200) return null;
  const coordinates = rawCamera.split(',');
  if (![6, 8].includes(coordinates.length) || coordinates.some(coordinate => coordinate.trim() === '')) return null;
  const camera = coordinates.map(Number);
  const [longitude, latitude, height, heading, pitch, roll] = camera;
  if (!camera.every(Number.isFinite) || Math.abs(longitude) > 180 || Math.abs(latitude) > 90 ||
      height < -10000 || height > 1e9 || Math.abs(heading) > 360 || Math.abs(pitch) > 90 || Math.abs(roll) > 360) {
    return null;
  }
  if (camera.length === 8 && camera.slice(6).some(size => !Number.isInteger(size) || size < 1 || size > 32768)) return null;
  return camera;
}

// Build the full map state query so every share link mirrors the UI.
function buildMapStateParams() {
  const params = new URLSearchParams();
  const bounds = map.getBounds();
  const layer = getActiveBaseLayerName();
  const minLat = bounds.getSouthWest().lat.toFixed(5);
  const minLon = bounds.getSouthWest().lng.toFixed(5);
  const maxLat = bounds.getNorthEast().lat.toFixed(5);
  const maxLon = bounds.getNorthEast().lng.toFixed(5);
  const zoom = map.getZoom();

  params.set('minLat', minLat);
  params.set('minLon', minLon);
  params.set('maxLat', maxLat);
  params.set('maxLon', maxLon);
  params.set('zoom', zoom);
  params.set('layer', layer);

  const theme = getThemePreference();
  if (theme) {
    params.set('theme', theme);
  }
  if (normalizeLegendScheme(currentLegendScheme) !== legendSchemeDefault) {
    params.set('legend', normalizeLegendScheme(currentLegendScheme));
  }

  const speedState = normalizeSpeedFilterState(loadSpeedFilterState());
  const speedParam = serializeSpeedFilterState(speedState);
  if (speedParam) {
    params.set('speed', speedParam);
  }
  params.set('view', spatialMapWanted ? '3d' : '2d');
  if (spatialMapWanted) {
    const camera = pendingSharedCamera || spatialMapSession?.view.cameraState();
    if (camera && camera.every(Number.isFinite)) params.set('camera', camera.join(','));
  }

  const dateRange = loadCustomDateRangeState();
  if (Array.isArray(dateRange) && dateRange.length === 2 && isFinite(dateRange[0]) && isFinite(dateRange[1])) {
    params.set('from', Math.floor(dateRange[0]));
    params.set('to', Math.floor(dateRange[1]));
  }

  const dateMode = loadDateRangeMode();
  if (dateMode) {
    params.set('dateMode', dateMode);
  }

  if (playbackShareActive || shouldPreserveTrackViewAutoplayShareState()) {
    params.set('play', '1');
  }

  return params;
}

// Get current URL params from map state
function getCurrentUrlParams() {
  const params = buildMapStateParams();
  return `?${params.toString()}`;
}

function buildCurrentShareURL() {
  const params = buildMapStateParams();
  const query = params.toString();
  return window.location.origin + window.location.pathname + (query ? '?' + query : '');
}

// Persist the last opened view so a fresh browser session resumes the same
// place and zoom, keeping orientation intuitive for returning visitors.
function saveMapViewState() {
  if (!map) return;
  try {
    const center = map.getCenter();
    const layer = getActiveBaseLayerName();
    const state = {
      lat: center.lat,
      lon: center.lng,
      zoom: map.getZoom(),
      layer: layer
    };
    localStorage.setItem(mapViewStorageKey, JSON.stringify(state));
    saveStoredBaseLayerName(layer);
  } catch (err) {
    console.warn('save view failed', err);
  }
}

// Load previously saved coordinates/zoom/layer when available. Corrupted
// payloads simply fall back to null so first-run users stay on defaults.
function loadMapViewState() {
  try {
    const raw = localStorage.getItem(mapViewStorageKey);
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    if (typeof parsed.lat !== 'number' || typeof parsed.lon !== 'number' || typeof parsed.zoom !== 'number') {
      return null;
    }
    return parsed;
  } catch (err) {
    console.warn('load view failed', err);
    return null;
  }
}

// Remember where the user actually is so we can reframe the map once
// radiation markers finish streaming in for the new viewport.
function setStoredUserCenter(lat, lon) {
  storedUserCenter = { lat: lat, lon: lon };
  waitForDangerFit = true;
}


var map;
var circleMarkers = {};
// Marker layer groups let us toggle categories without refetching everything.
var markerLayerGroups = null;
// Layer state tracks which view each category was loaded for.
var markerLayerState = null;
// Track the current viewport signature so we only reload on real view changes.
var markerViewKey = '';
let markerRequestViewportKey = null;
let markerDateRangeKey = '';
// Keep shared render helpers per view so overlap pruning stays consistent.
var markerRenderState = null;
// Persist filter choices so we can avoid reloading base layers on live toggles.
var markerFilterState = null;
// Guard async callbacks so stale marker loads cannot mutate shared loading UI.
var markerLoadToken = 0;
let releaseViewportRenderQueue = null;

const renderSampleBounds = [1, 2, 4, 8, 12, 16, 25, 33, 50, 75, 100, 150, 250, 500, 1000, 2000];

function recordSlowRenderOperation(started, load, operation) {
  if (!started || !window.peloraProfilerEvent) return;
  const elapsed = performance.now() - started;
  if (elapsed >= 16) window.peloraProfilerEvent('render-slow-operation', {load, operation, elapsedMS: Math.round(elapsed)});
}

function recordRenderSample(metric, elapsed) {
  if (!window.peloraProfilerCount) return;
  const bound = renderSampleBounds.find(maximum => elapsed <= maximum);
  window.peloraProfilerCount(metric + '-ms-le-' + (bound ?? 'overflow'));
}

function renderSamplePercentiles(counters) {
  const metrics = ['render-frame-processing', 'render-queue-age', 'render-active-frame-interval'];
  const percentiles = {};
  for (const metric of metrics) {
    const bounds = [...renderSampleBounds, 'overflow'];
    const counts = bounds.map(bound => counters[metric + '-ms-le-' + bound] || 0);
    const samples = counts.reduce((total, count) => total + count, 0);
    if (!samples) continue;
    const series = {samples};
    for (const percentile of [50, 95, 99]) {
      const rank = Math.ceil(samples * percentile / 100);
      let cumulative = 0;
      const bound = bounds[counts.findIndex(count => (cumulative += count) >= rank)];
      series['p' + percentile + 'UpperMS'] = bound === 'overflow' ? '>2000' : bound;
    }
    percentiles[metric] = series;
  }
  return percentiles;
}

function viewportRenderBudget(previousFrame, currentFrame) {
  const frameInterval = previousFrame ? currentFrame - previousFrame : 16;
  const budget = frameInterval > 20 ? 64 / frameInterval : frameInterval / 4;
  return Math.max(2, Math.min(8, budget));
}
// markerSettledToken advances only after the active marker stream and its
// render queue have both finished. QR classification uses it to avoid
// deciding from a partially loaded viewport.
var markerSettledToken = 0;
var markerViewportState = null;
var currentDateFullRange = null;
var isTrackView = false;
var osmLayer, googleSatellite, mapboxSatellite;
var trackBounds;
var currentTrackID = null;
var trackViewInitialViewportFallbackPending = false;
const shortLinkBox = document.getElementById('shortLinkDisplay');
let shortLinkTimer = null;
let shortLinkAbort = null;
let lastShortLinkFull = '';
let pendingShortLinkFull = '';
let shortLinkCommitPromise = null;
let shortLinkCommitTarget = '';
let shortLinkFocusDelayTimer = null;
let shortLinkPendingUrl = '';
let shortLinkFocusReady = (typeof document.hasFocus === 'function') ? document.hasFocus() : false;
let shortLinkCopiedTimer = null;
const shortLinkIdleDelayMs = 1200;
const shortLinkFocusDelayMs = 900;
const mapViewStorageKey = 'cim.map.view.v1';
const mapLayerStorageKey = 'cim.map.layer.v1';
let storedUserCenter = null;
let waitForDangerFit = false;
// Cache short link payloads by target URL so play/pause toggles reuse two entries.
const shortLinkCache = new Map();
const mapCacheStatusNode = document.getElementById('mapCacheStatus');
const mapCacheResetConfirmModalNode = document.getElementById('mapCacheResetConfirmModal');
const mapCacheResetConfirmButtonNode = document.getElementById('mapCacheResetConfirmButton');
const mapCacheResetCancelButtonNode = document.getElementById('mapCacheResetCancelButton');
const mapCacheResetConfirmTitleNode = document.getElementById('mapCacheResetConfirmTitle');
const mapCacheResetConfirmTextNode = document.getElementById('mapCacheResetConfirmText');
const offlineCacheDatabaseName = 'cim-offline-cache-v1';
const offlineCacheStoreTiles = 'tiles';
const offlineCacheStoreMarkerStreams = 'marker_streams';
const offlineCacheStoreMarkerParts = 'marker_parts';
const offlineCacheStoreMeta = 'meta';
const markerCachePresenceKey = 'pelora-marker-coverage-v2';
const markerCacheMaxBytes = 32 * 1024 * 1024;
const markerCacheMaxEntries = 1024;
const markerPartBytes = 256 * 1024;
const markerCacheMaximumBudget = 256 * 1024 * 1024;
const markerCachePendingWrites = 4 * 1024 * 1024;
let markerDiskBudget = markerCacheMaxBytes;
navigator.storage?.estimate?.().then(function(estimate) {
  if (Number.isFinite(estimate.quota) && estimate.quota > 0) {
    const available = Math.max(0, estimate.quota - (estimate.usage || 0));
    markerDiskBudget = Math.min(markerCacheMaximumBudget, Math.floor(estimate.quota / 8),
      Math.max(Math.min(markerCacheMaxBytes, available), Math.floor(available / 4)));
  }
}).catch(error => console.warn('marker cache quota estimation failed:', error));
const markerCacheMaxResponseBytes = 8 * 1024 * 1024;
const markerMemoryMaxPoints = 100000;
const markerCacheFreshMilliseconds = 5 * 60 * 1000;
let offlineCacheDatabaseOpening;
let latestCacheTrafficMode = 'network';
let offlineCacheStatsSnapshot = null;
let desktopRuntimeStatusLine = '';
let internetConnectivityState = navigator.onLine ? 'online' : 'offline';
let desktopExternalLinkRoutingBound = false;

function applyTopOverlayLayoutByRuntimeMode() {
  const rootNode = document.documentElement;
  if (!rootNode) {
    return;
  }
  // Keep short URL close to the top title area in both desktop webview and browser mode.
  rootNode.style.setProperty('--short-link-top', '56px');
}

const mapCacheLabelFallbacks = {
  map: 'Map',
  mode_network: 'network',
  mode_cache_hit: 'cache hit',
  mode_cache_mixed: 'cache+network',
  provider_osm: 'OSM',
  provider_google: 'Google',
  provider_markers: 'Markers',
  markers_cached: 'Markers',
  tiles_downloaded: 'Tiles',
  hits_misses: 'H/M',
  storage: 'Cache',
  reset: 'reset',
  unknown: 'unknown',
  online: 'online',
  offline: 'offline',
  reset_title: 'Reset offline cache?',
  reset_text: 'This will remove saved map tiles and cached marker streams from this browser.',
  cancel: 'Cancel',
  reset_button: 'Reset',
};
const mapCacheTranslationKeys = Object.keys(mapCacheLabelFallbacks).map(function(name) {
  return 'map_cache_' + name;
});

function ensureMapCacheTranslationsForAllLanguages() {
  if (!translations || typeof translations !== 'object') {
    return;
  }
  const englishBundle = translations.en || {};
  Object.keys(translations).forEach(function(languageCode) {
    const languageBundle = translations[languageCode];
    if (!languageBundle || typeof languageBundle !== 'object') {
      return;
    }
    mapCacheTranslationKeys.forEach(function(translationKey) {
      if (languageBundle[translationKey]) {
        return;
      }
      if (translationKey === 'map_cache_markers_cached') {
        languageBundle[translationKey] = languageBundle.map_cache_provider_markers || englishBundle.map_cache_provider_markers || mapCacheLabelFallbacks.markers_cached;
        return;
      }
      languageBundle[translationKey] = englishBundle[translationKey] || translationKey.replace(/^map_cache_/, '');
    });
  });
}

function updateInternetConnectivityState(isInternetOnline) {
  const nextState = isInternetOnline ? 'online' : 'offline';
  if (internetConnectivityState === nextState) {
    return;
  }
  internetConnectivityState = nextState;
  latestCacheTrafficMode = isInternetOnline ? 'network' : 'cache';
  renderOfflineCacheStatus();
}

function isInternetOnlineNow() {
  return internetConnectivityState === 'online';
}

function mapCacheText(key) {
  const translated = translate('map_cache_' + key);
  if (translated && translated !== 'map_cache_' + key) {
    return translated;
  }
  return mapCacheLabelFallbacks[key] || key;
}

function applyMapCacheLocalization() {
  if (mapCacheResetConfirmTitleNode) {
    mapCacheResetConfirmTitleNode.textContent = mapCacheText('reset_title');
  }
  if (mapCacheResetConfirmTextNode) {
    mapCacheResetConfirmTextNode.textContent = mapCacheText('reset_text');
  }
  if (mapCacheResetCancelButtonNode) {
    mapCacheResetCancelButtonNode.textContent = mapCacheText('cancel');
  }
  if (mapCacheResetConfirmButtonNode) {
    mapCacheResetConfirmButtonNode.textContent = mapCacheText('reset_button');
  }
}

ensureMapCacheTranslationsForAllLanguages();
applyMapCacheLocalization();
applyTopOverlayLayoutByRuntimeMode();

function openMapCacheResetConfirmModal() {
  if (!mapCacheResetConfirmModalNode) {
    return;
  }
  mapCacheResetConfirmModalNode.style.display = 'flex';
  mapCacheResetConfirmModalNode.setAttribute('aria-hidden', 'false');
}

function closeMapCacheResetConfirmModal() {
  if (!mapCacheResetConfirmModalNode) {
    return;
  }
  mapCacheResetConfirmModalNode.style.display = 'none';
  mapCacheResetConfirmModalNode.setAttribute('aria-hidden', 'true');
}

async function clearOfflineCacheWithConfirmation() {
  markerLayerNames.concat(markerLiveLayerName).forEach(closeMarkerLayerStream);
  for (const download of markerDownloads.values()) {
    download.cacheable = false;
    clearTimeout(download.idleTimer);
    download.cancel?.();
  }
  markerDownloads.clear();
  await offlineCacheStorage.clearAll();
  recordMarkerCachePresence(false);
  offlineCacheStatsSnapshot = {
    tiles: { osm: 0, google: 0, mapbox: 0 },
    markers: 0,
    markerStreams: 0,
    markerPoints: 0,
    total: 0,
    tileRequests: 0,
    tileHits: 0,
    tileMisses: 0,
    tileDownloads: 0,
  };
  latestCacheTrafficMode = 'network';
  await renderOfflineCacheStatus();
  updateMarkers(true);
}

if (mapCacheResetCancelButtonNode) {
  mapCacheResetCancelButtonNode.addEventListener('click', function() {
    closeMapCacheResetConfirmModal();
  });
}
if (mapCacheResetConfirmModalNode) {
  mapCacheResetConfirmModalNode.addEventListener('click', function(event) {
    if (event.target === mapCacheResetConfirmModalNode) {
      closeMapCacheResetConfirmModal();
    }
  });
}
if (mapCacheResetConfirmButtonNode) {
  mapCacheResetConfirmButtonNode.addEventListener('click', function() {
    clearOfflineCacheWithConfirmation()
      .catch(function(error) {
        console.warn('offline cache clear failed:', error);
      })
      .finally(function() {
        closeMapCacheResetConfirmModal();
      });
  });
}
document.addEventListener('keydown', function(event) {
  if (event.key === 'Escape' && mapCacheResetConfirmModalNode && mapCacheResetConfirmModalNode.style.display === 'flex') {
    closeMapCacheResetConfirmModal();
  }
});

function formatBytes(byteCount) {
  const safeBytes = Number.isFinite(byteCount) && byteCount > 0 ? byteCount : 0;
  if (safeBytes < 1024) return `${safeBytes} B`;
  if (safeBytes < 1024 * 1024) return `${(safeBytes / 1024).toFixed(1)} KB`;
  if (safeBytes < 1024 * 1024 * 1024) return `${(safeBytes / (1024 * 1024)).toFixed(1)} MB`;
  return `${(safeBytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

function formatCompactBytes(byteCount) {
  const safeBytes = Number.isFinite(byteCount) && byteCount > 0 ? byteCount : 0;
  if (safeBytes < 1024) return `${Math.round(safeBytes)}B`;
  if (safeBytes < 1024 * 1024) return `${(safeBytes / 1024).toFixed(1)}K`;
  if (safeBytes < 1024 * 1024 * 1024) return `${(safeBytes / (1024 * 1024)).toFixed(1)}M`;
  return `${(safeBytes / (1024 * 1024 * 1024)).toFixed(1)}G`;
}

function openOfflineCacheDatabase() {
  if (offlineCacheDatabaseOpening) return offlineCacheDatabaseOpening;
  offlineCacheDatabaseOpening = new Promise(function(resolve, reject) {
    if (!window.indexedDB) {
      reject(new Error('IndexedDB is not available'));
      return;
    }
    const request = indexedDB.open(offlineCacheDatabaseName, 3);
    let blocked = false;
    request.onupgradeneeded = function(event) {
      const db = event.target.result;
      if (!db.objectStoreNames.contains(offlineCacheStoreTiles)) {
        db.createObjectStore(offlineCacheStoreTiles, { keyPath: 'key' });
      }
      if (!db.objectStoreNames.contains(offlineCacheStoreMarkerStreams)) {
        db.createObjectStore(offlineCacheStoreMarkerStreams, { keyPath: 'key' });
      }
      const streams = event.target.transaction.objectStore(offlineCacheStoreMarkerStreams);
      if (!db.objectStoreNames.contains(offlineCacheStoreMarkerParts)) {
        const parts = db.createObjectStore(offlineCacheStoreMarkerParts, {keyPath: ['generation', 'index']});
        parts.createIndex('written', 'writtenAt');
      }
      if (!streams.indexNames.contains('coverage')) streams.createIndex('coverage', ['scope', 'savedAt', 'query.minLat', 'query.minLon', 'query.maxLat', 'query.maxLon', 'byteSize']);
      if (!streams.indexNames.contains('size')) streams.createIndex('size', ['savedAt', 'byteSize', 'markerCount']);
      if (!streams.indexNames.contains('parts-generation')) streams.createIndex('parts-generation', 'generation');
      if (!db.objectStoreNames.contains(offlineCacheStoreMeta)) {
        db.createObjectStore(offlineCacheStoreMeta, { keyPath: 'key' });
      }
    };
    request.onsuccess = function() {
      const connection = request.result;
      if (blocked) {
        connection.close();
        return;
      }
      connection.onversionchange = function() {
        connection.close();
        offlineCacheDatabaseOpening = null;
      };
      resolve(connection);
      cleanAbandonedMarkerParts(connection);
    };
    request.onerror = function() { reject(request.error || new Error('IndexedDB open failed')); };
    request.onblocked = function() {
      blocked = true;
      reject(new Error('IndexedDB is waiting for another tab to close its cache'));
    };
  }).catch(function(error) {
    offlineCacheDatabaseOpening = null;
    throw error;
  });
  return offlineCacheDatabaseOpening;
}

function cleanAbandonedMarkerParts(database) {
  const cutoff = Date.now() - 24 * 60 * 60 * 1000;
  const transaction = database.transaction([offlineCacheStoreMarkerStreams, offlineCacheStoreMarkerParts], 'readwrite');
  const manifests = transaction.objectStore(offlineCacheStoreMarkerStreams).index('parts-generation');
  const parts = transaction.objectStore(offlineCacheStoreMarkerParts);
  const knownGenerations = new Set();
  const scan = parts.index('written').openKeyCursor(IDBKeyRange.upperBound(cutoff));
  scan.onsuccess = function() {
    const cursor = scan.result;
    if (!cursor) return;
    const generation = cursor.primaryKey[0];
    if (knownGenerations.has(generation)) {
      cursor.continue();
      return;
    }
    const manifest = manifests.getKey(generation);
    manifest.onsuccess = function() {
      if (manifest.result === undefined) parts.delete(markerPartRange(generation));
      knownGenerations.add(generation);
      cursor.continue();
    };
  };
  transaction.onabort = function() { console.warn('marker cache cleanup failed:', transaction.error); };
}

let markerHistoryHead = null;
let markerRevisionCheck = null;
let markerRevisionCheckedAt = 0;
let markerRevisionUnsupported = false;

function rememberMarkerStreamHead(head) {
  const received = typeof head === 'string' && /^(.*):(\d+)$/.exec(head);
  if (!received) return;
  if (!markerHistoryHead) {
    markerHistoryHead = head;
    return;
  }
  const current = /^(.*):(\d+)$/.exec(markerHistoryHead);
  if (current && received[1] === current[1] && BigInt(received[2]) > BigInt(current[2])) {
    markerHistoryHead = head;
  }
}

function checkMarkerHistory(force = false) {
  if (!navigator.onLine) return Promise.resolve(null);
  if (markerRevisionCheck) return markerRevisionCheck;
  if (!force && Date.now() - markerRevisionCheckedAt < markerCacheFreshMilliseconds) return Promise.resolve(markerHistoryHead);
  const sentHead = markerHistoryHead;
  markerRevisionCheck = fetch('/api/marker-revision', {cache:'no-store', headers:
    sentHead ? {'If-None-Match':JSON.stringify(sentHead)} : {}
  }).then(async function(response) {
    if (response.status === 304) return markerHistoryHead;
    if (!response.ok) throw new Error('Marker revision unavailable');
    markerRevisionUnsupported = response.status === 204;
    const head = response.ok && response.status !== 204 ? await response.json() : null;
    if (markerHistoryHead === sentHead) markerHistoryHead = head;
    else if (head) rememberMarkerStreamHead(head);
    return markerHistoryHead;
  }).catch(function(error) {
    console.warn('marker revision check failed:', error);
    return null;
  }).finally(function() {
    markerRevisionCheckedAt = Date.now();
    markerRevisionCheck = null;
  });
  return markerRevisionCheck;
}

function markerPartRange(generation) {
  return IDBKeyRange.bound([generation, 0], [generation, Infinity]);
}

const offlineCacheStorage = {
  async readMeta(key) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMeta], 'readonly');
      const request = tx.objectStore(offlineCacheStoreMeta).get(key);
      request.onsuccess = function() { resolve(request.result ? request.result.value : null); };
      request.onerror = function() { reject(request.error || new Error('IndexedDB meta read failed')); };
    });
  },
  async writeMeta(key, value) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMeta], 'readwrite');
      tx.objectStore(offlineCacheStoreMeta).put({ key: key, value: value });
      tx.oncomplete = function() { resolve(); };
      tx.onerror = function() { reject(tx.error || new Error('IndexedDB meta write failed')); };
    });
  },
  async loadTile(tileKey) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreTiles], 'readonly');
      const request = tx.objectStore(offlineCacheStoreTiles).get(tileKey);
      request.onsuccess = function() { resolve(request.result || null); };
      request.onerror = function() { reject(request.error || new Error('IndexedDB tile read failed')); };
    });
  },
  async saveTile(tileEntry) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreTiles], 'readwrite');
      tx.objectStore(offlineCacheStoreTiles).put(tileEntry);
      tx.oncomplete = function() { resolve(); };
      tx.onerror = function() { reject(tx.error || new Error('IndexedDB tile write failed')); };
    });
  },
  async deleteTilesByProvider(providerName) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      let removedBytes = 0;
      const tx = db.transaction([offlineCacheStoreTiles], 'readwrite');
      const request = tx.objectStore(offlineCacheStoreTiles).openCursor();
      request.onsuccess = function(event) {
        const cursor = event.target.result;
        if (!cursor) return;
        const tileEntry = cursor.value || {};
        const tileKey = String(tileEntry.key || cursor.key || '');
        if (tileEntry.provider === providerName || tileKey.indexOf(providerName + ':') === 0) {
          removedBytes += Math.max(0, Number(tileEntry.byteSize) || 0);
          cursor.delete();
        }
        cursor.continue();
      };
      tx.oncomplete = function() { resolve(removedBytes); };
      tx.onerror = function() { reject(tx.error || new Error('IndexedDB provider tile cleanup failed')); };
    });
  },
  async findMarkerStreams(scope, requestBounds, legacyMatches) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const entries = [];
      const tx = db.transaction([offlineCacheStoreMarkerStreams, offlineCacheStoreMarkerParts], 'readonly');
      const store = tx.objectStore(offlineCacheStoreMarkerStreams);
      const parts = tx.objectStore(offlineCacheStoreMarkerParts);
      const request = legacyMatches ? store.openCursor() :
        store.index('coverage').openKeyCursor(IDBKeyRange.bound([scope, 0], [scope, Infinity]), 'prev');
      let remaining = [requestBounds];
      request.onsuccess = function() {
        const cursor = request.result;
        if (!cursor || !remaining.length) {
          resolve(entries);
          return;
        }
        if (legacyMatches) {
          if (legacyMatches(cursor.value)) entries.push(cursor.value);
          cursor.continue();
          return;
        }
        const [, , minLat, minLon, maxLat, maxLon] = cursor.key;
        const coverage = unwrapMarkerBounds({minLat, minLon, maxLat, maxLon});
        if (!remaining.some(bounds => markerCoverageIntersections(bounds, coverage).length)) {
          cursor.continue();
          return;
        }
        store.get(cursor.primaryKey).onsuccess = function(event) {
          const entry = event.target.result;
          if (!entry?.generation) {
            if (entry) {
              entries.push(entry);
              if (entry.complete !== false) remaining = subtractMarkerCoverage(remaining, coverage);
            }
            cursor.continue();
            return;
          }
          // Check the manifest before replaying. Read one part at a time
          // instead of cloning an entire response in one IndexedDB request.
          parts.count(markerPartRange(entry.generation)).onsuccess = function(countEvent) {
            if (countEvent.target.result !== entry.partCount) {
              cursor.continue();
              return;
            }
            entries.push(entry);
            if (entry.complete !== false) remaining = subtractMarkerCoverage(remaining, coverage);
            cursor.continue();
          };
        };
      };
      tx.onabort = function() { reject(tx.error || new Error('IndexedDB marker coverage read failed')); };
    });
  },
  async readMarkerStream(key) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMarkerStreams, offlineCacheStoreMarkerParts], 'readonly');
      const request = tx.objectStore(offlineCacheStoreMarkerStreams).get(key);
      request.onsuccess = function() {
        const entry = request.result;
        if (!entry?.generation) {
          resolve(entry);
          return;
        }
        const count = tx.objectStore(offlineCacheStoreMarkerParts).count(markerPartRange(entry.generation));
        count.onsuccess = function() { resolve(count.result === entry.partCount ? entry : undefined); };
      };
      tx.onabort = function() { reject(tx.error || new Error('IndexedDB marker manifest read failed')); };
    });
  },
  async writeMarkerPart(generation, index, markers) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMarkerParts], 'readwrite');
      tx.objectStore(offlineCacheStoreMarkerParts).put({generation, index, markers, writtenAt:Date.now()});
      tx.oncomplete = resolve;
      tx.onabort = function() { reject(tx.error || new Error('IndexedDB marker part write failed')); };
    });
  },
  async readMarkerPart(generation, index) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMarkerParts], 'readonly');
      const request = tx.objectStore(offlineCacheStoreMarkerParts).get([generation, index]);
      request.onsuccess = function() { resolve(request.result?.markers); };
      request.onerror = function() { reject(request.error); };
    });
  },
  async deleteMarkerParts(generation) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMarkerParts], 'readwrite');
      tx.objectStore(offlineCacheStoreMarkerParts).delete(markerPartRange(generation));
      tx.oncomplete = resolve;
      tx.onabort = function() { reject(tx.error || new Error('IndexedDB marker part removal failed')); };
    });
  },
  async updateMarkerStreamHead(entry, head) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMarkerStreams], 'readwrite');
      const store = tx.objectStore(offlineCacheStoreMarkerStreams);
      const request = store.get(entry.key);
      request.onsuccess = function() {
        const manifest = request.result;
        if (manifest?.revision === entry.revision && manifest.generation === entry.generation && manifest.head === entry.head) {
          store.put({...manifest, head, savedAt:Date.now()});
        }
      };
      tx.oncomplete = resolve;
      tx.onabort = function() { reject(tx.error || new Error('IndexedDB marker revision write failed')); };
    });
  },
  async saveMarkerStream(streamEntry) {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreMarkerStreams, offlineCacheStoreMarkerParts], 'readwrite');
      const store = tx.objectStore(offlineCacheStoreMarkerStreams);
      const parts = tx.objectStore(offlineCacheStoreMarkerParts);
      const previous = store.get(streamEntry.key);
      const totals = {bytes:0, entries:0, markers:0};
      previous.onsuccess = function() {
        const older = previous.result;
        const keepOlder = older && (older.savedAt > streamEntry.savedAt ||
          (older.complete !== false && streamEntry.complete === false));
        if (keepOlder) {
          if (streamEntry.generation) parts.delete(markerPartRange(streamEntry.generation));
        } else {
          store.put(streamEntry);
          if (older?.generation && older.generation !== streamEntry.generation) parts.delete(markerPartRange(older.generation));
        }
        const scan = store.index('size').openKeyCursor(null, 'prev');
        const empty = [];
        function retain(entry) {
          const [, bytes, markers] = entry.index;
          if (totals.entries < markerCacheMaxEntries && totals.bytes + bytes <= markerDiskBudget) {
            totals.bytes += bytes;
            totals.entries++;
            totals.markers += markers;
            return;
          }
          store.get(entry.key).onsuccess = function(event) {
            const manifest = event.target.result;
            if (manifest?.generation) parts.delete(markerPartRange(manifest.generation));
            store.delete(entry.key);
          };
        }
        scan.onsuccess = function() {
          const cursor = scan.result;
          if (!cursor) {
            for (const entry of empty) retain(entry);
            return;
          }
          const entry = {key:cursor.primaryKey, index:cursor.key};
          if (cursor.key[2]) retain(entry);
          else empty.push(entry);
          cursor.continue();
        };
      };
      tx.oncomplete = function() { resolve(totals); };
      tx.onabort = function() { reject(tx.error || new Error('IndexedDB marker stream write failed')); };
    });
  },
  async clearAll() {
    const db = await openOfflineCacheDatabase();
    return new Promise(function(resolve, reject) {
      const tx = db.transaction([offlineCacheStoreTiles, offlineCacheStoreMarkerStreams, offlineCacheStoreMarkerParts, offlineCacheStoreMeta], 'readwrite');
      tx.objectStore(offlineCacheStoreTiles).clear();
      tx.objectStore(offlineCacheStoreMarkerStreams).clear();
      tx.objectStore(offlineCacheStoreMarkerParts).clear();
      tx.objectStore(offlineCacheStoreMeta).clear();
      tx.oncomplete = function() { resolve(); };
      tx.onerror = function() { reject(tx.error || new Error('IndexedDB clear failed')); };
    });
  }
};

function parseMarkerStreamQueryParams(params, layerName) {
  if (!params || typeof params.get !== 'function') {
    return null;
  }
  const zoom = Number(params.get('zoom'));
  const minLat = Number(params.get('minLat'));
  const minLon = Number(params.get('minLon'));
  const maxLat = Number(params.get('maxLat'));
  const maxLon = Number(params.get('maxLon'));
  if (![zoom, minLat, minLon, maxLat, maxLon].every(Number.isFinite)) {
    return null;
  }
  return {
    layerName: layerName || '',
    zoom: zoom,
    minLat: minLat,
    minLon: minLon,
    maxLat: maxLat,
    maxLon: maxLon,
    trackID: params.get('trackID') || '',
    initialTrack: params.get('initialTrack') === '1',
    speeds: params.get('speeds') || '',
    spatial: params.get('spatial') || '',
    spatialHeight: params.get('spatialHeight') || '',
    resolution: params.get('resolution') || '',
    dateFrom: params.get('dateFrom') || '',
    dateTo: params.get('dateTo') || '',
    visibleMinLat: params.get('visibleMinLat') || '',
    visibleMinLon: params.get('visibleMinLon') || '',
    visibleMaxLat: params.get('visibleMaxLat') || '',
    visibleMaxLon: params.get('visibleMaxLon') || '',
    realtime: params.get('realtime') || '',
    liveOnly: params.get('liveOnly') || '',
    orbitalRevision: layerName === markerLiveLayerName ? '' : (window.peloraOrbitalRevision || ''),
  };
}

function markerCacheMayHaveCoverage() {
  try {
    return localStorage.getItem(markerCachePresenceKey) === '1';
  } catch {
    return true;
  }
}

function recordMarkerCachePresence(present) {
  try {
    if (present) localStorage.setItem(markerCachePresenceKey, '1');
    else localStorage.removeItem(markerCachePresenceKey);
  } catch {
    // When storage is restricted, cache lookups must consult IndexedDB.
  }
}

function markerCacheScope(query) {
  const scope = [query.layerName, query.zoom, query.trackID, query.speeds, query.dateFrom, query.dateTo,
    query.realtime, query.liveOnly, query.spatial];
  if (query.resolution || query.spatialHeight) scope.push(query.resolution, query.spatialHeight);
  if (query.orbitalRevision) scope.push('orbit', query.orbitalRevision);
  if (query.speeds === 'orbit' && query.resolution !== 'raw') scope.push('orbit-lod-v2');
  return JSON.stringify(scope);
}

function unwrapMarkerBounds(bounds) {
  return {...bounds, maxLon: bounds.maxLon < bounds.minLon ? bounds.maxLon + 360 : bounds.maxLon};
}

function markerCoverageIntersections(requestedBounds, cachedBounds) {
  const offset = Math.floor((requestedBounds.minLon - cachedBounds.minLon) / 360) * 360;
  return [offset, offset + 360].map(function(shift) {
    return getBoundsIntersection(requestedBounds, {
      minLat: cachedBounds.minLat, maxLat: cachedBounds.maxLat,
      minLon: cachedBounds.minLon + shift, maxLon: cachedBounds.maxLon + shift
    });
  }).filter(Boolean);
}

function subtractMarkerCoverage(regions, coveredBounds) {
  return regions.flatMap(function(region) {
    let remaining = [region];
    for (const intersection of markerCoverageIntersections(region, coveredBounds)) {
      remaining = remaining.flatMap(part => buildIncrementalBoundsRegions(intersection, part));
    }
    return remaining;
  });
}

async function loadCachedMarkerRegions(query, requestBounds, allowLegacy) {
  const scope = markerCacheScope(query);
  function overlaps(entry) {
    return entry.query && Array.isArray(entry.markers) &&
      markerCoverageIntersections(requestBounds, unwrapMarkerBounds(entry.query)).length > 0;
  }
  const entries = await offlineCacheStorage.findMarkerStreams(scope, requestBounds);
  if (entries.length || !allowLegacy || query.orbitalRevision) return entries;
  // Version 1 entries remain readable offline. Old spatial flight keys carry
  // their height mode in the URL rather than in the cached query metadata.
  return offlineCacheStorage.findMarkerStreams(scope, requestBounds, function(entry) {
    if (!overlaps(entry) || entry.scope) return false;
    const spatial = new URLSearchParams(entry.key.split(':').slice(2).join(':')).get('spatial') || '';
    return markerCacheScope({...entry.query, spatial}) === scope;
  });
}

async function readOfflineCacheStats() {
  const emptyStats = {
    tiles: { osm: 0, google: 0, mapbox: 0 },
    markers: 0,
    markerStreams: 0,
    markerPoints: 0,
    total: 0,
    tileRequests: 0,
    tileHits: 0,
    tileMisses: 0,
    tileDownloads: 0,
  };
  const storedStats = await offlineCacheStorage.readMeta('stats');
  if (!storedStats || typeof storedStats !== 'object') {
    return emptyStats;
  }
  const osmSize = Number(storedStats.tiles && storedStats.tiles.osm) || 0;
  const googleSize = Number(storedStats.tiles && storedStats.tiles.google) || 0;
  const mapboxSize = Number(storedStats.tiles && storedStats.tiles.mapbox) || 0;
  const markerSize = Number(storedStats.markers) || 0;
  const markerStreams = Number(storedStats.markerStreams) || 0;
  const markerPoints = Number(storedStats.markerPoints) || 0;
  return {
    tiles: { osm: Math.max(0, osmSize), google: Math.max(0, googleSize), mapbox: Math.max(0, mapboxSize) },
    markers: Math.max(0, markerSize),
    markerStreams: Math.max(0, markerStreams),
    markerPoints: Math.max(0, markerPoints),
    total: Math.max(0, Number(storedStats.total) || (osmSize + googleSize + mapboxSize + markerSize)),
    tileRequests: Math.max(0, Number(storedStats.tileRequests) || 0),
    tileHits: Math.max(0, Number(storedStats.tileHits) || 0),
    tileMisses: Math.max(0, Number(storedStats.tileMisses) || 0),
    tileDownloads: Math.max(0, Number(storedStats.tileDownloads) || 0),
  };
}

async function removeLegacyOSMTileCache() {
  const migrationKey = 'osm_vector_cache_migration_v1';
  const migrationDone = await offlineCacheStorage.readMeta(migrationKey);
  if (migrationDone === true) {
    return;
  }
  await offlineCacheStorage.deleteTilesByProvider('osm');
  const stats = await readOfflineCacheStats();
  stats.tiles.osm = 0;
  stats.total = Math.max(0, stats.tiles.google + stats.tiles.mapbox + stats.markers);
  await offlineCacheStorage.writeMeta('stats', stats);
  await offlineCacheStorage.writeMeta(migrationKey, true);
  offlineCacheStatsSnapshot = stats;
}

async function updateOfflineCacheStats(nextStats) {
  offlineCacheStatsSnapshot = nextStats;
  await offlineCacheStorage.writeMeta('stats', nextStats);
}

async function applyTileStatsDelta(providerName, previousBytes, nextBytes) {
  const stats = offlineCacheStatsSnapshot || await readOfflineCacheStats();
  const providerKey = providerName === 'google' ? 'google' : providerName === 'mapbox' ? 'mapbox' : 'osm';
  const safePrev = Math.max(0, Number(previousBytes) || 0);
  const safeNext = Math.max(0, Number(nextBytes) || 0);
  stats.tiles[providerKey] = Math.max(0, (Number(stats.tiles[providerKey]) || 0) - safePrev + safeNext);
  stats.total = Math.max(0, stats.tiles.osm + stats.tiles.google + stats.tiles.mapbox + stats.markers);
  await updateOfflineCacheStats(stats);
}

async function recordTileCacheAccess(resultType, downloadedTileCount) {
  const stats = offlineCacheStatsSnapshot || await readOfflineCacheStats();
  stats.tileRequests = (Number(stats.tileRequests) || 0) + 1;
  if (resultType === 'hit') {
    stats.tileHits = (Number(stats.tileHits) || 0) + 1;
  } else {
    stats.tileMisses = (Number(stats.tileMisses) || 0) + 1;
  }
  if (Number.isFinite(downloadedTileCount) && downloadedTileCount > 0) {
    stats.tileDownloads = (Number(stats.tileDownloads) || 0) + downloadedTileCount;
  }
  await updateOfflineCacheStats(stats);
}

async function recordDownloadedTiles(downloadedTileCount) {
  if (!Number.isFinite(downloadedTileCount) || downloadedTileCount <= 0) {
    return;
  }
  const stats = offlineCacheStatsSnapshot || await readOfflineCacheStats();
  stats.tileDownloads = (Number(stats.tileDownloads) || 0) + downloadedTileCount;
  await updateOfflineCacheStats(stats);
}

async function updateMarkerCacheStats(totals) {
  const stats = offlineCacheStatsSnapshot || await readOfflineCacheStats();
  stats.markers = totals.bytes;
  stats.markerStreams = totals.entries;
  stats.markerPoints = totals.markers;
  stats.total = stats.tiles.osm + stats.tiles.google + stats.tiles.mapbox + totals.bytes;
  await updateOfflineCacheStats(stats);
}

function splitCacheStatusSegmentsIntoBalancedLines(segmentEntries, forcedSecondLineStartIndex) {
  if (!Array.isArray(segmentEntries) || segmentEntries.length === 0) {
    return [''];
  }
  if (Number.isInteger(forcedSecondLineStartIndex) && forcedSecondLineStartIndex > 0 && forcedSecondLineStartIndex < segmentEntries.length) {
    return [
      segmentEntries.slice(0, forcedSecondLineStartIndex).map(function(segmentEntry) { return segmentEntry.html; }).join(' · '),
      segmentEntries.slice(forcedSecondLineStartIndex).map(function(segmentEntry) { return segmentEntry.html; }).join(' · '),
    ];
  }
  const totalLength = segmentEntries.reduce(function(accumulator, segmentEntry) {
    return accumulator + (segmentEntry.textLength || 0);
  }, 0) + Math.max(0, segmentEntries.length - 1) * 3;
  const targetLength = Math.ceil(totalLength / 2);
  const firstLineSegments = [];
  const secondLineSegments = [];
  let currentLength = 0;

  segmentEntries.forEach(function(segmentEntry) {
    const entryLength = (segmentEntry.textLength || 0) + (firstLineSegments.length > 0 ? 3 : 0);
    if (currentLength < targetLength || firstLineSegments.length === 0) {
      firstLineSegments.push(segmentEntry.html);
      currentLength += entryLength;
      return;
    }
    secondLineSegments.push(segmentEntry.html);
  });

  if (secondLineSegments.length === 0) {
    return [firstLineSegments.join(' · ')];
  }
  return [firstLineSegments.join(' · '), secondLineSegments.join(' · ')];
}

function updateBottomRightControlStackLayout() {
  const rootNode = document.documentElement;
  if (!rootNode || !mapCacheStatusNode) {
    return;
  }
  const attributionNode = document.querySelector('.leaflet-control-attribution');
  const verticalGap = 6;
  const attributionHeight = attributionNode ? (attributionNode.offsetHeight || 0) : 0;
  const cacheBottom = attributionHeight + verticalGap;
  const cachePanelHeight = mapCacheStatusNode.offsetHeight || 0;
  const themeToggleBottom = cacheBottom + cachePanelHeight + verticalGap;
  const themeToggleNode = document.getElementById('themeToggle');
  const themeToggleHeight = themeToggleNode ? (themeToggleNode.offsetHeight || 0) : 0;
  const legendSchemeToggleNode = document.getElementById('legendSchemeToggle');
  const legendSchemeToggleHeight = legendSchemeToggleNode ? (legendSchemeToggleNode.offsetHeight || 28) : 28;
  const legendSchemeBottom = themeToggleBottom + themeToggleHeight + verticalGap;
  const legendBottom = legendSchemeBottom + legendSchemeToggleHeight + verticalGap;

  rootNode.style.setProperty('--map-cache-bottom', Math.max(0, cacheBottom) + 'px');
  rootNode.style.setProperty('--legend-bottom', Math.max(0, legendBottom) + 'px');
  rootNode.style.setProperty('--legend-scheme-bottom', Math.max(0, legendSchemeBottom) + 'px');
  rootNode.style.setProperty('--theme-toggle-bottom', Math.max(0, themeToggleBottom) + 'px');
}

async function renderOfflineCacheStatus() {
  if (!mapCacheStatusNode) {
    return;
  }
  const stats = offlineCacheStatsSnapshot || await readOfflineCacheStats();
  offlineCacheStatsSnapshot = stats;
  let quotaBytes = 0;
  let indexedDBUsageBytes = 0;
  if (navigator.storage && navigator.storage.estimate) {
    try {
      const estimate = await navigator.storage.estimate();
      quotaBytes = Number(estimate && estimate.quota) || 0;
      indexedDBUsageBytes = Number(estimate && estimate.usageDetails && estimate.usageDetails.indexedDB) || Number(estimate && estimate.usage) || 0;
    } catch (error) {
      quotaBytes = 0;
      indexedDBUsageBytes = 0;
    }
  }
  const onlineCode = isInternetOnlineNow() ? 'ON' : 'OFF';
  const modeCode = latestCacheTrafficMode === 'cache' ? 'C' : latestCacheTrafficMode === 'mixed' ? 'M' : 'N';
  const desktopMode = !!window.desktopWebViewMode;
  const tileTotal = stats.tiles.osm + stats.tiles.google + stats.tiles.mapbox;
  const measuredTotal = Math.max(stats.total, indexedDBUsageBytes);
  const effectiveTotal = desktopMode ? Math.max(tileTotal, indexedDBUsageBytes) : measuredTotal;
  const firstLine = `<span class="cache-connectivity-dot ${isInternetOnlineNow() ? 'online' : 'offline'}" aria-hidden="true"></span>${onlineCode} ${modeCode} O${formatCompactBytes(stats.tiles.osm)} G${formatCompactBytes(stats.tiles.google)}`;
  const secondLine = `D${Number(stats.tileDownloads) || 0} H${Number(stats.tileHits) || 0}/${Number(stats.tileMisses) || 0} P${Number(stats.markerPoints) || 0} S${formatCompactBytes(effectiveTotal)}/${quotaBytes > 0 ? formatCompactBytes(quotaBytes) : 'U'}`;
  mapCacheStatusNode.innerHTML =
    (window.peloraProfilerEnabled ? '<a class="profiler-link" href="/profiler/" target="_blank" rel="noopener">Profiler</a>' : '') +
    `<div class="cache-status-lines">` +
    `<div class="cache-inline-line">${firstLine}</div>` +
    `<div class="cache-inline-line">${secondLine}</div>` +
    `</div>` +
    `<button id="resetMapCacheLink" class="cache-reset-link" type="button" title="${escapeHtml(mapCacheText('reset_button'))}" aria-label="${escapeHtml(mapCacheText('reset_button'))}">⟲</button>`;
  updateBottomRightControlStackLayout();
  const resetLink = document.getElementById('resetMapCacheLink');
  if (resetLink) {
    resetLink.onclick = function() {
      openMapCacheResetConfirmModal();
    };
  }
}

window.addEventListener('online', function() {
  updateInternetConnectivityState(true);
  refreshMarkerCoverage();
});
window.addEventListener('offline', function() {
  updateInternetConnectivityState(false);
});
window.addEventListener('resize', function() {
  updateBottomRightControlStackLayout();
});

L.CachedTileLayer = L.TileLayer.extend({
  createTile: function(coords, done) {
    const tileImage = document.createElement('img');
    tileImage.alt = '';
    tileImage.setAttribute('role', 'presentation');
    const tileURL = this.getTileUrl(coords);
    const providerName = this.options.cacheProvider || 'osm';
    const cacheVariantResolver = typeof this.options.cacheVariantResolver === 'function'
      ? this.options.cacheVariantResolver
      : null;
    const cacheVariant = cacheVariantResolver ? (cacheVariantResolver(tileURL, coords) || '') : '';
    const tileKey = cacheVariant
      ? `${providerName}:${cacheVariant}:${coords.z}:${coords.x}:${coords.y}`
      : `${providerName}:${coords.z}:${coords.x}:${coords.y}`;
    const legacyTileKey = cacheVariant ? `${providerName}:${coords.z}:${coords.x}:${coords.y}` : '';
    const finalize = function(error) {
      if (typeof done === 'function') {
        done(error || null, tileImage);
      }
    };

    tileImage.onload = function() { finalize(null); };
    tileImage.onerror = function() { finalize(new Error('tile load failed')); };

    async function cacheTileInBackground() {
      try {
        let response = null;
        try {
          response = await fetch(tileURL, { mode: 'cors', cache: 'no-store' });
        } catch (corsError) {
          response = await fetch(tileURL, { mode: 'no-cors', cache: 'no-store' });
        }
        const blob = await response.blob();
        const previousTile = await offlineCacheStorage.loadTile(tileKey);
        if (!blob || blob.size <= 0) {
          return;
        }
        await offlineCacheStorage.saveTile({ key: tileKey, provider: providerName, blob: blob, byteSize: blob.size, savedAt: Date.now() });
        await applyTileStatsDelta(providerName, previousTile ? previousTile.byteSize : 0, blob.size);
        await recordDownloadedTiles(previousTile ? 0 : 1);
        latestCacheTrafficMode = 'network';
        renderOfflineCacheStatus();
      } catch (error) {
        // The tile provider and the same-origin marker stream can fail independently.
        if (!navigator.onLine) updateInternetConnectivityState(false);
      }
    }

    (async function() {
      let cachedTile = await offlineCacheStorage.loadTile(tileKey);
      if (!cachedTile && legacyTileKey) {
        cachedTile = await offlineCacheStorage.loadTile(legacyTileKey);
        if (cachedTile && cachedTile.blob) {
          // Preserve offline compatibility after cache key schema upgrades.
          await offlineCacheStorage.saveTile({
            key: tileKey,
            provider: providerName,
            blob: cachedTile.blob,
            byteSize: Number(cachedTile.byteSize) || cachedTile.blob.size || 0,
            savedAt: Date.now(),
          });
        }
      }
      if (cachedTile && cachedTile.blob) {
        await recordTileCacheAccess('hit', 0);
        latestCacheTrafficMode = isInternetOnlineNow() ? 'mixed' : 'cache';
        tileImage.src = URL.createObjectURL(cachedTile.blob);
        renderOfflineCacheStatus();
        return;
      }
      await recordTileCacheAccess('miss', 0);
      if (!isInternetOnlineNow()) {
        latestCacheTrafficMode = 'cache';
        renderOfflineCacheStatus();
        finalize(new Error('tile missing in offline cache'));
        return;
      }
      latestCacheTrafficMode = 'network';
      tileImage.src = tileURL;
      cacheTileInBackground();
      renderOfflineCacheStatus();
    })().catch(function(error) {
      if (!isInternetOnlineNow()) {
        latestCacheTrafficMode = 'cache';
      } else {
        // Fallback to direct tile URL when cache logic fails in WebView/CORS edge cases.
        tileImage.src = tileURL;
      }
      renderOfflineCacheStatus();
    });

    return tileImage;
  }
});

const osmRasterTileURL = 'https://tile.openstreetmap.org/{z}/{x}/{y}.png';
const osmAttributionHTML = '&copy; <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener noreferrer">OpenStreetMap</a> contributors';

function loadMapAsset(path, kind) {
  return new Promise(function(resolve, reject) {
    const asset = document.createElement(kind);
    if (kind === 'link') {
      asset.rel = 'stylesheet';
      asset.href = path;
    } else {
      asset.src = path;
    }
    asset.onload = resolve;
    asset.onerror = function() { reject(new Error('Could not load ' + path)); };
    document.head.appendChild(asset);
  });
}

let osmVectorAssets;
function loadOSMVectorAssets() {
  if (!osmVectorAssets) {
    osmVectorAssets = Promise.all([
      loadMapAsset(window.peloraAssetBase + 'maplibre-gl.css', 'link'),
      loadMapAsset(window.peloraAssetBase + 'maplibre-gl.js', 'script').then(function() {
        return loadMapAsset(window.peloraAssetBase + 'leaflet-maplibre-gl.js', 'script');
      })
    ]);
  }
  return osmVectorAssets;
}

// The Leaflet control host supplies existing controls and viewport geometry.
// Only the active renderer owns tiles, marker graphics and pointer gestures.
let spatialMapSession = null;
let spatialMapGeneration = 0;
let spatialMapWanted = false;
let mapViewModeExplicit = false;
let spatialInitialLayer = null;
let pendingSharedCamera = null;
let initialMeasurementsPending = true;

function finishInitialMeasurements(success = true) {
  if (!initialMeasurementsPending) return;
  initialMeasurementsPending = false;
  if (success) markMapStartup('visible-markers-complete');
}
let spatialAssets = null;
let pendingSpatialSurface = null;
let spatialImagery = null;

const SpatialMarker = L.Layer.extend({
  initialize: function(latLng, radius) {
    this.position = L.latLng(latLng);
    this.options = {radius: radius};
  },
  onAdd: function() { spatialMapSession?.view.add(this, true); },
  onRemove: function() { spatialMapSession?.view.remove(this); },
  getLatLng: function() { return this.position; },
  setRadius: function(radius) {
    this.options.radius = radius;
    spatialMapSession?.view.restyle(this);
  },
  setIcon: function() { spatialMapSession?.view.restyle(this); },
  setStyle: function() { spatialMapSession?.view.restyle(this); },
  bindTooltip: function() { return this; },
  bindPopup: function() { return this; }
});

function createMapRealtimeMarker(latLng, icon) {
  if (spatialMapSession) return new SpatialMarker(latLng, icon.radius);
  return L.marker(latLng, {
    icon: L.divIcon({className: '', html: icon.html, iconSize: [icon.size, icon.size], iconAnchor: [icon.radius, icon.radius]})
  });
}

function transferMarkerGraphics() {
  const zoom = map.getZoom();
  for (const markerKey in circleMarkers) {
    const previous = circleMarkers[markerKey];
    const measurement = previous.sourceMarker;
    if (!measurement) continue;
    const group = markerLayerGroups?.[previous.layerGroupName] || map;
    let replacement;
    if (previous.isRealtime) {
      const icon = buildRealtimeIcon(measurement, zoom, Date.now() / 1000);
      if (!icon) {
        removeMarkerByKey(markerKey);
        continue;
      }
      replacement = createMapRealtimeMarker(previous.getLatLng(), icon)
        .bindTooltip(() => getTooltipContent(measurement), {direction:'top', className:'custom-tooltip', offset:[0,-8], interactive:true})
        .bindPopup(() => getPopupContent(measurement), {className:'live-marker-popup'});
    } else {
      replacement = createDoseMarkerWithContrastOutline(measurement.lat, measurement.lon, measurement.doseRate, measurement.speed, zoom)
        .bindTooltip(() => getTooltipContent(measurement), {direction:'top', className:'custom-tooltip track-marker-tooltip', offset:[0,-8], interactive:true});
      bindTrackMarkerPopup(replacement, measurement);
    }
    removeMarkerByKey(markerKey);
    replacement.markerKey = markerKey;
    replacement.layerGroupName = previous.layerGroupName;
    replacement.sourceMarker = measurement;
    replacement.doseRate = measurement.doseRate;
    replacement.date = measurement.date;
    replacement.markerLat = measurement.lat;
    replacement.markerLon = measurement.lon;
    replacement.date = previous.date;
    replacement.doseRate = previous.doseRate;
    replacement.isRealtime = previous.isRealtime;
    replacement.measurementZoom = previous.measurementZoom;
    replacement.rawMeasurement = previous.rawMeasurement;
    replacement.markerViewportGeneration = previous.markerViewportGeneration;
    circleMarkers[markerKey] = replacement;
    group.addLayer(replacement);
  }
}

function stopSpatialMap() {
  const session = spatialMapSession;
  if (!session) {
    pendingSpatialSurface?.remove();
    pendingSpatialSurface = null;
    if (spatialInitialLayer) {
      const layer = spatialInitialLayer;
      spatialInitialLayer = null;
      setBaseLayer(layer);
    }
    scheduleMeasurementViewportUpdate();
    return;
  }
  if (session.layer) map.attributionControl.removeAttribution(spatialImagery[session.layer].attribution);
  session.markerPrefetch?.close();
  spatialMapSession = null;
  discardRetainedSpatialMarkers(session.retainedMarkers);
  updateMapAttributionPrefix();
  session.view.destroy();
  session.surface.remove();
  map.setView = session.flatSetView;
  session.handlers.forEach(handler => handler.enable());
  syncMarkerLayerVisibility(loadSpeedFilterState());
  transferMarkerGraphics();
  setBaseLayer(session.layer);
  refreshMapControlSelectedStates();
  refreshBaseLayerToggleIcon();
  scheduleMeasurementViewportUpdate();
}

function useSpatialViewport(camera) {
  const session = spatialMapSession;
  if (!session) return;
  session.viewport = null;
  if (camera) {
    session.viewport = {
      bounds: camera.bounds,
      zoom: isTrackView ? Math.max(camera.measurementZoom, ...camera.details.filter(region => !region.raw).map(region => region.zoom)) : camera.measurementZoom,
      details: isTrackView ? [] : camera.details
    };
    const center = map.getCenter();
    const point = L.latLng(camera.lat, camera.lon);
    if (map.getZoom() !== camera.zoom || map.distance(center, point) > 156543 / Math.pow(2, camera.zoom)) {
      session.flatSetView.call(map, point, camera.zoom, {animate: false});
    }
  }
  updateUrl();
  scheduleMeasurementViewportUpdate();
}

function spatialMapFailed(error) {
  window.peloraProfilerEvent?.("cesium-failed");
  console.error('Cesium map:', error);
  mapViewModeExplicit = true;
  syncSpatialMap(false);
  updateUrl();
}

function syncSpatialMap(enabled) {
  if (enabled === spatialMapWanted || !spatialImagery) return;
  window.peloraProfilerEvent?.(enabled ? "3d-requested" : "2d-requested");
  spatialMapWanted = enabled;
  const viewModeButton = document.getElementById('mapViewModeButton');
  if (viewModeButton) {
    const targetMode = enabled ? '2D' : '3D';
    viewModeButton.textContent = targetMode;
    viewModeButton.dataset.targetMode = targetMode;
    viewModeButton.setAttribute('aria-label', targetMode);
  }
  const generation = ++spatialMapGeneration;
  if (!enabled) {
    pendingSharedCamera = null;
    stopSpatialMap();
    return;
  }
  const surface = document.createElement('div');
  surface.className = 'cesium-map-surface';
  surface.setAttribute('aria-busy', 'true');
  surface.setAttribute('aria-label', '3D');
  map.getContainer().appendChild(surface);
  L.DomEvent.disableClickPropagation(surface);
  L.DomEvent.disableScrollPropagation(surface);
  pendingSpatialSurface = surface;
  if (!spatialAssets) {
    window.CESIUM_BASE_URL = window.peloraAssetBase + 'cesium/';
    spatialAssets = Promise.all([
      loadMapAsset(window.peloraAssetBase + 'Cesium.js', 'script'),
      loadMapAsset(window.peloraAssetBase + 'cesium/Widgets/CesiumWidget/CesiumWidget.css', 'link'),
      loadMapAsset(window.peloraAssetBase + 'cesium-map.js', 'script')
    ]).catch(function(error) {
      spatialAssets = null;
      throw error;
    });
  }
  spatialAssets.then(function() {
    if (generation !== spatialMapGeneration) return;
    window.peloraProfilerEvent?.("cesium-assets-ready");
    const layer = spatialInitialLayer || getActiveBaseLayerName();
    spatialInitialLayer = null;
    [osmLayer, googleSatellite, mapboxSatellite].forEach(function(baseLayer) {
      if (baseLayer && map.hasLayer(baseLayer)) map.removeLayer(baseLayer);
    });
    const flatSetView = map.setView;
    let view;
    try {
      view = createPeloraCesiumScene(surface, {
        color: getGradientColor,
        popup: getPopupContent,
        failed: spatialMapFailed,
        ready: function() {
          if (generation !== spatialMapGeneration) return;
          surface.removeAttribute('aria-busy');
          markMapStartup('cesium-first-frame');
          window.peloraProfilerEvent?.('3d-first-frame');
        },
        measurementsLoading: function() { return initialMeasurementsPending; },
        markerFrame: function() { markMapStartup('cesium-marker-frame'); window.peloraProfilerEvent?.('3d-marker-primitive-frame'); },
        diagnostics: window.peloraProfilerEvent,
        counter: window.peloraProfilerCount,
        moved: useSpatialViewport
      });
    } catch (error) {
      surface.remove();
      setBaseLayer(layer);
      throw error;
    }
    const handlers = map._handlers.filter(handler => handler.enabled());
    handlers.forEach(handler => handler.disable());
    pendingSpatialSurface = null;
    spatialMapSession = {surface, layer: null, view, flatSetView, handlers, viewport: null, retainedMarkers: new Map()};
    markMapStartup('cesium-initialized');
    window.peloraProfilerEvent?.('3d-scene-created');
    updateMapAttributionPrefix();
    map.setView = function(center, zoom, options) {
      const result = flatSetView.call(map, center, zoom, options);
      if (spatialMapSession) view.setView(map.getCenter(), map.getZoom());
      return result;
    };
    setBaseLayer(layer);
    if (pendingSharedCamera) {
      view.restoreCamera(pendingSharedCamera);
      trackViewHasSharedCamera = true;
      pendingSharedCamera = null;
    } else if (!fitInitialElevatedTrack(view)) {
      view.setView(map.getCenter(), map.getZoom());
    }
    if (isTrackView) {
      const keepCamera = function(event) {
        if (event.isTrusted) trackViewInitialHeightFitDone = true;
      };
      ['pointerdown', 'wheel', 'keydown'].forEach(function(eventName) {
        surface.addEventListener(eventName, keepCamera, {passive:true});
      });
    }
    useSpatialViewport(view.cameraView());
    transferMarkerGraphics();
    syncMarkerLayerVisibility(loadSpeedFilterState());
    if (doseMarkerCanvasRenderer && map.hasLayer(doseMarkerCanvasRenderer)) {
      map.removeLayer(doseMarkerCanvasRenderer);
      doseMarkerCanvasRenderer = null;
    }
    cancelDebouncedMarkerUpdate();
    updateMarkers(false);
  }).catch(function(error) {
    if (generation === spatialMapGeneration) spatialMapFailed(error);
  });
}

function updateMapAttributionPrefix() {
  if (!map.attributionControl) return;
  const projectCredit = '<a href="https://matveynator.github.io/chicha-isotope-map" target="_blank" rel="noopener noreferrer">chicha</a>';
  const leafletCredit = '<a href="https://leafletjs.com" target="_blank" rel="noopener noreferrer">Leaflet</a>';
  const cesiumCredit = '<a href="https://cesium.com/platform/cesiumjs/" target="_blank" rel="noopener noreferrer">Cesium</a>';
  const prefix = projectCredit + ' | ' + leafletCredit + (spatialMapSession ? ' | ' + cesiumCredit : '');
  map.attributionControl.setPrefix(prefix);
}

let dateSliderAssets;
let latestDateSliderRange;
function renderDateSliderRange(minTs, maxTs) {
  latestDateSliderRange = [minTs, maxTs];
  const requestedRange = latestDateSliderRange;
  if (!dateSliderAssets) {
    dateSliderAssets = Promise.all([
      loadMapAsset(window.peloraAssetBase + 'nouislider.min.css', 'link'),
      loadMapAsset(window.peloraAssetBase + 'nouislider.min.js', 'script'),
      loadMapAsset(window.peloraAssetBase + 'wNumb.min.js', 'script')
    ]);
  }
  dateSliderAssets.then(function() {
    if (latestDateSliderRange !== requestedRange) return;
    if (window.__initSliderOnce) {
      window.__initSliderOnce(minTs, maxTs);
      window.__initSliderOnce = null;
    }
    if (window.__syncDateSliders) window.__syncDateSliders(minTs, maxTs);
  }).catch(function(error) {
    console.warn('Date slider load failed:', error);
    if (window.__setDateSliderVisibility) window.__setDateSliderVisibility(false);
  });
}

function browserSupportsOSMVectorMap() {
  try {
    return !!(
      window.maplibregl &&
      typeof window.maplibregl.supported === 'function' &&
      window.maplibregl.supported() &&
      typeof L.maplibreGL === 'function'
    );
  } catch (supportError) {
    console.warn('OSM vector support check failed:', supportError);
    return false;
  }
}

// OSMBaseLayer keeps one stable Leaflet layer identity while its renderer changes.
L.OSMBaseLayer = L.Layer.extend({
  initialize: function(options) {
    L.setOptions(this, options);
    this._themeName = normalizeThemePreference(options && options.theme) || 'light';
    this._lightStyleURL = String(options && options.lightStyleURL || '').trim();
    this._darkStyleURL = String(options && options.darkStyleURL || '').trim();
    this._activeBaseRenderer = null;
    this._leafletMap = null;
    this._vectorStyleReady = false;
    this._usingRasterFallback = false;
  },

  onAdd: function(leafletMap) {
    this._leafletMap = leafletMap;
    const ownerLayer = this;
    if (!this._selectedStyleURL()) {
      this._showRasterFallback('vector style URL is empty');
      return;
    }
    const operation = loadOSMVectorAssets();
    this._vectorLoad = operation;
    operation.then(function() {
      if (ownerLayer._vectorLoad === operation && ownerLayer._leafletMap === leafletMap && !ownerLayer._activeBaseRenderer) {
        ownerLayer._showPreferredRenderer();
      }
    }).catch(function(error) {
      if (ownerLayer._leafletMap === leafletMap) ownerLayer._showRasterFallback(error.message);
    });
  },

  onRemove: function(leafletMap) {
    if (this._activeBaseRenderer && leafletMap.hasLayer(this._activeBaseRenderer)) {
      leafletMap.removeLayer(this._activeBaseRenderer);
    }
    this._activeBaseRenderer = null;
    this._leafletMap = null;
    this._vectorStyleReady = false;
    this._usingRasterFallback = false;
  },

  setTheme: function(themeName) {
    const normalizedThemeName = normalizeThemePreference(themeName) || 'light';
    if (this._themeName === normalizedThemeName) return;
    this._themeName = normalizedThemeName;

    if (!this._activeBaseRenderer || this._usingRasterFallback) return;
    const styleURL = this._selectedStyleURL();
    const maplibreMap = this._activeBaseRenderer.getMaplibreMap();
    if (!styleURL || !maplibreMap || typeof maplibreMap.setStyle !== 'function') {
      this._showRasterFallback('vector style URL is unavailable');
      return;
    }
    this._vectorStyleReady = false;
    try {
      maplibreMap.setStyle(styleURL);
    } catch (styleChangeError) {
      console.warn('OSM vector style change failed:', styleChangeError);
      this._showRasterFallback('vector style could not be changed');
    }
  },

  _selectedStyleURL: function() {
    return this._themeName === 'dark' ? this._darkStyleURL : this._lightStyleURL;
  },

  _showPreferredRenderer: function() {
    const styleURL = this._selectedStyleURL();
    if (!styleURL || !browserSupportsOSMVectorMap()) {
      this._showRasterFallback(styleURL ? 'WebGL is unavailable' : 'vector style URL is empty');
      return;
    }

    const ownerLayer = this;
    let vectorLayer;
    let maplibreMap;
    try {
      vectorLayer = L.maplibreGL({
        style: styleURL,
        pane: 'tilePane',
        attribution: osmAttributionHTML
      });
      this._activeBaseRenderer = vectorLayer;
      this._usingRasterFallback = false;
      this._vectorStyleReady = false;
      vectorLayer.addTo(this._leafletMap);
      maplibreMap = vectorLayer.getMaplibreMap();
    } catch (vectorStartError) {
      console.warn('OSM vector map start failed:', vectorStartError);
      if (vectorLayer && this._leafletMap.hasLayer(vectorLayer)) {
        this._leafletMap.removeLayer(vectorLayer);
      }
      this._activeBaseRenderer = null;
      this._showRasterFallback('vector renderer failed to start');
      return;
    }

    maplibreMap.on('style.load', function() {
      if (ownerLayer._activeBaseRenderer !== vectorLayer) return;
      ownerLayer._vectorStyleReady = true;
      updateInternetConnectivityState(true);
    });
    maplibreMap.on('error', function(mapErrorEvent) {
      if (ownerLayer._activeBaseRenderer !== vectorLayer) return;
      const mapError = mapErrorEvent && mapErrorEvent.error;
      console.warn('OSM vector map error:', mapError || mapErrorEvent);
      if (!ownerLayer._vectorStyleReady) {
        ownerLayer._showRasterFallback('vector style failed to load');
      } else if (!navigator.onLine) {
        updateInternetConnectivityState(false);
      }
    });
  },

  _showRasterFallback: function(reason) {
    if (!this._leafletMap || this._usingRasterFallback) return;
    if (reason) {
      console.warn('OSM vector map fallback:', reason);
    }
    if (this._activeBaseRenderer && this._leafletMap.hasLayer(this._activeBaseRenderer)) {
      this._leafletMap.removeLayer(this._activeBaseRenderer);
    }

    const ownerLayer = this;
    const rasterLayer = L.tileLayer(osmRasterTileURL, {
      maxZoom: 18,
      className: 'osm-raster-fallback-layer',
      attribution: osmAttributionHTML
    });
    rasterLayer.on('load', function() {
      if (ownerLayer._activeBaseRenderer === rasterLayer) {
        updateInternetConnectivityState(true);
      }
    });
    rasterLayer.on('tileerror', function() {
      if (ownerLayer._activeBaseRenderer === rasterLayer && !navigator.onLine) {
        updateInternetConnectivityState(false);
      }
    });
    this._activeBaseRenderer = rasterLayer;
    this._usingRasterFallback = true;
    rasterLayer.addTo(this._leafletMap);
  }
});

/* ---------------------------------------------------------------
 *  refreshDownloadLink() toggles the track download button.
 *  We compute the href lazily so the button is only active when a
 *  track is selected, keeping the default map uncluttered.
 * ---------------------------------------------------------------*/
function refreshDownloadLink() {
  var link = document.getElementById('downloadTrackLink');
  var box  = document.querySelector('.download-track-container');
  if (!link || !box) {
    syncMobileTrackDownloadButton(null);
    return;
  }
  if (currentTrackID) {
    // Encode IDs so hyphens and other safe characters keep round-tripping in URLs.
    var encodedTrackID = encodeURIComponent(currentTrackID);
    link.setAttribute('aria-label', translate('download_track_cim'));
    link.setAttribute('title', translate('download_track_cim'));
    if (window.desktopNativeUpload) {
      link.removeAttribute('href');
      link.removeAttribute('download');
      link.onclick = function (event) {
        event.preventDefault();
        downloadCurrentTrackNativeDesktop();
      };
    } else {
      link.href = '/api/track/' + encodedTrackID + '.json';
      link.setAttribute('download', currentTrackID + '.json');
      link.onclick = null;
    }
    box.style.display = 'block';
  } else {
    link.setAttribute('aria-label', translate('download_track_cim'));
    link.setAttribute('title', translate('download_track_cim'));
    link.href = '#';
    link.removeAttribute('download');
    link.onclick = null;
    box.style.display = 'none';
  }
  syncMobileTrackDownloadButton(link);
}

function syncMobileTrackDownloadButton(sourceLink) {
  var mobileDownloadButton = document.getElementById('mobileTrackDownloadButton');
  if (!mobileDownloadButton) {
    return;
  }
  mobileDownloadButton.disabled = !currentTrackID;
  mobileDownloadButton.setAttribute('aria-label', translate('download_track_cim'));
  mobileDownloadButton.setAttribute('title', translate('download_track_cim'));
  if (sourceLink && sourceLink.getAttribute('download')) {
    mobileDownloadButton.dataset.downloadFilename = sourceLink.getAttribute('download');
  } else {
    delete mobileDownloadButton.dataset.downloadFilename;
  }
}

function downloadCurrentTrackNativeDesktop() {
  if (!currentTrackID) {
    return;
  }
  var encodedTrackID = encodeURIComponent(currentTrackID);
  fetch('/desktop/download-track/' + encodedTrackID + '.json', { method: 'POST' })
    .then(function (response) {
      if (!response.ok) {
        throw new Error('desktop track download request failed');
      }
      return response.json();
    })
    .then(function (payload) {
      if (payload.status === 'cancelled') {
        return;
      }
      if (payload.status !== 'saved') {
        throw new Error('desktop track download returned unexpected status');
      }
    })
    .catch(function () {
      alert(translate('error_during_upload'));
    });
}

/* ---------------------------------------------------------------
 * Track view playback controls keep the single-track view engaging
 * without forcing the full dataset to render immediately.
 * ---------------------------------------------------------------*/
function setTrackViewPlaybackButtonState(state) {
  const isPlaying = state === 'playing' || shouldPreserveTrackViewAutoplayShareState();
  const labelKey = isPlaying ? 'date_slider_stop' : 'track_view_play';
  const iconText = isPlaying ? '⏸' : '▶';
  if (!trackViewPlaybackButton) {
    const mobileOnlyTrackPlaybackButton = document.getElementById('mobileTrackPlayButton');
    if (mobileOnlyTrackPlaybackButton) {
      mobileOnlyTrackPlaybackButton.classList.toggle('is-playing', isPlaying);
      mobileOnlyTrackPlaybackButton.setAttribute('aria-pressed', isPlaying ? 'true' : 'false');
      mobileOnlyTrackPlaybackButton.setAttribute('aria-label', translate(labelKey));
      const mobileOnlyIconNode = mobileOnlyTrackPlaybackButton.querySelector('span[aria-hidden="true"]');
      if (mobileOnlyIconNode) {
        mobileOnlyIconNode.textContent = iconText;
      }
    }
    syncTrackViewPlaybackShareState(isPlaying);
    return;
  }
  trackViewPlaybackButton.classList.toggle('is-playing', isPlaying);
  trackViewPlaybackButton.textContent = iconText;
  trackViewPlaybackButton.setAttribute('title', translate(labelKey));
  trackViewPlaybackButton.setAttribute('aria-label', translate(labelKey));
  trackViewPlaybackButton.setAttribute('aria-pressed', isPlaying ? 'true' : 'false');
  const mobileTrackPlaybackButton = document.getElementById('mobileTrackPlayButton');
  if (mobileTrackPlaybackButton) {
    mobileTrackPlaybackButton.classList.toggle('is-playing', isPlaying);
    mobileTrackPlaybackButton.setAttribute('aria-pressed', isPlaying ? 'true' : 'false');
    mobileTrackPlaybackButton.setAttribute('aria-label', translate(labelKey));
    const iconNode = mobileTrackPlaybackButton.querySelector('span[aria-hidden="true"]');
    if (iconNode) {
      iconNode.textContent = iconText;
    }
  }
  syncTrackViewPlaybackShareState(isPlaying);
}

function refreshTrackViewPlaybackControl() {
  if (!trackViewPlaybackContainer || !trackViewPlaybackButton) {
    return;
  }
  syncTrackViewDesktopActions();
  if (currentTrackID) {
    trackViewPlaybackContainer.style.display = 'flex';
    if (trackViewPlaybackActive) {
      setTrackViewPlaybackButtonState('playing');
    } else {
      setTrackViewPlaybackButtonState('stopped');
    }
  } else {
    trackViewPlaybackContainer.style.display = 'none';
  }
}

function shouldUseTrackViewDesktopActions() {
  if (!currentTrackID) {
    return false;
  }
  if (!window.matchMedia) {
    return true;
  }
  return window.matchMedia('(min-width: 768px)').matches;
}

function rememberTrackViewPlaybackLocation() {
  if (trackViewPlaybackOriginalLocation || !trackViewPlaybackContainer || !trackViewPlaybackContainer.parentNode) {
    return;
  }
  trackViewPlaybackOriginalLocation = {
    parentNode: trackViewPlaybackContainer.parentNode,
    nextSibling: trackViewPlaybackContainer.nextSibling,
  };
}

function restoreTrackViewPlaybackLocation() {
  if (!trackViewPlaybackOriginalLocation || !trackViewPlaybackContainer) {
    return;
  }
  const parentNode = trackViewPlaybackOriginalLocation.parentNode;
  if (!parentNode || trackViewPlaybackContainer.parentNode === parentNode) {
    return;
  }
  if (trackViewPlaybackOriginalLocation.nextSibling && trackViewPlaybackOriginalLocation.nextSibling.parentNode === parentNode) {
    parentNode.insertBefore(trackViewPlaybackContainer, trackViewPlaybackOriginalLocation.nextSibling);
  } else {
    parentNode.appendChild(trackViewPlaybackContainer);
  }
}

function syncTrackViewDesktopActions() {
  if (!trackViewPlaybackContainer) {
    return;
  }
  rememberTrackViewPlaybackLocation();
  const playbackSlot = document.getElementById('trackViewPlaybackSlot');
  if (shouldUseTrackViewDesktopActions() && playbackSlot) {
    if (trackViewPlaybackContainer.parentNode !== playbackSlot) {
      playbackSlot.appendChild(trackViewPlaybackContainer);
    }
    return;
  }
  restoreTrackViewPlaybackLocation();
}

// Track view playback control sits where the date slider play button lives.
function createTrackViewPlaybackControl() {
  if (!map) {
    return;
  }
  const TrackCtrl = L.Control.extend({
    onAdd() {
      const div = L.DomUtil.create('div', 'leaflet-control-layers track-playback-control');
      div.innerHTML = `
        <button id="trackPlaybackButton" class="slider-play-btn" type="button">
          ▶
        </button>
      `;
      L.DomEvent.disableClickPropagation(div);
      return div;
    }
  });
  const control = new TrackCtrl({ position: 'bottomleft' });
  control.addTo(map);
  trackViewPlaybackContainer = control.getContainer();
  rememberTrackViewPlaybackLocation();
  trackViewPlaybackButton = trackViewPlaybackContainer.querySelector('#trackPlaybackButton');
  if (trackViewPlaybackButton) {
    trackViewPlaybackButton.addEventListener('click', function () {
      toggleTrackViewPlayback();
    });
  }
  syncTrackViewDesktopActions();
  refreshTrackViewPlaybackControl();
}

function clearTrackViewPlaybackMarkers() {
  Object.keys(circleMarkers).forEach(function(key) {
    removeMarkerByKey(key);
  });
}

function renderTrackViewMarker(marker, zoomLevel, index) {
  const isLive = marker && marker.speed < 0;
  let rendered;
  if (isLive) {
    const nowSec = Date.now() / 1000;
    const icon = buildRealtimeIcon(marker, zoomLevel, nowSec);
    if (!icon) {
      return;
    }
    rendered = createMapRealtimeMarker([marker.lat, marker.lon], icon)
    .bindTooltip(() => getTooltipContent(marker), { direction:'top', className:'custom-tooltip', offset:[0,-8], interactive:true })
    .bindPopup(getPopupContent(marker), { className: 'live-marker-popup' });
  } else {
    rendered = createDoseMarkerWithContrastOutline(marker.lat, marker.lon, marker.doseRate, marker.speed, zoomLevel)
    .bindTooltip(() => getTooltipContent(marker), { direction:'top', className:'custom-tooltip track-marker-tooltip', offset:[0,-8], interactive:true });
    bindTrackMarkerPopup(rendered, marker);
  }

  rendered.doseRate = marker.doseRate;
  rendered.date = marker.date;
  rendered.isRealtime = isLive;
  rendered.sourceMarker = marker;
  const trackKey = marker.trackID || currentTrackID || 'track';
  const markerKey = marker.id || trackKey + ':' + marker.date + ':' + index;
  removeMarkerByKey(markerKey);
  rendered.markerKey = markerKey;
  circleMarkers[markerKey] = rendered;
  rendered.addTo(map);
  if (!isLive) {
    attachTrackMarkerHitTarget(rendered, marker, map);
  }
  if (trackViewPlaybackActive) {
    showPlaybackCalendarForMarker(marker);
  }
}

function compareTrackMarkersForLayerOrder(a, b) {
  const aDose = a && Number.isFinite(a.doseRate) ? a.doseRate : -Infinity;
  const bDose = b && Number.isFinite(b.doseRate) ? b.doseRate : -Infinity;
  if (aDose !== bDose) {
    return aDose - bDose;
  }
  const aDate = a && typeof a.date === 'number' ? a.date : 0;
  const bDate = b && typeof b.date === 'number' ? b.date : 0;
  return aDate - bDate;
}

function renderTrackViewSnapshot() {
  if (!map || !Array.isArray(trackViewMarkers)) {
    return;
  }
  clearTrackViewPlaybackMarkers();
  const zoom = map.getZoom();
  const measurements = trackViewMarkers;
  const displayMarkers = measurements.slice().sort(compareTrackMarkersForLayerOrder);
  const spatialSession = spatialMapSession;
  if (!spatialSession) {
    displayMarkers.forEach((marker, index) => renderTrackViewMarker(marker, zoom, index));
    return;
  }
  const generation = trackViewPlaybackGeneration;
  const loadToken = markerLoadToken;
  let index = 0;
  function renderSnapshotFrame() {
    if (measurements !== trackViewMarkers || spatialSession !== spatialMapSession || trackViewPlaybackActive ||
        generation !== trackViewPlaybackGeneration || loadToken !== markerLoadToken) return;
    const deadline = performance.now() + 4;
    while (index < displayMarkers.length) {
      renderTrackViewMarker(displayMarkers[index], zoom, index);
      index++;
      if (performance.now() >= deadline) break;
    }
    if (index < displayMarkers.length) requestAnimationFrame(renderSnapshotFrame);
  }
  requestAnimationFrame(renderSnapshotFrame);
}

function trackViewMarkerBounds(markers) {
  if (!Array.isArray(markers) || !markers.length) {
    return null;
  }
  let bounds = null;
  markers.forEach(function(marker) {
    if (!marker || typeof marker.lat !== 'number' || typeof marker.lon !== 'number') {
      return;
    }
    if (!Number.isFinite(marker.lat) || !Number.isFinite(marker.lon)) {
      return;
    }
    const latLng = L.latLng(marker.lat, marker.lon);
    bounds = bounds ? bounds.extend(latLng) : L.latLngBounds(latLng, latLng);
  });
  return bounds && bounds.isValid && bounds.isValid() ? bounds : null;
}

function fitInitialElevatedTrack(view) {
  const bounds = trackViewInitialSpatialBounds;
  if (!view || trackViewInitialHeightFitDone || !bounds || !(bounds.MaxAltitudeM > 0) ||
      ![bounds.West, bounds.East, bounds.MaxAltitudeM].every(Number.isFinite)) return false;
  trackViewInitialHeightFitDone = true;
  if (trackViewHasSharedCamera) return false;
  view.fitElevatedTrack(bounds);
  return true;
}

function fitTrackViewBoundsToScreen(bounds) {
  if (!map || !bounds) {
    return;
  }
  clearTrackViewReloadTimer();
  suppressTrackViewReloadFor(900);
  trackViewProgrammaticFitPending = true;
  const mapSize = map.getSize();
  const horizontalPadding = Math.max(1, Math.round(mapSize.x * 0.05));
  const verticalPadding = Math.max(1, Math.round(mapSize.y * 0.05));
  if (spatialMapSession && (trackViewHasSharedCamera || trackViewInitialHeightFitDone || trackViewInitialSpatialBounds?.MaxAltitudeM > 0)) {
    if (fitInitialElevatedTrack(spatialMapSession.view)) useSpatialViewport(spatialMapSession.view.cameraView());
  } else {
    map.fitBounds(bounds, {padding: [horizontalPadding, verticalPadding]});
  }
  trackViewInitialFitDone = true;
  setTimeout(function() {
    finishTrackViewProgrammaticMove();
  }, 250);
}

function finishTrackViewProgrammaticMove() {
  trackViewProgrammaticFitPending = false;
  suppressTrackViewReloadFor(650);
  clearTrackViewReloadTimer();
  maybeAutoplayTrackViewPlayback();
}

function fitTrackViewToFullTrack() {
  if (!map) {
    return;
  }
  const bounds = trackBounds || trackViewMarkerBounds(trackViewMarkers);
  if (!bounds) {
    return;
  }
  fitTrackViewBoundsToScreen(bounds);
  adjustMarkerRadius();
}

function shouldLimitTrackViewToViewport() {
  if (!isTrackView || !currentTrackID) {
    return false;
  }
  if (!window.matchMedia) {
    return false;
  }
  return window.matchMedia('(max-width: 767px)').matches;
}

function createMarkerOverlapPruner(map) {
  // Keep a small per-bucket history so only near-identical overlaps are pruned.
  const bucketSize = 12;
  const overlapBuckets = new Map();
  // 60% area overlap threshold keeps only heavy stacks while preserving nearby detail.
  const overlapThreshold = 0.6;
  const maxVisibleOverlapLayers = 2;

  function bucketKey(point) {
    return `${Math.floor(point.x / bucketSize)}:${Math.floor(point.y / bucketSize)}`;
  }

  function circleIntersectionArea(r1, r2, distance) {
    if (distance >= r1 + r2) return 0;
    if (distance <= Math.abs(r1 - r2)) return Math.PI * Math.min(r1, r2) * Math.min(r1, r2);
    const first = r1 * r1 * Math.acos((distance * distance + r1 * r1 - r2 * r2) / (2 * distance * r1));
    const second = r2 * r2 * Math.acos((distance * distance + r2 * r2 - r1 * r1) / (2 * distance * r2));
    const third = 0.5 * Math.sqrt(
      (-distance + r1 + r2) *
      (distance + r1 - r2) *
      (distance - r1 + r2) *
      (distance + r1 + r2)
    );
    return first + second - third;
  }

  function overlapRatio(a, b) {
    const dx = a.x - b.x;
    const dy = a.y - b.y;
    const distance = Math.sqrt(dx * dx + dy * dy);
    const areaA = Math.PI * a.r * a.r;
    const areaB = Math.PI * b.r * b.r;
    const minArea = Math.min(areaA, areaB);
    if (minArea <= 0) return 0;
    const intersection = circleIntersectionArea(a.r, b.r, distance);
    return intersection / minArea;
  }

  function lessImportantMarker(first, second) {
    const firstDose = Number.isFinite(first.doseRate) ? first.doseRate : -Infinity;
    const secondDose = Number.isFinite(second.doseRate) ? second.doseRate : -Infinity;
    if (firstDose !== secondDose) {
      return firstDose < secondDose;
    }
    return String(first.key) > String(second.key);
  }

  return function prune(markerKey, lat, lon, radius, doseRate) {
    if (!markerKey || typeof lat !== 'number' || typeof lon !== 'number') {
      return;
    }
    if (typeof radius !== 'number' || radius <= 0) {
      return;
    }
    const point = map.latLngToLayerPoint([lat, lon]);
    const entry = { key: markerKey, x: point.x, y: point.y, r: radius, doseRate: doseRate };
    const key = bucketKey(point);
    let stack = overlapBuckets.get(key);
    if (!stack) {
      stack = [];
      overlapBuckets.set(key, stack);
    }
    stack.push(entry);
    const overlaps = stack.filter(function(candidate) {
      return candidate !== entry && overlapRatio(candidate, entry) >= overlapThreshold;
    });
    if (overlaps.length < maxVisibleOverlapLayers) {
      return;
    }
    const candidates = overlaps.concat([entry]);
    let dropEntry = candidates[0];
    for (let index = 1; index < candidates.length; index += 1) {
      if (lessImportantMarker(candidates[index], dropEntry)) {
        dropEntry = candidates[index];
      }
    }
    removeMarkerByKey(dropEntry.key);
    overlapBuckets.set(key, stack.filter(function(candidate) {
      return candidate.key !== dropEntry.key;
    }));
  };
}

function trackViewDelay(ms) {
  return new Promise(function(resolve) {
    setTimeout(resolve, ms);
  });
}

function createTrackViewPlaybackState() {
  return {
    pointIndex: 0,
    generation: trackViewPlaybackGeneration,
  };
}

function normalizeTrackViewPlaybackMarker(marker) {
  if (!marker || typeof marker.lat !== 'number' || typeof marker.lon !== 'number') {
    return null;
  }
  if (typeof marker.doseRate !== 'number') {
    return null;
  }
  if (typeof marker.speed !== 'number' || !isFinite(marker.speed)) {
    marker.speed = 0;
  }
  return marker;
}

function trackViewMarkerIsVisibleOnScreen(marker) {
  if (!map || !marker || typeof marker.lat !== 'number' || typeof marker.lon !== 'number') {
    return false;
  }
  if (spatialMapSession && marker.transport === 'orbit') {
    return spatialMapSession.view.isOrbitalPlaybackPointVisible(marker);
  }
  const viewport = visibleMeasurementViewport();
  return Boolean(viewport && boundsContainPoint(viewport.bounds, marker.lat, marker.lon));
}

function createTrackViewPlaybackPlan(pointCount) {
  const slowestPointDelayMs = trackViewPlaybackConfig.slowestPointDelayMs;
  if (!Number.isFinite(pointCount) || pointCount <= 0) {
    return {
      mode: 'point-delay',
      pointDelayMs: slowestPointDelayMs,
      targetDurationMs: 0,
    };
  }
  const idealPointDelayMs = trackViewPlaybackConfig.targetDurationMs / pointCount;
  if (!Number.isFinite(idealPointDelayMs) || idealPointDelayMs >= slowestPointDelayMs) {
    return {
      mode: 'point-delay',
      pointDelayMs: slowestPointDelayMs,
      targetDurationMs: pointCount * slowestPointDelayMs,
    };
  }
  return {
    mode: 'timeline',
    pointDelayMs: idealPointDelayMs,
    targetDurationMs: trackViewPlaybackConfig.targetDurationMs,
  };
}

function trackViewPlaybackShouldContinue(state) {
  return trackViewPlaybackActive && state.generation === trackViewPlaybackGeneration;
}

async function playTrackViewPoints(state, points) {
  const playbackPlan = createTrackViewPlaybackPlan(points.length);
  if (playbackPlan.mode === 'timeline') {
    await playTrackViewPointsOnTimeline(state, points, playbackPlan);
    return;
  }
  await playTrackViewPointsWithPointDelay(state, points, playbackPlan);
}

async function playTrackViewPointsWithPointDelay(state, points, playbackPlan) {
  for (let i = state.pointIndex; i < points.length; i++) {
    if (!trackViewPlaybackShouldContinue(state)) return;
    renderTrackViewMarker(points[i], map.getZoom(), i);
    state.pointIndex = i + 1;
    await trackViewDelay(playbackPlan.pointDelayMs);
    if (!trackViewPlaybackShouldContinue(state)) return;
  }
}

function playTrackViewPointsOnTimeline(state, points, playbackPlan) {
  return new Promise(function(resolve) {
    const playbackStartedAt = performance.now();
    function renderTimelineFrame(frameTime) {
      if (!trackViewPlaybackShouldContinue(state)) {
        resolve();
        return;
      }
      const elapsedMs = Math.max(0, frameTime - playbackStartedAt);
      const expectedPointCount = Math.min(
        points.length,
        Math.max(state.pointIndex + 1, Math.ceil((elapsedMs / playbackPlan.targetDurationMs) * points.length))
      );
      const deadline = performance.now() + 4;
      while (state.pointIndex < expectedPointCount && trackViewPlaybackShouldContinue(state)) {
        renderTrackViewMarker(points[state.pointIndex], map.getZoom(), state.pointIndex);
        state.pointIndex += 1;
        if (spatialMapSession && performance.now() >= deadline) break;
      }
      if (state.pointIndex >= points.length || !trackViewPlaybackShouldContinue(state)) {
        resolve();
        return;
      }
      requestAnimationFrame(renderTimelineFrame);
    }
    requestAnimationFrame(renderTimelineFrame);
  });
}

function stopTrackViewPlayback(refreshMarkers) {
  if (!trackViewPlaybackActive) {
    return;
  }
  trackViewPlaybackActive = false;
  setTrackViewPlaybackButtonState('stopped');
  hidePlaybackCalendar();
  if (refreshMarkers) {
    renderTrackViewSnapshot();
  }
}

async function startTrackViewPlayback() {
  if (!currentTrackID) {
    return;
  }
  if (!Array.isArray(trackViewMarkers) || !trackViewMarkers.length) {
    return;
  }
  clearTrackViewReloadTimer();
  suppressTrackViewReloadFor(700);
  trackViewPlaybackGeneration += 1;
  trackViewPlaybackActive = true;
  setTrackViewPlaybackButtonState('playing');

  if (markerStreamSource) {
    markerStreamSource.close();
  }
  hidePlaybackCalendar();
  clearTrackViewPlaybackMarkers();

  trackViewPlaybackState = createTrackViewPlaybackState();
  const playbackGeneration = trackViewPlaybackState.generation;
  try {
    const sortedTrackMarkers = trackViewMarkers
      .map(normalizeTrackViewPlaybackMarker)
      .filter(Boolean)
      .sort(function(a, b) {
        const aDate = typeof a.date === 'number' ? a.date : 0;
        const bDate = typeof b.date === 'number' ? b.date : 0;
        return aDate - bDate;
      });
    const visibleTrackMarkers = sortedTrackMarkers.filter(trackViewMarkerIsVisibleOnScreen);
    const normalized = spatialMapSession || visibleTrackMarkers.length ? visibleTrackMarkers : sortedTrackMarkers;
    if (normalized.length) {
      showPlaybackCalendarForMarker(normalized[0]);
    }
    await playTrackViewPoints(trackViewPlaybackState, normalized);
  } catch (err) {
    console.warn('Track playback failed:', err);
  } finally {
    if (playbackGeneration === trackViewPlaybackGeneration) {
      stopTrackViewPlayback(true);
    }
  }
}

function toggleTrackViewPlayback() {
  if (trackViewAutoplayRequested && !trackViewAutoplayDone && !trackViewPlaybackActive) {
    trackViewAutoplayFromUrl = false;
    clearTrackViewAutoplayRetryTimer();
    trackViewAutoplayRequested = false;
    trackViewAutoplayDone = true;
    setTrackViewPlaybackButtonState('stopped');
    renderTrackViewSnapshot();
    return;
  }
  if (trackViewPlaybackActive) {
    trackViewAutoplayFromUrl = false;
    trackViewAutoplayRequested = false;
    trackViewAutoplayDone = true;
    clearTrackViewAutoplayRetryTimer();
    stopTrackViewPlayback(true);
    return;
  }
  if (!trackViewMarkersReady || !Array.isArray(trackViewMarkers) || !trackViewMarkers.length) {
    trackViewAutoplayFromUrl = false;
    clearTrackViewAutoplayRetryTimer();
    trackViewAutoplayRequested = true;
    trackViewAutoplayDone = false;
    setTrackViewPlaybackButtonState('playing');
    updateMarkers(true);
    return;
  }
  startTrackViewPlayback();
}

function resetTrackViewPlaybackForZoom() {
  if (!isTrackView || !currentTrackID) {
    return;
  }
  // Zooming changes the visible bounds, so clear state before re-streaming.
  const hadReadyMarkers = trackViewMarkersReady;
  const preserveUrlAutoplay = trackViewAutoplayFromUrl && trackViewAutoplayRequested && !trackViewAutoplayDone;
  trackViewPlaybackGeneration += 1;
  stopTrackViewPlayback(false);
  if (hadReadyMarkers && !preserveUrlAutoplay) {
    trackViewAutoplayRequested = false;
    trackViewAutoplayDone = true;
    trackViewAutoplayFromUrl = false;
    clearTrackViewAutoplayRetryTimer();
  }
  trackViewMarkers = [];
  trackViewMarkersReady = false;
  clearTrackViewPlaybackMarkers();
}

function maybeAutoplayTrackViewPlayback() {
  if (!trackViewAutoplayRequested || trackViewAutoplayDone) {
    return;
  }
  if (!currentTrackID || !map) {
    return;
  }
  if (trackViewPlaybackActive) {
    trackViewAutoplayDone = true;
    trackViewAutoplayFromUrl = false;
    trackViewAutoplayRequested = false;
    clearTrackViewAutoplayRetryTimer();
    return;
  }
  if (trackViewProgrammaticFitPending) {
    clearTrackViewAutoplayRetryTimer();
    trackViewAutoplayRetryTimer = setTimeout(function() {
      trackViewAutoplayRetryTimer = null;
      maybeAutoplayTrackViewPlayback();
    }, 320);
    return;
  }
  if (!Array.isArray(trackViewMarkers) || !trackViewMarkers.length) {
    return;
  }
  trackViewAutoplayDone = true;
  trackViewAutoplayFromUrl = false;
  trackViewAutoplayRequested = false;
  clearTrackViewAutoplayRetryTimer();
  startTrackViewPlayback();
}

// New controller to cancel previous request
var markerStreamSource = null;
let activeTrackDownloadKey = '';
var trackPlaybackActive = false;
var playbackMarkersRendered = false;
// Playback sharing flags keep URL state aligned with the active play button.
const initialTrackViewAutoplayRequestFromUrl = currentUrlRequestsTrackViewPlayback();
let playbackShareActive = initialTrackViewAutoplayRequestFromUrl;
// Autoplay flags capture URL intent and ensure we trigger playback only once.
let playbackAutoplayRequested = false;
let playbackAutoplayDone = false;
// Track view playback flags avoid auto-starting more than once per page load.
let trackViewAutoplayRequested = initialTrackViewAutoplayRequestFromUrl;
let trackViewAutoplayDone = false;
let trackViewAutoplayFromUrl = initialTrackViewAutoplayRequestFromUrl;
let trackViewAutoplayPendingShare = initialTrackViewAutoplayRequestFromUrl;
let trackViewAutoplayRetryTimer = null;
let trackViewPlaybackActive = false;
// Generation guards stop in-flight playback loops when a new viewport starts.
let trackViewPlaybackGeneration = 0;
const trackViewPlaybackConfig = {
  slowestPointDelayMs: 70,
  targetDurationMs: 30000,
};
let trackViewPlaybackButton = null;
let trackViewPlaybackContainer = null;
let trackViewPlaybackOriginalLocation = null;
let trackViewProgrammaticFitPending = false;
let trackViewInitialFitDone = false;
let trackViewInitialHeightFitDone = false;
let trackViewHasSharedCamera = false;
let trackViewInitialSpatialBounds = window.peloraInitialTrackBounds || null;
let trackViewMarkers = [];
let trackViewMarkersReady = false;
let trackViewReloadTimer = null;
let trackViewReloadSuppressedUntil = 0;
let playbackCalendarContainer = null;
let playbackCalendarSheet = null;
let playbackCalendarDateNode = null;
let playbackCalendarCurrentKey = '';
let playbackCalendarPulseTimer = null;

var liveHistoryCache = new Map();
let dateSliderWidthSyncBound = false;
let dateSliderWidthResizeObserver = null;

function syncDateSliderWidthToSpeedFilter() {
  const dateSliderBox = document.querySelector('.date-slider-box');
  if (!dateSliderBox) {
    return;
  }
  // The redesigned time control has its own responsive width instead of matching the speed card.
  dateSliderBox.style.width = '';
}

function watchDateSliderWidthToSpeedFilter() {
  if (dateSliderWidthSyncBound) {
    syncDateSliderWidthToSpeedFilter();
    return;
  }
  dateSliderWidthSyncBound = true;
  window.addEventListener('resize', syncDateSliderWidthToSpeedFilter);
  if (typeof ResizeObserver === 'function') {
    const speedFilterControl = document.querySelector('.speed-filter-control');
    if (speedFilterControl) {
      dateSliderWidthResizeObserver = new ResizeObserver(syncDateSliderWidthToSpeedFilter);
      dateSliderWidthResizeObserver.observe(speedFilterControl);
    }
  }
  syncDateSliderWidthToSpeedFilter();
}

function createPlaybackCalendarControl() {
  if (playbackCalendarContainer) {
    return;
  }
  const logoNode = document.getElementById('mapLogo');
  if (!logoNode) {
    return;
  }
  const div = document.createElement('div');
  div.className = 'playback-calendar-control';
  div.innerHTML = `
    <div class="playback-calendar" aria-live="polite" lang="${escapeHtml(currentAppLocale())}" dir="auto">
      <div class="playback-calendar-sheet">
        <span class="playback-calendar-icon" aria-hidden="true"></span>
        <span class="playback-calendar-date" dir="auto"></span>
      </div>
    </div>
  `;
  logoNode.appendChild(div);
  playbackCalendarContainer = div.querySelector('.playback-calendar');
  playbackCalendarSheet = div.querySelector('.playback-calendar-sheet');
  playbackCalendarDateNode = div.querySelector('.playback-calendar-date');
}

function setMapLogoPlaybackCalendarVisible(isVisible) {
  const logoNode = document.getElementById('mapLogo');
  if (!logoNode) {
    return;
  }
  logoNode.classList.toggle('is-showing-playback-calendar', !!isVisible);
}

function formatPlaybackCalendarDate(timestamp) {
  if (!isValidDateSliderTimestamp(timestamp)) {
    return null;
  }
  const date = new Date(timestamp * 1000);
  if (!Number.isFinite(date.getTime())) {
    return null;
  }
  const locale = currentAppLocale();
  let dateFormatter;
  try {
    dateFormatter = new Intl.DateTimeFormat([locale, 'en'], { calendar: 'gregory', month: 'short', year: 'numeric' });
  } catch (err) {
    dateFormatter = new Intl.DateTimeFormat(['en'], { calendar: 'gregory', month: 'short', year: 'numeric' });
  }
  const key = String(date.getUTCFullYear()) + '-' + String(date.getUTCMonth() + 1).padStart(2, '0');
  return {
    key: key,
    locale: locale,
    text: dateFormatter.format(date),
  };
}

function renderPlaybackCalendarDate(formattedDate) {
  if (!playbackCalendarDateNode || !formattedDate) {
    return;
  }
  if (playbackCalendarContainer && formattedDate.locale) {
    playbackCalendarContainer.setAttribute('lang', formattedDate.locale);
  }
  playbackCalendarDateNode.textContent = formattedDate.text;
}

function showPlaybackCalendarForMarker(marker) {
  if (!marker || !playbackCalendarContainer || !playbackCalendarSheet) {
    return;
  }
  const formattedDate = formatPlaybackCalendarDate(marker.date);
  if (!formattedDate) {
    return;
  }
  setMapLogoPlaybackCalendarVisible(true);
  playbackCalendarContainer.classList.add('is-visible');
  if (formattedDate.key === playbackCalendarCurrentKey) {
    return;
  }
  if (!playbackCalendarCurrentKey) {
    playbackCalendarCurrentKey = formattedDate.key;
    renderPlaybackCalendarDate(formattedDate);
    return;
  }
  playbackCalendarCurrentKey = formattedDate.key;
  if (playbackCalendarPulseTimer) {
    clearTimeout(playbackCalendarPulseTimer);
    playbackCalendarPulseTimer = null;
  }
  playbackCalendarSheet.classList.remove('is-flipping');
  void playbackCalendarSheet.offsetWidth;
  playbackCalendarSheet.classList.add('is-flipping');
  playbackCalendarPulseTimer = setTimeout(function() {
    renderPlaybackCalendarDate(formattedDate);
    playbackCalendarSheet.classList.remove('is-flipping');
    playbackCalendarPulseTimer = null;
  }, 180);
}

function hidePlaybackCalendar() {
  if (playbackCalendarPulseTimer) {
    clearTimeout(playbackCalendarPulseTimer);
    playbackCalendarPulseTimer = null;
  }
  playbackCalendarCurrentKey = '';
  if (playbackCalendarSheet) {
    playbackCalendarSheet.classList.remove('is-flipping');
  }
  if (playbackCalendarContainer) {
    playbackCalendarContainer.classList.remove('is-visible');
  }
  setMapLogoPlaybackCalendarVisible(false);
  if (playbackCalendarDateNode) {
    playbackCalendarDateNode.textContent = '';
  }
}


/**
 * Load previously saved speed-filter state from sessionStorage.
 * If nothing is stored yet, return defaults that reflect backend capabilities.
 * Fresh sessions show walking and driving only, unless the operator
 * explicitly opts in to live readings or a shared URL selects them.
 */
function loadSpeedFilterState() {
  // We derive defaults from the realtime flag so the UI matches backend capabilities.
  const base = { orbit: false, plane: false, car: true, ped: true };
  if (window.safecastRealtimeEnabled) {
    base.live = Boolean(window.safecastRealtimeDefault);
  }
  try {
    const raw = sessionStorage.getItem('speedFilterState');
    const st = raw ? JSON.parse(raw) : {};
    const merged = Object.assign({}, base, st);
    if (!window.safecastRealtimeEnabled) {
      delete merged.live;
    }
    return merged;
  } catch (e) {
    return base;
  }
}

// ---------- helpers for time-range state ------------------------
function normalizeDateRangeState(range) {
  if (!Array.isArray(range) || range.length !== 2) {
    return null;
  }
  const start = Number(range[0]);
  const end = Number(range[1]);
  if (!isFinite(start) || !isFinite(end)) {
    return null;
  }
  return start <= end ? [start, end] : [end, start];
}

function dateRangesMatch(firstRange, secondRange) {
  const first = normalizeDateRangeState(firstRange);
  const second = normalizeDateRangeState(secondRange);
  if (!first || !second) {
    return false;
  }
  return Math.abs(first[0] - second[0]) < 1 && Math.abs(first[1] - second[1]) < 1;
}

function loadDateRangeState() {
  try { return normalizeDateRangeState(JSON.parse(sessionStorage.getItem('dateRangeState'))); }
  catch(e){ return null; }
}
function saveDateRangeState(st) {
  const range = normalizeDateRangeState(st);
  if (!range) {
    clearDateRangeState();
    return;
  }
  sessionStorage.setItem('dateRangeState', JSON.stringify(range));
}
function clearDateRangeState() {
  sessionStorage.removeItem('dateRangeState');
}
function setCurrentDateFullRange(range) {
  currentDateFullRange = normalizeDateRangeState(range);
}
function isValidDateSliderTimestamp(timestamp) {
  return Number.isFinite(timestamp) && timestamp > 0;
}
function normalizeDateSliderRange(minTs, maxTs) {
  if (!isValidDateSliderTimestamp(minTs) || !isValidDateSliderTimestamp(maxTs)) {
    return null;
  }
  if (maxTs > minTs) {
    return [minTs, maxTs];
  }
  return [minTs - 1, maxTs + 1];
}
function loadCustomDateRangeState(defaultRange) {
  const savedRange = loadDateRangeState();
  if (!savedRange) {
    return null;
  }
  const effectiveDefaultRange = normalizeDateRangeState(defaultRange) || currentDateFullRange;
  if (effectiveDefaultRange && dateRangesMatch(savedRange, effectiveDefaultRange)) {
    return null;
  }
  return savedRange;
}
function saveCustomDateRangeState(range, defaultRange) {
  if (dateRangesMatch(range, defaultRange || currentDateFullRange)) {
    clearDateRangeState();
    return;
  }
  saveDateRangeState(range);
}
// Remember the slider mode so shared URLs can restore the same range selector.
function loadDateRangeMode() {
  const mode = sessionStorage.getItem('dateRangeMode');
  return mode === 'year' || mode === 'month' ? mode : '';
}
function saveDateRangeMode(mode) {
  if (mode === 'year' || mode === 'month') {
    sessionStorage.setItem('dateRangeMode', mode);
  }
}

function formatSliderYear(year) {
  try {
    return new Intl.NumberFormat([currentAppLocale(), 'en'], { useGrouping: false }).format(Number(year));
  } catch (err) {
    return String(year);
  }
}

/**
 * Return a localized "Month YYYY" string for the application language.
 */
function tsToNiceStr(ts){
  const date = new Date(ts * 1000);
  try {
    return new Intl.DateTimeFormat([currentAppLocale(), 'en'], {
      calendar: 'gregory',
      month: 'short',
      year: 'numeric'
    }).format(date);
  } catch (err) {
    return date.toLocaleDateString('en', { month: 'short', year: 'numeric' });
  }
}


// absolute month difference between two unix timestamps
function monthsApart(ts0, ts1){
  const d0 = new Date(ts0 * 1000);
  const d1 = new Date(ts1 * 1000);
  return Math.abs((d1.getFullYear() - d0.getFullYear()) * 12 +
    (d1.getMonth()     - d0.getMonth()));
}

/**
 * Persist current speed-filter state into sessionStorage
 * so the user’s choice is remembered for the whole session.
 */
function saveSpeedFilterState(state) {
  // Persist only supported options so stale realtime toggles do not leak between sessions.
  const toSave = Object.assign({}, state);
  if (!window.safecastRealtimeEnabled) {
    delete toSave.live;
  }
  sessionStorage.setItem('speedFilterState', JSON.stringify(toSave));
}

/**
 * Attach a lightweight tooltip to a control so every hint shares one theme-aware renderer.
 * We return show/hide/destroy handlers to let callers reuse a single tooltip while controls collapse.
 */
function attachControlTooltip(target, options) {
  if (!target) {
    return {
      hide: function noopHide() {},
      destroy: function noopDestroy() {},
    };
  }

  const opts = Object.assign({
    placement: 'top',
    html: false,
    maxWidth: 280,
    offset: 10,
    showDelay: 0,
    shouldShow: null,
  }, options || {});

  let tooltipEl = null;
  let tooltipShowTimer = null;

  function resolveContent() {
    const content = typeof opts.content === 'function' ? opts.content() : opts.content;
    return content || '';
  }

  function positionTooltip() {
    if (!tooltipEl || !target) {
      return;
    }
    const rect = target.getBoundingClientRect();
    if (rect.width === 0 && rect.height === 0) {
      return;
    }
    const tipRect = tooltipEl.getBoundingClientRect();
    const margin = Number(opts.offset) || 10;
    let left = rect.left + (rect.width / 2) - (tipRect.width / 2);
    let top = rect.top - tipRect.height - margin;

    const placement = typeof opts.placement === 'function' ? opts.placement() : opts.placement;
    switch (placement) {
      case 'bottom':
        top = rect.bottom + margin;
        left = rect.left + (rect.width / 2) - (tipRect.width / 2);
        break;
      case 'left':
        left = rect.left - tipRect.width - margin;
        top = rect.top + (rect.height / 2) - (tipRect.height / 2);
        break;
      case 'right':
        left = rect.right + margin;
        top = rect.top + (rect.height / 2) - (tipRect.height / 2);
        break;
      default:
        // keep default top placement
        break;
    }

    const viewportPadding = 8;
    left = Math.max(viewportPadding, Math.min(left, window.innerWidth - tipRect.width - viewportPadding));
    top = Math.max(viewportPadding, Math.min(top, window.innerHeight - tipRect.height - viewportPadding));
    tooltipEl.style.left = left + 'px';
    tooltipEl.style.top = top + 'px';
  }

  function showTooltip() {
    if (!target || !target.isConnected) {
      return;
    }
    const rects = target.getClientRects();
    if (!rects || rects.length === 0) {
      return;
    }
    // Allow callers to suppress tooltips during modal states like playback.
    if (typeof opts.shouldShow === 'function' && !opts.shouldShow()) {
      return;
    }
    const content = resolveContent();
    if (!content) {
      return;
    }
    if (tooltipEl) {
      if (opts.html) {
        tooltipEl.innerHTML = content;
      } else {
        tooltipEl.textContent = content;
      }
      positionTooltip();
      return;
    }
    tooltipEl = document.createElement('div');
    tooltipEl.className = 'control-tooltip';
    tooltipEl.setAttribute('role', 'tooltip');
    const maxWidth = typeof opts.maxWidth === 'number' ? opts.maxWidth + 'px' : opts.maxWidth;
    tooltipEl.style.maxWidth = maxWidth;
    if (opts.html) {
      tooltipEl.innerHTML = content;
    } else {
      tooltipEl.textContent = content;
    }
    document.body.appendChild(tooltipEl);
    positionTooltip();
    window.addEventListener('scroll', positionTooltip, true);
    window.addEventListener('resize', positionTooltip);
    target.addEventListener('transitionend', positionTooltip);
    const revealTooltip = function () {
      if (tooltipEl) {
        positionTooltip();
        tooltipEl.classList.add('control-tooltip--visible');
      }
    };
    if (Number(opts.showDelay) > 0) {
      tooltipShowTimer = setTimeout(revealTooltip, Number(opts.showDelay));
    } else {
      requestAnimationFrame(revealTooltip);
    }
    setTimeout(positionTooltip, 220);
  }

  function hideTooltip() {
    if (tooltipShowTimer) {
      clearTimeout(tooltipShowTimer);
      tooltipShowTimer = null;
    }
    if (!tooltipEl) {
      return;
    }
    window.removeEventListener('scroll', positionTooltip, true);
    window.removeEventListener('resize', positionTooltip);
    target.removeEventListener('transitionend', positionTooltip);
    const el = tooltipEl;
    tooltipEl = null;
    el.classList.remove('control-tooltip--visible');
    setTimeout(function () {
      if (el.parentNode) {
        el.parentNode.removeChild(el);
      }
    }, 150);
  }

  function destroyTooltip() {
    hideTooltip();
    target.removeEventListener('mouseenter', showTooltip);
    target.removeEventListener('mouseleave', hideTooltip);
    target.removeEventListener('focus', showTooltip);
    target.removeEventListener('blur', hideTooltip);
    target.removeEventListener('keydown', onKeyDown);
  }

  function onKeyDown(ev) {
    if (ev.key === 'Escape') {
      hideTooltip();
    }
  }

  target.addEventListener('mouseenter', showTooltip);
  target.addEventListener('mouseleave', hideTooltip);
  target.addEventListener('focus', showTooltip);
  target.addEventListener('blur', hideTooltip);
  target.addEventListener('keydown', onKeyDown);

  return {
    show: showTooltip,
    hide: hideTooltip,
    destroy: destroyTooltip,
  };
}

function initializeMobileControlDock() {
  const dock = document.getElementById('mobileControlDock');
  if (!dock) {
    return;
  }
  const rootNode = document.documentElement;
  const dockPanel = dock.querySelector('.mobile-dock-panel');
  if (!dockPanel) {
    return;
  }
  const buttons = Array.from(dock.querySelectorAll('[data-mobile-panel]'));
  const playbackButton = dock.querySelector('[data-mobile-action="playback"]');
  const trackActionButtons = Array.from(dock.querySelectorAll('[data-mobile-track-action]'));
  const mobileQuery = window.matchMedia('(max-width: 767px)');
  const dockedControlRecords = new Map();

  function ensureMobileSettingsLinks() {
    let linksNode = document.getElementById('mobileSettingsLinks');
    if (linksNode) {
      return linksNode;
    }
    linksNode = document.createElement('div');
    linksNode.id = 'mobileSettingsLinks';
    linksNode.className = 'mobile-settings-links';
    [
      { info: 'api', label: 'API/MCP' },
      { info: 'legal', labelKey: 'attr_legal' },
      { info: 'sources', labelKey: 'attr_sources' },
      { info: 'license', labelKey: 'attr_license' },
      { href: 'https://matveynator.github.io/chicha-isotope-map', label: 'GitHub' }
    ].forEach(function(linkSpec) {
      const linkNode = document.createElement('a');
      linkNode.href = linkSpec.href || '#';
      linkNode.className = 'mobile-settings-link';
      if (linkSpec.info) {
        linkNode.classList.add('attr-link');
        linkNode.dataset.info = linkSpec.info;
      }
      if (linkSpec.href) {
        linkNode.target = '_blank';
        linkNode.rel = 'noopener noreferrer';
      }
      linkNode.textContent = linkSpec.label || translate(linkSpec.labelKey);
      linksNode.appendChild(linkNode);
    });
    return linksNode;
  }

  function ensureMobileLegendToggleButton() {
    let buttonNode = document.getElementById('mobileLegendToggleButton');
    if (buttonNode) {
      renderLegendSchemeControls();
      return buttonNode;
    }
    buttonNode = document.createElement('button');
    buttonNode.id = 'mobileLegendToggleButton';
    buttonNode.className = 'mobile-settings-link mobile-legend-toggle-button';
    buttonNode.type = 'button';
    buttonNode.setAttribute('aria-label', 'Toggle legend color scheme');
    buttonNode.innerHTML = '<span data-legend-toggle-label>' + escapeHtml(legendToggleText(currentLegendScheme)) + '</span>';
    buttonNode.addEventListener('click', function(event) {
      event.preventDefault();
      stepLegendScheme(1);
    });
    return buttonNode;
  }

  function findMobilePanelNodes(panelName) {
    if (panelName === 'layers') {
      const speedFilterNode = document.querySelector('.speed-filter-control');
      const layerNode = Array.from(document.querySelectorAll('.leaflet-control-layers:not(.speed-filter-control):not(.date-slider-box):not(.track-playback-control)')).slice(0, 1)[0] || null;
      return [speedFilterNode, layerNode].filter(function(controlNode) { return Boolean(controlNode); });
    }
    if (panelName === 'time') {
      const dateSliderNode = document.querySelector('.date-slider-box');
      return dateSliderNode ? [dateSliderNode] : [];
    }
    if (panelName === 'settings') {
      const settingsNodes = ['themeToggle']
        .map(function(elementID) { return document.getElementById(elementID); })
        .filter(function(elementNode) { return Boolean(elementNode); });
      settingsNodes.push(ensureMobileLegendToggleButton());
      settingsNodes.push(ensureMobileSettingsLinks());
      return settingsNodes;
    }
    return [];
  }

  function rememberDockedControlLocation(controlNode) {
    if (dockedControlRecords.has(controlNode)) {
      return;
    }
    dockedControlRecords.set(controlNode, {
      parentNode: controlNode.parentNode,
      nextSibling: controlNode.nextSibling,
    });
  }

  function restoreDockedControls() {
    Array.from(dockPanel.children).forEach(function(controlNode) {
      const controlRecord = dockedControlRecords.get(controlNode);
      controlNode.classList.remove('is-in-mobile-dock');
      if (controlRecord && controlRecord.parentNode) {
        if (controlRecord.nextSibling && controlRecord.nextSibling.parentNode === controlRecord.parentNode) {
          controlRecord.parentNode.insertBefore(controlNode, controlRecord.nextSibling);
        } else {
          controlRecord.parentNode.appendChild(controlNode);
        }
      }
      dockedControlRecords.delete(controlNode);
    });
  }

  function syncDockedControlLayout(activePanel) {
    if (activePanel === 'time') {
      if (typeof syncDateSliderWidthToSpeedFilter === 'function') {
        syncDateSliderWidthToSpeedFilter();
      }
      const dateSliderNode = document.getElementById('dateSlider');
      const yearSliderNode = document.getElementById('yearSlider');
      if (dateSliderNode && dateSliderNode.noUiSlider) {
        dateSliderNode.noUiSlider.updateOptions({}, false);
      }
      if (yearSliderNode && yearSliderNode.noUiSlider) {
        yearSliderNode.noUiSlider.updateOptions({}, false);
      }
    }
  }

  function moveControlsIntoDockPanel(activePanel, retryAllowed) {
    restoreDockedControls();
    dockPanel.replaceChildren();
    if (!activePanel || !mobileQuery.matches) {
      return;
    }
    const panelNodes = findMobilePanelNodes(activePanel);
    if (!panelNodes.length) {
      if (retryAllowed) {
        requestAnimationFrame(function() {
          if ((rootNode.getAttribute('data-mobile-panel') || '') === activePanel) {
            moveControlsIntoDockPanel(activePanel, false);
          }
        });
      }
      return;
    }
    panelNodes.forEach(function(controlNode) {
      rememberDockedControlLocation(controlNode);
      controlNode.classList.add('is-in-mobile-dock');
      dockPanel.appendChild(controlNode);
    });
    syncDockedControlLayout(activePanel);
    requestAnimationFrame(function() {
      if ((rootNode.getAttribute('data-mobile-panel') || '') === activePanel) {
        syncDockedControlLayout(activePanel);
      }
    });
  }

  function setActivePanel(nextPanel) {
    const currentPanel = rootNode.getAttribute('data-mobile-panel') || '';
    const activePanel = currentPanel === nextPanel ? '' : nextPanel;
    if (activePanel) {
      rootNode.setAttribute('data-mobile-panel', activePanel);
    } else {
      rootNode.removeAttribute('data-mobile-panel');
    }
    buttons.forEach(function(button) {
      const isActive = button.getAttribute('data-mobile-panel') === activePanel;
      button.setAttribute('aria-expanded', isActive ? 'true' : 'false');
    });
    moveControlsIntoDockPanel(activePanel, true);
  }

  buttons.forEach(function(button) {
    button.addEventListener('click', function() {
      if (!mobileQuery.matches) {
        return;
      }
      setActivePanel(button.getAttribute('data-mobile-panel') || '');
    });
  });

  if (playbackButton) {
    playbackButton.addEventListener('click', function() {
      if (!mobileQuery.matches) {
        return;
      }
      setActivePanel('');
      if (trackPlaybackActive || playbackMarkersRendered) {
        if (typeof window.__stopMapPlayback === 'function') {
          window.__stopMapPlayback(true);
        }
        return;
      }
      if (typeof window.__toggleMapPlayback === 'function') {
        window.__toggleMapPlayback();
      }
    });
  }

  trackActionButtons.forEach(function(button) {
    button.addEventListener('click', function(event) {
      if (!mobileQuery.matches || !currentTrackID) {
        return;
      }
      event.preventDefault();
      setActivePanel('');
      const actionName = button.getAttribute('data-mobile-track-action') || '';
      if (actionName === 'back') {
        const backToAllButton = document.getElementById('backToAllButton');
        if (backToAllButton) {
          backToAllButton.click();
        }
        return;
      }
      if (actionName === 'play') {
        toggleTrackViewPlayback();
        return;
      }
      if (actionName === 'download') {
        const downloadTrackLink = document.getElementById('downloadTrackLink');
        if (downloadTrackLink) {
          downloadTrackLink.click();
        }
      }
    });
  });

  document.addEventListener('keydown', function(event) {
    if (event.key === 'Escape') {
      setActivePanel('');
    }
  });

  function handleMobileQueryChange(event) {
    if (!event.matches) {
      setActivePanel('');
    }
  }

  if (typeof mobileQuery.addEventListener === 'function') {
    mobileQuery.addEventListener('change', handleMobileQueryChange);
  } else if (typeof mobileQuery.addListener === 'function') {
    mobileQuery.addListener(handleMobileQueryChange);
  }
}

function refreshMapControlSelectedStates() {
  document.querySelectorAll('.leaflet-control-layers-base label').forEach(function(label) {
    const input = label.querySelector('input');
    label.classList.toggle('is-selected', Boolean(input && input.checked));
  });

  document.querySelectorAll('.speed-filter-row').forEach(function(row) {
    const input = row.querySelector('input[type=checkbox]');
    row.classList.toggle('is-selected', Boolean(input && input.checked));
  });
}

function currentNewIconThemeName() {
  return document.documentElement.dataset.theme === 'dark' ? 'night' : 'day';
}

function newIconPath(iconName, themeName) {
  return window.peloraAssetBase + 'new-icons/' + (themeName || currentNewIconThemeName()) + '/' + iconName + '.png';
}

function refreshThemedNewIcons() {
  const themeName = currentNewIconThemeName();
  document.querySelectorAll('[data-new-icon]').forEach(function(iconImage) {
    const iconName = iconImage.getAttribute('data-new-icon');
    if (iconName) {
      iconImage.src = newIconPath(iconName, themeName);
    }
  });

  document.querySelectorAll('[data-theme-icon]').forEach(function(iconImage) {
    const iconKind = iconImage.getAttribute('data-theme-icon');
    if (iconKind === 'day') {
      iconImage.src = newIconPath(document.documentElement.dataset.theme === 'dark' ? 'day_off' : 'day_on', themeName);
    } else if (iconKind === 'night') {
      iconImage.src = newIconPath(document.documentElement.dataset.theme === 'dark' ? 'night_on' : 'night_off', themeName);
    } else if (iconKind === 'download') {
      iconImage.src = window.peloraAssetBase + 'new-icons/' + themeName + '/download-' + themeName + '.png';
    } else if (iconKind === 'back') {
      const backThemeSuffix = themeName === 'night' ? 'night-white' : 'day-black';
      iconImage.src = window.peloraAssetBase + 'new-icons/' + themeName + '/back-' + backThemeSuffix + '-transparent.png';
    }
  });

  if (typeof refreshBaseLayerToggleIcon === 'function') {
    refreshBaseLayerToggleIcon();
  }
}

const desktopAdminStorageKey = 'desktop-admin-settings-v1';
const desktopAdminSetupDoneKey = 'desktop-admin-setup-done-v1';

function createDesktopAdminDefaultModel() {
  return {
    autoImportWeeklyArchive: true,
    importSourcesSafecast: true,
    importSourcesAtomFast: true,
    realtimeUpdatesEnabled: true,
    weeklyArchiveURL: 'https://pelora.org/api/json/weekly.tgz',
    dbPath: '',
    dbSizeGB: 0,
    importStatusLine: '',
  };
}

function loadDesktopAdminModel() {
  const fallbackModel = createDesktopAdminDefaultModel();
  try {
    const rawModel = localStorage.getItem(desktopAdminStorageKey);
    if (!rawModel) {
      return fallbackModel;
    }
    const parsedModel = JSON.parse(rawModel);
    return Object.assign({}, fallbackModel, parsedModel);
  } catch (error) {
    console.warn('desktop admin model restore failed:', error);
    return fallbackModel;
  }
}

function saveDesktopAdminModel(adminModel) {
  localStorage.setItem(desktopAdminStorageKey, JSON.stringify(adminModel));
}

function renderDesktopAdminPanel(adminModel) {
  const panelNode = document.getElementById('desktopAdminPanel');
  if (!panelNode) return;
  const databasePathText = (adminModel.dbPath || '').trim();
  const databaseSizeText = Number.isFinite(Number(adminModel.dbSizeGB))
    ? `${Number(adminModel.dbSizeGB).toFixed(2)} GB`
    : '—';
  panelNode.innerHTML = `
    <h3>${translate('desktop_admin_panel_title')}</h3>
    <div class="desktop-admin-row">
      <label for="desktopAdminDBPath">${translate('desktop_admin_option_db_path')}</label><br>
      <input id="desktopAdminDBPath" type="text" style="width:100%; box-sizing:border-box;" value="${escapeHtml(databasePathText)}" placeholder="/path/to/chicha-isotope-map.db">
    </div>
    <div class="desktop-admin-row"><strong>${translate('desktop_admin_option_db_size')}:</strong> <span id="desktopDbSizeValue">${databaseSizeText}</span></div>
    <div class="desktop-admin-row"><label><input id="desktopAdminAutoImport" type="checkbox" ${adminModel.autoImportWeeklyArchive ? 'checked' : ''}> ${translate('desktop_admin_option_auto_import')}</label></div>
    <div class="desktop-admin-row"><label><input id="desktopAdminSourceSafecast" type="checkbox" ${adminModel.importSourcesSafecast ? 'checked' : ''}> ${translate('desktop_admin_option_source_safecast')}</label></div>
    <div class="desktop-admin-row"><label><input id="desktopAdminSourceAtomFast" type="checkbox" ${adminModel.importSourcesAtomFast ? 'checked' : ''}> ${translate('desktop_admin_option_source_atomfast')}</label></div>
    <div class="desktop-admin-row"><label><input id="desktopAdminRealtimeUpdates" type="checkbox" ${adminModel.realtimeUpdatesEnabled ? 'checked' : ''}> ${translate('desktop_admin_option_realtime_updates')}</label></div>
    <div class="desktop-admin-row" style="opacity:0.8;">${adminModel.importStatusLine || ''}</div>
    <div class="desktop-admin-actions">
      <button id="desktopAdminApplyButton" class="desktop-admin-btn" type="button">${translate('desktop_admin_apply')}</button>
    </div>
  `;
}

function collectDesktopAdminModelFromPanel() {
  const currentModel = createDesktopAdminDefaultModel();
  currentModel.dbPath = (document.getElementById('desktopAdminDBPath')?.value || '').trim();
  currentModel.autoImportWeeklyArchive = !!document.getElementById('desktopAdminAutoImport')?.checked;
  currentModel.importSourcesSafecast = !!document.getElementById('desktopAdminSourceSafecast')?.checked;
  currentModel.importSourcesAtomFast = !!document.getElementById('desktopAdminSourceAtomFast')?.checked;
  currentModel.realtimeUpdatesEnabled = !!document.getElementById('desktopAdminRealtimeUpdates')?.checked;
  currentModel.weeklyArchiveURL = 'https://pelora.org/api/json/weekly.tgz';
  return currentModel;
}

function applyDesktopAdminRuntimeFlags(adminModel) {
  window.safecastRealtimeEnabled = !!adminModel.realtimeUpdatesEnabled;
}

async function triggerDesktopBootstrapImportIfEnabled(adminModel) {
  try {
    await fetch('/desktop/admin/bootstrap-import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        enableHistoricalImport: adminModel.autoImportWeeklyArchive,
        enableSafecastImport: adminModel.importSourcesSafecast,
        enableAtomFastImport: adminModel.importSourcesAtomFast,
        enableRealtimeUpdates: adminModel.realtimeUpdatesEnabled,
      }),
    });
  } catch (error) {
    console.warn('desktop bootstrap import request failed:', error);
  }
}

async function fetchDesktopServerSettings() {
  const response = await fetch('/desktop/admin/settings', { method: 'GET' });
  if (!response.ok) {
    throw new Error('desktop settings request failed');
  }
  return response.json();
}

async function saveDesktopServerSettings(adminModel) {
  const response = await fetch('/desktop/admin/settings', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      dbPath: (adminModel.dbPath || '').trim(),
      enableHistoricalImport: adminModel.autoImportWeeklyArchive,
      enableSafecastImport: adminModel.importSourcesSafecast,
      enableAtomFastImport: adminModel.importSourcesAtomFast,
      enableRealtimeUpdates: adminModel.realtimeUpdatesEnabled,
    }),
  });
  if (!response.ok) {
    throw new Error('desktop settings save failed');
  }
}

function renderDesktopStatusLine(statusText) {
  const statusLineNode = document.getElementById('desktopStatusLine');
  if (!statusLineNode) return;
  desktopRuntimeStatusLine = (statusText || '').trim();
  // Keep legacy node hidden because status is now merged into cache status line.
  statusLineNode.style.display = 'none';
  statusLineNode.textContent = statusText;
  renderOfflineCacheStatus();
}

async function refreshDesktopStatusLine() {
  const statusLineNode = document.getElementById('desktopStatusLine');
  if (!statusLineNode) return;
  try {
    const statusResponse = await fetch('/desktop/admin/status', { method: 'GET' });
    if (!statusResponse.ok) return;
    const statusPayload = await statusResponse.json();
    const line = `${statusPayload.line || ''}`;
    if (typeof statusPayload.dbSizeGB !== 'undefined') {
      const cachedModel = loadDesktopAdminModel();
      cachedModel.dbSizeGB = Number(statusPayload.dbSizeGB) || 0;
      saveDesktopAdminModel(cachedModel);
      const sizeNode = document.getElementById('desktopDbSizeValue');
      if (sizeNode) {
        sizeNode.textContent = `${cachedModel.dbSizeGB.toFixed(2)} GB`;
      }
    }
    renderDesktopStatusLine(line);
  } catch (error) {
    console.warn('desktop status request failed:', error);
  }
}

function initializeDesktopAdminUI() {
  if (!window.desktopWebViewMode) return;

  const toggleButton = document.getElementById('desktopAdminToggle');
  const panelNode = document.getElementById('desktopAdminPanel');
  const setupOverlayNode = document.getElementById('desktopAdminSetupOverlay');
  const setupCardNode = document.getElementById('desktopAdminSetupCard');
  if (!toggleButton || !panelNode || !setupOverlayNode || !setupCardNode) return;

  let adminModel = loadDesktopAdminModel();
  applyDesktopAdminRuntimeFlags(adminModel);
  renderDesktopAdminPanel(adminModel);
  toggleButton.style.display = 'inline-flex';
  refreshDesktopStatusLine();
  setInterval(refreshDesktopStatusLine, 5000);

  const applyPanelModel = async function () {
    adminModel = collectDesktopAdminModelFromPanel();
    await saveDesktopServerSettings(adminModel);
    saveDesktopAdminModel(adminModel);
    applyDesktopAdminRuntimeFlags(adminModel);
    renderDesktopAdminPanel(adminModel);
    bindPanelApplyButton();
    setTimeout(function () { window.location.reload(); }, 120);
  };

  const bindPanelApplyButton = function () {
    const applyButton = document.getElementById('desktopAdminApplyButton');
    if (!applyButton) return;
    applyButton.addEventListener('click', async function () {
      await applyPanelModel();
      triggerDesktopBootstrapImportIfEnabled(adminModel);
    });
  };
  bindPanelApplyButton();

  toggleButton.addEventListener('click', function () {
    panelNode.style.display = panelNode.style.display === 'block' ? 'none' : 'block';
  });

  const setupCompleted = localStorage.getItem(desktopAdminSetupDoneKey) === '1';
  fetchDesktopServerSettings().then(function (serverSettings) {
    adminModel.autoImportWeeklyArchive = !!serverSettings.enableHistoricalImport;
    adminModel.importSourcesSafecast = !!serverSettings.enableSafecastImport;
    adminModel.importSourcesAtomFast = !!serverSettings.enableAtomFastImport;
    adminModel.realtimeUpdatesEnabled = !!serverSettings.enableRealtimeUpdates;
    adminModel.dbPath = (serverSettings.dbPath || '').trim();
    adminModel.dbSizeGB = Number(serverSettings.dbSizeGB) || 0;
    adminModel.importStatusLine = (serverSettings.importStatus || '').trim();
    saveDesktopAdminModel(adminModel);
    renderDesktopAdminPanel(adminModel);
    bindPanelApplyButton();
  }).catch(function (error) {
    console.warn('desktop settings bootstrap failed:', error);
  });
  if (setupCompleted) return;

  setupCardNode.innerHTML = `
    <h3>${translate('desktop_setup_title')}</h3>
    <p>${translate('desktop_setup_intro')}</p>
    <div class="desktop-admin-row"><label><input id="desktopSetupAutoImport" type="checkbox" checked> ${translate('desktop_admin_option_auto_import')}</label></div>
    <div class="desktop-admin-row"><label><input id="desktopSetupSafecast" type="checkbox" checked> ${translate('desktop_admin_option_source_safecast')}</label></div>
    <div class="desktop-admin-row"><label><input id="desktopSetupAtomFast" type="checkbox" checked> ${translate('desktop_admin_option_source_atomfast')}</label></div>
    <div class="desktop-admin-row"><label><input id="desktopSetupRealtimeUpdates" type="checkbox" checked> ${translate('desktop_admin_option_realtime_updates')}</label></div>
    <div class="desktop-admin-actions"><button id="desktopSetupApplyButton" class="desktop-admin-btn" type="button">${translate('desktop_setup_apply')}</button></div>
  `;
  setupOverlayNode.style.display = 'flex';
  const applySetupButton = document.getElementById('desktopSetupApplyButton');
  if (!applySetupButton) return;
  applySetupButton.addEventListener('click', async function () {
    adminModel.autoImportWeeklyArchive = !!document.getElementById('desktopSetupAutoImport')?.checked;
    adminModel.importSourcesSafecast = !!document.getElementById('desktopSetupSafecast')?.checked;
    adminModel.importSourcesAtomFast = !!document.getElementById('desktopSetupAtomFast')?.checked;
    adminModel.realtimeUpdatesEnabled = !!document.getElementById('desktopSetupRealtimeUpdates')?.checked;
    adminModel.weeklyArchiveURL = 'https://pelora.org/api/json/weekly.tgz';
    try {
      await saveDesktopServerSettings(adminModel);
    } catch (error) {
      console.warn('desktop setup save failed:', error);
    }
    saveDesktopAdminModel(adminModel);
    applyDesktopAdminRuntimeFlags(adminModel);
    renderDesktopAdminPanel(adminModel);
    bindPanelApplyButton();
    localStorage.setItem(desktopAdminSetupDoneKey, '1');
    setupOverlayNode.style.display = 'none';
    triggerDesktopBootstrapImportIfEnabled(adminModel);
  });
}


document.addEventListener('DOMContentLoaded', function () {
  refreshMapLogoText();

  // Initialize trackID from path while allowing dashes and URL-escaped segments.
  var match = window.location.pathname.match(/^\/trackid\/([^/?#]+)/);
  if (match) {
    currentTrackID = decodeURIComponent(match[1]);
    isTrackView = true;
    document.documentElement.dataset.trackView = 'true';
    var backBox = document.querySelector('.back-to-all-container');
    if (backBox) backBox.style.display = 'block';
  }
  refreshDownloadLink();
  refreshTrackViewPlaybackControl();
  window.addEventListener('resize', syncTrackViewDesktopActions);

  // Theme-aware hover hints keep visitors oriented without repeating markup titles.
  var uploadLabel = document.querySelector('.upload-btn');
  attachControlTooltip(uploadLabel, {
    placement: 'left',
    content: function () { return translate('upload_button_tooltip'); },
    maxWidth: 320,
  });

  // Desktop actions are on the right; mobile keeps its existing left stack.
  const shareTooltipPlacement = () => window.matchMedia('(min-width: 768px)').matches ? 'left' : 'right';
  var locateBtn = document.getElementById('locateButton');
  attachControlTooltip(locateBtn, {
    placement: shareTooltipPlacement,
    content: function () { return translate('locate_button_tooltip'); },
    offset: 8,
  });

  const viewModeButton = document.getElementById('mapViewModeButton');
  attachControlTooltip(viewModeButton, {
    placement: shareTooltipPlacement,
    content: () => viewModeButton?.getAttribute('aria-label'),
    offset: 8,
  });
  const desktopAdminButton = document.getElementById('desktopAdminToggle');
  attachControlTooltip(desktopAdminButton, {
    placement: 'left',
    content: () => translate('desktop_admin_panel_title'),
    offset: 8,
  });

  var qrBtn = document.getElementById('qrButton');
  attachControlTooltip(qrBtn, {
    placement: shareTooltipPlacement,
    content: function () { return translate('qr_button_tooltip'); },
    offset: 8,
  });

  var shortLink = document.getElementById('shortLinkDisplay');
  if (shortLink) {
    var shortLinkHandle = attachControlTooltip(shortLink, {
      placement: shareTooltipPlacement,
      content: function () { return translate('short_link_tooltip'); },
      maxWidth: 260,
      offset: 8,
      showDelay: 190,
    });
    window.__hideShortLinkHint = shortLinkHandle.hide;
  }

  var legendBox = document.getElementById('legend');
  if (legendBox) {
    legendBox.addEventListener('keydown', function (ev) {
      if (ev.key === 'Enter' || ev.key === ' ') {
        ev.preventDefault();
        openLegendModal();
      }
    });
    renderLegendSchemeControls();
    // Establish the bottom stack before asynchronous cache metrics arrive.
    updateBottomRightControlStackLayout();
  }
  var legendSchemeToggle = document.getElementById('legendSchemeToggle');
  if (legendSchemeToggle) {
    legendSchemeToggle.addEventListener('click', function(ev) {
      ev.preventDefault();
      stepLegendScheme(1);
    });
  }
  document.querySelectorAll('[data-alara-legend-link]').forEach(function(linkNode) {
    linkNode.addEventListener('click', function(ev) {
      ev.preventDefault();
      setLegendScheme(legendSchemeDefault);
    });
  });

  var githubLink = document.querySelector('.github-link');
  if (githubLink && window.showGithubLinkTooltip) {
    var githubHandle = attachControlTooltip(githubLink, {
      placement: 'top',
      html: true,
      maxWidth: 320,
      content: function () {
        var version = window.chichaVersion;
        var title = translate('github_link_tooltip_title');
        var desc = translate('github_link_tooltip_desc');
        var versionText = translate('github_link_tooltip_version');
        if (typeof versionText === 'string' && versionText.indexOf('{version}') !== -1) {
          versionText = versionText.replace('{version}', version);
        }
        return '<div class="control-tooltip__title">' + title + '</div>' +
          '<div>' + desc + '</div>' +
          '<div class="control-tooltip__meta">' + versionText + '</div>';
      },
    });
    window.__hideGithubHint = githubHandle.hide;
    githubLink.addEventListener('click', function () {
      githubHandle.hide();
    });
  }

  // Initialize layers and automatic daylight-based theme switch
  const urlParams = new URLSearchParams(window.location.search);
  // Google tiles always use satellite imagery for consistent look
  const googleSat   = 'https://mt1.google.com/vt/lyrs=s&x={x}&y={y}&z={z}';
  // Mapbox tiles require an access token, so we build the URL only when provided.
  const mapboxToken = (window.mapboxToken || '').trim();
  const mapboxSat   = mapboxToken
    ? `https://api.mapbox.com/styles/v1/mapbox/satellite-v9/tiles/256/{z}/{x}/{y}@2x?access_token=${mapboxToken}`
    : '';

  const requestedViewMode = urlParams.get('view');
  mapViewModeExplicit = requestedViewMode === '2d' || requestedViewMode === '3d';
  const legacyTransport = parseSpeedFilterParam(urlParams.get('speed') || (urlParams.get('airborne') === '1' ? 'plane' : ''));
  const initialSpatialView = mapViewModeExplicit ? requestedViewMode === '3d' :
    Boolean(legacyTransport?.plane || (isTrackView && trackViewInitialSpatialBounds?.MaxAltitudeM > 0));
  spatialImagery = {
    'OpenStreetMap': {url: osmRasterTileURL, maximumLevel: 18, attribution: osmAttributionHTML},
    'Google Satellite': {url: googleSat, maximumLevel: 20, attribution: '© Google'}
  };
  if (mapboxSat) spatialImagery['Mapbox Satellite'] = {url: mapboxSat, maximumLevel: 20, attribution: '© Mapbox'};

  const initialThemeName = normalizeThemePreference(urlParams.get('theme')) || getThemePreference();
  const osmVectorStyles = window.osmVectorStyles || {};
  osmLayer = new L.OSMBaseLayer({
    theme: initialThemeName,
    lightStyleURL: osmVectorStyles.light,
    darkStyleURL: osmVectorStyles.dark
  });

  // Use the same satellite layer regardless of theme
  googleSatellite = new L.CachedTileLayer(googleSat, {
    maxZoom: 20,
    attribution: '&copy; Google',
    className: 'google-satellite-layer', // Apply theme-aware styling to satellite tiles.
    cacheProvider: 'google'
  });
  // Mapbox Satellite is optional because the tiles require a token.
  mapboxSatellite = mapboxSat ? new L.CachedTileLayer(mapboxSat, {
    maxZoom: 20,
    attribution: '&copy; Mapbox',
    className: 'google-satellite-layer', // Reuse the satellite styling so it matches our theme tweaks.
    cacheProvider: 'mapbox'
  }) : null;

  if (initialSpatialView) {
    const requestedLayer = normalizeBaseLayerName(urlParams.get('layer'));
    spatialInitialLayer = requestedLayer || (window.peloraOrbitalTrack ? 'Google Satellite' : 'OpenStreetMap');
    pendingSharedCamera = parseSharedCamera(urlParams.get('camera'));
  }

  map = L.map('map', {
    center: [defaultCfg.lat, defaultCfg.lon],
    zoom  : defaultCfg.zoom,
    layers: [],
  });

  markMapStartup('leaflet-initialized');
  updateMapAttributionPrefix();

  // Layer control
  var baseLayers = {
    "OpenStreetMap": osmLayer,
    "Google Satellite": googleSatellite
  };
  if (mapboxSatellite) {
    baseLayers["Mapbox Satellite"] = mapboxSatellite;
  }

  const baseLayerControl = L.control.layers(baseLayers, null, {
    position: 'topright',
    collapsed: true
  }).addTo(map);
  baseLayerControl.getContainer().classList.add('map-base-layer-control');
  initializeBaseLayerToggleButton();
  const baseLayerToggle = baseLayerControl.getContainer().querySelector('.leaflet-control-layers-toggle');
  attachControlTooltip(baseLayerToggle, {
    placement: () => window.matchMedia('(min-width: 768px)').matches ? 'left' : 'top',
    content: () => getActiveBaseLayerName() === 'OpenStreetMap' ? 'Google Satellite' : 'OpenStreetMap',
    offset: 8,
    shouldShow: () => window.matchMedia('(min-width: 768px)').matches,
  });

  // Add custom attribution links that open informative popups
  map.attributionControl.addAttribution(
		'<a href="#" class="attr-link" data-info="api">' + translate('attr_api') + '</a> | ' +
    '<a href="#" class="attr-link" data-info="legal">' + translate('attr_legal') + '</a> | ' +
    '<a href="#" class="attr-link" data-info="sources">' + translate('attr_sources') + '</a> | ' +
    '<a href="#" class="attr-link" data-info="license">' + translate('attr_license') + '</a> | ' +
    '<a href="/space">NASA RadLab</a>'
  );
  removeLegacyOSMTileCache()
    .then(function() {
      return readOfflineCacheStats();
    })
    .then(function(stats) {
      offlineCacheStatsSnapshot = stats;
      return renderOfflineCacheStatus();
    })
    .catch(function(error) {
      console.warn('offline cache migration or stats init failed:', error);
    });

  if (isTrackView) {
    map.on('zoomend', function() {
      if (spatialMapSession) return;
      adjustMarkerRadius();
      scheduleTrackViewReload();
    });
    map.on('moveend', function() { if (!spatialMapSession) scheduleTrackViewReload(); });
  } else {
    map.on('zoomend', function() {
      if (spatialMapSession) return;
      adjustMarkerRadius();
      if (trackPlaybackActive) {
        // Zoom changes the requested marker layer, so restart playback on a clean surface.
        if (typeof window.__restartMapPlaybackForZoomChange === 'function') {
          window.__restartMapPlaybackForZoomChange();
        } else {
          stopPlayback(true);
        }
        return;
      }
      if (playbackMarkersRendered) {
        // Finished playback dots are transient; after zoom we restore canonical marker rendering.
        stopPlayback(true);
        return;
      }
      debounceUpdateMarkers();
    });
    map.on('moveend', function() {
      if (spatialMapSession) return;
      if (trackPlaybackActive || playbackMarkersRendered) {
        // Panning changes visible bounds, so replay overlays must be discarded before reloading markers.
        stopPlayback(true);
        return;
      }
      debounceUpdateMarkers();
    });
  }

  // Load map state from URL
  loadMapFromUrl();
  refreshMapControlSelectedStates();
  refreshBaseLayerToggleIcon();

  // Update URL on map changes
  map.on('baselayerchange', function() {
    refreshMapControlSelectedStates();
    refreshBaseLayerToggleIcon();
    updateUrl();
  });
  map.on('moveend', updateUrl);
  map.on('zoomend', updateUrl);

  // Initialize UI elements
  initializeUIElements();
  initializeMobileControlDock();
  cancelDebouncedMarkerUpdate();
  if (initialSpatialView) syncSpatialMap(true);
  else updateMarkers(false);
  initializeDesktopAdminUI();
  createPlaybackCalendarControl();
  requestAnimationFrame(function() { markMapStartup('map-interface'); });

  // Periodically refresh realtime styling so markers fade without map motion.
  if (window.safecastRealtimeEnabled) setInterval(adjustMarkerRadius, 60 * 1000);

  /**
   * Build independent filters for live readings and transport classes.
   * Walking and driving are selected by default.
   */
  function createSpeedFilterControls() {

    if (isTrackView) return;   // hidden in track view

    // load previously saved state (or defaults)
    const state = loadSpeedFilterState();

    // custom Leaflet control
    const SpeedCtrl = L.Control.extend({
      onAdd() {
        const div = L.DomUtil.create('div', 'leaflet-control-layers speed-filter-control');

        function row(id, iconName, checked, title) {
          const live = id === 'sfLive';
          const icon = live
            ? `<img src="${window.peloraAssetBase}images/safecast-heart-logo.png" alt=""/>`
            : `<img data-new-icon="${iconName}" alt=""/>`;
          return `
            <label class="speed-filter-row${live ? ' speed-filter-live' : ''}" title="${escapeHtml(title)}">
              <span class="speed-filter-check">
                <input id="${id}" type="checkbox" aria-label="${escapeHtml(title)}" ${checked ? 'checked' : ''}/>
              </span>
              <span class="speed-filter-icon" aria-hidden="true">
                ${icon}
              </span>
            </label>`;
        }

        // Live is an independent opt-in filter, above the transport choices.
        const pieces = [];
        const orbitalTitle = translate('speed_filter_button_orbit_title');
        const transportPlaneTitle = translate('speed_filter_button_plane_title');
        const transportCarTitle = translate('speed_filter_button_car_title');
        const transportPedTitle = translate('speed_filter_button_ped_title');
        if (window.safecastRealtimeEnabled) {
          pieces.push(row('sfLive', null, state.live, translate('speed_filter_tooltip_live')));
        }
        pieces.push(
          row('sfPed', 'pedestrian', state.ped, transportPedTitle),
          row('sfCar', 'car', state.car, transportCarTitle),
          row('sfPlane', 'airplane', state.plane, transportPlaneTitle),
          row('sfOrbit', 'rocket', state.orbit, orbitalTitle)
        );
        div.innerHTML = pieces.join('');
        refreshThemedNewIcons();

        function refreshSpeedFilterIcons() {
          refreshThemedNewIcons();
        }
        const themeObserver = new MutationObserver(function() {
          refreshSpeedFilterIcons();
        });
        themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });

        // We collect all checkboxes so keyboard focus and pointer use can share a single tooltip instance.
        const checkboxes = Array.from(div.querySelectorAll('input[type=checkbox]'));
        refreshMapControlSelectedStates();

        // Keep the filter compact on small screens by avoiding persistent helper tooltips.

        // prevent map drag/zoom while clicking inside the control
        L.DomEvent.disableClickPropagation(div);

        // attach change-handlers
        checkboxes.forEach(cb => {
          cb.addEventListener('change', () => {
            const prevState = cloneMarkerFilterState(state);
            if (window.safecastRealtimeEnabled) {
              state.live = div.querySelector('#sfLive').checked;
            } else {
              delete state.live;
            }
            state.plane = div.querySelector('#sfPlane').checked;
            state.orbit = div.querySelector('#sfOrbit').checked;
            state.car   = div.querySelector('#sfCar').checked;
            state.ped   = div.querySelector('#sfPed').checked;
            saveSpeedFilterState(state);   // remember choice
            // Orbit spans several orders of magnitude. Switch palette only
            // when entering this mode; manual legend choices remain possible.
            if (state.orbit && !prevState.orbit && currentLegendScheme !== legendSchemeSafecast) {
              setLegendScheme(legendSchemeSafecast, { skipUrl: true });
            }
            if (shouldOnlyToggleLive(prevState, state)) {
              updateLiveLayerOnly(state);  // refresh only realtime markers
            } else {
              debounceUpdateMarkers();     // redraw with new filter
            }
            updateUrl();                   // keep share links aligned with filters
            refreshMapControlSelectedStates();
          });
        });

        div.__speedFilterDestroy = function() {
          themeObserver.disconnect();
        };
        return div;
      },
      onRemove(div) {
        if (div && typeof div.__speedFilterDestroy === 'function') {
          div.__speedFilterDestroy();
          delete div.__speedFilterDestroy;
        }
      }
    });

    new SpeedCtrl({ position: 'topleft' }).addTo(map);
    refreshMapControlSelectedStates();
  }



  // Call it
  createSpeedFilterControls();
  createDateRangeSlider();
  watchDateSliderWidthToSpeedFilter();



});


/**
 * Date-range control with two modes:
 *  - YEAR (single handle): labels show full [minYear..maxYear] when NO user filter is active,
 *    otherwise they show [chosenYear..maxYear].
 *  - MONTH (double handle): classic [from..to] range.
 *
 * Key ideas:
 *  • We expose window.__setDateSliderVisibility(show)
 *  • We expose window.__initSliderOnce(minTs,maxTs) for first build
 *  • We expose window.__syncDateSliders(minTs,maxTs) to keep ranges/labels
 *    in sync with the current map viewport on every pan/zoom IF no custom
 *    time filter is set by the user.
 *
 * Shared date state is limited to the current full range plus 3 window.* hooks;
 * no vendor APIs beyond noUiSlider.
 */
function createDateRangeSlider(){

  if (isTrackView) return;   // no date control in single-track mode

  let sliderBox, yearSlider, monthSlider;
  // Default to the last known mode so shared links keep the same UI affordance.
  let mode  = loadDateRangeMode() || 'month';               // 'year' | 'month'
  saveDateRangeMode(mode); // persist default so URL state stays explicit
  updateUrl(); // publish the default mode before any slider interaction
  let initY = false, initM = false;  // lazy init flags
  let sliderTooltipHandle = null;    // tooltip helper for hover hints

  // We store the "full range" of current viewport to detect
  // whether a saved filter is actually "show all".
  let fullRange = null; // [minTs,maxTs]

  // Clamp saved ranges to the visible data bounds so shared links reopen faithfully.
  function normalizeSavedRange(saved, minTs, maxTs) {
    if (!Array.isArray(saved) || saved.length !== 2) return null;
    const rawStart = Number(saved[0]);
    const rawEnd = Number(saved[1]);
    if (!isFinite(rawStart) || !isFinite(rawEnd)) return null;
    const start = Math.max(Math.min(rawStart, rawEnd), minTs);
    const end = Math.min(Math.max(rawStart, rawEnd), maxTs);
    if (!isFinite(start) || !isFinite(end)) return null;
    return [start, end];
  }

  // Keep slider handles aligned with the saved range without triggering redundant work.
  function rangesMatch(current, next) {
    if (!Array.isArray(current) || !Array.isArray(next) || current.length !== 2 || next.length !== 2) return false;
    return Math.abs(Number(current[0]) - Number(next[0])) < 1 && Math.abs(Number(current[1]) - Number(next[1])) < 1;
  }

  // Apply a saved range to both sliders so URL-driven views feel consistent.
  function syncSlidersToRange(savedRange, minTs, maxTs) {
    const normalized = normalizeSavedRange(savedRange, minTs, maxTs);
    if (!normalized) return null;
    if (monthSlider && monthSlider.noUiSlider) {
      const current = monthSlider.noUiSlider.get().map(Number);
      if (!rangesMatch(current, normalized)) {
        monthSlider.noUiSlider.set(normalized);
      }
    }
    if (yearSlider && yearSlider.noUiSlider) {
      const year = new Date(normalized[0] * 1000).getUTCFullYear();
      const currentYear = Number(yearSlider.noUiSlider.get());
      if (!isFinite(currentYear) || currentYear !== year) {
        yearSlider.noUiSlider.set(year);
      }
    }
    return normalized;
  }

  function buildYearSliderRange(minTs, maxTs) {
    const minYear = new Date(minTs * 1000).getUTCFullYear();
    const maxYear = new Date(maxTs * 1000).getUTCFullYear();
    return {
      displayMin: minYear,
      displayMax: maxYear,
      sliderMin: minYear,
      sliderMax: maxYear > minYear ? maxYear : minYear + 1,
    };
  }

  const DateCtrl = L.Control.extend({
    onAdd(){
      sliderBox = L.DomUtil.create('div','leaflet-control-layers date-slider-box');
      sliderBox.style.display = 'none'; // hidden until needed
      sliderBox.innerHTML = `
        <div class="slider-actions">
          <button id="btnPlay" class="slider-play-btn" title="${translate('date_slider_play')}" aria-label="${translate('date_slider_play')}">▶</button>
        </div>
        <div class="slider-track-row">
          <div id="lblMin" class="slider-label"></div>
          <div class="slider-track-wrap">
            <div id="yearSlider"></div>
            <div id="dateSlider"></div>
          </div>
          <div id="lblMax" class="slider-label"></div>
        </div>
        <div class="slider-toggle" aria-label="Date mode">
          <button id="btnMonth" type="button">M</button>
          <button id="btnYear" type="button">Y</button>
        </div>
        <div class="slider-actions">
          <button id="btnReset" class="slider-reset-btn" title="Reset"> ⟲ </button>
        </div>
      `;
      sliderBox.setAttribute('role', 'group');
      sliderBox.setAttribute('tabindex', '0');
      sliderBox.setAttribute('aria-label', translate('date_slider_tooltip'));
      L.DomEvent.disableClickPropagation(sliderBox);
      sliderTooltipHandle = attachControlTooltip(sliderBox, {
        placement: 'top',
        content: function () { return translate('date_slider_tooltip'); },
        // Hide the slider hint while playback runs so it never obscures the map view.
        shouldShow: function () { return !trackPlaybackActive; },
        maxWidth: 300,
      });
      return sliderBox;
    }
  });
  new DateCtrl({ position:'bottomleft' }).addTo(map);

  const btnY = sliderBox.querySelector('#btnYear');
  const btnM = sliderBox.querySelector('#btnMonth');
  const btnPlay = sliderBox.querySelector('#btnPlay');
  const btnReset = sliderBox.querySelector('#btnReset');
  const backToAllButton = document.getElementById('backToAllButton');
  const lblMin = () => sliderBox.querySelector('#lblMin');
  const lblMax = () => sliderBox.querySelector('#lblMax');

  function isCustomDateRangeSelected(savedRange, defaultRange) {
    if (!Array.isArray(savedRange) || savedRange.length !== 2) return false;
    if (!Array.isArray(defaultRange) || defaultRange.length !== 2) return false;
    const savedStart = Number(savedRange[0]);
    const savedEnd = Number(savedRange[1]);
    const defaultStart = Number(defaultRange[0]);
    const defaultEnd = Number(defaultRange[1]);
    if (!isFinite(savedStart) || !isFinite(savedEnd) || !isFinite(defaultStart) || !isFinite(defaultEnd)) return false;
    return Math.abs(savedStart - defaultStart) > 1 || Math.abs(savedEnd - defaultEnd) > 1;
  }

  function updateActionButtonsHighlight() {
    const savedRange = loadCustomDateRangeState(fullRange);
    const defaultRange = fullRange;
    const hasCustomDateRange = isCustomDateRangeSelected(savedRange, defaultRange);
    if (btnReset) {
      btnReset.classList.toggle('is-attention', hasCustomDateRange);
    }
    if (backToAllButton) {
      backToAllButton.classList.toggle('is-attention', hasCustomDateRange);
    }
  }

  btnY.onclick = () => switchMode('year');
  btnM.onclick = () => switchMode('month');
  btnY.classList.toggle('active', mode === 'year');
  btnM.classList.toggle('active', mode === 'month');
  btnPlay.onclick = () => togglePlayback();
  setPlayButtonState('stopped');
  // Allow playback in both year and month modes so the button reflects the active range filter.
  btnPlay.disabled = false;
  updateActionButtonsHighlight();

  // Show/hide the whole control (called from updateMarkers())
  window.__setDateSliderVisibility = (show)=>{
    sliderBox.style.display = show ? 'flex' : 'none';
    if(!show) clearDateRangeState();
    updateActionButtonsHighlight();
    if (!show && sliderTooltipHandle) {
      sliderTooltipHandle.hide();
    }
    if (!show) {
      stopPlayback(true);
    }
  };

  const playbackConfig = {
    pointDelayMs: 20,
    trackDelayMs: 200,
    viewportRestartDelayMs: 450,
  };
  let playbackAbortController = null;
  let playbackPaused = false;
  let playbackResume = null;
  let playbackState = null;
  let playbackViewportRestartTimer = null;

  // Playback toggles stream markers off and paints one track at a time so movement is readable.
  function setPlayButtonState(state) {
    const isPlaying = state === 'playing';
    const labelKey = isPlaying ? 'date_slider_stop' : 'date_slider_play';
    btnPlay.classList.toggle('is-playing', isPlaying);
    btnPlay.textContent = isPlaying ? '⏸' : '▶';
    btnPlay.title = translate(labelKey);
    btnPlay.setAttribute('aria-label', translate(labelKey));
    const mobilePlaybackButton = document.querySelector('[data-mobile-action="playback"]');
    if (mobilePlaybackButton) {
      mobilePlaybackButton.classList.toggle('is-playing', isPlaying);
      mobilePlaybackButton.setAttribute('aria-pressed', isPlaying ? 'true' : 'false');
      mobilePlaybackButton.setAttribute('aria-label', translate(isPlaying ? 'date_slider_stop' : 'mobile_dock_play'));
    }
    if (playbackShareActive !== isPlaying) {
      // Keep the share URL in sync with the play button state for deep links.
      playbackShareActive = isPlaying;
      if (typeof updateUrl === 'function') {
        updateUrl();
      }
    }
  }

  // Autoplay should only start once, after sliders are ready for playback.
  function maybeStartPlaybackFromUrl() {
    if (!playbackAutoplayRequested || playbackAutoplayDone) {
      return;
    }
    if (trackPlaybackActive || playbackPaused) {
      playbackAutoplayDone = true;
      return;
    }
    if (!sliderBox || sliderBox.style.display === 'none') {
      return;
    }
    playbackAutoplayDone = true;
    togglePlayback();
  }

  function clearPlaybackMarkers() {
    Object.keys(circleMarkers).forEach(function(key) {
      removeMarkerByKey(key);
    });
    playbackMarkersRendered = false;
  }

  function prepareCleanPlaybackSurface() {
    if (typeof cancelDebouncedMarkerUpdate === 'function') {
      cancelDebouncedMarkerUpdate();
    }
    if (markerStreamSource) {
      markerStreamSource.close();
      markerStreamSource = null;
    }
    releaseViewportRenderQueue?.();
    releaseViewportRenderQueue = null;
    markerLoadToken++;
    if (spatialMapSession) {
      spatialMapSession.markerPrefetch?.close();
      spatialMapSession.markerPrefetch = null;
    }
    const loadingOverlay = document.getElementById('loadingOverlay');
    if (loadingOverlay) loadingOverlay.style.display = 'none';
    clearMarkerLayerGroups();
    clearPlaybackMarkers();
    hidePlaybackCalendar();
  }

  function clearPlaybackViewportRestartTimer() {
    if (playbackViewportRestartTimer) {
      clearTimeout(playbackViewportRestartTimer);
      playbackViewportRestartTimer = null;
    }
  }

  function restartPlaybackAfterViewportReset() {
    clearPlaybackViewportRestartTimer();
    playbackViewportRestartTimer = setTimeout(function() {
      playbackViewportRestartTimer = null;
      if (isTrackView || trackPlaybackActive || playbackPaused) {
        return;
      }
      if (!sliderBox || sliderBox.style.display === 'none' || sliderBox.offsetParent === null) {
        return;
      }
      togglePlayback();
    }, playbackConfig.viewportRestartDelayMs);
  }

  function restartMapPlaybackForZoomChange() {
    if (!(trackPlaybackActive || playbackPaused)) {
      return false;
    }
    stopPlayback(false, { keepViewportRestart: true });
    prepareCleanPlaybackSurface();
    restartPlaybackAfterViewportReset();
    return true;
  }

  function resolvePlaybackRange() {
    // Month mode should respect the visible month slider even before session storage syncs.
    if (mode === 'month' && monthSlider && monthSlider.noUiSlider) {
      return monthSlider.noUiSlider.get().map(Number);
    }
    const saved = loadCustomDateRangeState(fullRange);
    if (Array.isArray(saved) && saved.length === 2) {
      return saved;
    }
    if (fullRange && fullRange.length === 2) {
      return fullRange;
    }
    const y = +yearSlider.noUiSlider.get();
    const yearStart = Date.UTC(y, 0, 1) / 1000;
    const yearEnd = Date.UTC(y + 1, 0, 1) / 1000 - 1;
    return [yearStart, yearEnd];
  }

  // Build the speed filter tags once so playback aligns with the UI toggles.
  function buildPlaybackSpeedTags() {
    const state = loadSpeedFilterState();
    const tags = [];
    if (state.ped) tags.push('ped');
    if (state.car) tags.push('car');
    if (state.plane) tags.push('flight');
    if (state.orbit) tags.push('orbit');
    return tags;
  }

  // The server streams points in track order, with demand from the 3D orbital player.
  function streamPlaybackMarkers(signal, speedTags, state) {
    const viewport = visibleMeasurementViewport();
    if (!viewport) { markPlaybackStreamDone(state); return Promise.resolve(); }
    const bounds = measurementRequestBounds(viewport.bounds);
    const range = resolvePlaybackRange();
    const params = new URLSearchParams({
      zoom: viewport.zoom,
      ...bounds,
      dateFrom: Math.floor(range[0]),
      dateTo: Math.floor(range[1]),
      speeds: speedTags.join(','),
      playback: '1',
    });
    if (spatialMapSession && speedTags.some(isFlightMarkerLayer)) params.set('spatial', '1');
    if (spatialMapSession && speedTags.includes('orbit')) params.set('flow', '1');
    return new Promise(function(resolve, reject) {
      const stream = openFilteredMarkerStream(params);
      function closeStream() {
        signal.removeEventListener('abort', abort);
        stream.close();
      }
      function abort() {
        closeStream();
        reject(new DOMException('Playback cancelled', 'AbortError'));
      }
      signal.addEventListener('abort', abort, { once: true });
      stream.onmessage = function(message) {
        const marker = JSON.parse(message.data);
        if (!marker.trackID || marker.speed < 0) return;
        state.queue.push(marker);
        wakePlayback(state);
      };
      stream.addEventListener('more', function() {
        state.requestNext = stream.requestNext;
        requestPlaybackBatch(state);
      });
      stream.addEventListener('done', function() {
        closeStream();
        markPlaybackStreamDone(state);
        resolve();
      });
      stream.onerror = function() {
        closeStream();
        reject(new Error('playback_fetch_failed'));
      };
      if (signal.aborted) abort();
    });
  }

  function addPlaybackMarker(marker, zoomLevel, index) {
    renderTrackViewMarker(marker, zoomLevel, index);
    showPlaybackCalendarForMarker(marker);
    playbackMarkersRendered = true;
  }

  function delay(ms) {
    return new Promise(function(resolve) {
      setTimeout(resolve, ms);
    });
  }

  function waitWhilePaused() {
    if (!playbackPaused) {
      return Promise.resolve();
    }
    return new Promise(function(resolve) {
      playbackResume = resolve;
    });
  }

  // Playback state keeps the queue and pause progress separate from stream IO
  // so playback can start with the first buffered track instead of waiting.
  function createPlaybackState() {
    return {
      queue: [],
      queueIndex: 0,
      requestNext: null,
      trail: [],
      streamDone: false,
      waiter: null,
    };
  }

  function wakePlayback(state) {
    if (state.waiter) {
      state.waiter();
      state.waiter = null;
    }
  }

  function markPlaybackStreamDone(state) {
    state.streamDone = true;
    wakePlayback(state);
  }

  function requestPlaybackBatch(state) {
    if (state.requestNext && state.queue.length - state.queueIndex <= 32) {
      const requestNext = state.requestNext;
      state.requestNext = null;
      requestNext();
    }
  }

  async function playTracksSequentially(state) {
    let activeTrack = null;
    let pointIndex = 0;
    while (playbackState === state) {
      if (state.queueIndex === state.queue.length) {
        if (state.streamDone) return;
        await new Promise(resolve => { state.waiter = resolve; });
        continue;
      }
      if (playbackPaused) {
        await waitWhilePaused();
        if (playbackState !== state) return;
      }
      const marker = state.queue[state.queueIndex];
      state.queue[state.queueIndex++] = null;
      if (state.queueIndex === state.queue.length ||
          (state.queueIndex >= 128 && state.queueIndex * 2 >= state.queue.length)) {
        state.queue = state.queue.slice(state.queueIndex);
        state.queueIndex = 0;
      }
      requestPlaybackBatch(state);
      const orbitalView = spatialMapSession && marker.transport === 'orbit';
      if (orbitalView && !spatialMapSession.view.isOrbitalPlaybackPointVisible(marker)) continue;
      if (activeTrack !== marker.trackID) {
        if (activeTrack !== null) {
          await delay(playbackConfig.trackDelayMs);
          if (playbackState !== state) return;
        }
        activeTrack = marker.trackID;
        pointIndex = 0;
      }
      if (orbitalView) {
        state.trail.push(marker.id || marker.trackID + ':' + marker.date + ':' + pointIndex);
        if (state.trail.length > 256) removeMarkerByKey(state.trail.shift());
      }
      addPlaybackMarker(marker, map.getZoom(), pointIndex++);
      await delay(playbackConfig.pointDelayMs);
    }
  }

  function stopPlayback(refreshMarkers, options) {
    const hasPlaybackState = trackPlaybackActive || playbackPaused || playbackMarkersRendered;
    if (!hasPlaybackState) {
      return;
    }
    const opts = options || {};
    if (!opts.keepViewportRestart) {
      clearPlaybackViewportRestartTimer();
    }
    trackPlaybackActive = false;
    playbackPaused = false;
    if (playbackResume) {
      playbackResume();
      playbackResume = null;
    }
    if (playbackState) markPlaybackStreamDone(playbackState);
    playbackState = null;
    if (btnPlay) {
      setPlayButtonState('stopped');
    }
    if (playbackAbortController) {
      playbackAbortController.abort();
      playbackAbortController = null;
    }
    hidePlaybackCalendar();
    clearPlaybackMarkers();
    if (refreshMarkers) {
      debounceUpdateMarkers(true);
    }
  }

  async function togglePlayback() {
    clearPlaybackViewportRestartTimer();
    if (trackPlaybackActive && !playbackPaused) {
      playbackPaused = true;
      setPlayButtonState('paused');
      return;
    }
    if (trackPlaybackActive && playbackPaused) {
      playbackPaused = false;
      setPlayButtonState('playing');
      if (playbackResume) {
        playbackResume();
        playbackResume = null;
      }
      return;
    }
    trackPlaybackActive = true;
    playbackPaused = false;
    setPlayButtonState('playing');
    if (sliderTooltipHandle) {
      // Ensure the date slider hint never stays visible once playback begins.
      sliderTooltipHandle.hide();
    }
    if (sliderBox && document.activeElement === sliderBox) {
      sliderBox.blur();
    }
    prepareCleanPlaybackSurface();
    const controller = new AbortController();
    playbackAbortController = controller;
    try {
      const speedTags = buildPlaybackSpeedTags();
      if (!speedTags.length) {
        stopPlayback(false);
        return;
      }
      const state = createPlaybackState();
      playbackState = state;
      const streamPromise = streamPlaybackMarkers(controller.signal, speedTags, state);
      const playbackPromise = playTracksSequentially(state);
      await Promise.all([streamPromise, playbackPromise]);
    } catch (err) {
      if (err && err.name === 'AbortError') {
        return;
      }
      console.warn('Measurement playback failed:', err);
    } finally {
      // Restore regular viewport markers after playback so zoomed-out views use merged radii again.
      if (playbackAbortController === controller) stopPlayback(true);
    }
  }

  // Keyboard shortcuts for playback are desktop-only to avoid hijacking touch users.
  const desktopShortcutQuery = window.matchMedia('(hover: hover) and (pointer: fine)');

  function isPlaybackShortcutAllowed(event) {
    const target = event.target;
    const tagName = target && target.tagName ? target.tagName.toLowerCase() : '';
    const isEditable = target && target.isContentEditable;
    if (tagName === 'input' || tagName === 'textarea' || tagName === 'select' || isEditable) {
      return false;
    }
    if (!desktopShortcutQuery.matches) {
      return false;
    }
    if (!sliderBox || sliderBox.style.display === 'none' || sliderBox.offsetParent === null) {
      return false;
    }
    return true;
  }

  function isSpaceKey(event) {
    return event.code === 'Space' || event.key === ' ' || event.key === 'Spacebar' || event.keyCode === 32;
  }

  function handlePlaybackShortcut(event) {
    if (!isSpaceKey(event)) {
      return;
    }
    if (!isPlaybackShortcutAllowed(event)) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    togglePlayback();
  }

  function suppressPlaybackShortcutKeyup(event) {
    if (!isSpaceKey(event)) {
      return;
    }
    if (!isPlaybackShortcutAllowed(event)) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
  }

  // Listen once for the map session, keeping the interaction predictable.
  document.addEventListener('keydown', handlePlaybackShortcut, true);
  document.addEventListener('keyup', suppressPlaybackShortcutKeyup, true);
  window.__toggleMapPlayback = togglePlayback;
  window.__stopMapPlayback = stopPlayback;
  window.__restartMapPlaybackForZoomChange = restartMapPlaybackForZoomChange;

  // One-time creation of both sliders using initial bounds
  window.__initSliderOnce = (minTs,maxTs)=>{
    if (initY && initM) return;
    fullRange = [minTs,maxTs]; // remember initial "full range"
    setCurrentDateFullRange(fullRange);
    const savedRange = loadCustomDateRangeState(fullRange);

    // YEAR slider (single handle)
    if(!initY){
      yearSlider = sliderBox.querySelector('#yearSlider');
      const yearRange = buildYearSliderRange(minTs, maxTs);

      noUiSlider.create(yearSlider,{
        start      : yearRange.displayMin,   // the handle can sit anywhere; labels decide what to show
        connect    : [true,false],
        orientation: 'horizontal',
        direction  : 'ltr',
        step       : 1,
        range      : { min:yearRange.sliderMin, max:yearRange.sliderMax },
        format     : wNumb({ decimals:0 })
      });

      // Update labels:
      //  - If NO user filter or filter equals fullRange → show full year bounds.
      //  - Else → show [chosen year..max year].
      yearSlider.noUiSlider.on('update', ([y])=>{
        if (mode !== 'year') return;
        const fr = fullRange || [minTs,maxTs];
        const saved = loadCustomDateRangeState(fr);
        const isFull = !saved;
	        const currentYearRange = buildYearSliderRange(fr[0], fr[1]);
	        if (isFull){
	          lblMin().textContent = formatSliderYear(currentYearRange.displayMin);
	          lblMax().textContent = formatSliderYear(currentYearRange.displayMax);
	        } else {
	          lblMin().textContent = formatSliderYear(y);
	          lblMax().textContent = formatSliderYear(currentYearRange.displayMax);
	        }
      });
      yearSlider.noUiSlider.on('change', updateDateFilter);
      yearSlider.style.display = mode === 'year' ? 'block' : 'none';
      initY = true;
    }

    // MONTH slider (double handle)
    if(!initM){
      monthSlider = sliderBox.querySelector('#dateSlider');
      noUiSlider.create(monthSlider,{
        start       : [minTs,maxTs],
        connect     : true,
        orientation : 'horizontal',
        direction   : 'ltr',
        step        : 3600, // 1 hour
        range       : { min:minTs, max:maxTs },
        format      : wNumb({ decimals:0 })
      });
      monthSlider.noUiSlider.on('update', ()=>{
        if (mode !== 'month') return;
        const [v0, v1] = monthSlider.noUiSlider.get().map(Number);
        lblMin().textContent = tsToNiceStr(v0);
        lblMax().textContent = tsToNiceStr(v1);
      });
      monthSlider.noUiSlider.on('change', updateDateFilter);
      monthSlider.style.display = mode === 'month' ? 'block' : 'none';
      initM = true;
    }

    // Restore the saved range so shared URLs reopen with matching slider handles.
    syncSlidersToRange(savedRange, minTs, maxTs);

    // Initial labels = full bounds
	    if (mode === 'year'){
	      const yearRange = buildYearSliderRange(minTs, maxTs);
	      lblMin().textContent = formatSliderYear(yearRange.displayMin);
	      lblMax().textContent = formatSliderYear(yearRange.displayMax);
    } else {
      lblMin().textContent = tsToNiceStr(minTs);
      lblMax().textContent = tsToNiceStr(maxTs);
    }
    updateActionButtonsHighlight();
    maybeStartPlaybackFromUrl();
  };

  // Sync ranges and labels to the *current* viewport on every pan/zoom,
  // but ONLY when user has not applied a custom time filter.
  window.__syncDateSliders = (minTs,maxTs)=>{
    if (!initY || !initM) return; // not built yet

    // Detect whether user has a custom time filter (not full range).
    const prevFull = fullRange;
    const saved = loadCustomDateRangeState(prevFull);
    fullRange = [minTs,maxTs]; // update "full" range to the new viewport
    setCurrentDateFullRange(fullRange);
    const customRange = saved && !dateRangesMatch(saved, fullRange) ? saved : null;
    const hasCustom = !!customRange;

    // Update YEAR slider bounds
    const yearRange = buildYearSliderRange(minTs, maxTs);
    yearSlider.noUiSlider.updateOptions({
      range: { min:yearRange.sliderMin, max:yearRange.sliderMax }
    }, false);

    // Update MONTH slider bounds
    monthSlider.noUiSlider.updateOptions({
      range: { min:minTs, max:maxTs }
    }, false);

    // Keep slider handles aligned with the saved range so deep links stay exact.
    if (customRange) {
      syncSlidersToRange(customRange, minTs, maxTs);
    }

    // If no custom filter → force labels to show full bounds and make month slider span all
    if (!hasCustom){
	      if (mode === 'year'){
	        lblMin().textContent = formatSliderYear(yearRange.displayMin);
	        lblMax().textContent = formatSliderYear(yearRange.displayMax);
      } else {
        monthSlider.noUiSlider.set([minTs,maxTs]);
        lblMin().textContent = tsToNiceStr(minTs);
        lblMax().textContent = tsToNiceStr(maxTs);
      }
      clearDateRangeState();
      updateUrl(); // keep shared links free of stale date filters
    }
    updateActionButtonsHighlight();
  };

  // Reset button → drop custom filter and show full bounds of the *current* viewport
  btnReset.onclick = ()=>{
    stopPlayback(false);
    // Clear playback-only layers and cached groups so reset always reflects the current viewport.
    clearPlaybackMarkers();
    clearMarkerLayerGroups();
    clearDateRangeState();
    if (initY && initM){
      const rY = yearSlider.noUiSlider.options.range;
      const rM = monthSlider.noUiSlider.options.range;
      const yearRange = fullRange ? buildYearSliderRange(fullRange[0], fullRange[1]) : null;
      yearSlider.noUiSlider.set(yearRange ? yearRange.displayMax : rY.max);      // handle position is cosmetic
      monthSlider.noUiSlider.set([rM.min, rM.max]);

	      lblMin().textContent = (mode==='year' && yearRange) ? formatSliderYear(yearRange.displayMin) : tsToNiceStr(rM.min);
	      lblMax().textContent = (mode==='year' && yearRange) ? formatSliderYear(yearRange.displayMax) : tsToNiceStr(rM.max);

      updateMarkers(true);
      updateUrl(); // keep reset reflected in shared links
    }
    updateActionButtonsHighlight();
  };

  function switchMode(next){
    if (mode === next) return;

    mode = next;
    saveDateRangeMode(next);
    btnY.classList.toggle('active', next==='year');
    btnM.classList.toggle('active', next==='month');
    yearSlider.style.display  = next==='year'  ? 'block' : 'none';
    monthSlider.style.display = next==='month' ? 'block' : 'none';
    // Keep playback available for both modes so users can animate any chosen range.
    btnPlay.disabled = false;
    updateActionButtonsHighlight();
    if (next !== 'year') {
      stopPlayback(true);
    }

    // Refresh labels on mode switch respecting full/custom state
    const saved = loadCustomDateRangeState(fullRange);
    const isFull = !saved;

	    if (next === 'year'){
	      const r = yearSlider.noUiSlider.options.range;
	      if (isFull){
	        lblMin().textContent = formatSliderYear(r.min);
	        lblMax().textContent = formatSliderYear(r.max);
	      } else {
	        const y = +yearSlider.noUiSlider.get();
	        lblMin().textContent = formatSliderYear(y);
	        lblMax().textContent = formatSliderYear(r.max);
	      }
    } else {
      const r = monthSlider.noUiSlider.options.range;
      if (isFull){
        monthSlider.noUiSlider.set([r.min, r.max]);
        lblMin().textContent = tsToNiceStr(r.min);
        lblMax().textContent = tsToNiceStr(r.max);
      } else {
        const [v0, v1] = monthSlider.noUiSlider.get().map(Number);
        lblMin().textContent = tsToNiceStr(v0);
        lblMax().textContent = tsToNiceStr(v1);
      }
    }

    // Do not change filter on mode flip; user intent remains the same
    updateUrl(); // keep the active mode in the shareable URL
  }

  function updateDateFilter(){
    stopPlayback(false);
    // YEAR mode → include data from selected year start up to the viewport max date
    if (mode==='year'){
      const y = +yearSlider.noUiSlider.get();
      // The year slider works as [selected year..latest available data].
      const rangeMax = monthSlider?.noUiSlider?.options?.range?.max ?? (fullRange ? fullRange[1] : Date.UTC(y + 1, 0, 1) / 1000 - 1);
      const yearStart = Date.UTC(y, 0, 1) / 1000;
      const rangeMin = fullRange ? fullRange[0] : yearStart;
      const from = Math.max(yearStart, rangeMin);
      saveCustomDateRangeState([from, rangeMax], fullRange);
    } else {
      saveCustomDateRangeState(monthSlider.noUiSlider.get().map(Number), fullRange);
    }
    debounceUpdateMarkers(true);
    updateUrl(); // reflect date filters in the shareable URL
    updateActionButtonsHighlight();
  }
}



// Function definitions

// ---------- Marker popups and tooltips ----------
function atomDetectorStoreURL(detectorName, trackID) {
  const detector = detectorName.toLowerCase().replace(/[\s_-]+/g, '');
  const fromAtomFast = String(trackID || '').startsWith('atomfast-');
  const russianMap = /^ru(?:[-_]|$)/i.test(currentLang);
  const atomFastFallback = russianMap
    ? '/dosimeters/atom-fast-8850-for-android/'
    : '/products/atom-fast?variant=50395906015387';
  let productPath;
  if (detector.startsWith('atomfast') || (fromAtomFast && /^(?:77100|8816|8850|4735)(?:new2?|old)?$/.test(detector))) {
    const fastModel = detector.match(/^(?:atomfast[^0-9]*)?(77100|8816|4735)(?:\D|$)/);
    const fast40 = /^atomfast[^0-9]*(?:40[×xх*]40|4040)(?:\D|$)/.test(detector);
    if (!russianMap) {
      productPath = fastModel || fast40 ? '/products/atom-fast' : atomFastFallback;
    } else if (fast40) {
      productPath = '/dosimeters/atom-fast-40-40-pro-дозиметр-радиации-на-сцинтилляторе-для-смартфона-copy-0/';
    } else if (fastModel && fastModel[1] !== '4735') {
      productPath = '/dosimeters/atom-fast-' + fastModel[1] + '-for-android/';
    } else {
      productPath = atomFastFallback;
    }
  } else if (detector.startsWith('atomswift')) {
    const swiftPath = /^atomswift[^0-9]*4730(?:\D|$)/.test(detector)
      ? '/dosimeters/atom-swift-4730-for-android/'
      : '/dosimeters/atom-swift-5530-for-android/';
    productPath = russianMap ? swiftPath : '/products/atom-swift';
  } else if (detector.startsWith('atomtag')) {
    productPath = russianMap ? '/dosimeters/atom-tag-for-android/' : '/products/atom-tag';
  } else if (detector.startsWith('atomsimple')) {
    productPath = russianMap ? '/dosimeters/atom-simple-smb20-for-android/' : '/';
  } else if (detector.startsWith('atommini2')) {
    productPath = russianMap ? '/dosimeters/atom-mini2-smb10-1/' : '/';
  } else if (detector.startsWith('atomgamma')) {
    productPath = russianMap ? '/dosimeters/atom-gamma-look-speedy/' : '/';
  } else if (detector.startsWith('atomspectra')) {
    productPath = russianMap ? '/gamma-ray-spectrometers-atom-spectra/' : '/collections/all';
  } else if (detector.startsWith('atomstart')) {
    productPath = russianMap ? atomFastFallback : '/';
  } else if (fromAtomFast && (!detector || /^(?:unknown(?:device)?|atom)$/.test(detector))) {
    productPath = atomFastFallback;
  } else {
    return null;
  }
  return new URL(productPath, russianMap ? 'https://kbradar.org' : 'https://atomspectra.com');
}

function detectorStoreURL(detectorName, trackID) {
  const detector = detectorName.trim();
  const radiacode = detector.match(/^(?:radia[\s_-]*code|rc(?=[\s_-]*(?:\d{3}g?|zero)(?:$|[^a-z0-9])))[\s_-]*(?:(102|103g?|110|zero)(?:$|[^a-z0-9]))?/i);
  let storeURL;
  if (radiacode) {
    const model = radiacode[1] ? radiacode[1].toLowerCase() : '110';
    storeURL = new URL('/products/radiacode-' + model, 'https://radiacode.com');
  } else if (isCzechRadLabel(detector)) {
    storeURL = new URL('https://www.suro.cz/aplikace/czechrad-wiki/index.php/Jak_se_mohu_zapojit_do_projektu%3F');
  } else if (/^(?:b[\s_-]*geigie|safecast\b)/i.test(detector)) {
    storeURL = new URL('https://bgeigiezen.safecast.jp/store-2/');
  } else if (/^(?:radex|радэкс|obsidian)/i.test(detector)) {
    storeURL = new URL('https://quarta-rad.ru/catalog');
  } else {
    storeURL = atomDetectorStoreURL(detector, trackID);
  }
  if (!storeURL) {
    return '';
  }
  storeURL.searchParams.set('utm_source', 'chicha-isotope-map');
  return storeURL.href;
}

function isCzechRadLabel(detectorName) {
  return /\b(?:czech[\s_-]*rad|s[uú]ro)\b/i.test(detectorName || '');
}

function markerDetectorName(marker) {
  // Safecast is also an import source and can accompany a more specific CzechRad label.
  if (isCzechRadLabel(marker.detector)) return marker.detector;
  if (marker.deviceName === 'Unknown' && marker.detector) return marker.detector;
  return marker.deviceName || marker.detector || '';
}

function renderDetectorName(detectorName, trackID, clickable) {
  const storeURL = detectorStoreURL(detectorName, trackID);
  const label = escapeHtml(detectorName || (storeURL ? 'AtomFast' : ''));
  if (clickable && storeURL) {
    return `<a href="${escapeHtml(storeURL)}" target="_blank" rel="noopener noreferrer">${label}</a>`;
  }
  return label;
}

function markerDetectorStoreLabel(locale) {
  // The simplified and traditional variants share the map's Chinese dictionary.
  if (locale === 'zh') {
    const chineseLanguage = (navigator.languages || []).find(language => /^zh(?:-|$)/i.test(language));
    if (/^zh(?:-hant(?:-|$)|-(?:tw|hk|mo)$)/i.test(chineseLanguage || '')) {
      return translate('marker_detector_get_one_traditional');
    }
  }
  return translate('marker_detector_get_one');
}

function radlabInstrumentURL(detectorName) {
  const match = detectorName.match(/^ISS\s*\/\s*([a-z0-9][a-z0-9-]*)\b/i);
  const radlab = 'https://visualization.osdr.nasa.gov/radlab/gui/';
  return match ? radlab + 'knowledgebase/' + encodeURIComponent(match[1]) : radlab + 'overview/';
}

function renderMarkerDetector(detectorName, trackID, clickable, labelKey, instrumentURL = '') {
  const unknownModel = detectorName === 'Unknown';
  const storeURL = instrumentURL || unknownModel ? '' : detectorStoreURL(detectorName, trackID);
  const name = escapeHtml(unknownModel ? translate('marker_detector_unknown') : detectorName || (storeURL ? 'AtomFast' : ''));
  if (!name) return '';
  const locale = currentAppLocale();
  const direction = /^(ar|fa|he|ps|ur)(?:-|$)/.test(locale) ? 'rtl' : 'ltr';
  const label = escapeHtml(translate(labelKey));
  const detectorURL = unknownModel ? '' : instrumentURL || storeURL;
  const linkAttributes = clickable && detectorURL
    ? `href="${escapeHtml(detectorURL)}" target="_blank" rel="noopener noreferrer"`
    : '';
  const detector = linkAttributes
    ? `<a class="marker-detector-name" ${linkAttributes} dir="auto" title="${name}"><bdi>${name}</bdi></a>`
    : `<bdi class="marker-detector-name" dir="auto" title="${name}">${name}</bdi>`;
  const storeLink = linkAttributes && storeURL
    ? `<a class="marker-detector-store" ${linkAttributes}><bdi>${escapeHtml(markerDetectorStoreLabel(locale))}</bdi><span aria-hidden="true">↗</span></a>`
    : '';
  return `<div class="marker-detector-row" lang="${escapeHtml(locale)}" dir="${direction}">
    <span class="marker-detector-identity"><span title="${label}">${label}:</span>${detector}</span>${storeLink}
  </div>`;
}

// Build HTML once so popups and tooltips share identical content.
  function buildLiveMarkerPopup(marker, fixed) {
    const doseRate = marker.doseRate || 0;
    const microValue = formatMicroRoentgen(doseRate);
    const doseColor = getGradientColor(doseRate);
    const statusKey = doseCategory(doseRate);
    const statusLabel = translate(statusKey);
    const statusTextColor = isDarkColor(doseColor) ? '#ffffff' : '#000000';
    const milliSievert = `${doseRate.toFixed(3)} ${translate('unit_micro_sievert_per_hour')}`;
    const lastSeen = formatDateTime(marker.date);
    const local = approximateLocalTime(marker.lat, marker.lon);
    const extrasRaw = (marker.liveExtra && typeof marker.liveExtra === 'object') ? marker.liveExtra : null;
    const extrasCopy = extrasRaw ? Object.assign({}, extrasRaw) : {};

    const climateParts = [];
    if (extrasRaw) {
      if (typeof extrasRaw.temperature_c === 'number') {
        climateParts.push(`${escapeHtml(translate('live_marker_temperature'))}: ${escapeHtml(formatExtraValue('temperature_c', extrasRaw.temperature_c))}`);
        delete extrasCopy.temperature_c;
      } else if (typeof extrasRaw.temperature_f === 'number') {
        climateParts.push(`${escapeHtml(translate('live_marker_temperature_f'))}: ${escapeHtml(formatExtraValue('temperature_f', extrasRaw.temperature_f))}`);
        delete extrasCopy.temperature_f;
      }
      if (typeof extrasRaw.humidity_percent === 'number') {
        climateParts.push(`${escapeHtml(translate('live_marker_humidity'))}: ${escapeHtml(formatExtraValue('humidity_percent', extrasRaw.humidity_percent))}`);
        delete extrasCopy.humidity_percent;
      }
    }

    const climateHtml = climateParts.length ? `<div class="live-popup-climate">${climateParts.join(' · ')}</div>` : '';
    // Tie the chart button styling to the current radiation color so it is
    // obvious that tapping it opens the dose history for this sensor.
    const chartBg = colorWithAlpha(doseColor, 0.18);
    const chartHover = colorWithAlpha(doseColor, 0.28);
    const chartBorder = colorWithAlpha(doseColor, 0.75);
    const chartGlow = colorWithAlpha(doseColor, 0.35);
    const chartFocus = colorWithAlpha(doseColor, 0.7);
    const extrasBlock = renderLiveExtras(extrasCopy);
    const deviceID = marker.deviceID || (marker.trackID ? marker.trackID.replace(/^live:/, '') : '');
    const attrs = [];
    if (deviceID) attrs.push(`data-device="${escapeHtml(deviceID)}"`);
    if (marker.deviceName) attrs.push(`data-name="${escapeHtml(marker.deviceName)}"`);
    if (marker.transport) attrs.push(`data-transport="${escapeHtml(marker.transport)}"`);
    if (marker.tube) attrs.push(`data-tube="${escapeHtml(marker.tube)}"`);
    if (marker.country) attrs.push(`data-country="${escapeHtml(marker.country)}"`);
    if (typeof marker.lat === 'number') attrs.push(`data-lat="${marker.lat}"`);
    if (typeof marker.lon === 'number') attrs.push(`data-lon="${marker.lon}"`);
    const chartLink = deviceID ? `<div><button type="button" class="live-chart-link live-chart-button" style="--live-chart-bg:${chartBg};--live-chart-hover:${chartHover};--live-chart-border:${chartBorder};--live-chart-glow:${chartGlow};--live-chart-text:${statusTextColor};--live-chart-focus:${chartFocus};" ${attrs.join(' ')}><span class="live-chart-icon" aria-hidden="true">📈</span><span>${translate('live_marker_chart_link')}</span></button></div>` : '';

    const metaBits = [];
    metaBits.push(`<div><strong>${translate('live_marker_last_seen')}:</strong> ${escapeHtml(lastSeen)}</div>`);
    if (local) {
      metaBits.push(`<div><strong>${translate('live_marker_local_time')}:</strong> ${escapeHtml(local.text)} (${escapeHtml(local.zone)})</div>`);
    }
    const deviceMeta = buildDeviceMeta(marker, fixed);
    if (deviceMeta) metaBits.push(deviceMeta);
    if (extrasBlock) metaBits.push(extrasBlock);
    if (chartLink) metaBits.push(chartLink);
    const metaHtmlBlock = metaBits.length ? `<div class="live-popup-meta">${metaBits.join('')}</div>` : '';

    return `
      <div class="custom-tooltip live-tooltip">
        <div class="live-tooltip-header">
          <img src="${window.peloraAssetBase}images/safecast-heart-logo.png" alt="Safecast realtime" class="live-tooltip-heart">
          <div>
            <div class="live-tooltip-title">${translate('live_marker_title')}</div>
            <p class="live-tooltip-desc">${describeLiveSensor(marker)}</p>
          </div>
        </div>
        <div class="live-popup-dose">
          <div class="live-popup-dose-primary" style="color:${doseColor};">
            ${microValue}<span class="live-popup-dose-unit">${translate('unit_micro_roentgen_per_hour')}</span>
          </div>
          <div class="live-popup-dose-secondary" style="color:${doseColor};">
            ${milliSievert}
          </div>
          <div class="live-popup-dose-status" style="background:${doseColor};color:${statusTextColor};">
            <a href="#" class="risk-link" style="color:${statusTextColor};">${escapeHtml(statusLabel)}</a>
          </div>
        </div>
        ${climateHtml}
        ${metaHtmlBlock}
      </div>`;
  }

  function buildTrackBubbleIcon(iconName) {
    return '<img class="track-marker-icon-image" src="' + escapeHtml(newIconPath(iconName)) + '" alt="">';
  }

  function buildRadiationSymbolSvg() {
    return `
      <svg viewBox="0 0 100 100" focusable="false" aria-hidden="true">
        <circle cx="50" cy="50" r="46" fill="none" stroke="currentColor" stroke-width="6"/>
        <circle cx="50" cy="50" r="8" fill="currentColor"/>
        <path d="M50 14 A36 36 0 0 1 81 32 L60 44 A13 13 0 0 0 50 37 Z" fill="currentColor"/>
        <path d="M82 68 A36 36 0 0 1 50 86 L50 63 A13 13 0 0 0 61 56 Z" fill="currentColor"/>
        <path d="M18 68 A36 36 0 0 1 19 32 L40 44 A13 13 0 0 0 39 56 Z" fill="currentColor"/>
      </svg>`;
  }

  function buildTrackMarkerAltitude(altitude, groundMetres, allowTerrain) {
    if (!altitude) return '';
    const belowGround = groundMetres < 0;
    const terrainEstimate = allowTerrain && !Number.isFinite(altitude.seaLevel) && Number.isFinite(altitude.terrainElevation);
    const seaLevel = terrainEstimate ? altitude.terrainElevation : altitude.seaLevel;
    const readings = [
      ['marker_altitude_label', seaLevel, 'meter', terrainEstimate || altitude.seaLevelEstimated, ''],
      [belowGround ? 'marker_altitude_below' : 'marker_altitude_ground',
        Number.isFinite(groundMetres) ? Math.abs(groundMetres) : undefined,
        'meter', altitude.groundEstimated, belowGround ? '↓' : '↑'],
      ['marker_altitude_recorded', altitude.recorded, 'meter', altitude.recordedDatumUnknown, ''],
      ['marker_snow_depth', altitude.snowDepthMM > 0 ? altitude.snowDepthMM : undefined, 'millimeter', true, '❄'],
      ['marker_air_temperature', altitude.airTemperature, 'celsius', true, ''],
      ['marker_device_temperature', altitude.deviceTemperature, 'celsius', false, '']
    ];
    const rows = readings.filter(([, reading]) => Number.isFinite(reading)).map(([label, reading, unit, estimated, icon]) => {
      const formatter = new Intl.NumberFormat([currentAppLocale(), 'en'], {
        style: 'unit', unit, unitDisplay: 'short', maximumFractionDigits: unit === 'meter' ? 0 : 1
      });
      const symbol = icon ? `<span class="track-marker-altitude-direction" aria-hidden="true">${icon}</span>` : '';
      const hintLabel = translate(label === 'marker_altitude_label' ? 'marker_altitude_sea' : label);
      const hint = ' title="' + escapeHtml(hintLabel) + '"';
      const source = label === 'marker_altitude_label' && terrainEstimate ? ' (DEM)' : '';
      return `<dt${hint}>${symbol}${escapeHtml(translate(label))}${source}:</dt><dd>${estimated ? '≈ ' : ''}${escapeHtml(formatter.format(reading))}</dd>`;
    });
    return rows.length ? `<dl class="track-marker-altitude">${rows.join('')}</dl>` : '';
  }

  function buildTrackMarkerBubble(marker, fixed, altitude) {
    const speedText = (typeof marker.speed === 'number' && isFinite(marker.speed) &&
      (marker.transport !== 'orbit' || marker.speed > 0))
      ? `${(marker.speed * 3.6).toFixed(1)} km/h`
      : '—';
    const doseRate = typeof marker.doseRate === 'number' && isFinite(marker.doseRate) ? marker.doseRate : 0;
    const doseColor = getGradientColor(doseRate);
    const statusLabel = translate(doseCategory(doseRate));
    const trackID = marker.trackID === window.peloraTrackStorageID && currentTrackID ? currentTrackID : String(marker.trackID || '');
    const markerTrackType = marker.transport === 'orbit' ? 'orbit' : (marker.trackType ||
      (marker.speed >= 70 ? 'plane' : marker.speed >= 7 ? 'car' : 'ped'));
    const trackTypeIcon = {ped: 'pedestrian', car: 'car', plane: 'airplane', orbit: 'rocket'}[markerTrackType];
    const trackTypeLabel = translate('speed_filter_button_' + markerTrackType + '_title');
    const trackTypeBlock = trackTypeIcon
      ? '<span class="track-marker-transport-icon" title="' + escapeHtml(trackTypeLabel) +
        '"><img data-new-icon="' + escapeHtml(trackTypeIcon) + '" src="' +
        escapeHtml(newIconPath(trackTypeIcon)) + '" alt="' + escapeHtml(trackTypeLabel) + '"></span>'
      : '';
    const groundMetres = altitude?.aboveGround;
    const showGroundAltitude = Number.isFinite(groundMetres) && (groundMetres > 10 || groundMetres <= -0.5);
    const altitudeBlock = buildTrackMarkerAltitude(altitude, showGroundAltitude ? groundMetres : undefined,
      markerTrackType === 'ped' || markerTrackType === 'car');
    const detectorName = markerDetectorName(marker) || marker.tube || '';
    const instrumentURL = marker.transport === 'orbit' && detectorName ? radlabInstrumentURL(detectorName) : '';
    const detector = renderMarkerDetector(detectorName, trackID, fixed, 'live_marker_detector', instrumentURL);
    const detectorBlock = detector
      ? `<span class="track-marker-row-icon" aria-hidden="true">${buildTrackBubbleIcon('filters_settings')}</span>${detector}`
      : '';
    const markerMonthYear = formatMarkerMonthYear(marker.date);
    const markerDateBlock = markerMonthYear
      ? `<span class="track-marker-row-icon" aria-hidden="true">${buildTrackBubbleIcon('calendar')}</span>
          <div class="track-marker-row-text">${markerDateLabel()}: <strong class="track-marker-date-value">${escapeHtml(markerMonthYear)}</strong></div>`
      : '';
    const qualitativeSpectrum = marker.radiation ? String(marker.radiation).trim() : '';
    const qualitativeBlock = qualitativeSpectrum
      ? `<div class="track-marker-spectrum">Spectrum composition: ${escapeHtml(qualitativeSpectrum)}</div>`
      : '';
    const trackIDContent = `
      <span class="track-marker-track-label">${translate('track_id')}:</span>
      <span class="track-marker-track-value">${escapeHtml(trackID || '—')}</span>`;
    const trackLinkAttrs = `data-track="${escapeHtml(trackID)}" data-lat="${escapeHtml(String(marker.lat))}" data-lon="${escapeHtml(String(marker.lon))}"`;
    const trackIDBlock = fixed && trackID
      ? `<a href="#" class="track-marker-track-pill track-link" ${trackLinkAttrs}>${trackIDContent}</a>`
      : `<span class="track-marker-track-pill is-inactive">${trackIDContent}</span>`;

    return `
      <div class="track-marker-bubble" style="--marker-level-color:${doseColor};">
        <div class="track-marker-bubble-main">
          <p class="track-marker-label">${translate('radiation_reading_label')}:</p>
          <div class="track-marker-primary"><span class="track-marker-dose-number">${(doseRate * 100).toFixed(2)}</span> <span class="track-marker-dose-unit">${translate('unit_micro_roentgen_per_hour')}</span></div>
          <p class="track-marker-label track-marker-hazard-label">${translate('radiation_hazard_label')}:</p>
          <div class="track-marker-secondary"><span class="track-marker-dose-number">${doseRate.toFixed(2)}</span> <span class="track-marker-dose-unit">${translate('unit_micro_sievert_per_hour')}</span></div>
          <div class="track-marker-limit">${annualExposureLimitLabel()}</div>
          <a href="#" class="track-marker-status risk-link">${escapeHtml(statusLabel)}</a>
        </div>
        <div class="track-marker-symbol" aria-hidden="true">${buildRadiationSymbolSvg()}</div>
        <div class="track-marker-footer">
          ${detectorBlock}
          <div class="track-marker-meta">
            <div class="track-marker-motion">
              ${markerDateBlock}
              <span class="track-marker-row-icon" aria-hidden="true">${buildTrackBubbleIcon('speed')}</span>
              <div class="track-marker-row-text">${translate('speed')}: <strong class="track-marker-speed-value">${escapeHtml(speedText)}</strong></div>
            </div>
            ${altitudeBlock}
          </div>
          ${qualitativeBlock}
          <span class="track-marker-row-icon" aria-hidden="true">${buildTrackBubbleIcon('link')}</span>
          <div class="track-marker-track-row">${trackIDBlock}${trackTypeBlock}</div>
        </div>
      </div>`;
  }

  function buildMarkerContent(marker, fixed, altitude) {
    if (marker.speed < 0) {
      return buildLiveMarkerPopup(marker, fixed);
    }
    return buildTrackMarkerBubble(marker, fixed, altitude);
  }

// Popup uses fixed marker content, so track IDs become links only after click.
function getPopupContent(marker) {
  return buildMarkerContent(marker, true, marker.popupAltitude);
}

function getTooltipContent(marker) {
  return buildMarkerContent(marker, false, marker.popupAltitude);
}

function bindTrackMarkerPopup(layer, marker) {
  layer.sourceMarker = marker;
  layer.bindPopup(() => getPopupContent(layer.sourceMarker), { className: 'track-marker-popup' });
}


/* ---------------------------------------------------------------
 * Marker layer management keeps speed/realtime toggles isolated so
 * we don't reload unrelated data on each checkbox change.
 * ---------------------------------------------------------------*/
const markerLayerNames = ['ped', 'car', 'plane', 'orbit'];
const markerLiveLayerName = 'live';

function initMarkerLayers() {
  if (markerLayerGroups || !map) {
    return;
  }
  markerLayerGroups = {
    ped: L.layerGroup(),
    car: L.layerGroup(),
    plane: L.layerGroup(),
    orbit: L.layerGroup(),
    live: L.layerGroup(),
  };
  markerLayerState = {
    ped: { loaded: false, viewKey: '', source: new Set(), pendingStreams: 0, streamFailed: false },
    car: { loaded: false, viewKey: '', source: new Set(), pendingStreams: 0, streamFailed: false },
    plane: { loaded: false, viewKey: '', source: new Set(), pendingStreams: 0, streamFailed: false },
    orbit: { loaded: false, viewKey: '', source: new Set(), pendingStreams: 0, streamFailed: false },
    live: { loaded: false, viewKey: '', source: new Set(), pendingStreams: 0, streamFailed: false },
  };
}

function visibleMeasurementViewport() {
  if (spatialMapSession) return spatialMapSession.viewport;
  if (spatialMapWanted && spatialInitialLayer) return null;
  return map ? {bounds: captureBoundsSnapshot(map.getBounds()), zoom: map.getZoom()} : null;
}

function markerRegionKey(bounds, zoom) {
  return [zoom, bounds.minLat.toFixed(5), bounds.minLon.toFixed(5), bounds.maxLat.toFixed(5), bounds.maxLon.toFixed(5)].join('|');
}

function buildMarkerViewKey(viewport = visibleMeasurementViewport()) {
  if (!viewport) return '';
  const outerKey = markerRegionKey(viewport.bounds, viewport.zoom);
  const details = (viewport.details || []).map(region => markerRegionKey(region.bounds, region.zoom) + (region.raw ? ':raw' : ''));
  return [spatialMapSession ? '3d' : '2d', outerKey, ...details].join('|');
}

function measurementRequestKey(viewport = visibleMeasurementViewport()) {
  if (viewport && isTrackView && !shouldLimitTrackViewToViewport()) return String(viewport.zoom);
  return buildMarkerViewKey(viewport);
}

function scheduleMeasurementViewportUpdate() {
  if (measurementRequestKey() === markerRequestViewportKey) return;
  if (isTrackView) {
    scheduleTrackViewReload();
  } else if (trackPlaybackActive || playbackMarkersRendered) {
    window.__stopMapPlayback?.(true);
  } else {
    debounceUpdateMarkers();
  }
}

// Keep longitude unwrapped for overlap calculations, then encode a crossing
// rectangle as west > east for the database's two indexed longitude ranges.
function snapMarkerCoverage(bounds, zoom) {
  const scale = 2 ** zoom;
  // Match server cell boundaries so a cached cell keeps its strongest point
  // when the next viewport only needs the adjacent cells.
  const west = Math.floor(bounds.minLon * scale) || -1;
  const east = Math.ceil(bounds.maxLon * scale) || 1;
  const south = Math.floor(bounds.minLat * scale) || -1;
  const north = Math.ceil(bounds.maxLat * scale) || 1;
  return {minLat: Math.max(-90, south / scale), minLon: west / scale,
    maxLat: Math.min(90, north / scale), maxLon: east / scale};
}

function measurementRequestBounds(bounds) {
  if (bounds.maxLon - bounds.minLon >= 360) return {...bounds, minLon: -180, maxLon: 180};
  const normalizeLongitude = longitude => longitude - 360 * Math.ceil((longitude - 180) / 360);
  const west = normalizeLongitude(bounds.minLon);
  return {...bounds, minLon: west === 180 ? -180 : west, maxLon: normalizeLongitude(bounds.maxLon)};
}

function mapMeasurementRegions(viewport, coverageBounds) {
  const regions = [];
  let remaining = [coverageBounds];
  // Align the nested depth bands with coarse cells before cutting out their
  // interiors. Regions at different levels only share the cell edges.
  for (const detail of viewport.details || []) {
    const detailBounds = snapMarkerCoverage(detail.bounds, viewport.zoom);
    for (const bounds of remaining.flatMap(part => markerCoverageIntersections(part, detailBounds))) {
      regions.push({zoom: detail.zoom, raw: detail.raw, bounds});
    }
    remaining = subtractMarkerCoverage(remaining, detailBounds);
  }
  return regions.concat(remaining.map(bounds => ({zoom: viewport.zoom, bounds})));
}

function spatialMeasurementMargin(viewport, coverageBounds, prefetchBounds, regions) {
  const margin = [];
  for (const detail of viewport.details || []) {
    const expanded = snapMarkerCoverage(expandBoundsSnapshot(detail.bounds, 0.5, true), detail.zoom);
    let remaining = [expanded];
    for (const region of regions.concat(margin)) {
      if (region.zoom === detail.zoom && Boolean(region.raw) === Boolean(detail.raw)) {
        remaining = subtractMarkerCoverage(remaining, region.bounds);
      }
    }
    margin.push(...remaining.map(bounds => ({...detail, bounds})));
  }
  for (const bounds of buildIncrementalBoundsRegions(coverageBounds, prefetchBounds)) {
    margin.push({zoom: viewport.zoom, bounds});
  }
  return margin;
}

function missingMeasurementRegions(regions, previousRegions) {
  return regions.flatMap(function(region) {
    let remaining = [region.bounds];
    for (const previous of previousRegions) {
      if (previous.zoom === region.zoom && Boolean(previous.raw) === Boolean(region.raw)) remaining = subtractMarkerCoverage(remaining, previous.bounds);
    }
    if (remaining.length > 4) return [region];
    return remaining.map(bounds => ({...region, bounds}));
  });
}

function captureBoundsSnapshot(bounds) {
  if (!bounds) {
    return null;
  }
  return {
    minLat: bounds.getSouthWest().lat,
    minLon: bounds.getSouthWest().lng,
    maxLat: bounds.getNorthEast().lat,
    maxLon: bounds.getNorthEast().lng,
  };
}

function clampLatitudeToMapLimit(latitude) {
  const maxLatitude = 85.0511287798066;
  return Math.max(-maxLatitude, Math.min(maxLatitude, latitude));
}

function expandBoundsSnapshot(boundsSnapshot, expansionRatio, fullGlobe = false) {
  if (!boundsSnapshot) {
    return null;
  }
  const latExpansion = (boundsSnapshot.maxLat - boundsSnapshot.minLat) * expansionRatio;
  const longitudeSpan = boundsSnapshot.maxLon - boundsSnapshot.minLon;
  const lonExpansion = fullGlobe ? Math.min(longitudeSpan * expansionRatio, Math.max(0, 360 - longitudeSpan) / 2)
    : longitudeSpan * expansionRatio;
  const south = boundsSnapshot.minLat - latExpansion;
  const north = boundsSnapshot.maxLat + latExpansion;
  return {
    minLat: fullGlobe ? Math.max(-90, south) : clampLatitudeToMapLimit(south),
    minLon: boundsSnapshot.minLon - lonExpansion,
    maxLat: fullGlobe ? Math.min(90, north) : clampLatitudeToMapLimit(north),
    maxLon: boundsSnapshot.maxLon + lonExpansion,
  };
}

function boundsContainPoint(boundsSnapshot, lat, lon) {
  if (!boundsSnapshot) {
    return false;
  }
  const longitude = lon + 360 * Math.ceil((boundsSnapshot.minLon - lon) / 360);
  return lat >= boundsSnapshot.minLat && lat <= boundsSnapshot.maxLat &&
    longitude >= boundsSnapshot.minLon && longitude <= boundsSnapshot.maxLon;
}

function getBoundsIntersection(firstBounds, secondBounds) {
  if (!firstBounds || !secondBounds) {
    return null;
  }
  const minLat = Math.max(firstBounds.minLat, secondBounds.minLat);
  const minLon = Math.max(firstBounds.minLon, secondBounds.minLon);
  const maxLat = Math.min(firstBounds.maxLat, secondBounds.maxLat);
  const maxLon = Math.min(firstBounds.maxLon, secondBounds.maxLon);
  if (minLat >= maxLat || minLon >= maxLon) {
    return null;
  }
  return { minLat: minLat, minLon: minLon, maxLat: maxLat, maxLon: maxLon };
}

function appendBoundsIfArea(regions, candidateBounds) {
  if (!candidateBounds) {
    return;
  }
  if (candidateBounds.minLat >= candidateBounds.maxLat || candidateBounds.minLon >= candidateBounds.maxLon) {
    return;
  }
  regions.push(candidateBounds);
}

function buildIncrementalBoundsRegions(previousBounds, nextBounds) {
  if (!nextBounds) {
    return [];
  }
  if (!previousBounds) {
    return [nextBounds];
  }
  const sharedBounds = getBoundsIntersection(previousBounds, nextBounds);
  if (!sharedBounds) {
    return [nextBounds];
  }
  const missingRegions = [];
  appendBoundsIfArea(missingRegions, {
    minLat: sharedBounds.maxLat,
    minLon: nextBounds.minLon,
    maxLat: nextBounds.maxLat,
    maxLon: nextBounds.maxLon,
  });
  appendBoundsIfArea(missingRegions, {
    minLat: nextBounds.minLat,
    minLon: nextBounds.minLon,
    maxLat: sharedBounds.minLat,
    maxLon: nextBounds.maxLon,
  });
  appendBoundsIfArea(missingRegions, {
    minLat: sharedBounds.minLat,
    minLon: nextBounds.minLon,
    maxLat: sharedBounds.maxLat,
    maxLon: sharedBounds.minLon,
  });
  appendBoundsIfArea(missingRegions, {
    minLat: sharedBounds.minLat,
    minLon: sharedBounds.maxLon,
    maxLat: sharedBounds.maxLat,
    maxLon: nextBounds.maxLon,
  });
  return missingRegions;
}

function markerLayerEnabled(name, state) {
  if (!state) {
    return false;
  }
  switch (name) {
    case markerLiveLayerName:
      return !!state.live;
    case 'plane':
      return !!state.plane;
    case 'orbit':
      return !!state.orbit;
    case 'car':
      return !!state.car;
    case 'ped':
      return !!state.ped;
    default:
      return false;
  }
}

function syncMarkerLayerVisibility(state) {
  if (!markerLayerGroups || !map) {
    return;
  }
  const allLayers = markerLayerNames.concat(markerLiveLayerName);
  allLayers.forEach(function(name) {
    const group = markerLayerGroups[name];
    if (!group) {
      return;
    }
    const enabled = markerLayerEnabled(name, state);
    if (spatialMapSession) {
      spatialMapSession.view.setLayerVisible(name, enabled);
      if (enabled && !map.hasLayer(group)) group.addTo(map);
      return;
    }
    if (enabled && !map.hasLayer(group)) {
      group.addTo(map);
    }
    if (!enabled && map.hasLayer(group)) {
      map.removeLayer(group);
    }
  });
}

function closeMarkerLayerStream(name) {
  if (!markerLayerState || !markerLayerState[name]) {
    return;
  }
  const sourceSet = markerLayerState[name].source;
  if (sourceSet && typeof sourceSet.forEach === 'function') {
    sourceSet.forEach(function(source) {
      if (source && typeof source.close === 'function') {
        source.close();
      }
    });
    sourceSet.clear();
  }
  markerLayerState[name].pendingStreams = 0;
  markerLayerState[name].loaded = false;
  markerLayerState[name].streamFailed = false;
}

function trackMarkerHitTargetsEnabled() {
  // Canvas renderer tolerance gives touch users a larger hit area without
  // doubling every track marker into a second Leaflet layer.
  return false;
}

function attachTrackMarkerHitTarget(visibleMarker, markerData, targetLayer) {
  if (!visibleMarker || !markerData || markerData.speed < 0 || !trackMarkerHitTargetsEnabled()) {
    return;
  }
  const hitTarget = L.marker([markerData.lat, markerData.lon], {
    icon: L.divIcon({
      className: '',
      html: '<div class="track-marker-hit-target"></div>',
      iconSize: [36, 36],
      iconAnchor: [18, 18]
    }),
    interactive: true,
    keyboard: false,
    zIndexOffset: 1000
  })
  .bindTooltip(() => getTooltipContent(markerData), { direction:'top', className:'custom-tooltip track-marker-tooltip', offset:[0,-8], interactive:true });
  bindTrackMarkerPopup(hitTarget, markerData);

  visibleMarker.__hitTarget = hitTarget;
  if (targetLayer && typeof targetLayer.addLayer === 'function') {
    targetLayer.addLayer(hitTarget);
    return;
  }
  if (map) {
    hitTarget.addTo(map);
  }
}

function removeMarkerByKey(markerKey, retainedMarkers = spatialMapSession?.retainedMarkers) {
  if (!markerKey) {
    return;
  }
  const layer = circleMarkers[markerKey] || retainedMarkers?.get(markerKey)?.marker;
  if (layer && layer.__hitTarget) {
    const hitTarget = layer.__hitTarget;
    if (layer.layerGroupName && markerLayerGroups && markerLayerGroups[layer.layerGroupName]) {
      markerLayerGroups[layer.layerGroupName].removeLayer(hitTarget);
    }
    if (map && map.hasLayer(hitTarget)) {
      map.removeLayer(hitTarget);
    }
    layer.__hitTarget = null;
  }
  if (layer && layer.layerGroupName && markerLayerGroups && markerLayerGroups[layer.layerGroupName]) {
    markerLayerGroups[layer.layerGroupName].removeLayer(layer);
  }
  if (layer && map && map.hasLayer(layer)) {
    map.removeLayer(layer);
  }
  if (layer) {
    delete circleMarkers[markerKey];
    retainedMarkers?.delete(markerKey);
    window.peloraProfilerCount?.('markers-render-removed');
  }
}

const spatialMarkerRetentionLimit = 65536;

function discardRetainedSpatialMarkers(retainedMarkers = spatialMapSession?.retainedMarkers) {
  if (!retainedMarkers) return;
  for (const markerKey of retainedMarkers.keys()) removeMarkerByKey(markerKey, retainedMarkers);
}

function markerWinsCell(candidate, existing) {
  if (candidate.doseRate !== existing.doseRate) return candidate.doseRate > existing.doseRate;
  if (candidate.date !== existing.date) return candidate.date > existing.date;
  if (candidate.trackID !== existing.trackID) return candidate.trackID < existing.trackID;
  return candidate.id < existing.id;
}

function markerRenderKey(marker) {
  if (!marker) {
    return '';
  }
  if (marker.aggregateKey) {
    return `aggregate:${marker.aggregateKey}`;
  }
  return marker.id || `${marker.trackID || 'track'}:${marker.date}:${marker.lat}:${marker.lon}`;
}

function clearMarkerLayerGroup(name) {
  if (!markerLayerGroups || !markerLayerGroups[name]) {
    return;
  }
  const group = markerLayerGroups[name];
  group.eachLayer(function(layer) {
    if (layer && layer.markerKey) {
      removeMarkerByKey(layer.markerKey);
    }
  });
  group.clearLayers();
  if (markerLayerState && markerLayerState[name]) {
    markerLayerState[name].loaded = false;
    markerLayerState[name].viewKey = '';
    markerLayerState[name].pendingStreams = 0;
    markerLayerState[name].streamFailed = false;
    if (markerLayerState[name].source && typeof markerLayerState[name].source.clear === 'function') {
      markerLayerState[name].source.clear();
    }
  }
}

function clearMarkerLayerGroups() {
  if (!markerLayerGroups) {
    return;
  }
  markerViewportState = null;
  markerLayerNames.concat(markerLiveLayerName).forEach(function(name) {
    closeMarkerLayerStream(name);
    clearMarkerLayerGroup(name);
  });
}

function createMarkerRenderState(zoomLevel) {
  return {
    livePlacement: createLivePlacementGrid(map, zoomLevel),
    pruneOverlap: createMarkerOverlapPruner(map),
    zoom: zoomLevel,
    spatial: Boolean(spatialMapSession),
  };
}

function cloneMarkerFilterState(state) {
  if (!state) {
    return null;
  }
  return {
    ped: !!state.ped,
    car: !!state.car,
    plane: !!state.plane,
    orbit: !!state.orbit,
    live: !!state.live,
  };
}

function baseFiltersChanged(prev, next) {
  if (!prev || !next) {
    return true;
  }
  return !!prev.ped !== !!next.ped || !!prev.car !== !!next.car || !!prev.plane !== !!next.plane || !!prev.orbit !== !!next.orbit;
}

function liveFilterChanged(prev, next) {
  if (!prev || !next) {
    return true;
  }
  return !!prev.live !== !!next.live;
}

function shouldOnlyToggleLive(prev, next) {
  if (!prev || !next) {
    return false;
  }
  // Keep base layers stable when only the live checkbox changes.
  const baseSame = !baseFiltersChanged(prev, next);
  const liveOnly = liveFilterChanged(prev, next);
  return baseSame && liveOnly;
}

// A viewport subscribes to downloads by coverage. Replacing it releases its
// callbacks, while shared requests keep receiving complete SSE packets.
const markerDownloads = new Map();
const markerDownloadLimit = 4;
const markerDownloadIdleMilliseconds = 600;
let activeMarkerDownloads = 0;
let activeMarkerRegionRequests = 0;
const profiledMarkerRevisions = new Map();

function markerDownloadKey(query) {
  return JSON.stringify([markerCacheScope(query), query.minLat, query.minLon, query.maxLat, query.maxLon]);
}

function pruneMarkerDownloads() {
  let retainedBytes = 0;
  let retainedEntries = 0;
  let retainedPoints = 0;
  for (const [key, download] of [...markerDownloads].reverse()) {
    if (download.listeners.size || download.state === 'loading' || download.state === 'queued') continue;
    if (!download.diskManifest) retainedBytes += download.byteSize;
    retainedEntries += 1;
    retainedPoints += download.markers.size;
    if (retainedBytes > markerCacheMaxBytes || retainedEntries > markerCacheMaxEntries ||
        retainedPoints > markerMemoryMaxPoints) markerDownloads.delete(key);
  }
}

let markerDownloadScheduled = false;
let markerRegionTransportAvailable = typeof ReadableStream === 'function' && typeof TextDecoder === 'function';

function usesMarkerRegionStream(download) {
  return !download.query.trackID && markerLayerNames.includes(download.query.layerName);
}

function scheduleMarkerDownloads() {
  if (markerDownloadScheduled || activeMarkerDownloads >= markerDownloadLimit) return;
  markerDownloadScheduled = true;
  // IndexedDB completions and adjacent layers enqueue in separate tasks.
  setTimeout(function() {
    markerDownloadScheduled = false;
    const useRegionTransport = markerRegionTransportAvailable;
    const canOpenRegionRequest = activeMarkerRegionRequests < markerDownloadLimit;
    const downloads = [...markerDownloads.values()];
    const queued = downloads.filter(download =>
      download.state === 'queued' && download.listeners.size &&
      (canOpenRegionRequest || !useRegionTransport || !usesMarkerRegionStream(download)));
    const availableSlots = markerDownloadLimit - activeMarkerDownloads;
    const selected = queued.filter(download => !download.peripheral).slice(0, availableSlots);
    if (selected.length < availableSlots && !downloads.some(download => download.peripheral && download.state === 'loading')) {
      const peripheral = queued.find(download => download.peripheral);
      if (peripheral) selected.push(peripheral);
    }
    if (useRegionTransport) {
      const regions = selected.filter(usesMarkerRegionStream);
      if (regions.length) openMarkerRegionStreams(regions);
    }
    for (const download of selected) {
      if (download.state === 'queued') startMarkerDownload(download);
    }
  }, markerRegionTransportAvailable ? 8 : 0);
}

function markerDownloadParams(download) {
  const params = new URLSearchParams(download.params);
  params.set('batch', '1');
  params.set('cursor', '1');
  if (download.cursor && (markerRegionTransportAvailable || !download.cursor.startsWith('v2.'))) params.set('resume', download.cursor);
  if (download.validation && markerRegionTransportAvailable) params.set('validate', download.validation.revision);
  if (measureMapStartup) params.set('perf', '1');
  return params;
}

function openMarkerRegionStreams(downloads) {
  activeMarkerRegionRequests++;
  const controller = new AbortController();
  const sources = new Map();
  const reasons = downloads.map(markerDownloadReason);
  const markerRegions = new Set();
  const terminalPackets = new Map();
  let receivedEOF = false;
  const regions = downloads.map(function(download, regionID) {
    const source = new EventTarget();
    source.addEventListener('message', event => source.onmessage?.(event));
    source.addEventListener('error', event => source.onerror?.(event));
    source.close = function() {
      sources.delete(regionID);
      if (!sources.size && !receivedEOF) controller.abort();
    };
    sources.set(regionID, source);
    startMarkerDownload(download, source);
    return {regionID, layer: download.query.layerName, query: markerDownloadParams(download).toString()};
  });
  const headers = {'Content-Type':'application/json', 'X-Pelora-Marker-Format':'json'};
  const route = '/api/marker-regions/stream';
  const id = window.peloraProfilerID?.();
  const started = performance.now();
  function noteLifecycle(event, detail = {}) {
    if (id) window.peloraProfilerEvent?.(event, {id, elapsedMS:Math.round(performance.now()-started), ...detail});
  }
  if (id) headers['X-Pelora-Profile-ID'] = id;
  const regionSignatures = id ? downloads.map(download => window.peloraProfilerRepeat?.(
    'marker-region', JSON.stringify([download.key, download.validation?.revision || '', download.cursor || ''])
  )) : [];
  noteLifecycle('sse-start', {route, regions:regions.length, reason:reasons.join(','), regionSignatures});
  let opened = false, firstMarker = false, failed = false, terminalRegions = 0;
  async function receiveRegions() {
    const response = await fetch(route, {
      method:'POST', headers, body:JSON.stringify(regions), signal:controller.signal
    });
    if (!response.ok || !response.body?.getReader || !response.headers.get('Content-Type')?.startsWith('text/event-stream')) {
      throw new Error('Marker region stream unavailable');
    }
    opened = true;
    noteLifecycle('sse-open');
    window.peloraProfilerCount?.('sse-multiplex-http', 1);
    window.peloraProfilerCount?.('sse-multiplex-regions', regions.length);
    for (const source of sources.values()) source.dispatchEvent(new Event('open'));
    const reader = response.body.getReader();
    const decoder = new TextDecoder('utf-8', {fatal:true});
    let pending = '';
    try {
      while (!controller.signal.aborted) {
        const {value: chunk, done} = await reader.read();
        if (done) {
          pending += decoder.decode();
          if (pending.trim() || [...sources.keys()].some(regionID => !terminalPackets.has(regionID))) {
            throw new Error('Incomplete marker region stream');
          }
          receivedEOF = true;
          for (const [regionID, packet] of terminalPackets) {
            sources.get(regionID)?.dispatchEvent(new MessageEvent('done', {data:packet}));
          }
          break;
        }
        pending += decoder.decode(chunk, {stream:true});
        let end = pending.indexOf('\n\n');
        while (end !== -1) {
          const frame = pending.slice(0, end);
          pending = pending.slice(end + 2);
          const dataStart = frame.indexOf('\ndata: ');
          if (dataStart >= 0) {
            const payloadLine = frame.slice(dataStart + 7);
            const packet = JSON.parse(payloadLine);
            if (!packet || !Number.isInteger(packet.regionID) || packet.regionID < 0 ||
                packet.regionID >= regions.length || typeof packet.event !== 'string') {
              throw new Error('Invalid marker region packet');
            }
            const source = sources.get(packet.regionID);
            const markers = !packet.event || packet.event === 'markers';
            if (source && terminalPackets.has(packet.regionID)) {
              throw new Error('Unexpected marker event after completion');
            }
            if (source && packet.event === 'done') {
              terminalPackets.set(packet.regionID, packet.payload);
              // The producer has stopped delivering points. The slot can
              // move on while this response still awaits checksum validation.
              source.dispatchEvent(new Event('region-terminal'));
              terminalRegions++;
              const outcome = packet.payload === 'end' ?
                (markerRegions.has(packet.regionID) ? 'changed' : 'empty') : packet.payload;
              if (['empty', 'changed', 'unchanged', 'reset', 'error'].includes(outcome)) {
                window.peloraProfilerCount?.('marker-region-' + outcome);
              }
              if (terminalRegions === regions.length && !markerRegions.size) {
                window.peloraProfilerCount?.('marker-requests-without-markers');
              }
              failed ||= !['end', 'unchanged', 'reset'].includes(packet.payload);
              noteLifecycle('sse-region-terminal', {region:packet.regionID, outcome});
            }
            if (source && markers) markerRegions.add(packet.regionID);
            if (source && !firstMarker && markers) {
              firstMarker = true;
              noteLifecycle('sse-first-message');
            }
            if (source && packet.event !== 'done') {
              const payload = markers && typeof packet.payload !== 'string' ?
                {records:packet.payload, bytes:markerPacketBytes(payloadLine)} : packet.payload;
              source.dispatchEvent(new MessageEvent(packet.event || 'message', {
                data:payload, lastEventId:packet.cursor || ''
              }));
            }
          }
          end = pending.indexOf('\n\n');
        }
        if (pending.length > 4 * 1024 * 1024) throw new Error('Marker region frame exceeds its limit');
      }
    } finally {
      reader.releaseLock();
    }
  }
  receiveRegions().catch(function(error) {
    if (!controller.signal.aborted) {
      failed = true;
      if (!opened) markerRegionTransportAvailable = false;
      console.warn('marker region stream failed:', error);
      controller.abort();
    }
  }).finally(function() {
    activeMarkerRegionRequests--;
    const outcome = failed || (sources.size && !controller.signal.aborted) ? 'error' :
      receivedEOF ? 'done' : 'cancelled';
    noteLifecycle('sse-close', {outcome});
    for (const source of [...sources.values()]) source.dispatchEvent(new Event('error'));
    scheduleMarkerDownloads();
  });
}

function newMarkerPartGeneration() {
  return Array.from(crypto.getRandomValues(new Uint32Array(4)), word => word.toString(16).padStart(8, '0')).join('');
}

async function copyMarkerPrefix(entry, isClosed) {
  const generation = newMarkerPartGeneration();
  try {
    for (let index = 0; index < entry.partCount; index++) {
      const markers = await offlineCacheStorage.readMarkerPart(entry.generation, index);
      if (isClosed() || !markers) {
        await offlineCacheStorage.deleteMarkerParts(generation);
        return null;
      }
      await offlineCacheStorage.writeMarkerPart(generation, index, markers);
    }
    return {generation, partCount:entry.partCount, markerCount:entry.markerCount};
  } catch (error) {
    await offlineCacheStorage.deleteMarkerParts(generation);
    throw error;
  }
}

function startMarkerPartWriter(download, prefix) {
  const generation = prefix?.generation || newMarkerPartGeneration();
  let bufferedMarkers = [];
  let bufferedBytes = 0;
  let writingBytes = 0;
  let partCount = prefix?.partCount || 0;
  let markerCount = prefix?.markerCount || 0;
  let failed = false;
  let pending = Promise.resolve();
  function writePart() {
    if (!bufferedMarkers.length || failed) return;
    const markers = bufferedMarkers;
    const bytes = bufferedBytes;
    const index = partCount++;
    bufferedMarkers = [];
    bufferedBytes = 0;
    writingBytes += bytes;
    pending = pending.then(async function() {
      if (!failed) await offlineCacheStorage.writeMarkerPart(generation, index, markers);
    }).catch(function(error) {
      failed = true;
      window.peloraProfilerCount?.('marker-cache-miss-quota');
      console.warn('marker part cache save failed:', error);
    }).finally(function() {
      writingBytes -= bytes;
    });
  }
  return {
    add(marker) {
      if (failed) return;
      const bytes = markerPacketBytes(JSON.stringify(marker));
      if (bufferedBytes && bufferedBytes + bytes > markerPartBytes) writePart();
      if (writingBytes + bufferedBytes + bytes > markerCacheMaxResponseBytes + markerCachePendingWrites || download.byteSize > markerDiskBudget) {
        failed = true;
        window.peloraProfilerCount?.('marker-cache-miss-write-budget');
        return;
      }
      bufferedMarkers.push(marker);
      bufferedBytes += bytes;
      markerCount++;
    },
    async finish(keep) {
      if (!keep) failed = true;
      writePart();
      await pending;
      if (failed) {
        await offlineCacheStorage.deleteMarkerParts(generation);
        return null;
      }
      return {generation, partCount, markerCount};
    }
  };
}

function markerDownloadReason(download) {
  if (download.nextReason) return download.nextReason;
  if (download.cursor) return 'resume';
  if (download.validation) return 'revalidate';
  return download.peripheral ? 'margin' : 'foreground';
}

function startMarkerDownload(download, regionSource) {
  const reason = markerDownloadReason(download);
  download.nextReason = null;
  window.peloraProfilerCount?.('marker-request-reason-' + reason);
  download.state = 'loading';
  activeMarkerDownloads++;
  if (download.cursor) window.peloraProfilerCount?.('markers-download-resumed');
  if (!regionSource && download.cursor?.startsWith('v2.')) {
    const previous = download.markers;
    download.markers = new Map();
    download.byteSize = 0;
    download.cursor = '';
    download.revision = null;
    download.head = null;
    for (const listener of download.listeners) listener.reset(previous);
  }
  const source = regionSource || openProfiledEventSource(download.endpoint, markerDownloadParams(download), reason);
  let partWriter = download.continuingPartWriter;
  download.continuingPartWriter = null;
  download.finishQueuedRetry = null;
  if (download.partPrefix) {
    if (download.cursor) partWriter = startMarkerPartWriter(download, download.partPrefix);
    else offlineCacheStorage.deleteMarkerParts(download.partPrefix.generation).catch(console.warn);
    download.partPrefix = null;
  }
  let slotReleased = false;
  function releaseDownloadSlot() {
    if (slotReleased) return;
    slotReleased = true;
    activeMarkerDownloads--;
  }
  if (regionSource) source.addEventListener('region-terminal', function() {
    releaseDownloadSlot();
    scheduleMarkerDownloads();
  }, {once: true});

  function finish(success, retry = false, unchanged = false) {
    if (download.source !== source) return;
    source.close();
    download.source = null;
    download.cancel = null;
    releaseDownloadSlot();
    if (retry && download.listeners.size) {
      if (partWriter && download.cursor) {
        download.continuingPartWriter = partWriter;
        download.finishQueuedRetry = function() {
          download.continuingPartWriter = null;
          download.finishQueuedRetry = null;
          completeDownload(false, false);
        };
      } else {
        partWriter?.finish(false).catch(error => console.warn('marker part cleanup failed:', error));
      }
      download.state = 'queued';
      scheduleMarkerDownloads();
      return;
    }
    completeDownload(success, unchanged);
  }

  function completeDownload(success, unchanged) {
    const validated = unchanged ? download.validation : null;
    if (validated) {
      download.markers = validated.memoryMarkers || new Map();
      download.diskManifest = validated.generation ? {
        generation: validated.generation, partCount: validated.partCount, markerCount: validated.markerCount
      } : null;
      if (!validated.generation && !validated.memoryMarkers) {
        for (const marker of validated.markers) download.markers.set(markerRenderKey(marker), marker);
      }
      download.summary = validated.summary;
      download.byteSize = validated.byteSize;
      download.cursor = validated.cursor;
    }
    download.validation = null;
    if (success) rememberMarkerStreamHead(download.head);
    download.state = success && (download.cacheable || validated) ? 'ready' :
      !success && download.cursor ? 'partial' : 'failed';
    download.savedAt = Date.now();
    const listeners = [...download.listeners];
    download.listeners.clear();
    for (const listener of listeners) listener.done(success, download.summary, unchanged);
    if (validated && download.head) {
      offlineCacheStorage.updateMarkerStreamHead(validated, download.head)
        .catch(error => console.warn('marker revision cache write failed:', error));
    } else if ((download.cacheable || partWriter) && !window.desktopWebViewMode) {
      const completed = {
        key:download.key, scope:download.scope, query:download.query, summary:download.summary,
        byteSize:download.byteSize, savedAt:download.savedAt, cursor:download.cursor,
        revision:download.revision, head:download.head, trackBounds:download.trackBounds, complete:success
      };
      const persist = partWriter ? partWriter.finish(success || download.cursor.startsWith('v2.')).then(async function(parts) {
        if (!parts) return null;
        try {
          const totals = await offlineCacheStorage.saveMarkerStream({...completed, ...parts});
          if (success && totals && markerDownloads.get(download.key) === download) {
            download.diskManifest = parts;
            download.state = 'ready';
          }
          return totals;
        } catch (error) {
          await offlineCacheStorage.deleteMarkerParts(parts.generation);
          throw error;
        }
      }) : (success || (download.cursor && download.markers.size)) ? offlineCacheStorage.saveMarkerStream({
          ...completed, markers:[...download.markers.values()], markerCount:download.markers.size,
          cursorMarkerCount:download.markers.size
        }) : Promise.resolve(null);
      persist.then(function(totals) {
        if (!totals) return;
        recordMarkerCachePresence(totals.entries > 0);
        return updateMarkerCacheStats(totals);
      }).catch(error => console.warn('marker stream cache save failed:', error));
    }
    pruneMarkerDownloads();
    scheduleMarkerDownloads();
  }
  download.source = source;
  download.cancel = () => finish(false);
  source.addEventListener('open', () => markMapStartup('sse-open'), {once: true});
  function receiveMarkers(event) {
    if (download.source !== source) return;
    const recording = window.peloraProfilerCollecting?.();
    const started = recording && performance.now();
    let records;
    const packed = typeof event.data !== 'string';
    try {
      const decoded = packed ? event.data.records : JSON.parse(event.data);
      records = event.type === 'markers' ? decoded : [decoded];
      if (!Array.isArray(records) || records.some(marker => !marker || !Number.isFinite(marker.lat) || !Number.isFinite(marker.lon))) {
        throw new Error('Invalid marker records');
      }
    } catch (error) {
      console.warn('invalid marker stream message:', error);
      finish(false);
      return;
    }
    markMapStartup('marker-received');
    window.peloraProfilerCount?.('markers-received', records.length);
    if (started) window.peloraProfilerCount('markers-decode-ms', performance.now() - started);
    download.byteSize += packed ? event.data.bytes : markerPacketBytes(event.data) + 1;
    if (download.byteSize > markerCacheMaxResponseBytes && download.cacheable) {
      if (!window.desktopWebViewMode && window.indexedDB) {
        partWriter = startMarkerPartWriter(download);
        for (const marker of download.markers.values()) partWriter.add(marker);
      }
      download.cacheable = false;
      download.markers.clear();
      if (!partWriter) download.cursor = '';
    }
    if (download.cacheable && /^\d{1,6}\.[a-f0-9]{64}$/.test(event.lastEventId) ||
        (download.cacheable || partWriter) && download.revision && event.lastEventId.startsWith('v2.')) {
      download.cursor = event.lastEventId;
    }
    for (const marker of records) {
      if (recording) profileReceivedMarker(marker);
      const markerKey = markerRenderKey(marker);
      if (download.cacheable) {
        const previous = download.markers.get(markerKey);
        if (marker.aggregateKey && previous && !markerWinsCell(marker, previous)) continue;
        download.markers.set(markerKey, marker);
      } else {
        partWriter?.add(marker);
      }
      for (const listener of download.listeners) listener.marker(marker, false, markerKey);
    }
  }
  source.onmessage = receiveMarkers;
  source.addEventListener('markers', receiveMarkers);
  source.addEventListener('bounds', function(event) {
    try {
      download.trackBounds = JSON.parse(event.data);
      for (const listener of download.listeners) listener.bounds?.(download.trackBounds);
    } catch (error) {
      console.warn('invalid marker stream bounds:', error);
    }
  });
  source.addEventListener('meta', function(event) {
    try {
      download.summary = JSON.parse(event.data);
    } catch (error) {
      console.warn('invalid marker stream summary:', error);
    }
  });
  source.addEventListener('revision', function(event) {
    try {
      const revision = JSON.parse(event.data);
      download.revision = revision.revision;
      download.head = revision.head;
    } catch (error) {
      console.warn('invalid marker revision:', error);
      finish(false);
    }
  });
  source.addEventListener('done', function(event) {
    if (event.data === 'reset' && !download.resetOnce) {
      download.resetOnce = true;
      download.nextReason = 'reset';
      download.cacheable = true;
      download.cursor = '';
      download.validation = null;
      download.revision = null;
      download.head = null;
      const replacedMarkers = download.markers;
      download.markers = new Map();
      download.byteSize = 0;
      download.summary = null;
      for (const listener of download.listeners) listener.reset(replacedMarkers);
      finish(false, true);
      return;
    }
    if (event.data === 'error') {
      retryTransport();
      return;
    }
    finish(event.data === 'end' || event.data === 'unchanged', false, event.data === 'unchanged');
  });
  function retryTransport() {
    const resume = !download.restarted && (Boolean(download.cursor) || Boolean(regionSource) && !partWriter);
    download.restarted = true;
    if (resume) download.nextReason = 'transport-retry';
    finish(false, resume);
  }
  source.onerror = retryTransport;
}

function markerPacketBytes(packet) {
  if (!/[^\x00-\x7F]/.test(packet)) return packet.length;
  let bytes = 0;
  for (const character of packet) {
    const code = character.codePointAt(0);
    if (code <= 0x7f) bytes += 1;
    else if (code <= 0x7ff) bytes += 2;
    else if (code <= 0xffff) bytes += 3;
    else bytes += 4;
  }
  return bytes;
}

function profileReceivedMarker(marker) {
  const identity = JSON.stringify([marker.trackID, marker.zoom, marker.id]);
  const revision = JSON.stringify(marker, (field, entry) =>
    field === 'aggregateKey' || field === 'trackType' || field === 'ellipsoidHeight' ? undefined : entry);
  if (profiledMarkerRevisions.get(identity) === revision) {
    window.peloraProfilerCount('markers-duplicate-received');
    window.peloraProfilerCount('markers-duplicate-json-bytes', markerPacketBytes(revision));
  } else {
    window.peloraProfilerCount('markers-unique-received');
  }
  profiledMarkerRevisions.delete(identity);
  profiledMarkerRevisions.set(identity, revision);
  if (profiledMarkerRevisions.size > 8192) profiledMarkerRevisions.delete(profiledMarkerRevisions.keys().next().value);
}

function attachMarkerDownload(download, listener, peripheral, replay = true) {
  clearTimeout(download.idleTimer);
  download.peripheral = download.listeners.size ? download.peripheral && peripheral : peripheral;
  download.listeners.add(listener);
  if (download.trackBounds) listener.bounds?.(download.trackBounds);
  if (replay) for (const [markerKey, marker] of download.markers) listener.marker(marker, true, markerKey);
  scheduleMarkerDownloads();
  return function detach() {
    download.listeners.delete(listener);
    if (download.listeners.size) return;
    download.idleTimer = setTimeout(function() {
      if (download.listeners.size) return;
      if (download.state === 'queued') {
        if (download.finishQueuedRetry) {
          download.finishQueuedRetry();
          return;
        }
        if (download.partPrefix) {
          offlineCacheStorage.deleteMarkerParts(download.partPrefix.generation).catch(console.warn);
          download.partPrefix = null;
        }
        download.state = download.cursor ? 'partial' : 'failed';
        pruneMarkerDownloads();
      }
      if (download.state === 'loading') download.cancel?.();
    }, download.cacheable ? markerDownloadIdleMilliseconds : 0);
  };
}

function isFlightMarkerLayer(layerName) {
  return layerName === 'plane' || layerName === 'orbit' || layerName === 'flight';
}

function startMarkerLayerStream(layerName, params, viewKey, handlers, refreshCache = false, peripheral = false) {
  const state = spatialMapSession && peripheral ? null : markerLayerState[layerName];
  if (isFlightMarkerLayer(layerName)) params.set('spatial', '1');
  const query = parseMarkerStreamQueryParams(params, layerName);
  const requestBounds = unwrapMarkerBounds(query);
  const endpoint = isFlightMarkerLayer(layerName) ? '/stream_filtered_markers' : '/stream_markers';
  const supportsCache = !window.desktopWebViewMode;
  const live = layerName === markerLiveLayerName;
  let closed = false;
  const detachDownloads = new Set();
  let closeStream;
  const session = {
    close: function() {
      closed = true;
      if (closeStream) closeStream(false);
      for (const detach of detachDownloads) detach();
      detachDownloads.clear();
    }
  };
  if (state) {
    state.source.add(session);
    if (!state.pendingStreams) state.streamFailed = false;
    state.pendingStreams++;
    state.loaded = false;
    state.viewKey = viewKey;
  }

  function finish(success, summary, queriedServer) {
    if (closed) return;
    session.close();
    if (state) {
      state.source.delete(session);
      state.streamFailed ||= !success;
      state.pendingStreams--;
      state.loaded = !state.streamFailed && state.pendingStreams === 0;
    }
    if (success) handlers.onDone(summary, queriedServer);
    else handlers.onError();
  }

  function cacheResponse(streamParams, markers, summary, bytes) {
    const streamQuery = parseMarkerStreamQueryParams(streamParams, layerName);
    const scope = markerCacheScope(streamQuery);
    const entry = {
      key: JSON.stringify([scope, streamQuery.minLat, streamQuery.minLon, streamQuery.maxLat, streamQuery.maxLon]),
      scope,
      query: streamQuery, markers: [...markers.values()], summary, byteSize: bytes,
      markerCount: markers.size, savedAt: Date.now()
    };
    offlineCacheStorage.saveMarkerStream(entry).then(function(totals) {
      recordMarkerCachePresence(totals.entries > 0);
      return updateMarkerCacheStats(totals);
    }).catch(function(error) {
      console.warn('marker stream cache save failed:', error);
    });
  }

  function streamRegion(region, provisional, summaries) {
    return new Promise(function(resolve) {
      const streamParams = new URLSearchParams(params);
      const bounds = measurementRequestBounds(region);
      for (const field of ['minLat', 'minLon', 'maxLat', 'maxLon']) streamParams.set(field, bounds[field]);
      const url = new URLSearchParams(streamParams);
      url.set('batch', '1');
      if (measureMapStartup) url.set('perf', '1');
      const source = openProfiledEventSource(endpoint,url);
      const markers = new Map();
      const superseded = new Set();
      let bytes = 0;
      let summary = null;
      closeStream = function(success) {
        source.close();
        closeStream = null;
        if (success) {
          if (summary) summaries.push(summary);
          if (supportsCache && bytes <= markerCacheMaxResponseBytes) cacheResponse(streamParams, markers, summary, bytes);
          handlers.onRegionUpdated?.(region, provisional, superseded);
        }
        resolve(success);
      };
      source.addEventListener('open', function() { markMapStartup('sse-open'); }, {once: true});
      function receiveMarkers(event) {
        let records;
        try {
          const decoded = JSON.parse(event.data);
          records = event.type === 'markers' ? decoded : [decoded];
          if (!Array.isArray(records) || records.some(marker => !marker || !Number.isFinite(marker.lat) || !Number.isFinite(marker.lon))) {
            throw new Error('Invalid marker records');
          }
        } catch (error) {
          console.warn('invalid marker stream message:', error);
          closeStream(false);
          return;
        }
        markMapStartup('marker-received');
        window.peloraProfilerCount?.('markers-received',records.length);
        if (supportsCache && bytes <= markerCacheMaxResponseBytes) {
          // UTF-16 length times three bounds the UTF-8 bytes without re-encoding.
          bytes += event.data.length * 3 + 1;
          if (bytes > markerCacheMaxResponseBytes) markers.clear();
        }
        for (const marker of records) {
          const key = markerRenderKey(marker);
          const replacesCache = provisional.has(key);
          if (replacesCache) superseded.add(key);
          if (supportsCache && bytes <= markerCacheMaxResponseBytes) markers.set(key, marker);
          handlers.onMarker(marker, false, replacesCache);
        }
      }
      source.onmessage = receiveMarkers;
      source.addEventListener('markers', receiveMarkers);
      source.addEventListener('meta', function(event) {
        try {
          summary = JSON.parse(event.data);
        } catch (error) {
          console.warn('invalid marker stream summary:', error);
        }
      });
      source.addEventListener('done', function(event) { closeStream(event.data === 'end'); });
      source.onerror = function() { closeStream(false); };
    });
  }

  function sharedRegion(region, provisional, summaries, existing, validating = false) {
    return new Promise(function(resolve) {
      const streamParams = new URLSearchParams(params);
      const bounds = measurementRequestBounds(region);
      for (const field of ['minLat', 'minLon', 'maxLat', 'maxLon']) streamParams.set(field, bounds[field]);
      const streamQuery = parseMarkerStreamQueryParams(streamParams, layerName);
      const key = markerDownloadKey(streamQuery);
      let download = existing || markerDownloads.get(key);
      if (!existing && download?.state === 'ready' && !download.diskManifest && !refreshCache && (download.revision ?
          Boolean(markerHistoryHead && download.head === markerHistoryHead) :
          Date.now() - download.savedAt < markerCacheFreshMilliseconds)) {
        for (const marker of download.markers.values()) {
          if (boundsContainPoint(region, marker.lat, marker.lon)) handlers.onMarker(marker, false, false);
        }
        resolve(true);
        return;
      }
      if (!download || (!download.cacheable && !download.partPrefix && !download.continuingDiskPrefix && !download.continuingPartWriter) || download.state === 'failed' || (download.state === 'ready' && !download.cursor)) {
        download = {
          key, query: streamQuery, scope: markerCacheScope(streamQuery), params: streamParams, endpoint,
          state: 'queued', markers: new Map(), listeners: new Set(), cacheable: true,
          byteSize: 0, cursor: '', summary: null, peripheral
        };
        markerDownloads.set(key, download);
      } else {
        window.peloraProfilerCount?.('markers-inflight-reused');
        if (download.state === 'partial' || download.state === 'ready' || download.state === 'stale') {
          download.state = 'queued';
          download.restarted = false;
          download.resetOnce = false;
        }
      }
      const superseded = new Set();
      let resumedDiskPrefix = Boolean(download.partPrefix || download.continuingDiskPrefix);
      if (validating) {
        for (const key of download.markers.keys()) {
          if (provisional.has(key)) superseded.add(key);
        }
      }
      const listener = {
        marker: function(marker, replay, markerKey) {
          if (!boundsContainPoint(region, marker.lat, marker.lon)) return;
          const replacesCache = provisional.has(markerKey);
          if (resumedDiskPrefix && replacesCache && marker.aggregateKey &&
              !markerWinsCell(marker, provisional.get(markerKey))) return;
          if (replacesCache) superseded.add(markerKey);
          handlers.onMarker(marker, Boolean(replay), replacesCache);
        },
        reset: function(replacedMarkers) {
          resumedDiskPrefix = false;
          download.continuingDiskPrefix = false;
          for (const [markerKey, marker] of replacedMarkers) {
            if (boundsContainPoint(region, marker.lat, marker.lon)) provisional.set(markerKey, marker);
          }
          superseded.clear();
        },
        done: function(success, summary, unchanged) {
          detachDownloads.delete(release);
          if (closed) return;
          if (success) {
            if (summary && ['visibleMinLat', 'visibleMinLon', 'visibleMaxLat', 'visibleMaxLon'].every(field =>
              query[field] === download.query[field]) && !existing) summaries.push(summary);
            if (!unchanged && !resumedDiskPrefix) handlers.onRegionUpdated?.(region, provisional, superseded);
          }
          resolve(success);
        }
      };
      const detach = attachMarkerDownload(download, listener, peripheral, !validating);
      const release = function() {
        detach();
        resolve(false);
      };
      detachDownloads.add(release);
    });
  }

  async function load() {
    const online = navigator.onLine;
    let missing = [requestBounds];
    const provisional = new Map();
    const summaries = [];
    const scope = markerCacheScope(query);
    function readyDownloads() {
      return [...markerDownloads.values()].filter(download =>
        download.scope === scope && download.state === 'ready' &&
        markerCoverageIntersections(requestBounds, unwrapMarkerBounds(download.query)).length
      );
    }
    function freshCoverage(entry) {
      return !online || (!refreshCache && (entry.revision ?
        Boolean(markerHistoryHead && entry.head === markerHistoryHead) :
        Date.now() - entry.savedAt < markerCacheFreshMilliseconds));
    }
    let diskEntries = [];
    let ready = live ? [] : readyDownloads();
    const memoryCoverage = ready.reduce(function(remaining, download) {
      return remaining.length && !download.diskManifest && freshCoverage(download)
        ? subtractMarkerCoverage(remaining, unwrapMarkerBounds(download.query)) : remaining;
    }, missing);
    if (memoryCoverage.length && supportsCache && (!online || (!live && markerCacheMayHaveCoverage()))) {
      try {
        diskEntries = await loadCachedMarkerRegions(query, requestBounds, !online);
      } catch (error) {
        console.warn('marker stream cache read failed:', error);
      }
      // Another view may finish a download while IndexedDB was reading.
      if (!live) ready = readyDownloads();
    }
    let cached = ready.map(download => ({
      ...download, ...download.diskManifest, complete: true, memoryDownload: download,
      memoryMarkers: download.diskManifest ? null : download.markers,
      markers: download.markers.values()
    }));
    const inMemoryKeys = new Set(cached.map(entry => entry.key));
    cached = cached.concat(diskEntries.filter(entry => !inMemoryKeys.has(entry.key)));
    cached.sort((first, second) => second.savedAt - first.savedAt);
    if (closed) return;
    const newerCoverage = [];
    const stale = [];
    const revisionCandidates = [];
    const headCheck = online && cached.some(entry => entry.revision) ? checkMarkerHistory(refreshCache) : null;
    let firstCachedMarker = true;
    window.peloraProfilerCount?.(cached.length?'marker-cache-hit':'marker-cache-miss');
    if (cached.length) markMapStartup('marker-cache-hit');
    for (const entry of cached) {
      const partial = entry.complete === false;
      const fresh = !partial && freshCoverage(entry);
      const coverage = unwrapMarkerBounds(entry.query);
      if (!fresh && !live && entry.cursor && (!entry.revision || partial) &&
          (Array.isArray(entry.markers) ? entry.cursorMarkerCount === entry.markers.length :
            Boolean(entry.memoryMarkers || (entry.generation && markerRegionTransportAvailable)))) stale.push(entry);
      let complete = true;
      for (let part = 0; part < (entry.generation ? entry.partCount : 1); part++) {
        const markers = entry.generation ? await offlineCacheStorage.readMarkerPart(entry.generation, part) : entry.markers;
        if (closed) return;
        if (!markers) {
          complete = false;
          if (entry.memoryDownload && markerDownloads.get(entry.key) === entry.memoryDownload) {
            markerDownloads.delete(entry.key);
          }
          window.peloraProfilerCount?.('marker-cache-miss-part-evicted');
          break;
        }
        for (const marker of markers) {
          if (!boundsContainPoint(requestBounds, marker.lat, marker.lon) ||
              newerCoverage.some(bounds => boundsContainPoint(bounds, marker.lat, marker.lon))) continue;
          if (!fresh) provisional.set(markerRenderKey(marker), marker);
          handlers.onMarker(marker, !fresh, false);
          if (firstCachedMarker && !document.hidden) {
            firstCachedMarker = false;
            await new Promise(resolve => requestAnimationFrame(() => setTimeout(resolve, 0)));
            if (closed) return;
          }
        }
      }
      if (!complete || partial) continue;
      if (fresh) {
        if (entry.memoryDownload && markerDownloads.get(entry.key) === entry.memoryDownload) {
          markerDownloads.delete(entry.key);
          markerDownloads.set(entry.key, entry.memoryDownload);
        }
        if ((entry.markerCount ?? entry.memoryMarkers?.size ?? entry.markers?.length) === 0) {
          window.peloraProfilerCount?.('marker-empty-region-cache-hit');
        }
        missing = subtractMarkerCoverage(missing, coverage);
      }
      else if (entry.revision) revisionCandidates.push(entry);
      newerCoverage.push(coverage);
      const visibleBounds = unwrapMarkerBounds({
        minLat: Number(entry.query.visibleMinLat), minLon: Number(entry.query.visibleMinLon),
        maxLat: Number(entry.query.visibleMaxLat), maxLon: Number(entry.query.visibleMaxLon)
      });
      // A cached summary describes its recorded visible rectangle, which may
      // include points outside the current view when only a strip overlaps.
      if (fresh && entry.summary && ['visibleMinLat', 'visibleMinLon', 'visibleMaxLat', 'visibleMaxLon'].every(field =>
        query[field] === entry.query[field]) && markerCoverageIntersections(requestBounds, visibleBounds).length) summaries.push(entry.summary);
    }
    if (cached.length) {
      latestCacheTrafficMode = 'cache';
      renderOfflineCacheStatus();
    }
    if (!online) {
      finish(cached.length > 0, combineMarkerRegionSummaries(summaries));
      return;
    }
    if (headCheck) {
      const head = await headCheck;
      if (closed) return;
      for (const entry of revisionCandidates) {
        if (head && entry.head === head) missing = subtractMarkerCoverage(missing, unwrapMarkerBounds(entry.query));
        else if (markerRegionTransportAvailable) stale.push(entry);
      }
    }
    const shared = [];
    let reusedRegions = 0;
    if (!live) {
      for (const entry of stale) {
        const coverage = unwrapMarkerBounds(entry.query);
        const uncovered = missing.flatMap(bounds => markerCoverageIntersections(bounds, coverage));
        if (!uncovered.length) continue;
        let download = markerDownloads.get(entry.key);
        if (download?.state === 'ready' && download.revision === entry.revision &&
            markerHistoryHead && download.head === markerHistoryHead) {
          missing = subtractMarkerCoverage(missing, coverage);
          reusedRegions++;
          continue;
        }
        if (!download?.cacheable || download.state === 'failed' || (entry.revision && download.state === 'ready')) {
          let prefix = null;
          const validateRevision = entry.revision && entry.complete !== false;
          // A complete disk manifest is already shown provisionally. Without
          // a revision, let normal coverage fetching replace it from scratch.
          if (entry.generation && entry.complete !== false && !validateRevision) continue;
          if (entry.generation && !validateRevision) {
            try {
              prefix = await copyMarkerPrefix(entry, () => closed);
            } catch (error) {
              console.warn('marker prefix cache read failed:', error);
            }
            if (closed) {
              if (prefix) offlineCacheStorage.deleteMarkerParts(prefix.generation).catch(console.warn);
              return;
            }
            if (!prefix) continue;
          }
          const streamParams = new URLSearchParams(params);
          for (const field of ['minLat', 'minLon', 'maxLat', 'maxLon', 'visibleMinLat', 'visibleMinLon', 'visibleMaxLat', 'visibleMaxLon']) {
            streamParams.set(field, entry.query[field]);
          }
          download = {
            key: entry.key, scope, query: entry.query, endpoint, params: streamParams, peripheral,
            state:'stale',
            markers: validateRevision || prefix ? new Map() : entry.memoryMarkers ? new Map(entry.memoryMarkers) :
              new Map(entry.markers.map(marker => [markerRenderKey(marker), marker])),
            listeners:new Set(), cacheable:!prefix, partPrefix:prefix, continuingDiskPrefix:Boolean(prefix),
            byteSize:validateRevision ? 0 : entry.byteSize,
            cursor:validateRevision ? '' : entry.cursor, validation:validateRevision ? entry : null,
            revision:entry.revision, head:entry.head, summary:entry.summary
          };
          markerDownloads.set(entry.key, download);
        }
        for (const region of uncovered) {
          shared.push(sharedRegion(region, provisional, summaries, download, true));
          reusedRegions++;
        }
        missing = subtractMarkerCoverage(missing, coverage);
      }
      for (const download of markerDownloads.values()) {
        if (download.scope !== scope || !download.cacheable ||
            (download.state !== 'loading' && download.state !== 'queued' && download.state !== 'partial')) continue;
        if (download.state === 'partial' && Date.now() - download.savedAt >= markerCacheFreshMilliseconds) continue;
        const coverage = unwrapMarkerBounds(download.query);
        for (const region of missing.flatMap(bounds => markerCoverageIntersections(bounds, coverage))) {
          shared.push(sharedRegion(region, provisional, summaries, download));
          reusedRegions++;
        }
        missing = subtractMarkerCoverage(missing, coverage);
      }
    }
    window.peloraProfilerCount?.('viewport-missing-regions', missing.length);
    window.peloraProfilerCount?.('viewport-reused-regions', reusedRegions + cached.length);
    if (!live) {
      for (const region of missing) shared.push(sharedRegion(region, provisional, summaries));
    }
    let success = true;
    if (live) {
      for (const region of missing) {
        if (closed) return;
        if (!await streamRegion(region, provisional, summaries)) success = false;
      }
    }
    if ((await Promise.all(shared)).some(result => !result)) success = false;
    if (closed) return;
    if (!success && live && supportsCache) {
      const [fallback] = await loadCachedMarkerRegions(query, requestBounds, true);
      if (closed) return;
      if (fallback) {
        for (const marker of fallback.markers) {
          if (boundsContainPoint(requestBounds, marker.lat, marker.lon)) handlers.onMarker(marker);
        }
        finish(true, fallback.summary);
        return;
      }
    }
    if (missing.length && success) {
      latestCacheTrafficMode = 'network';
      renderOfflineCacheStatus();
    }
    finish(success, combineMarkerRegionSummaries(summaries), missing.length > 0);
  }

  load().catch(function(error) {
    console.warn('marker layer load failed:', error);
    finish(false);
  });
  return session;
}

function combineMarkerRegionSummaries(summaries) {
  if (!summaries.length) return null;
  const visible = summaries.filter(summary => summary.visibleCount > 0);
  return {
    visibleCount: visible.reduce((count, summary) => count + summary.visibleCount, 0),
    visibleMinTs: visible.length ? Math.min(...visible.map(summary => summary.visibleMinTs)) : 0,
    visibleMaxTs: visible.length ? Math.max(...visible.map(summary => summary.visibleMaxTs)) : 0
  };
}

function updateLiveLayerOnly(state, options) {
  const opts = options || {};
  const manageLoadingOverlay = opts.manageLoadingOverlay !== false;
  initMarkerLayers();
  if (!map || !markerLayerGroups) {
    return;
  }
  // Keep live refresh isolated so toggling it never tears down base layers.
  const viewKey = buildMarkerViewKey();
  if (viewKey) {
    markerViewKey = viewKey;
  }
  if (!markerRenderState) {
    markerRenderState = createMarkerRenderState(map.getZoom());
  }
  syncMarkerLayerVisibility(state);
  const loadingEl = document.getElementById('loadingOverlay');
  const liveEnabled = markerLayerEnabled(markerLiveLayerName, state);

  if (liveEnabled && window.safecastRealtimeEnabled) {
    if (manageLoadingOverlay && loadingEl) {
      loadingEl.style.display = 'block';
    }
    closeMarkerLayerStream(markerLiveLayerName);
    clearMarkerLayerGroup(markerLiveLayerName);
    const viewport = visibleMeasurementViewport();
    if (!viewport) { if (manageLoadingOverlay && loadingEl) loadingEl.style.display = 'none'; return; }
    const requestBounds = spatialMapSession ? viewport.bounds : expandBoundsSnapshot(viewport.bounds, 0.5);
    const params = new URLSearchParams({
      zoom: viewport.zoom,
      ...measurementRequestBounds(requestBounds),
      realtime: '1',
      liveOnly: '1',
    });
    startMarkerLayerStream(markerLiveLayerName, params, viewKey, {
      onMarker: function(m) {
        if (m && typeof m.speed === 'number' && m.speed < 0) {
          const queue = [{ marker: m, layerName: markerLiveLayerName }];
          queue.forEach(function(entry) {
            const group = markerLayerGroups[entry.layerName];
            if (!group) {
              return;
            }
            const nowSec = Date.now() / 1000;
            const icon = markerRenderState.livePlacement ? buildRealtimeIcon(entry.marker, map.getZoom(), nowSec) : null;
            if (!icon) {
              return;
            }
            const placedLatLng = markerRenderState.livePlacement.place(L.latLng(entry.marker.lat, entry.marker.lon), icon.radius);
            const marker = createMapRealtimeMarker([placedLatLng.lat, placedLatLng.lng], icon)
            .bindTooltip(() => getTooltipContent(entry.marker), { direction:'top', className:'custom-tooltip', offset:[0,-8], interactive:true })
            .bindPopup(getPopupContent(entry.marker), { className: 'live-marker-popup' });
            marker.doseRate = entry.marker.doseRate;
            marker.date = entry.marker.date;
            marker.isRealtime = true;
            marker.sourceMarker = entry.marker;
            marker.markerLat = entry.marker.lat;
            marker.markerLon = entry.marker.lon;
            const markerKey = markerRenderKey(entry.marker);
            removeMarkerByKey(markerKey);
            marker.markerKey = markerKey;
            marker.layerGroupName = entry.layerName;
            circleMarkers[markerKey] = marker;
            group.addLayer(marker);
          });
        }
      },
      onDone: function() {
        if (manageLoadingOverlay && loadingEl) {
          loadingEl.style.display = 'none';
        }
      },
      onError: function() {
        if (manageLoadingOverlay && loadingEl) {
          loadingEl.style.display = 'none';
        }
      },
    });
  } else {
    closeMarkerLayerStream(markerLiveLayerName);
    clearMarkerLayerGroup(markerLiveLayerName);
    if (manageLoadingOverlay && loadingEl) {
      loadingEl.style.display = 'none';
    }
  }

  markerFilterState = cloneMarkerFilterState(state);
}

function updateMapMarkers(loadingEl, forceReload, loadToken, viewport) {
  initMarkerLayers();
  if (!map || !markerLayerGroups) {
    markerSettledToken = loadToken;
    if (loadingEl) loadingEl.style.display = 'none';
    return;
  }

  const state = loadSpeedFilterState();
  const prevState = markerFilterState;
  const baseChanged = baseFiltersChanged(prevState, state);
  const liveChanged = liveFilterChanged(prevState, state);
  const viewKey = buildMarkerViewKey(viewport);
  const viewChanged = viewKey && viewKey !== markerViewKey;
  const {bounds: viewportBounds, zoom} = viewport;
  const coverageBounds = snapMarkerCoverage(viewportBounds, zoom);
  const spatialSession = spatialMapSession;
  const spatial = Boolean(spatialSession);
  const prefetchBounds = snapMarkerCoverage(expandBoundsSnapshot(viewportBounds, 0.5, spatial), zoom);
  const regions = mapMeasurementRegions(viewport, coverageBounds);
  const previousViewport = markerViewportState;
  const anyBaseEnabled = markerLayerNames.some(function(name) {
    return markerLayerEnabled(name, state);
  });
  const shouldReload = forceReload || viewChanged || (anyBaseEnabled && (!previousViewport || !previousViewport.bounds));
  const sameRenderer = previousViewport?.spatial === Boolean(spatialMapSession);
  const canUseIncrementalReload = shouldReload && !forceReload && !baseChanged && sameRenderer &&
    Boolean(previousViewport?.bounds) && (spatialMapSession || previousViewport.zoom === zoom);
  const previousRegions = canUseIncrementalReload
    ? (spatialMapSession ? previousViewport.regions : [{zoom, bounds: previousViewport.bounds}])
    : [];
  const missingRegions = missingMeasurementRegions(regions, previousRegions);
  if (shouldReload) {
    markerViewKey = viewKey;
  }

  const savedRange = loadCustomDateRangeState();
  const dateRangeKey = savedRange?.join(':') || '';
  const dateRangeChanged = dateRangeKey !== markerDateRangeKey;
  markerDateRangeKey = dateRangeKey;
  if (forceReload || dateRangeChanged) discardRetainedSpatialMarkers();
  if (spatialSession && (forceReload || dateRangeChanged || baseChanged)) {
    spatialSession.markerPrefetch?.close();
    spatialSession.markerPrefetch = null;
  }

  const retiringLayers = new Map();
  const sameRenderScale = markerRenderState?.spatial === spatial && markerRenderState.zoom === zoom;
  // Graphics can already cover the overlap while the network is still
  // loading it. Only confirmed coverage can suppress requests for that area.
  const retainGraphics = !dateRangeChanged && (previousViewport
    ? (!forceReload || sameRenderer && previousViewport.zoom === zoom)
    : (!forceReload && sameRenderScale));
  if (shouldReload && !canUseIncrementalReload) {
    if (retainGraphics) {
      if (!sameRenderScale && !spatial) {
        for (const name of markerLayerNames) retiringLayers.set(name, markerLayerGroups[name].getLayers());
      }
    } else {
      clearMarkerLayerGroups();
    }
    markerRenderState = createMarkerRenderState(zoom);
  } else if (!markerRenderState) {
    markerRenderState = createMarkerRenderState(map.getZoom());
  }

  syncMarkerLayerVisibility(state);

  const renderQueue = [];
  const queuedMarkers = new Map();
  const deferredRegionRetirements = [];
  let outdatedMarkerScan = null;
  let renderQueueIndex = 0;
  let renderFrame = null;
  let previousRenderFrame = 0;
  let pendingRenderItems = 0;
  const measureViewport = Boolean(window.peloraProfilerEvent);
  const viewportStarted = measureViewport ? performance.now() : 0;
  const viewportVisibilityGeneration = profilerVisibilityGeneration;
  const viewportStartedVisible = measureViewport && !document.hidden;
  let firstVisibleMarkerRendered = false;
  let streamsFinalized = false;
  let foregroundMeasured = false;
  let visibleNetworkUsed = false;
  let prefetchStarted = false;
  let prefetchRunning = false;
  let prefetchFailed = false;
  const prefetchRequests = [];
  const prioritizeViewport = shouldReload && !canUseIncrementalReload;
  const peripheralRegions = !spatial && prioritizeViewport ? buildIncrementalBoundsRegions(coverageBounds, prefetchBounds) : [];

  releaseViewportRenderQueue = function() {
    if (renderFrame !== null) cancelAnimationFrame(renderFrame);
    renderFrame = null;
    window.peloraProfilerCount?.('render-queue-obsolete-jobs', pendingRenderItems);
    renderQueue.length = 0;
    queuedMarkers.clear();
    outdatedMarkerScan = null;
    deferredRegionRetirements.length = 0;
    if (spatialSession) spatialSession.continueMarkerPrefetch = null;
    renderQueueIndex = 0;
    pendingRenderItems = 0;
    if (!foregroundMeasured) {
      window.peloraProfilerCount?.('viewport-superseded');
      window.peloraProfilerEvent?.('viewport-superseded', {
        load: loadToken, startedAtMS: Math.round(viewportStarted),
        elapsedMS: Math.round(performance.now() - viewportStarted)
      });
    }
  };

  function isActiveLoad() {
    return loadToken === markerLoadToken;
  }

  function viewportWasVisible() {
    return viewportStartedVisible && !document.hidden && viewportVisibilityGeneration === profilerVisibilityGeneration;
  }

  function enqueueMarker(marker, layerName, provisional, replacesCache, requestRegion) {
    if (!isActiveLoad()) {
      return;
    }
    // Queue the canvas redraw as soon as the first visible sample arrives.
    // A burst of EventSource callbacks can otherwise delay the render queue's first frame.
    if (!firstVisibleMarkerRendered && boundsContainPoint(viewportBounds, marker.lat, marker.lon)) {
      firstVisibleMarkerRendered = true;
      renderQueuedMarker(marker, layerName, provisional, replacesCache, requestRegion);
      if (measureViewport && viewportWasVisible()) requestAnimationFrame(() => {
        if (isActiveLoad() && viewportWasVisible()) window.peloraProfilerEvent('viewport-first-marker-frame', {
          load: loadToken, elapsedMS: Math.round(performance.now() - viewportStarted)
        });
      });
      return;
    }
    const entry = {marker, layerName, provisional, replacesCache, requestRegion};
    const key = layerMarkerKey(marker, layerName, requestRegion.zoom);
    if (provisional || replacesCache) {
      queuedMarkers.delete(key);
    } else {
      const queued = queuedMarkers.get(key);
      if (queued?.requestRegion === requestRegion && (marker.aggregateKey || queued.marker === marker)) {
        if (marker.aggregateKey && markerWinsCell(marker, queued.marker)) queued.marker = marker;
        window.peloraProfilerCount?.('markers-render-coalesced');
        return;
      }
      entry.markerKey = key;
      queuedMarkers.set(key, entry);
    }
    enqueueMarkerRender(entry);
  }

  function enqueueMarkerRender(entry) {
    // Reconciliation must see every marker queued before it.
    if (entry.reconcile) queuedMarkers.clear();
    entry.queuedAt = performance.now();
    renderQueue.push(entry);
    pendingRenderItems += 1;
    window.peloraProfilerCount?.('render-queue-peak',pendingRenderItems,true);
    if (renderFrame === null) renderFrame = requestAnimationFrame(drainRenderQueue);
  }

  function drainRenderQueue(frameTime) {
    renderFrame = null;
    if (!isActiveLoad()) return;
    const budget = viewportRenderBudget(previousRenderFrame, frameTime);
    if (previousRenderFrame) recordRenderSample('render-active-frame-interval', frameTime - previousRenderFrame);
    previousRenderFrame = frameTime;
    const start = performance.now();
    const deadline = start + budget;
    const oldest = renderQueue[renderQueueIndex];
    if (oldest) {
      const age = start - oldest.queuedAt;
      window.peloraProfilerCount?.('render-queue-age-ms-peak', age, true);
      recordRenderSample('render-queue-age', age);
    }
    // Let arriving foreground markers and viewport cleanup both advance.
    const markerDeadline = outdatedMarkerScan ? start + budget / 2 : deadline;
    while (renderQueueIndex < renderQueue.length && performance.now() < markerDeadline) {
      const entry = renderQueue[renderQueueIndex];
      const operationStarted = window.peloraProfilerEvent ? performance.now() : 0;
      let complete = true;
      if (entry.reconcile) complete = entry.reconcile(markerDeadline) !== false;
      else renderQueuedMarker(entry.marker, entry.layerName, entry.provisional, entry.replacesCache, entry.requestRegion);
      recordSlowRenderOperation(operationStarted, loadToken, entry.operation || (entry.reconcile ? 'reconcile' : 'render-marker'));
      if (!complete) break;
      renderQueue[renderQueueIndex] = null;
      renderQueueIndex += 1;
      if (entry.markerKey && queuedMarkers.get(entry.markerKey) === entry) queuedMarkers.delete(entry.markerKey);
      pendingRenderItems -= 1;
    }
    if (outdatedMarkerScan) {
      const scanStarted = performance.now();
      while (performance.now() - scanStarted < budget / 2) {
        if (!outdatedMarkerScan.next().done) continue;
        outdatedMarkerScan = null;
        for (const {layerName, reconcile} of deferredRegionRetirements) {
          if (retiringLayers.has(layerName)) enqueueMarkerRender({operation: 'retire-region', reconcile});
        }
        deferredRegionRetirements.length = 0;
        break;
      }
      recordSlowRenderOperation(scanStarted, loadToken, 'remove-outdated-markers');
    }
    if (window.peloraProfilerCount) {
      const elapsed = performance.now() - start;
      window.peloraProfilerCount('render-frame-processing-ms-peak', elapsed, true);
      window.peloraProfilerCount('render-frame-processing-ms-total', elapsed);
      window.peloraProfilerCount('render-processing-frames');
      recordRenderSample('render-frame-processing', elapsed);
    }
    if ((renderQueueIndex < renderQueue.length || outdatedMarkerScan) && renderFrame === null) {
      renderFrame = requestAnimationFrame(drainRenderQueue);
    }
    if (renderQueueIndex < renderQueue.length) return;
    renderQueue.length = 0;
    renderQueueIndex = 0;
    if (outdatedMarkerScan) return;
    previousRenderFrame = null;
    finalizeStreams();
  }

  function layerMarkerKey(marker, layerName, requestZoom) {
    const key = markerRenderKey(marker);
    return marker.aggregateKey ? layerName + ':' + requestZoom + ':' + key : key;
  }

  function resizeSpatialMarker(marker) {
    const radius = getRadius(marker.doseRate, map.getZoom());
    if (marker.options.radius !== radius) marker.setRadius(radius);
  }

  function showRetainedSpatialMarker(markerKey, marker) {
    spatialSession.retainedMarkers.delete(markerKey);
    circleMarkers[markerKey] = marker;
    resizeSpatialMarker(marker);
    spatialSession.view.add(marker, true);
  }

  function renderQueuedMarker(m, layerName, provisional, replacesCache, requestRegion) {
    window.peloraProfilerCount?.('marker-render-submissions');
    const group = markerLayerGroups[layerName];
    if (!group) {
      return;
    }
    if (markerLayerNames.includes(layerName)) m.trackType = layerName === 'orbit' ? 'plane' : layerName;
    const markerKey = layerMarkerKey(m, layerName, requestRegion.zoom);
    const retainedMarkers = spatialMapSession?.retainedMarkers;
    const retained = retainedMarkers?.get(markerKey);
    if (retained && retained.marker.measurementZoom === requestRegion.zoom &&
        retained.marker.rawMeasurement === Boolean(requestRegion.raw) &&
        retained.marker.layerGroupName === layerName) {
      showRetainedSpatialMarker(markerKey, retained.marker);
    }
    const existing = circleMarkers[markerKey];
    if (existing?.layerGroupName === layerName && existing.sourceMarker) {
      const sameRecord = existing.sourceMarker === m;
      const sameScale = existing.measurementZoom === requestRegion.zoom && existing.rawMeasurement === Boolean(requestRegion.raw);
      if (sameScale && (sameRecord || (!replacesCache && (m.aggregateKey ?
          !markerWinsCell(m, existing.sourceMarker) : existing.sourceMarker.id === m.id)))) {
        if (!provisional) existing.provisionalCache = false;
        existing.markerViewportGeneration = loadToken;
        window.peloraProfilerCount?.('markers-render-reused');
        return;
      }
      const previous = existing.sourceMarker;
      const sameAltitude = previous.ellipsoidHeight === m.ellipsoidHeight &&
        previous.popupAltitude?.aboveGround === m.popupAltitude?.aboveGround &&
        previous.popupAltitude?.groundEstimated === m.popupAltitude?.groundEstimated &&
        previous.popupAltitude?.seaLevelEstimated === m.popupAltitude?.seaLevelEstimated &&
        previous.earthFixed?.[0] === m.earthFixed?.[0] &&
        previous.earthFixed?.[1] === m.earthFixed?.[1] &&
        previous.earthFixed?.[2] === m.earthFixed?.[2];
      if (sameScale && !existing.isRealtime && m.speed >= 0 && previous.lat === m.lat &&
          previous.lon === m.lon && (!spatialMapSession || sameAltitude)) {
        existing.sourceMarker = m;
        existing.doseRate = m.doseRate;
        existing.date = m.date;
        existing.provisionalCache = provisional;
        existing.markerViewportGeneration = loadToken;
        existing.setRadius(getRadius(m.doseRate, spatialMapSession ? map.getZoom() : zoom));
        if (!spatialMapSession) existing.setStyle({fillColor:getGradientColor(m.doseRate), fillOpacity:getFillOpacity(m.speed)});
        window.peloraProfilerCount?.('markers-render-updated-in-place');
        if (boundsContainPoint(viewportBounds, m.lat, m.lon)) markFirstMarkerFrame();
        return;
      }
    }
    let marker;
    if (m.speed < 0) { // realtime marker with value inside the circle
      const nowSec = Date.now() / 1000;
      const icon = markerRenderState.livePlacement ? buildRealtimeIcon(m, zoom, nowSec) : null;
      if (!icon) {
        return;
      }
      const placedLatLng = markerRenderState.livePlacement.place(L.latLng(m.lat, m.lon), icon.radius);
      marker = createMapRealtimeMarker([placedLatLng.lat, placedLatLng.lng], icon)
      .bindTooltip(() => getTooltipContent(m), { direction:'top', className:'custom-tooltip', offset:[0,-8], interactive:true })
      .bindPopup(getPopupContent(m), { className: 'live-marker-popup' });
    } else {
      marker = createDoseMarkerWithContrastOutline(m.lat, m.lon, m.doseRate, m.speed, spatialMapSession ? map.getZoom() : zoom);
      marker.bindTooltip(() => getTooltipContent(marker.sourceMarker), { direction:'top', className:'custom-tooltip track-marker-tooltip', offset:[0,-8], interactive:true });
      bindTrackMarkerPopup(marker, m);
    }

    marker.doseRate = m.doseRate;
    marker.date = m.date;
    marker.isRealtime = m.speed < 0;
    marker.sourceMarker = m;
    marker.markerLat = m.lat;
    marker.markerLon = m.lon;
    marker.provisionalCache = provisional;
    marker.measurementZoom = requestRegion.zoom;
    marker.rawMeasurement = Boolean(requestRegion.raw);
    marker.markerViewportGeneration = loadToken;
    removeMarkerByKey(markerKey);
    marker.markerKey = markerKey;
    marker.layerGroupName = layerName;
    circleMarkers[markerKey] = marker;
    group.addLayer(marker);
    window.peloraProfilerCount?.('markers-render-created');
    if (boundsContainPoint(viewportBounds, m.lat, m.lon)) markFirstMarkerFrame();
    if (m.speed >= 0) {
      attachTrackMarkerHitTarget(marker, m, group);
    }
    if (m.speed >= 0 && !spatialMapSession && markerRenderState.pruneOverlap) {
      markerRenderState.pruneOverlap(markerKey, m.lat, m.lon, marker.options && marker.options.radius, m.doseRate);
    }
  }

  let fallbackMinTs = Infinity;
  let fallbackMaxTs = -Infinity;
  let fallbackMarkerCount = 0;
  let visibleSummaryMinTs = Infinity;
  let visibleSummaryMaxTs = -Infinity;
  let visibleSummaryMarkerCount = 0;
  let visibleSummarySeen = false;
  let pendingStreams = 0;
  let baseStreamFailed = false;
  let foregroundStreamFailed = false;

  function mergeVisibleSummary(summary, allowSliderSummary) {
    if (!allowSliderSummary || !summary || typeof summary !== 'object') {
      return;
    }
    if (!Object.prototype.hasOwnProperty.call(summary, 'visibleCount')) {
      return;
    }
    visibleSummarySeen = true;
    const visibleCount = Number(summary.visibleCount) || 0;
    const visibleMinTs = Number(summary.visibleMinTs);
    const visibleMaxTs = Number(summary.visibleMaxTs);
    visibleSummaryMarkerCount += visibleCount;
    if (visibleCount > 0 && Number.isFinite(visibleMinTs) && Number.isFinite(visibleMaxTs)) {
      visibleSummaryMinTs = Math.min(visibleSummaryMinTs, visibleMinTs);
      visibleSummaryMaxTs = Math.max(visibleSummaryMaxTs, visibleMaxTs);
    }
  }

  function finalizeStreams() {
    if (!isActiveLoad() || streamsFinalized || pendingStreams > 0 || pendingRenderItems > 0 || outdatedMarkerScan) {
      return;
    }
    streamsFinalized = true;
    window.peloraProfilerEvent?.('viewport-queue-complete',{load:loadToken});
    if (!foregroundMeasured) {
      foregroundMeasured = true;
      if (measureViewport) {
        // Animation frames can wait for a hidden tab to regain visibility.
        if (foregroundStreamFailed) {
          window.peloraProfilerCount?.('viewport-failed');
          window.peloraProfilerEvent('viewport-failed', {
            load: loadToken, startedAtMS: Math.round(viewportStarted),
            elapsedMS: Math.round(performance.now() - viewportStarted)
          });
        } else if (viewportWasVisible()) {
          window.peloraProfilerCount?.('viewport-completed');
          window.peloraProfilerEvent('viewport-complete', {
            load: loadToken, startedAtMS: Math.round(viewportStarted),
            elapsedMS: Math.round(performance.now() - viewportStarted)
          });
        } else {
          window.peloraProfilerCount?.('viewport-cancelled');
          window.peloraProfilerEvent('viewport-interrupted', {load: loadToken, outcome: 'hidden', elapsedMS: Math.round(performance.now() - viewportStarted)});
        }
      }
    }
    finishInitialMeasurements(!foregroundStreamFailed);
    const connection = navigator.connection;
    const slowConnection = connection && (connection.saveData || connection.rtt >= 200 || connection.downlink <= 3);
    if (prioritizeViewport && visibleNetworkUsed && !state.plane && !state.orbit && !prefetchStarted && !baseStreamFailed &&
        !foregroundStreamFailed && peripheralRegions.length && !slowConnection) {
      prefetchStarted = true;
      markerLayerNames.forEach(function(name) {
        if (!markerLayerEnabled(name, state)) return;
        peripheralRegions.forEach(function(region) { prefetchRequests.push({name, region}); });
      });
      const activeLayer = [osmLayer, googleSatellite, mapboxSatellite].find(function(layer) { return layer && map.hasLayer(layer); });
      if (activeLayer && typeof activeLayer.isLoading === 'function' && activeLayer.isLoading()) {
        activeLayer.once('load', startPeripheralStream);
      } else {
        requestAnimationFrame(startPeripheralStream);
      }
    }
    function collectRenderedVisibleDateRange() {
      const renderedRange = {
        count: 0,
        minTs: Infinity,
        maxTs: -Infinity,
      };
      Object.keys(circleMarkers).forEach(function(markerKey) {
        const markerLayer = circleMarkers[markerKey];
        if (!markerLayer || markerLayer.isRealtime || !markerLayer.layerGroupName || markerLayer.layerGroupName === markerLiveLayerName) {
          return;
        }
        if (!markerLayerEnabled(markerLayer.layerGroupName, state)) {
          return;
        }
        if (!isValidDateSliderTimestamp(markerLayer.date)) {
          return;
        }
        if (typeof markerLayer.markerLat !== 'number' || typeof markerLayer.markerLon !== 'number') {
          return;
        }
        if (!boundsContainPoint(viewportBounds, markerLayer.markerLat, markerLayer.markerLon)) {
          return;
        }
        renderedRange.count += 1;
        renderedRange.minTs = Math.min(renderedRange.minTs, markerLayer.date);
        renderedRange.maxTs = Math.max(renderedRange.maxTs, markerLayer.date);
      });
      return renderedRange;
    }
    const canUseDateRangeSummary = visibleSummarySeen || !canUseIncrementalReload;
    const summaryMinTs = visibleSummarySeen ? visibleSummaryMinTs : fallbackMinTs;
    const summaryMaxTs = visibleSummarySeen ? visibleSummaryMaxTs : fallbackMaxTs;
    const summaryMarkerCount = visibleSummarySeen ? visibleSummaryMarkerCount : fallbackMarkerCount;
    let sliderRange = normalizeDateSliderRange(summaryMinTs, summaryMaxTs);
    let datedMarkerCount = summaryMarkerCount;
    const collectStarted = window.peloraProfilerEvent ? performance.now() : 0;
    const renderedRange = collectRenderedVisibleDateRange();
    recordSlowRenderOperation(collectStarted, loadToken, 'visible-date-range');
    const hasRenderedVisibleDateRange = renderedRange.count > 0 && Number.isFinite(renderedRange.minTs) && Number.isFinite(renderedRange.maxTs);
    if (hasRenderedVisibleDateRange) {
      datedMarkerCount = Math.max(datedMarkerCount, renderedRange.count);
      sliderRange = normalizeDateSliderRange(
        Math.min(sliderRange?.[0] ?? Infinity, renderedRange.minTs),
        Math.max(sliderRange?.[1] ?? -Infinity, renderedRange.maxTs));
    }
    const needSlider = datedMarkerCount > 0 && !!sliderRange;
    if (needSlider && window.__setDateSliderVisibility){
      window.__setDateSliderVisibility(true);
    } else if (!savedRange && !baseStreamFailed && canUseDateRangeSummary && window.__setDateSliderVisibility) {
      window.__setDateSliderVisibility(false);
    }
    if (needSlider) renderDateSliderRange(sliderRange[0], sliderRange[1]);
    if (waitForDangerFit && storedUserCenter) {
      reframeAroundUser();
    }
    markerViewportState = {
      zoom: zoom,
      spatial: Boolean(spatialMapSession),
      regions,
      bounds: baseStreamFailed || foregroundStreamFailed ? null : (!spatial && prefetchRunning && !prefetchFailed && !prefetchRequests.length ? prefetchBounds : coverageBounds),
    };
    markerSettledToken = loadToken;
    if (loadingEl) loadingEl.style.display = 'none';
  }

  function startPeripheralStream() {
    if (!isActiveLoad() || prefetchFailed || !prefetchRequests.length) return;
    const next = prefetchRequests.shift();
    prefetchRunning = true;
    streamsFinalized = false;
    requestLayerStream(next.name, {zoom, bounds: next.region}, false, false, true);
  }

  function planSpatialPrefetch() {
    const connection = navigator.connection;
    if (!navigator.onLine || connection?.saveData || (connection?.downlink > 0 && connection.downlink <= 3)) return;
    const layerNames = markerLayerNames.filter(name =>
      markerLayerEnabled(name, state) && (name !== 'orbit' || viewport.zoom >= 10));
    const margin = spatialMeasurementMargin(viewport, coverageBounds, prefetchBounds, regions);
    const requests = margin.flatMap(region => layerNames.map(layerName => ({layerName, region})));
    function nextRequest() {
      if (!isActiveLoad() || spatialMapSession !== spatialSession || spatialSession.markerPrefetch || !requests.length ||
          measurementRequestKey() !== markerRequestViewportKey) return;
      const {layerName, region} = requests.shift();
      const params = buildStreamParamsForBounds(layerName, region);
      function finishPrefetch() {
        spatialSession.markerPrefetch = null;
        if (spatialSession.continueMarkerPrefetch) setTimeout(spatialSession.continueMarkerPrefetch, 0);
      }
      // Keep the active neighbor request available for the next camera view.
      spatialSession.markerPrefetch = startMarkerLayerStream(layerName, params, viewKey, {
        onMarker() {},
        onDone: finishPrefetch,
        onError: finishPrefetch,
      }, false, true);
    }
    spatialSession.continueMarkerPrefetch = nextRequest;
    setTimeout(nextRequest, 40);
  }

  function buildStreamParamsForBounds(layerName, region) {
    const params = new URLSearchParams({
      zoom: region.zoom, ...measurementRequestBounds(region.bounds),
      speeds: layerName === 'plane' ? 'flight' : layerName, realtime: '0',
    });
    if (region.raw || (!spatialMapSession && isFlightMarkerLayer(layerName) && region.zoom >= 15)) {
      params.set('resolution', 'raw');
    } else if (spatialMapSession && isFlightMarkerLayer(layerName) && region.zoom >= 15) {
      params.set('resolution', 'aggregate');
    }
    if (savedRange) {
      params.set('dateFrom', Math.floor(savedRange[0]));
      params.set('dateTo', Math.floor(savedRange[1]));
    }
    const visibleBounds = measurementRequestBounds(viewportBounds);
    params.set('visibleMinLat', visibleBounds.minLat);
    params.set('visibleMinLon', visibleBounds.minLon);
    params.set('visibleMaxLat', visibleBounds.maxLat);
    params.set('visibleMaxLon', visibleBounds.maxLon);
    return params;
  }

  function visibleMeasurementRegion(latitude, longitude) {
    return regions.find(region => boundsContainPoint(region.bounds, latitude, longitude));
  }

  function markerMatchesMeasurementRegion(marker) {
    const region = visibleMeasurementRegion(marker.markerLat, marker.markerLon);
    return region && region.zoom === marker.measurementZoom && Boolean(region.raw) === marker.rawMeasurement;
  }

  function* removeOutdatedBaseMarkers() {
    const session = spatialMapSession;
    const now = session ? Date.now() : 0;
    if (session) {
      // Camera turns may reuse the same primitives. Keep hidden markers out
      // of the active set so counts and filters follow the current viewport.
      for (const [markerKey, retained] of session.retainedMarkers) {
        yield;
        if (session.retainedMarkers.get(markerKey) !== retained) continue;
        if (now - retained.hiddenAt >= markerCacheFreshMilliseconds) {
          removeMarkerByKey(markerKey);
        } else if (markerMatchesMeasurementRegion(retained.marker)) {
          showRetainedSpatialMarker(markerKey, retained.marker);
          window.peloraProfilerCount?.('markers-render-reused');
        }
      }
    }
    for (const markerKey of Object.keys(circleMarkers)) {
      yield;
      const marker = circleMarkers[markerKey];
      if (!marker || marker.isRealtime || (!session && !markerLayerEnabled(marker.layerGroupName, state))) continue;
      if (!boundsContainPoint(session ? coverageBounds : prefetchBounds, marker.markerLat, marker.markerLon)) {
        if (session) {
          session.view.add(marker, false);
          delete circleMarkers[markerKey];
          session.retainedMarkers.set(markerKey, {marker, hiddenAt: now});
          if (session.retainedMarkers.size > spatialMarkerRetentionLimit) {
            removeMarkerByKey(session.retainedMarkers.keys().next().value);
          }
        } else {
          removeMarkerByKey(markerKey);
        }
        continue;
      }
      if (!session || !markerLayerEnabled(marker.layerGroupName, state)) continue;
      resizeSpatialMarker(marker);
      if (markerMatchesMeasurementRegion(marker)) continue;
      if (!retiringLayers.has(marker.layerGroupName)) retiringLayers.set(marker.layerGroupName, []);
      retiringLayers.get(marker.layerGroupName).push(marker);
    }
  }

  function retireLayer(layerName, bounds) {
    const previousMarkers = retiringLayers.get(layerName);
    if (!previousMarkers) return;
    const remaining = [];
    for (const marker of previousMarkers) {
      if (circleMarkers[marker.markerKey] !== marker || marker.markerViewportGeneration === loadToken) continue;
      if (!bounds || boundsContainPoint(bounds, marker.markerLat, marker.markerLon)) removeMarkerByKey(marker.markerKey);
      else remaining.push(marker);
    }
    if (remaining.length) retiringLayers.set(layerName, remaining);
    else retiringLayers.delete(layerName);
  }

  function requestLayerRegions(layerNames, requestRegions) {
    // Submit each visible region across enabled layers before moving outward.
    // The shared download queue bounds network concurrency for all layers.
    for (const region of requestRegions) {
      for (const layerName of layerNames) requestLayerStream(layerName, region, true, true, false);
    }
  }

  function requestLayerStream(layerName, region, trackSummaries, allowSliderSummary, peripheral) {
    const params = buildStreamParamsForBounds(layerName, region);
    pendingStreams += 1;
    const retirementBounds = spatialMapSession || canUseIncrementalReload ? region.bounds : undefined;
    let previousMarkers;
    let previousMarkerIndex = 0;
    const remaining = [];
    function retireLayerForRegion(deadline) {
      previousMarkers ??= retiringLayers.get(layerName);
      if (!previousMarkers) return true;
      while (previousMarkerIndex < previousMarkers.length && performance.now() < deadline) {
        const marker = previousMarkers[previousMarkerIndex++];
        if (circleMarkers[marker.markerKey] !== marker || marker.markerViewportGeneration === loadToken) continue;
        if (!retirementBounds || boundsContainPoint(retirementBounds, marker.markerLat, marker.markerLon)) {
          removeMarkerByKey(marker.markerKey);
        } else {
          remaining.push(marker);
        }
      }
      if (previousMarkerIndex < previousMarkers.length) return false;
      if (remaining.length) retiringLayers.set(layerName, remaining);
      else retiringLayers.delete(layerName);
      return true;
    }
    startMarkerLayerStream(layerName, params, viewKey, {
      onMarker: function(m, provisional, replacesCache) {
        if (!isActiveLoad()) {
          return;
        }
        if (spatialMapSession) {
          const visibleRegion = visibleMeasurementRegion(m.lat, m.lon);
          if (!visibleRegion || visibleRegion.zoom !== region.zoom || Boolean(visibleRegion.raw) !== Boolean(region.raw)) return;
        }
        const isLive = m.speed < 0;
        const markerInsideViewport = boundsContainPoint(viewportBounds, m.lat, m.lon);
        if (!isLive && markerInsideViewport && isValidDateSliderTimestamp(m.date)) {
          fallbackMarkerCount += 1;
          fallbackMinTs = Math.min(fallbackMinTs, m.date);
          fallbackMaxTs = Math.max(fallbackMaxTs, m.date);
        }
        if (!isLive && savedRange && (m.date < savedRange[0] || m.date > savedRange[1])) {
          return;
        }
        enqueueMarker(m, layerName, provisional, replacesCache, region);
      },
      onRegionUpdated: function(updatedBounds, provisional, superseded) {
        if (!isActiveLoad() || !provisional.size) return;
        const provisionalEntries = provisional.entries();
        enqueueMarkerRender({operation: 'reconcile-region', reconcile: function(deadline) {
          while (performance.now() < deadline) {
            const entry = provisionalEntries.next();
            if (entry.done) return true;
            const [key, marker] = entry.value;
            if (superseded.has(key) || !boundsContainPoint(updatedBounds, marker.lat, marker.lon)) continue;
            const graphicsKey = layerMarkerKey(marker, layerName, region.zoom);
            if (circleMarkers[graphicsKey]?.sourceMarker === marker) removeMarkerByKey(graphicsKey);
          }
          return false;
        }});
      },
      onDone: function(summary, queriedServer) {
        if (!isActiveLoad()) {
          return;
        }
        if (outdatedMarkerScan && spatial) {
          deferredRegionRetirements.push({layerName, reconcile: retireLayerForRegion});
        } else if (retiringLayers.has(layerName)) {
          enqueueMarkerRender({operation: 'retire-region', reconcile: retireLayerForRegion});
        }
        mergeVisibleSummary(summary, allowSliderSummary);
        visibleNetworkUsed ||= !peripheral && queriedServer;
        pendingStreams -= 1;
        if (peripheral && prefetchRequests.length) startPeripheralStream();
        finalizeStreams();
      },
      onError: function() {
        if (!isActiveLoad()) {
          return;
        }
        if (peripheral) prefetchFailed = true;
        if (!peripheral && layerName !== markerLiveLayerName) foregroundStreamFailed = true;
        if (trackSummaries) {
          baseStreamFailed = true;
        }
        pendingStreams -= 1;
        finalizeStreams();
      },
    }, forceReload && !dateRangeChanged, peripheral);
  }

  if (shouldReload) {
    if (canUseIncrementalReload || retainGraphics) {
      outdatedMarkerScan = removeOutdatedBaseMarkers();
      renderFrame = requestAnimationFrame(drainRenderQueue);
    }
    const layersToRequest = [];
    markerLayerNames.forEach(function(name) {
      if (!markerLayerEnabled(name, state)) {
        closeMarkerLayerStream(name);
        retireLayer(name);
        return;
      }
      if (canUseIncrementalReload && missingRegions.length === 0 && markerLayerState[name].loaded) {
        markerLayerState[name].viewKey = viewKey;
        return;
      }
      closeMarkerLayerStream(name);
      // Keep existing layers during incremental panning so center markers stay stable.
      if (!canUseIncrementalReload && markerLayerState && markerLayerState[name]) {
        markerLayerState[name].viewKey = viewKey;
      }
      layersToRequest.push(name);
    });
    requestLayerRegions(layersToRequest, canUseIncrementalReload && missingRegions.length ? missingRegions : regions);
  } else if (baseChanged) {
    const layersToRequest = [];
    markerLayerNames.forEach(function(name) {
      const prevEnabled = markerLayerEnabled(name, prevState || {});
      const nextEnabled = markerLayerEnabled(name, state);
      const layerState = markerLayerState[name];
      if (prevEnabled === nextEnabled && (!nextEnabled || layerState.loaded)) return;
      if (!nextEnabled) {
        if (spatialMapSession && layerState.loaded) return;
        closeMarkerLayerStream(name);
        clearMarkerLayerGroup(name);
        return;
      }
      if (spatialMapSession && layerState.loaded && layerState.viewKey === viewKey) return;
      closeMarkerLayerStream(name);
      layersToRequest.push(name);
    });
    requestLayerRegions(layersToRequest, regions);
  }

  if (spatialSession && (shouldReload || baseChanged)) planSpatialPrefetch();

  if (liveChanged || shouldReload) {
    updateLiveLayerOnly(state, { manageLoadingOverlay: false });
  }

  markerFilterState = cloneMarkerFilterState(state);

  if (pendingStreams > 0) {
    if (loadingEl) loadingEl.style.display = 'block';
  } else {
    if (!anyBaseEnabled && pendingRenderItems === 0 && !outdatedMarkerScan) {
      finishInitialMeasurements();
      if (!savedRange && window.__setDateSliderVisibility) window.__setDateSliderVisibility(false);
      markerSettledToken = loadToken;
      if (loadingEl) {
        loadingEl.style.display = 'none';
      }
    } else {
      finalizeStreams();
    }
  }
}


/* Request markers for current bounds/zoom, render them,
 * and keep the date sliders in sync with the viewport.
 */
function updateMarkers(forceReload, retainTrackPreview){
  if (spatialMapWanted && spatialInitialLayer && !spatialMapSession) return;
  releaseViewportRenderQueue?.();
  releaseViewportRenderQueue = null;
  const loadToken = ++markerLoadToken;
  window.peloraProfilerEvent?.('viewport-update-start',{load:loadToken,mode:spatialMapSession?'3d':'2d'});
  const loadingEl = document.getElementById('loadingOverlay');
  if (trackPlaybackActive || trackViewPlaybackActive) {
    if (forceReload && trackViewPlaybackActive) {
      if (isTrackView && isTrackViewReloadSuppressed()) {
        markerSettledToken = loadToken;
        if (loadingEl) loadingEl.style.display='none';
        return;
      }
      stopTrackViewPlayback(false);
    } else {
      markerSettledToken = loadToken;
      if (loadingEl) loadingEl.style.display='none';
      return;
    }
  }
  const viewport = visibleMeasurementViewport();
  markerRequestViewportKey = measurementRequestKey(viewport);
  if (!viewport) {
    markerLayerNames.concat(markerLiveLayerName).forEach(closeMarkerLayerStream);
    if (markerStreamSource) markerStreamSource.close();
    markerViewKey = '';
    markerSettledToken = loadToken;
    finishInitialMeasurements();
    if (loadingEl) loadingEl.style.display = 'none';
    return;
  }
  if (!isTrackView) {
    updateMapMarkers(loadingEl, forceReload, loadToken, viewport);
    return;
  }
  if (loadingEl) loadingEl.style.display='block';

  const {bounds, zoom} = viewport;
  const trackBoundsToRequest = spatialMapSession ? bounds : expandBoundsSnapshot(bounds, 0.5);
  const params = {zoom, ...measurementRequestBounds(trackBoundsToRequest)};
  if (currentTrackID) {
    params.trackID = window.peloraTrackStorageID || currentTrackID;
    const filters = loadSpeedFilterState();
    if (spatialMapWanted || filters.plane || filters.orbit) params.spatial = 1;
    params.spatialHeight = 1;
    params.realtime = 0;
    if (!trackViewInitialSpatialBounds) params.initialTrack = 1;
    if (!shouldLimitTrackViewToViewport() || trackViewInitialViewportFallbackPending) {
      params.minLat = -90;
      params.minLon = -180;
      params.maxLat = 90;
      params.maxLon = 180;
    }
  }

  const trackParams = new URLSearchParams(params);
  const trackQuery = parseMarkerStreamQueryParams(trackParams, 'track');
  const requestedTrackZoom = Math.round(trackQuery.zoom);
  // The track endpoint uses the same raw rows above its spatial threshold
  // and caps the two-level detail boost at measurement zoom 20.
  trackQuery.zoom = trackQuery.spatial === '1' && requestedTrackZoom >= 15 ? 0 : Math.min(20, requestedTrackZoom + 2);
  const trackDownloadKey = markerDownloadKey(trackQuery);
  const needsTrackBounds = trackQuery.initialTrack && navigator.onLine;
  const activeTrackDownload = markerDownloads.get(trackDownloadKey);
  const waitingForTrackBounds = function(download) {
    return download?.query.initialTrack && (download.state === 'loading' || download.state === 'queued');
  };
  if (!forceReload && activeTrackDownloadKey === trackDownloadKey &&
      (!needsTrackBounds || activeTrackDownload?.trackBounds || waitingForTrackBounds(activeTrackDownload)) &&
      markerStreamSource?.refreshViewport) {
    // The full track has the same source scope after a camera-mode switch.
    markerStreamSource.refreshViewport(loadToken);
    return;
  }
  if (markerStreamSource) markerStreamSource.close();
  activeTrackDownloadKey = trackDownloadKey;

  const previewMarkers = retainTrackPreview || !forceReload ? Object.entries(circleMarkers) : [];
  if (!previewMarkers.length) {
    for (const key in circleMarkers) removeMarkerByKey(key);
    circleMarkers = {};
  }
  trackViewMarkers = [];
  trackViewMarkersReady = false;
  let refreshTrackZoom = false;

  const renderQueue = [];
  let renderQueueIndex = 0;
  let renderScheduled = false;
  let pendingRenderItems = 0;
  let streamDone = false;
  let trackLoadToken = loadToken;
  let firstTrackMarkerRendered = false;

  function isActiveLoad() {
    return trackLoadToken === markerLoadToken;
  }

  function finalizeTrackStream() {
    if (!isActiveLoad() || !streamDone || pendingRenderItems > 0 || trackViewMarkersReady) return;
    if (refreshTrackZoom) {
      updateMarkers(true, true);
      return;
    }
    previewMarkers.forEach(function([key, preview]) {
      if (circleMarkers[key] === preview && preview.markerViewportGeneration !== trackLoadToken) removeMarkerByKey(key);
    });
    trackViewMarkersReady = true;
    window.peloraProfilerEvent?.('viewport-queue-complete',{load:trackLoadToken});
    finishInitialMeasurements();
    markerSettledToken = trackLoadToken;
    if (loadingEl) loadingEl.style.display = 'none';
    const displayMarkers = trackViewMarkers.slice().sort(compareTrackMarkersForLayerOrder);
    displayMarkers.forEach(function(marker) {
      const rendered = circleMarkers[markerRenderKey(marker)];
      if (rendered && typeof rendered.bringToFront === 'function') rendered.bringToFront();
    });
    maybeAutoplayTrackViewPlayback();
  }

  function enqueueMarker(marker) {
    if (!isActiveLoad()) {
      return;
    }
    if (!firstTrackMarkerRendered) {
      firstTrackMarkerRendered = true;
      renderQueuedMarker(marker);
      return;
    }
    renderQueue.push(marker);
    pendingRenderItems += 1;
    window.peloraProfilerCount?.('render-queue-peak',pendingRenderItems,true);
    if (!renderScheduled) {
      renderScheduled = true;
      requestAnimationFrame(drainRenderQueue);
    }
  }

  function drainRenderQueue() {
    renderScheduled = false;
    if (!isActiveLoad()) {
      renderQueue.length = 0;
      renderQueueIndex = 0;
      pendingRenderItems = 0;
      return;
    }
    const start = performance.now();
    while (renderQueueIndex < renderQueue.length && performance.now() - start < 12) {
      renderQueuedMarker(renderQueue[renderQueueIndex]);
      renderQueueIndex += 1;
      pendingRenderItems -= 1;
    }
    if (renderQueueIndex < renderQueue.length) {
      renderScheduled = true;
      requestAnimationFrame(drainRenderQueue);
      return;
    }
    renderQueue.length = 0;
    renderQueueIndex = 0;
    finalizeTrackStream();
  }

  function renderQueuedMarker(marker) {
    window.peloraProfilerCount?.('marker-render-submissions');
    const key = markerRenderKey(marker);
    const existing = circleMarkers[key];
    if (existing?.sourceMarker === marker) {
      existing.markerViewportGeneration = trackLoadToken;
      window.peloraProfilerCount?.('markers-render-reused');
    } else {
      renderTrackViewMarker(marker, map.getZoom(), key);
      if (circleMarkers[key]) circleMarkers[key].markerViewportGeneration = trackLoadToken;
    }
    markFirstMarkerFrame();
  }

  function receiveTrackBounds(bounds) {
    if (!isActiveLoad()) return;
    if (![bounds.MinLat, bounds.MinLon, bounds.MaxLat, bounds.MaxLon].every(Number.isFinite)) return;
    trackViewInitialSpatialBounds = bounds;
    if (!mapViewModeExplicit && !spatialMapWanted && bounds.trackType === 'plane') syncSpatialMap(true);
    if (trackViewInitialFitDone) {
      if (fitInitialElevatedTrack(spatialMapSession?.view)) useSpatialViewport(spatialMapSession.view.cameraView());
      return;
    }
    trackBounds = L.latLngBounds([bounds.MinLat, bounds.MinLon], [bounds.MaxLat, bounds.MaxLon]);
    fitTrackViewBoundsToScreen(trackBounds);
    refreshTrackZoom = shouldLimitTrackViewToViewport() && map.getZoom() !== zoom;
    trackViewInitialViewportFallbackPending = false;
  }

  function receiveTrackMarker(marker) {
    if (!isActiveLoad()) {
      return;
    }
    if (!mapViewModeExplicit && !spatialMapWanted && marker.trackType === 'plane') syncSpatialMap(true);
    markMapStartup('marker-received');
    trackViewMarkers.push(marker);
    window.peloraProfilerCount?.('track-markers-accepted');
    enqueueMarker(marker);
  }

  function finishTrack(success) {
    if (!isActiveLoad()) {
      return;
    }
    if (!success) {
      finishInitialMeasurements();
      markerSettledToken = trackLoadToken;
      if (loadingEl) loadingEl.style.display='none';
      return;
    }
    streamDone = true;
    if (isTrackView) {
      trackViewMarkers.sort(function(a, b) {
        const aDate = typeof a.date === 'number' ? a.date : 0;
        const bDate = typeof b.date === 'number' ? b.date : 0;
        return aDate - bDate;
      });

      if (shouldLimitTrackViewToViewport() && trackViewInitialViewportFallbackPending) {
        const initialFullTrackBounds = trackViewMarkerBounds(trackViewMarkers);
        trackViewInitialViewportFallbackPending = false;
        trackViewMarkers = [];
        trackViewMarkersReady = false;
        clearTrackViewPlaybackMarkers();
        if (initialFullTrackBounds) {
          trackBounds = initialFullTrackBounds;
          fitTrackViewBoundsToScreen(initialFullTrackBounds);
          setTimeout(function() {
            updateMarkers(true);
          }, 280);
          return;
        }
      }

      trackViewInitialViewportFallbackPending = false;
      if (trackViewAutoplayRequested && !trackViewAutoplayDone && !trackViewPlaybackActive && !trackViewMarkers.length) {
        trackViewAutoplayFromUrl = false;
        clearTrackViewAutoplayRetryTimer();
        trackViewAutoplayRequested = false;
        trackViewAutoplayDone = true;
        setTrackViewPlaybackButtonState('stopped');
      }
      if (!trackViewInitialFitDone) {
        fitTrackViewToFullTrack();
      }
      finalizeTrackStream();
    }
  }

  function failTrack() {
    if (!isActiveLoad()) return;
    if (loadingEl) loadingEl.style.display='none';
    if (isTrackView && trackViewInitialViewportFallbackPending) {
      trackViewInitialViewportFallbackPending = false;
    }
    if (isTrackView && trackViewAutoplayRequested && !trackViewAutoplayDone && !trackViewPlaybackActive) {
      trackViewAutoplayFromUrl = false;
      clearTrackViewAutoplayRetryTimer();
      trackViewAutoplayRequested = false;
      trackViewAutoplayDone = true;
      setTrackViewPlaybackButtonState('stopped');
    }
    finishInitialMeasurements();
    markerSettledToken = trackLoadToken;
  }

  function resetTrackDownload() {
    previewMarkers.push(...Object.entries(circleMarkers));
    for (const marker of Object.values(circleMarkers)) marker.markerViewportGeneration = 0;
    trackViewMarkers = [];
    renderQueue.length = 0;
    renderQueueIndex = 0;
    pendingRenderItems = 0;
  }

  function useTrackViewport(nextToken) {
    trackLoadToken = nextToken;
    for (const marker of trackViewMarkers) {
      const rendered = circleMarkers[markerRenderKey(marker)];
      if (rendered?.sourceMarker === marker) rendered.markerViewportGeneration = nextToken;
    }
    if (trackViewMarkersReady) {
      markerSettledToken = nextToken;
      if (loadingEl) loadingEl.style.display = 'none';
    }
  }

  function openTrackDownload() {
    let download = markerDownloads.get(trackDownloadKey);
    if (needsTrackBounds && !download?.trackBounds && !waitingForTrackBounds(download)) {
      download = null;
    }
    const ready = download?.state === 'ready' && !download.diskManifest && !forceReload &&
      Date.now() - download.savedAt < markerCacheFreshMilliseconds;
    if (ready) {
      markerStreamSource = {close() {}, refreshViewport: useTrackViewport};
      if (download.trackBounds) receiveTrackBounds(download.trackBounds);
      for (const marker of download.markers.values()) receiveTrackMarker(marker);
      finishTrack(true);
      return;
    }
    if (!download || download.diskManifest || !download.cacheable || download.state === 'failed' ||
        (download.state === 'ready' && !download.cursor)) {
      download = {
        key: trackDownloadKey, scope: markerCacheScope(trackQuery), query: trackQuery,
        params: trackParams, endpoint: '/stream_markers', state: 'queued',
        markers: new Map(), listeners: new Set(), cacheable: true, byteSize: 0, cursor: '', summary: null
      };
      markerDownloads.set(trackDownloadKey, download);
    } else if (download.state === 'partial' || download.state === 'ready') {
      download.state = 'queued';
      download.resetOnce = false;
      download.restarted = false;
    }
    const detach = attachMarkerDownload(download, {
      marker: receiveTrackMarker, bounds: receiveTrackBounds, reset: resetTrackDownload,
      done: success => success ? finishTrack(true) : failTrack()
    }, false);
    markerStreamSource = {close: detach};
  }

  const cachedDownload = markerDownloads.get(trackDownloadKey);
  if (forceReload || window.desktopWebViewMode || !window.indexedDB || (cachedDownload && !cachedDownload.diskManifest)) {
    openTrackDownload();
    return;
  }
  let readingCache = true;
  markerStreamSource = {close() { readingCache = false; }};
  async function restoreTrackDownload() {
    try {
      const entry = await offlineCacheStorage.readMarkerStream(trackDownloadKey);
      if (!readingCache || !isActiveLoad()) return;
      if (!entry || entry.complete === false ||
          (needsTrackBounds && !entry.trackBounds) ||
          (navigator.onLine && Date.now() - entry.savedAt >= markerCacheFreshMilliseconds)) {
        openTrackDownload();
        return;
      }
      if (entry.trackBounds) receiveTrackBounds(entry.trackBounds);
      for (let index = 0; index < (entry.generation ? entry.partCount : 1); index++) {
        const markers = entry.generation ? await offlineCacheStorage.readMarkerPart(entry.generation, index) : entry.markers;
        if (!readingCache || !isActiveLoad()) return;
        if (!markers) {
          resetTrackDownload();
          openTrackDownload();
          return;
        }
        for (const marker of markers) receiveTrackMarker(marker);
      }
      markerStreamSource = {close() {}, refreshViewport:useTrackViewport};
      finishTrack(true);
    } catch (error) {
      console.warn('track cache read failed:', error);
      if (readingCache && isActiveLoad()) {
        resetTrackDownload();
        openTrackDownload();
      }
    }
  }
  restoreTrackDownload();
}


async function refreshMarkerCoverage() {
  const loadToken = markerLoadToken;
  if (!map || !navigator.onLine || document.hidden || trackPlaybackActive || trackViewPlaybackActive ||
      playbackMarkersRendered || markerSettledToken !== loadToken) return;
  const previousHead = markerHistoryHead;
  const head = await checkMarkerHistory(true);
  if (markerLoadToken !== loadToken || document.hidden || trackPlaybackActive ||
      trackViewPlaybackActive || playbackMarkersRendered) return;
  if ((head && head !== previousHead) || markerRevisionUnsupported || (head && isTrackView)) updateMarkers(true, isTrackView);
  else updateLiveLayerOnly(loadSpeedFilterState(), {manageLoadingOverlay:false});
}

setInterval(refreshMarkerCoverage, markerCacheFreshMilliseconds);
window.addEventListener('focus', function() { if (!isTrackView) refreshMarkerCoverage(); });


async function fetchLiveHistory(deviceID) {
  if (!deviceID) throw new Error('device');
  if (liveHistoryCache.has(deviceID)) {
    return liveHistoryCache.get(deviceID);
  }
  const resp = await fetch('/realtime_history?device=' + encodeURIComponent(deviceID));
  if (!resp.ok) {
    throw new Error('history');
  }
  const data = await resp.json();
  liveHistoryCache.set(deviceID, data);
  return data;
}

function chartColors() {
  const theme = document.documentElement.dataset.theme;
  const prefersDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
  const dark = theme === 'dark' || (!theme && prefersDark);
  if (dark) {
    return {
      grid: 'rgba(255,255,255,0.18)',
      line: '#90caf9',
      text: '#e2e8f0',
      panel: '#1f252d',
      plot: '#11161c'
    };
  }
  return {
    grid: 'rgba(17,24,39,0.15)',
    line: '#1e88e5',
    text: '#1f2937',
    panel: '#f4f5f7',
    plot: '#ffffff'
  };
}

function radiationLineColor(valueMicroRoentgen) {
  return getGradientColor(valueMicroRoentgen / 100);
}

function niceNumber(range, round) {
  if (!isFinite(range) || range === 0) return 0;
  const exponent = Math.floor(Math.log10(Math.abs(range)));
  const fraction = range / Math.pow(10, exponent);
  let niceFraction;
  if (round) {
    if (fraction < 1.5) niceFraction = 1;
    else if (fraction < 3) niceFraction = 2;
    else if (fraction < 7) niceFraction = 5;
    else niceFraction = 10;
  } else {
    if (fraction <= 1) niceFraction = 1;
    else if (fraction <= 2) niceFraction = 2;
    else if (fraction <= 5) niceFraction = 5;
    else niceFraction = 10;
  }
  return niceFraction * Math.pow(10, exponent);
}

function niceTicks(min, max, count) {
  if (!isFinite(min) || !isFinite(max) || count <= 0) return [];
  if (min === max) return [min];
  const range = niceNumber(max - min, false);
  if (range === 0) return [];
  const spacing = niceNumber(range / (count - 1), true);
  if (!isFinite(spacing) || spacing === 0) return [];
  const niceMin = Math.floor(min / spacing) * spacing;
  const niceMax = Math.ceil(max / spacing) * spacing;
  const ticks = [];
  for (let v = niceMin; v <= niceMax + spacing / 2; v += spacing) {
    ticks.push(v);
  }
  return ticks;
}

const TIME_TICK_STEPS = [
  60,
  120,
  300,
  600,
  900,
  1800,
  3600,
  7200,
  14400,
  21600,
  43200,
  86400,
  172800,
  604800,
  1209600,
  2592000,
  7776000,
  15552000,
  31536000,
];

function selectTimeStep(spanSeconds, bucketSeconds) {
  if (!isFinite(spanSeconds) || spanSeconds <= 0) {
    return bucketSeconds || 60;
  }
  let minStep = spanSeconds / 6;
  if (bucketSeconds && bucketSeconds > minStep) {
    minStep = bucketSeconds;
  } else if (bucketSeconds) {
    minStep = Math.max(bucketSeconds, minStep / 2);
  }
  for (let i = 0; i < TIME_TICK_STEPS.length; i++) {
    if (TIME_TICK_STEPS[i] >= minStep) {
      return TIME_TICK_STEPS[i];
    }
  }
  return Math.max(bucketSeconds || TIME_TICK_STEPS[TIME_TICK_STEPS.length - 1], Math.round(minStep));
}

function buildTimeTicks(start, end, bucketSeconds) {
  if (!isFinite(start) || !isFinite(end) || end <= start) return [];
  const span = end - start;
  const step = selectTimeStep(span, bucketSeconds);
  if (!isFinite(step) || step <= 0) return [];
  const ticks = [];
  const first = Math.ceil(start / step) * step;
  for (let ts = first; ts <= end; ts += step) {
    ticks.push(ts);
  }
  return ticks;
}

function secondsForUnit(unit) {
  switch (unit) {
    case 'hour':
      return 3600;
    case 'day':
      return 86400;
    default:
      return 0;
  }
}

// buildSegmentTicks divides the range into evenly spaced segments without relying
// on heuristics so the canvas grid can honour strict hour/day/month splits.
function buildSegmentTicks(start, end, segments, unit) {
  if (!isFinite(start) || !isFinite(end) || end <= start) return [];
  if (!segments || segments <= 0) return [];
  if (unit === 'month') {
    const ticks = [];
    let cursor = new Date(start * 1000);
    cursor = new Date(Date.UTC(cursor.getUTCFullYear(), cursor.getUTCMonth(), 1, 0, 0, 0, 0));
    for (let i = 1; i < segments; i++) {
      cursor = new Date(Date.UTC(cursor.getUTCFullYear(), cursor.getUTCMonth() + 1, 1, 0, 0, 0, 0));
      const ts = Math.floor(cursor.getTime() / 1000);
      if (ts <= start || ts >= end) {
        continue;
      }
      ticks.push(ts);
    }
    return ticks;
  }
  const step = secondsForUnit(unit);
  if (!step) return [];
  const ticks = [];
  for (let i = 1; i < segments; i++) {
    const ts = start + step * i;
    if (ts <= start || ts >= end) continue;
    ticks.push(ts);
  }
  return ticks;
}

function formatTimeTickLabel(ts, spanSeconds, lang) {
  if (!isFinite(ts)) return '';
  const date = new Date(ts * 1000);
  if (!isFinite(spanSeconds) || spanSeconds <= 0) {
    return date.toLocaleString(lang, { hour: '2-digit', minute: '2-digit' });
  }
  if (spanSeconds <= 48 * 3600) {
    return date.toLocaleString(lang, { hour: '2-digit', minute: '2-digit' });
  }
  if (spanSeconds <= 400 * 86400) {
    return date.toLocaleDateString(lang, { month: 'short', day: 'numeric' });
  }
  if (spanSeconds <= 5 * 365 * 86400) {
    return date.toLocaleDateString(lang, { year: 'numeric', month: 'short' });
  }
  return date.toLocaleDateString(lang, { year: 'numeric' });
}

function formatAveragingWindow(seconds) {
  if (!seconds || !isFinite(seconds)) return '';
  const abs = Math.abs(seconds);
  const units = [
    { limit: 3600, key: 'duration_minutes', divisor: 60 },
    { limit: 48 * 3600, key: 'duration_hours', divisor: 3600 },
    { limit: 14 * 86400, key: 'duration_days', divisor: 86400 },
    { limit: 90 * 86400, key: 'duration_weeks', divisor: 604800 },
    { limit: Infinity, key: 'duration_months', divisor: 2592000 },
  ];
  let chosen = units[units.length - 1];
  for (let i = 0; i < units.length; i++) {
    if (abs < units[i].limit) {
      chosen = units[i];
      break;
    }
  }
  const template = translate(chosen.key);
  if (!template) return '';
  const count = Math.max(1, Math.round(abs / chosen.divisor));
  return template.replace('[[count]]', count);
}

function describeRangeLabel(range) {
  if (!range || typeof range.start !== 'number' || typeof range.end !== 'number') return '';
  if (range.end <= range.start) return '';
  const lang = (typeof currentLang !== 'undefined' && currentLang) ? currentLang : 'en';
  const span = range.end - range.start;
  let startOpts;
  let endOpts;
  if (span <= 48 * 3600) {
    startOpts = { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' };
    endOpts = startOpts;
  } else if (span <= 120 * 86400) {
    startOpts = { month: 'short', day: 'numeric' };
    endOpts = { month: 'short', day: 'numeric' };
  } else if (span <= 720 * 86400) {
    startOpts = { year: 'numeric', month: 'short' };
    endOpts = { year: 'numeric', month: 'short' };
  } else {
    startOpts = { year: 'numeric', month: 'short' };
    endOpts = { year: 'numeric', month: 'short' };
  }
  const startText = new Date(range.start * 1000).toLocaleString(lang, startOpts);
  const endText = new Date(range.end * 1000).toLocaleString(lang, endOpts);
  if (!startText || !endText) return '';
  return startText + ' → ' + endText;
}

function drawLiveChart(canvas, radiationPoints, extrasByKey, options) {
  if (!canvas) return;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  const dpr = window.devicePixelRatio || 1;
  const width = canvas.clientWidth;
  const height = canvas.clientHeight;
  if (width === 0 || height === 0) return;
  canvas.width = width * dpr;
  canvas.height = height * dpr;
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, width, height);

  const colors = chartColors();
  canvas.style.background = colors.panel;

  const fontTokens = resolveFontTokens(); // Use CSS-driven sizes so canvas labels match the rest of the UI.
  const fonts = {
    axisY: fontTokens.sm + ' ' + fontTokens.family,
    axisX: fontTokens.xs + ' ' + fontTokens.family,
    extras: fontTokens.sm + ' ' + fontTokens.family,
    legend: fontTokens.base + ' ' + fontTokens.family,
  };

  const extras = {};
  if (extrasByKey && typeof extrasByKey === 'object') {
    Object.keys(extrasByKey).forEach(function(key) {
      const series = extrasByKey[key];
      if (Array.isArray(series) && series.length) {
        extras[key] = series;
      }
    });
  }
  const extraKeys = sortExtraKeys(Object.keys(extras));
  const hasRadiation = Array.isArray(radiationPoints) && radiationPoints.length > 0;
  if (!hasRadiation && extraKeys.length === 0) {
    return;
  }

  const baseSeries = hasRadiation ? radiationPoints : extras[extraKeys[0]];
  if (!baseSeries || !baseSeries.length) {
    return;
  }

      const opts = options || {};
      let minX = baseSeries[0].timestamp;
  let maxX = baseSeries[baseSeries.length - 1].timestamp || (minX + 1);
  if (typeof opts.start === 'number' && typeof opts.end === 'number' && opts.end > opts.start) {
    minX = opts.start;
    maxX = opts.end;
  }
  if (!(maxX > minX)) {
    maxX = minX + 1;
  }
  const bucketSeconds = typeof opts.bucketSeconds === 'number' ? opts.bucketSeconds : 0;

  let minY;
  let maxY;
  if (hasRadiation) {
    minY = radiationPoints[0].value;
    maxY = radiationPoints[0].value;
    radiationPoints.forEach(function(point) {
      if (point.value < minY) minY = point.value;
      if (point.value > maxY) maxY = point.value;
    });
  } else {
    const key = extraKeys[0];
    minY = extras[key][0].value;
    maxY = extras[key][0].value;
    extras[key].forEach(function(point) {
      if (point.value < minY) minY = point.value;
      if (point.value > maxY) maxY = point.value;
    });
  }
  if (minY === maxY) {
    const delta = minY === 0 ? 0.5 : Math.abs(minY) * 0.2;
    minY -= delta;
    maxY += delta;
  }

  const extraRanges = {};
  extraKeys.forEach(function(key) {
    const series = extras[key];
    let minVal = series[0].value;
    let maxVal = series[0].value;
    series.forEach(function(point) {
      if (point.value < minVal) minVal = point.value;
      if (point.value > maxVal) maxVal = point.value;
    });
    if (minVal === maxVal) {
      const delta = minVal === 0 ? 0.5 : Math.abs(minVal) * 0.2;
      minVal -= delta;
      maxVal += delta;
    }
    extraRanges[key] = { min: minVal, max: maxVal };
  });

  const extraColumnWidth = 72;
  const rightPad = extraKeys.length ? extraColumnWidth * extraKeys.length + 20 : 20;
  const leftPad = hasRadiation ? 70 : 50;
  const topPad = 64;
  const bottomPad = 44;

  const plotLeft = leftPad;
  const plotRight = width - rightPad;
  const plotTop = topPad;
  const plotBottom = height - bottomPad;
      const plotW = Math.max(plotRight - plotLeft, 10);
      const plotH = Math.max(plotBottom - plotTop, 10);

  // Paint a dedicated plot background so the grid and fills feel Grafana-like.
  ctx.fillStyle = colors.plot;
  ctx.fillRect(plotLeft, plotTop, plotW, plotH);

  const lang = (typeof currentLang !== 'undefined' && currentLang) ? currentLang : 'en';
  const spanSeconds = maxX - minX;

  const rangeX = (maxX - minX) || 1;
  const rangeY = hasRadiation ? ((maxY - minY) || 1) : 1;

  ctx.strokeStyle = colors.grid;
  ctx.lineWidth = 1;
  ctx.beginPath();
  ctx.moveTo(plotLeft, plotTop);
  ctx.lineTo(plotLeft, plotBottom);
  ctx.lineTo(plotRight, plotBottom);
  if (extraKeys.length) {
    ctx.moveTo(plotRight, plotTop);
    ctx.lineTo(plotRight, plotBottom);
  }
  ctx.stroke();

  const ticksY = niceTicks(minY, maxY, 5);
  ctx.font = fonts.axisY;
  ctx.fillStyle = colors.text;
  ctx.textAlign = 'right';
  ctx.textBaseline = 'middle';
  ticksY.forEach(function(value) {
    if (!isFinite(value)) return;
    const y = plotBottom - ((value - minY) / rangeY) * plotH;
    ctx.strokeStyle = colorWithAlpha(colors.grid, 0.5);
    ctx.beginPath();
    ctx.moveTo(plotLeft, y);
    ctx.lineTo(plotRight, y);
    ctx.stroke();
    const label = formatMicroRoentgenValue(value);
    ctx.fillStyle = colors.text;
    ctx.fillText(label, plotLeft - 8, y);
  });

  const tickUnit = opts.tickUnit || null;
  const tickSegments = opts.tickSegments || 0;
  const forcedTicks = (tickUnit && tickSegments > 0) ? buildSegmentTicks(minX, maxX, tickSegments, tickUnit) : null;
  const ticksX = forcedTicks && forcedTicks.length ? forcedTicks : buildTimeTicks(minX, maxX, bucketSeconds);
  const approxStep = (tickUnit && tickSegments > 0)
    ? (tickUnit === 'month' ? (maxX - minX) / tickSegments : secondsForUnit(tickUnit))
    : (bucketSeconds || 0);
  const axisLabelY = height - 12;
  ctx.textAlign = 'center';
  ctx.textBaseline = 'top';
  ctx.font = fonts.axisX;
  ctx.strokeStyle = colorWithAlpha(colors.grid, 0.35);
  let lastLabelRight = -Infinity;
  let firstLabelLeft = Infinity;
  const labelSpacing = spanSeconds > 365 * 86400 ? 28 : 12;
  ticksX.forEach(function(ts) {
    if (!isFinite(ts)) return;
    const x = plotLeft + ((ts - minX) / rangeX) * plotW;
    ctx.beginPath();
    ctx.moveTo(x, plotTop);
    ctx.lineTo(x, plotBottom);
    ctx.stroke();
    const label = formatTimeTickLabel(ts, spanSeconds, lang);
    if (!label) return;
    const labelWidth = ctx.measureText(label).width;
    const labelLeft = x - labelWidth / 2;
    const labelRight = x + labelWidth / 2;
    if (labelLeft < lastLabelRight + labelSpacing) {
      return;
    }
    ctx.fillStyle = colors.text;
    ctx.fillText(label, x, axisLabelY);
    lastLabelRight = labelRight;
    if (labelLeft < firstLabelLeft) {
      firstLabelLeft = labelLeft;
    }
  });

  const tolerance = Math.max(60, approxStep || 0);
  const showStart = !ticksX.some(function(ts) { return Math.abs(ts - minX) < tolerance; });
  const showEnd = !ticksX.some(function(ts) { return Math.abs(ts - maxX) < tolerance; });
  ctx.fillStyle = colors.text;
  const startLabel = formatTimeTickLabel(minX, spanSeconds, lang);
  if (showStart && startLabel) {
    const startWidth = ctx.measureText(startLabel).width;
    const startRight = plotLeft + startWidth;
    if (startRight < firstLabelLeft - labelSpacing) {
      ctx.textAlign = 'left';
      ctx.fillText(startLabel, plotLeft, axisLabelY);
    }
  }
  ctx.textAlign = 'right';
  const endLabel = formatTimeTickLabel(maxX, spanSeconds, lang);
  if (showEnd && endLabel) {
    const endWidth = ctx.measureText(endLabel).width;
    const endLeft = plotRight - endWidth;
    if (endLeft > lastLabelRight + labelSpacing) {
      ctx.fillText(endLabel, plotRight, axisLabelY);
    }
  }

  if (hasRadiation) {
    const radiationCoords = radiationPoints.map(function(point) {
      return {
        x: plotLeft + ((point.timestamp - minX) / rangeX) * plotW,
        y: plotBottom - ((point.value - minY) / rangeY) * plotH,
        value: point.value
      };
    });

    // Build a spectrum gradient that follows the Safecast legend formula for the chart styling.
    const radiationStroke = buildRadiationGradient(ctx, plotLeft, plotTop, plotBottom, minY, maxY, 1, 1);
    const radiationFill = buildRadiationGradient(ctx, plotLeft, plotTop, plotBottom, minY, maxY, 0.5, 0.5);

    // Treat the latest datapoint as "now" for the dimming mask and marker.
    const currentIndex = radiationCoords.length - 1;
    const currentCoord = radiationCoords[currentIndex];
    const maskPadding = 6;

    // Paint the dimming layer, clipped to the area under the curve up to "now".
    ctx.save();
    ctx.beginPath();
    buildSmoothPath(ctx, radiationCoords.slice(0, currentIndex + 1));
    ctx.lineTo(currentCoord.x, plotBottom);
    ctx.lineTo(plotLeft, plotBottom);
    ctx.closePath();
    ctx.clip();
    ctx.fillStyle = colorWithAlpha(colors.plot === '#ffffff' ? '#0f172a' : '#0b1120', 0.25);
    ctx.fillRect(plotLeft - maskPadding, plotTop - maskPadding, plotW + maskPadding * 2, plotH + maskPadding * 2);
    ctx.restore();

    // Fill the area under the line with the multicolor radiation gradient.
    ctx.beginPath();
    buildSmoothPath(ctx, radiationCoords);
    ctx.lineTo(plotRight, plotBottom);
    ctx.lineTo(plotLeft, plotBottom);
    ctx.closePath();
    ctx.fillStyle = radiationFill;
    ctx.fill();

    // Draw a bright outline first so the line pops like the reference styling.
    ctx.lineWidth = 4;
    ctx.lineCap = 'round';
    ctx.lineJoin = 'round';
    ctx.strokeStyle = colorWithAlpha('#ffffff', 0.35);
    ctx.beginPath();
    buildSmoothPath(ctx, radiationCoords);
    ctx.stroke();

    // Draw the smoothed line using the same legend-driven gradient.
    ctx.lineWidth = 2.2;
    ctx.lineCap = 'round';
    ctx.lineJoin = 'round';
    ctx.strokeStyle = radiationStroke;
    ctx.beginPath();
    buildSmoothPath(ctx, radiationCoords);
    ctx.stroke();

    // Draw the vertical "now" line and bubble marker on the curve.
    ctx.strokeStyle = colorWithAlpha(colors.text, 0.4);
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(currentCoord.x, plotTop);
    ctx.lineTo(currentCoord.x, plotBottom);
    ctx.stroke();

    ctx.fillStyle = colorWithAlpha('#ffffff', 0.9);
    ctx.beginPath();
    ctx.arc(currentCoord.x, currentCoord.y, 6, 0, Math.PI * 2);
    ctx.fill();
    ctx.fillStyle = radiationLineColor(currentCoord.value);
    ctx.beginPath();
    ctx.arc(currentCoord.x, currentCoord.y, 3.2, 0, Math.PI * 2);
    ctx.fill();
  }

  extraKeys.forEach(function(key, idx) {
    const series = extras[key];
    const range = extraRanges[key];
    const denom = (range.max - range.min) || 1;
    const color = colorForExtraKey(key);
    const extraCoords = series.map(function(point) {
      return {
        x: plotLeft + ((point.timestamp - minX) / rangeX) * plotW,
        y: plotBottom - ((point.value - range.min) / denom) * plotH
      };
    });
    ctx.beginPath();
    buildSmoothPath(ctx, extraCoords);
    ctx.lineTo(plotRight, plotBottom);
    ctx.lineTo(plotLeft, plotBottom);
    ctx.closePath();
    ctx.fillStyle = colorWithAlpha(color, 0.12);
    ctx.fill();

    ctx.strokeStyle = color;
    ctx.lineWidth = 1.6;
    ctx.setLineDash([4, 3]);
    ctx.beginPath();
    buildSmoothPath(ctx, extraCoords);
    ctx.stroke();
    ctx.setLineDash([]);

    const xBase = plotRight + 8 + idx * extraColumnWidth;
    const suffix = extraUnitSuffix(key);
    const maxLabel = formatExtraAxisValue(key, range.max);
    const minLabel = formatExtraAxisValue(key, range.min);
    ctx.font = fonts.extras;
    ctx.fillStyle = color;
    ctx.textAlign = 'left';
    ctx.textBaseline = 'alphabetic';
    if (maxLabel) {
      ctx.fillText(maxLabel + (suffix ? ' ' + suffix : ''), xBase, plotTop + 12);
    }
    if (minLabel) {
      ctx.fillText(minLabel + (suffix ? ' ' + suffix : ''), xBase, plotBottom - 4);
    }
  });

  ctx.font = fonts.legend;
  ctx.fillStyle = colors.text;
  ctx.textAlign = 'left';
  const legendY = topPad - 20;
  let legendX = plotLeft;
  const legendEntries = [];
  if (hasRadiation) {
    // The legend reuses a gradient so the key matches the multi-hued line.
    const legendGradient = ctx.createLinearGradient(legendX, legendY, legendX + 18, legendY);
    legendGradient.addColorStop(0, radiationLineColor(minY));
    legendGradient.addColorStop(1, radiationLineColor(maxY));
    legendEntries.push({ label: translate('radiation_dose') + ' (µR/h)', color: legendGradient, solid: true });
  }
  extraKeys.forEach(function(key) {
    const suffix = extraUnitSuffix(key);
    const label = labelForExtraKey(key) + (suffix ? ' (' + suffix + ')' : '');
    legendEntries.push({ label: label, color: colorForExtraKey(key), solid: false });
  });
  legendEntries.forEach(function(entry) {
    ctx.strokeStyle = entry.color;
    ctx.lineWidth = entry.solid ? 3 : 1.5;
    ctx.setLineDash(entry.solid ? [] : [5, 3]);
    ctx.beginPath();
    ctx.moveTo(legendX, legendY);
    ctx.lineTo(legendX + 18, legendY);
    ctx.stroke();
    ctx.setLineDash([]);
    ctx.fillStyle = colors.text;
    ctx.fillText(entry.label, legendX + 24, legendY + 4);
    legendX += ctx.measureText(entry.label).width + 64;
  });
}

// buildSmoothPath draws a quadratic-curve path through the provided points so
// chart lines feel closer to Grafana's smoothing without extra dependencies.
function buildSmoothPath(ctx, points) {
  if (!points || points.length === 0) return;
  if (points.length === 1) {
    ctx.moveTo(points[0].x, points[0].y);
    return;
  }
  ctx.moveTo(points[0].x, points[0].y);
  for (let i = 1; i < points.length; i++) {
    const prev = points[i - 1];
    const curr = points[i];
    const midX = (prev.x + curr.x) / 2;
    const midY = (prev.y + curr.y) / 2;
    ctx.quadraticCurveTo(prev.x, prev.y, midX, midY);
  }
  const last = points[points.length - 1];
  ctx.lineTo(last.x, last.y);
}

// buildRadiationGradient maps Safecast legend thresholds to a multi-stop gradient.
function buildRadiationGradient(ctx, left, top, bottom, minValue, maxValue, topAlpha, bottomAlpha) {
  const span = (maxValue - minValue) || 1;
  const stops = [
    { value: minValue, alpha: bottomAlpha },
    // µR/h thresholds derived from the dose-rate formula used in getGradientColor.
    { value: 4, alpha: topAlpha },
    { value: 8, alpha: topAlpha },
    { value: 11, alpha: topAlpha },
    { value: 20, alpha: topAlpha },
    { value: 30, alpha: topAlpha },
    { value: 99, alpha: topAlpha },
    { value: maxValue, alpha: bottomAlpha }
  ];
  // Anchor low values to the bottom of the chart so the gradient reads low→high.
  const gradient = ctx.createLinearGradient(left, bottom, left, top);
  const used = new Set();
  stops.forEach(function(stop) {
    const value = Math.min(Math.max(stop.value, minValue), maxValue);
    const t = Math.min(Math.max((value - minValue) / span, 0), 1);
    const key = t.toFixed(3);
    if (used.has(key)) return;
    used.add(key);
    gradient.addColorStop(t, colorWithAlpha(radiationLineColor(value), stop.alpha));
  });
  return gradient;
}


function updateChartHeading(element, key, ranges) {
  if (!element) return;
  const base = translate('live_chart_' + key);
  const range = ranges && ranges[key];
  const desc = describeRangeLabel(range);
  element.textContent = desc ? base + ' · ' + desc : base;
}

function updateChartWindowLabel(rangeKey, ranges) {
  const el = document.querySelector(`.live-chart-window[data-range="${rangeKey}"]`);
  if (!el) return;
  const range = ranges && ranges[rangeKey];
  if (!range || !range.bucketSeconds) {
    el.textContent = '';
    return;
  }
  const windowText = formatAveragingWindow(range.bucketSeconds);
  if (!windowText) {
    el.textContent = '';
    return;
  }
  const template = translate('live_chart_averaged');
  el.textContent = template ? template.replace('[[window]]', windowText) : windowText;
}

function hideLiveModal() {
  const modal = document.getElementById('liveModal');
  if (modal) modal.style.display = 'none';
}

// liveChartState caches range data so we can redraw charts when hidden panels become visible.
const liveChartState = {
  ranges: {},
  series: {},
  extras: {},
  options: {}
};

function renderLiveRange(rangeKey) {
  const canvas = document.querySelector(`.live-chart-canvas[data-range="${rangeKey}"]`);
  const empty = document.querySelector(`.live-chart-empty[data-range="${rangeKey}"]`);
  const series = liveChartState.series[rangeKey] || [];
  const extras = liveChartState.extras[rangeKey] || null;
  const options = liveChartState.options[rangeKey] || {};
  const hasSeries = (series && series.length) || hasExtraSeries(extras);
  if (canvas && hasSeries) {
    if (empty) empty.style.display = 'none';
    drawLiveChart(canvas, series, extras, options);
  } else if (empty) {
    empty.textContent = translate('live_marker_no_data');
    empty.style.display = 'block';
  }
}

function setActiveLiveRange(rangeKey) {
  const blocks = document.querySelectorAll('.live-chart-block');
  const buttons = document.querySelectorAll('.live-range-button');
  blocks.forEach(function(block) {
    const matches = block.dataset && block.dataset.range === rangeKey;
    block.classList.toggle('is-active', matches);
  });
  buttons.forEach(function(button) {
    const matches = button.dataset && button.dataset.range === rangeKey;
    button.classList.toggle('is-active', matches);
  });
  renderLiveRange(rangeKey);
}

function updateLiveRangeButtons() {
  const buttons = document.querySelectorAll('.live-range-button');
  buttons.forEach(function(button) {
    const rangeKey = button.dataset ? button.dataset.range : '';
    if (!rangeKey) return;
    const label = translate('live_chart_' + rangeKey);
    button.textContent = label || rangeKey;
  });
}

async function openLiveModal(deviceID, fallback) {
  const modal = document.getElementById('liveModal');
  if (!modal) return;
  modal.style.display = 'flex';

  const titleEl = document.getElementById('liveModalTitle');
  const descEl = document.getElementById('liveModalDescription');
  const metaEl = document.getElementById('liveModalMeta');
  const extraEl = document.getElementById('liveModalExtra');

  const dayTitle = document.getElementById('liveChartTitleDay');
  const weekTitle = document.getElementById('liveChartTitleWeek');
  const monthTitle = document.getElementById('liveChartTitleMonth');
  const allTitle = document.getElementById('liveChartTitleAll');
  updateChartHeading(dayTitle, 'day');
  updateChartHeading(weekTitle, 'week');
  updateChartHeading(monthTitle, 'month');
  updateChartHeading(allTitle, 'all');
  updateLiveRangeButtons();
  setActiveLiveRange('day');

  const closeBtn = document.getElementById('liveModalClose');
  if (closeBtn) closeBtn.textContent = translate('live_chart_close');

  const fallbackMarker = {
    deviceID: fallback && fallback.device ? String(fallback.device) : (fallback && fallback.id ? String(fallback.id) : ''),
    deviceName: fallback && fallback.name ? fallback.name : '',
    transport: fallback && fallback.transport ? fallback.transport : '',
    country: fallback && fallback.country ? fallback.country : '',
    tube: fallback && fallback.tube ? fallback.tube : '',
  };

  if (titleEl) {
    titleEl.textContent = fallbackMarker.deviceName || translate('live_marker_title');
  }
  if (descEl) {
    descEl.textContent = describeLiveSensor(fallbackMarker);
  }
  if (metaEl) {
    metaEl.innerHTML = buildDeviceMeta(fallbackMarker);
  }
  if (extraEl) {
    extraEl.innerHTML = '';
  }

  ['day','week','month','all'].forEach(function(range){
    const empty = document.querySelector(`.live-chart-empty[data-range="${range}"]`);
    if (empty) { empty.textContent = ''; empty.style.display = 'none'; }
    const canvas = document.querySelector(`.live-chart-canvas[data-range="${range}"]`);
    if (canvas) {
      const ctx = canvas.getContext('2d');
      if (ctx) ctx.clearRect(0,0,canvas.width,canvas.height);
    }
    updateChartWindowLabel(range);
  });
  liveChartState.ranges = {};
  liveChartState.series = {};
  liveChartState.extras = {};
  liveChartState.options = {};

  try {
    const data = await fetchLiveHistory(deviceID);
    const merged = {
      deviceID: data.deviceID || fallbackMarker.deviceID,
      deviceName: data.deviceName || fallbackMarker.deviceName,
      transport: data.transport || fallbackMarker.transport,
      tube: data.tube || fallbackMarker.tube,
      country: data.country || fallbackMarker.country,
      lat: fallback && fallback.lat ? parseFloat(fallback.lat) : undefined,
      lon: fallback && fallback.lon ? parseFloat(fallback.lon) : undefined,
      liveExtra: data.extra || null,
    };

    if (titleEl) {
      titleEl.textContent = merged.deviceName || translate('live_marker_title');
    }
    if (descEl) {
      descEl.textContent = describeLiveSensor(merged);
    }
    if (metaEl) {
      const metaParts = [];
      const metaBlock = buildDeviceMeta(merged);
      if (metaBlock) metaParts.push(metaBlock);
      const local = approximateLocalTime(merged.lat, merged.lon);
      if (local) {
        metaParts.push('<div><strong>' + translate('live_marker_local_time') + ':</strong> ' + escapeHtml(local.text) + ' (' + escapeHtml(local.zone) + ')</div>');
      }
      metaEl.innerHTML = metaParts.join('');
    }
    if (extraEl) {
      extraEl.innerHTML = renderLiveExtras(merged.liveExtra);
    }

  const ranges = (data && data.ranges && typeof data.ranges === 'object') ? data.ranges : {};
  // Range metadata keeps headings and averaging labels aligned with backend aggregation.

  updateChartHeading(dayTitle, 'day', ranges);
  updateChartHeading(weekTitle, 'week', ranges);
  updateChartHeading(monthTitle, 'month', ranges);
  updateChartHeading(allTitle, 'all', ranges);
    updateChartWindowLabel('day', ranges);
    updateChartWindowLabel('week', ranges);
    updateChartWindowLabel('month', ranges);
    updateChartWindowLabel('all', ranges);

    ['day','week','month','all'].forEach(function(range){
      const series = data.series && data.series[range] ? data.series[range] : [];
      const extras = data.extraSeries && data.extraSeries[range] ? data.extraSeries[range] : null;
      const rangeInfo = ranges && ranges[range] ? ranges[range] : null;
      const options = {};
      // Passing explicit bounds avoids axes jumping when resampled data omits raw endpoints.
      if (rangeInfo && typeof rangeInfo.start === 'number' && typeof rangeInfo.end === 'number') {
        options.start = rangeInfo.start;
        options.end = rangeInfo.end;
      }
      if (rangeInfo && typeof rangeInfo.bucketSeconds === 'number') {
        options.bucketSeconds = rangeInfo.bucketSeconds;
      }
      if (range === 'day') {
        options.tickUnit = 'hour';
        options.tickSegments = 24;
      } else if (range === 'week') {
        options.tickUnit = 'day';
        options.tickSegments = 7;
      } else if (range === 'month') {
        options.tickUnit = 'day';
        options.tickSegments = 24;
      } else if (range === 'all') {
        options.tickUnit = 'month';
        options.tickSegments = 12;
      }
      liveChartState.ranges[range] = rangeInfo || null;
      liveChartState.series[range] = series;
      liveChartState.extras[range] = extras;
      liveChartState.options[range] = options;
    });
    renderLiveRange('day');
  } catch (err) {
    if (descEl) {
      descEl.textContent = translate('live_marker_history_error');
    }
    liveChartState.ranges = {};
    liveChartState.series = {};
    liveChartState.extras = {};
    liveChartState.options = {};
    ['day','week','month','all'].forEach(function(range){
      const empty = document.querySelector(`.live-chart-empty[data-range="${range}"]`);
      if (empty) {
        empty.textContent = translate('live_marker_no_data');
        empty.style.display = 'block';
      }
      updateChartWindowLabel(range);
    });
  }
}




let debounceTimeout;

function cancelDebouncedMarkerUpdate() {
  clearTimeout(debounceTimeout);
  debounceTimeout = null;
}

function debounceUpdateMarkers() {
  cancelDebouncedMarkerUpdate();
  const forceReload = arguments.length > 0 ? Boolean(arguments[0]) : false;
  debounceTimeout = setTimeout(function() {
    debounceTimeout = null;
    updateMarkers(forceReload);
  }, 300);
}

function scheduleTrackViewReload() {
  if (!isTrackView) {
    return;
  }
  if (trackViewProgrammaticFitPending || isTrackViewReloadSuppressed()) {
    return;
  }
  if (trackViewReloadTimer) {
    clearTimeout(trackViewReloadTimer);
  }
  trackViewReloadTimer = setTimeout(function() {
    trackViewReloadTimer = null;
    if (isTrackViewReloadSuppressed()) {
      return;
    }
    resetTrackViewPlaybackForZoom();
    updateMarkers(false, Boolean(spatialMapSession));
  }, 200);
}

function adjustMarkerRadius() {
  var zoomLevel = map.getZoom();
  const nowSec = Date.now() / 1000;
  for (let key in circleMarkers) {
    let marker = circleMarkers[key];
    if (marker.isRealtime) {
      // Recompute icon style so stale sensors fade without user interaction.
      const icon = buildRealtimeIcon(marker.sourceMarker || marker, zoomLevel, nowSec);
      if (!icon) {
        removeMarkerByKey(key);
        continue;
      }
      marker.setIcon(L.divIcon({className:'', html: icon.html, iconSize:[icon.size, icon.size], iconAnchor:[icon.radius, icon.radius]}));
    } else if (typeof marker.setRadius === 'function') {
      // Circle markers scale by adjusting radius directly
      let newRadius = getRadius(marker.doseRate, zoomLevel);
      marker.setRadius(newRadius);
    }
  }
}

/* -----------------------------------------------------------------
 *  viewTrack() — switch to single-track mode.
 *  Set currentTrackID = trackID before changing window.location.
 * -----------------------------------------------------------------*/
function viewTrack(trackID, focusPoint) {
  currentTrackID = trackID;   // new
  isTrackView    = true;

  const params = buildMapStateParams();
  ['minLat', 'minLon', 'maxLat', 'maxLon', 'zoom', 'from', 'to', 'dateMode', 'speed', 'view', 'camera'].forEach(function(paramName) {
    params.delete(paramName);
  });
  params.delete('play');
  if (focusPoint && Number.isFinite(focusPoint.lat) && Number.isFinite(focusPoint.lon)) {
    params.set('focusLat', focusPoint.lat.toFixed(6));
    params.set('focusLon', focusPoint.lon.toFixed(6));
    params.set('focusZoom', Math.max(12, map.getZoom()));
  }
  // Encode the track ID so namespaced IDs (e.g. safecast-123) survive routing.
  const trackURL = `/trackid/${encodeURIComponent(trackID)}?${params.toString()}`;

  window.location.href = trackURL;
}


function setBaseLayer(layerName) {
  const normalizedLayerName = normalizeBaseLayerName(layerName) || 'OpenStreetMap';
  if (spatialInitialLayer) {
    spatialInitialLayer = normalizedLayerName;
    return;
  }
  if (spatialMapSession) {
    const layer = spatialImagery[normalizedLayerName] ? normalizedLayerName : 'OpenStreetMap';
    const previousLayer = spatialMapSession.layer;
    if (previousLayer === layer && spatialMapSession.imageryMounted) return;
    if (previousLayer) map.attributionControl.removeAttribution(spatialImagery[previousLayer].attribution);
    spatialMapSession.layer = layer;
    map.attributionControl.addAttribution(spatialImagery[layer].attribution);
    spatialMapSession.view.setImagery(spatialImagery[layer]);
    spatialMapSession.imageryMounted = true;
    return;
  }
  const targetLayer = normalizedLayerName === 'Google Satellite' ? googleSatellite :
    normalizedLayerName === 'Mapbox Satellite' && mapboxSatellite ? mapboxSatellite : osmLayer;
  for (const baseLayer of [osmLayer, googleSatellite, mapboxSatellite]) {
    if (baseLayer && baseLayer !== targetLayer && map.hasLayer(baseLayer)) map.removeLayer(baseLayer);
  }
  if (!map.hasLayer(targetLayer)) targetLayer.addTo(map);
}

// markShortLinkFocusReady flips the readiness flag once the user keeps the
// page focused long enough. Delaying the readiness ensures /api/shorten is
// only reached once a visitor pauses, avoiding noisy calls while they zoom.
function markShortLinkFocusReady() {
  shortLinkFocusReady = true;
  flushPendingShortLink();
}

// handleShortLinkFocus starts a short delay after the user focuses the page so
// intermediate zoom steps never trigger /api/shorten. The delay gives the
// visitor time to stop at the zoom level they actually want to share.
function handleShortLinkFocus() {
  shortLinkFocusReady = false;
  if (shortLinkFocusDelayTimer) {
    clearTimeout(shortLinkFocusDelayTimer);
  }
  shortLinkFocusDelayTimer = setTimeout(() => {
    shortLinkFocusDelayTimer = null;
    markShortLinkFocusReady();
  }, shortLinkFocusDelayMs);
}

// handleShortLinkBlur resets readiness immediately on blur so returning to the
// tab always waits for the focus grace period. This keeps outbound shorten
// requests aligned with intentional interaction.
function handleShortLinkBlur() {
  shortLinkFocusReady = false;
  if (shortLinkFocusDelayTimer) {
    clearTimeout(shortLinkFocusDelayTimer);
    shortLinkFocusDelayTimer = null;
  }
}

// flushPendingShortLink sends the queued /api/shorten request only when the
// focus delay has elapsed and the URL differs from the last confirmed target.
// Keeping this narrow prevents redundant backend calls while people are still
// zooming toward their desired level.
function flushPendingShortLink() {
  if (!shortLinkBox) return;
  if (!shortLinkFocusReady) return;
  if (!shortLinkPendingUrl) return;
  if (shortLinkPendingUrl === lastShortLinkFull) {
    shortLinkPendingUrl = '';
    return;
  }
  const target = shortLinkPendingUrl;
  shortLinkPendingUrl = '';
  requestShortLink(target);
}

function scheduleShortLinkRefresh() {
  if (!shortLinkBox) return;
  const full = window.location.href;
  if (!full) {
    return;
  }
  shortLinkPendingUrl = full;
  if (shortLinkTimer) {
    clearTimeout(shortLinkTimer);
  }
  shortLinkTimer = setTimeout(() => {
    shortLinkTimer = null;
    flushPendingShortLink();
  }, shortLinkIdleDelayMs);
}

function requestShortLink(fullURL) {
  if (!shortLinkBox) return;
  pendingShortLinkFull = fullURL;

  const cached = shortLinkCache.get(fullURL);
  if (cached) {
    // Reuse cached short links so play/pause toggles don't exhaust storage.
    pendingShortLinkFull = '';
    lastShortLinkFull = cached.target || fullURL;
    if (shortLinkAbort) {
      shortLinkAbort.abort();
      shortLinkAbort = null;
    }
    applyShortLink(cached);
    return;
  }

  let controller = null;
  if (typeof AbortController !== 'undefined') {
    if (shortLinkAbort) {
      shortLinkAbort.abort();
    }
    controller = new AbortController();
    shortLinkAbort = controller;
  }

  const options = {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ url: fullURL, commit: false })
  };
  if (controller) {
    options.signal = controller.signal;
  }

  fetch('/api/shorten', options)
    .then(response => {
      if (!response.ok) {
        throw new Error('shorten failed: ' + response.status);
      }
      return response.json();
    })
    .then(data => {
      if (pendingShortLinkFull !== fullURL) {
        return;
      }
      if (!data || !data.short || !data.target) {
        throw new Error('shorten response missing URL');
      }
      lastShortLinkFull = data.target;
      pendingShortLinkFull = '';
      if (controller === shortLinkAbort) {
        shortLinkAbort = null;
      }
      applyShortLink(data);
    })
    .catch(err => {
      if (err && err.name === 'AbortError') {
        return;
      }
      if (pendingShortLinkFull === fullURL) {
        pendingShortLinkFull = '';
        resetShortLinkPreview();
      }
      if (controller === shortLinkAbort) {
        shortLinkAbort = null;
      }
      console.error('short link fetch failed', err);
    });
}

function applyShortLink(details) {
  if (!shortLinkBox || !details) return;
  const shortURL = details.short || '';
  const code = details.code || '';
  const target = details.target || '';
  const storedFlag = !!details.stored;
  const stored = storedFlag ? 'true' : 'false';
  if (!shortURL || !target) {
    resetShortLinkPreview();
    return;
  }
  if (shortLinkCopiedTimer) {
    clearTimeout(shortLinkCopiedTimer);
    shortLinkCopiedTimer = null;
  }
  shortLinkBox.classList.remove('copied');
  setShortLinkLabel(shortURL);
  shortLinkBox.dataset.href = shortURL;
  shortLinkBox.dataset.code = code;
  shortLinkBox.dataset.target = target;
  shortLinkBox.dataset.persisted = stored;
  applyShortLinkMeasuredWidth('--short-link-url-width', shortURL);
  applyShortLinkMeasuredWidth('--short-link-copied-width', translate('short_link_copied'));
  // Cache the response so we reuse the same short URL for identical targets.
  shortLinkCache.set(target, {
    short: shortURL,
    code: code,
    target: target,
    stored: storedFlag,
  });
}

function setShortLinkLabel(labelText) {
  if (!shortLinkBox) return;
  let labelNode = shortLinkBox.querySelector('.short-link-label');
  if (!labelNode) {
    labelNode = document.createElement('span');
    labelNode.className = 'short-link-label';
    shortLinkBox.appendChild(labelNode);
  }
  labelNode.textContent = labelText || '';
}

function applyShortLinkMeasuredWidth(cssPropertyName, labelText) {
  if (!shortLinkBox || !labelText) return;
  const linkBoxStyle = getComputedStyle(shortLinkBox);
  const measuringNode = document.createElement('span');
  measuringNode.textContent = labelText;
  measuringNode.style.position = 'fixed';
  measuringNode.style.left = '-10000px';
  measuringNode.style.top = '-10000px';
  measuringNode.style.visibility = 'hidden';
  measuringNode.style.whiteSpace = 'nowrap';
  measuringNode.style.fontFamily = linkBoxStyle.fontFamily;
  measuringNode.style.fontSize = linkBoxStyle.fontSize;
  measuringNode.style.fontWeight = linkBoxStyle.fontWeight;
  document.body.appendChild(measuringNode);
  const measuredWidth = Math.ceil(measuringNode.getBoundingClientRect().width);
  document.body.removeChild(measuringNode);
  const iconSpace = parseFloat(linkBoxStyle.getPropertyValue('--map-ui-icon-size')) || shortLinkBox.offsetHeight || 44;
  const rightInset = 12;
  shortLinkBox.style.setProperty(cssPropertyName, (measuredWidth + iconSpace + rightInset) + 'px');
}

function resetShortLinkPreview() {
  if (!shortLinkBox) return;
  if (window.__hideShortLinkHint) {
    window.__hideShortLinkHint();
  }
  if (shortLinkCopiedTimer) {
    clearTimeout(shortLinkCopiedTimer);
    shortLinkCopiedTimer = null;
  }
  shortLinkBox.classList.remove('copied');
  setShortLinkLabel('');
  delete shortLinkBox.dataset.href;
  delete shortLinkBox.dataset.code;
  delete shortLinkBox.dataset.target;
  delete shortLinkBox.dataset.persisted;
}

// finalizeShortLink persists the reserved code only after the visitor copies it.
// Returning a promise keeps the UI non-blocking while honoring the "share memory
// by communicating" proverb — the page communicates with the backend instead of
// toggling global flags.
function finalizeShortLink(targetOverride) {
  if (!shortLinkBox) {
    return Promise.reject(new Error('short link box missing'));
  }
  const requestedTarget = typeof targetOverride === 'string' ? targetOverride.trim() : '';
  const previewTarget = shortLinkBox.dataset.target || '';
  const target = requestedTarget || previewTarget;
  const previewMatchesTarget = previewTarget === target;
  const persisted = previewMatchesTarget && shortLinkBox.dataset.persisted === 'true';
  const href = previewMatchesTarget ? (shortLinkBox.dataset.href || '') : '';
  const code = previewMatchesTarget ? (shortLinkBox.dataset.code || '') : '';
  if (!target) {
    return Promise.reject(new Error('missing short link target'));
  }
  if (persisted && href) {
    return Promise.resolve(href);
  }
  if (shortLinkCommitPromise && shortLinkCommitTarget === target) {
    return shortLinkCommitPromise;
  }

  const payload = { url: target, commit: true };
  if (code) {
    payload.code = code;
  }

  const options = {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload)
  };

  const pending = fetch('/api/shorten', options)
    .then(response => {
      if (!response.ok) {
        throw new Error('commit failed: ' + response.status);
      }
      return response.json();
    })
    .then(data => {
      if (!data || !data.short || !data.target) {
        throw new Error('shorten response missing URL');
      }
      if (shortLinkCommitPromise !== pending || shortLinkCommitTarget !== target) {
        return data.short;
      }
      lastShortLinkFull = data.target;
      pendingShortLinkFull = '';
      applyShortLink(data);
      return data.short;
    });

  shortLinkCommitPromise = pending;
  shortLinkCommitTarget = target;
  pending.finally(() => {
    if (shortLinkCommitPromise === pending && shortLinkCommitTarget === target) {
      shortLinkCommitPromise = null;
      shortLinkCommitTarget = '';
    }
  });
  return pending;
}

function resetShortLinkCopiedState(fallbackShortLink) {
  if (!shortLinkBox) return;
  if (shortLinkCopiedTimer) {
    clearTimeout(shortLinkCopiedTimer);
    shortLinkCopiedTimer = null;
  }
  shortLinkBox.classList.remove('copied');
  setShortLinkLabel(shortLinkBox.dataset.href || fallbackShortLink || '');
}

// copyShortLinkToClipboard waits for the backend to confirm persistence so
// users never copy a dangling preview link. The clipboard work stays inside the
// fulfilled branch to avoid race conditions when multiple copy attempts happen.
function copyShortLinkToClipboard() {
  if (!shortLinkBox) return;
  const currentShareURL = buildCurrentShareURL();
  finalizeShortLink(currentShareURL)
    .then(link => {
      if (!link) {
        throw new Error('empty short link');
      }

      const signalSuccess = () => {
        if (!shortLinkBox) return;
        if (shortLinkCopiedTimer) {
          clearTimeout(shortLinkCopiedTimer);
          shortLinkCopiedTimer = null;
        }
        const originalShortLink = shortLinkBox.dataset.href || link;
        const copiedText = translate('short_link_copied');
        applyShortLinkMeasuredWidth('--short-link-copied-width', copiedText);
        setShortLinkLabel(copiedText);
        shortLinkBox.classList.add('copied');
        if (!shortLinkBox.matches(':hover')) {
          if (document.activeElement === shortLinkBox) {
            shortLinkBox.blur();
          }
          resetShortLinkCopiedState(originalShortLink);
          return;
        }
        shortLinkCopiedTimer = setTimeout(() => {
          resetShortLinkCopiedState(originalShortLink);
        }, 900);
      };

      const fallbackCopy = () => {
        const textarea = document.createElement('textarea');
        textarea.value = link;
        textarea.setAttribute('readonly', '');
        textarea.style.position = 'fixed';
        textarea.style.top = '-1000px';
        document.body.appendChild(textarea);
        textarea.select();
        try {
          if (document.execCommand('copy')) {
            signalSuccess();
          }
        } catch (err) {
          console.error('copy failed', err);
        } finally {
          document.body.removeChild(textarea);
        }
      };

      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(link)
          .then(signalSuccess)
          .catch(() => fallbackCopy());
      } else {
        fallbackCopy();
      }
    })
    .catch(err => {
      console.error('finalize short link failed', err);
    });
}

// Locate the nearest marker exceeding 30 µR/h (0.30 µSv/h) so the user can
// immediately see the closest high reading relative to their position.
function findNearestDanger(userLatLng) {
  if (!map || !userLatLng) return null;
  const threshold = 0.30; // µSv/h
  let closest = null;
  let minDistance = Infinity;
  Object.values(circleMarkers).forEach(marker => {
    if (!marker || typeof marker.doseRate !== 'number') return;
    if (marker.doseRate < threshold) return;
    const dist = map.distance(userLatLng, marker.getLatLng());
    if (!isFinite(dist)) return;
    if (dist < minDistance) {
      minDistance = dist;
      closest = marker;
    }
  });
  return closest;
}

// Keep the map centered on the user while zooming just enough so the closest
// dangerous marker sits near the edge of the viewport. We never zoom out
// below level 10 to avoid losing city-level context.
function reframeAroundUser() {
  if (!storedUserCenter || !map) return;
  const userLatLng = L.latLng(storedUserCenter.lat, storedUserCenter.lon);
  const nearest = findNearestDanger(userLatLng);
  let targetZoom = Math.max(10, map.getZoom());

  if (nearest) {
    const bounds = L.latLngBounds(userLatLng, nearest.getLatLng());
    targetZoom = Math.max(10, map.getBoundsZoom(bounds, true));
  } else {
    targetZoom = Math.max(12, targetZoom);
  }

  map.setView(userLatLng, targetZoom);
  saveMapViewState();
  waitForDangerFit = false;
}

// Kick off a GeoIP fetch when browser geolocation is unavailable. The endpoint
// relies on the user's remote address, so the client does not have to expose
// extra personal data to third parties.
async function requestGeoIPFallback() {
  try {
    const resp = await fetch('/api/geoip', { method: 'GET' });
    if (!resp.ok || resp.status === 204) return null;
    const payload = await resp.json();
    if (typeof payload.lat !== 'number' || typeof payload.lon !== 'number') {
      return null;
    }
    return { lat: payload.lat, lon: payload.lon };
  } catch (err) {
    console.warn('geoip fallback failed', err);
    return null;
  }
}

// Try to resolve the user's position via browser APIs first, then fall back to
// GeoIP. We only run this when the operator enabled auto-locate and there is no
// stored or URL-provided state to respect.
function autoLocateUser() {
  if (!defaultCfg.autoLocate) return;
  if (isTrackView) {
    // Track views should remain centered on the track; skipping auto-locate
    // avoids overriding the live track stream with a GeoIP/geolocation guess.
    return;
  }
  const params = new URLSearchParams(window.location.search);
  const hasExplicitBounds = params.has('minLat') && params.has('minLon') && params.has('maxLat') && params.has('maxLon');
  if (hasExplicitBounds || loadMapViewState()) return;

  const usePosition = ({ lat, lon }) => {
    setStoredUserCenter(lat, lon);
    map.setView([lat, lon], Math.max(12, defaultCfg.zoom));
    saveMapViewState();
  };

  if (navigator.geolocation) {
    navigator.geolocation.getCurrentPosition(
      pos => {
        usePosition({ lat: pos.coords.latitude, lon: pos.coords.longitude });
      },
      async () => {
        const ipGuess = await requestGeoIPFallback();
        if (ipGuess) {
          usePosition(ipGuess);
        }
      },
      { enableHighAccuracy: false, timeout: 5000 }
    );
  } else {
    requestGeoIPFallback().then(guess => {
      if (guess) {
        usePosition(guess);
      }
    });
  }
}

function loadMapFromUrl() {
  const params = new URLSearchParams(window.location.search);
  const storedView = isTrackView ? null : loadMapViewState();

  // Apply URL-provided filters early so controls and marker queries stay in sync.
  const themeParam = normalizeThemePreference(params.get('theme'));
  if (themeParam) {
    saveForcedThemePreference(themeParam);
  }
  const speedParam = parseSpeedFilterParam(params.get('speed') || (params.get('airborne') === '1' ? 'plane' : ''));
  if (speedParam) {
    saveSpeedFilterState(speedParam);
  }
  // An explicitly shared legend takes precedence over the orbital default.
  const orbitEnabled = !isTrackView && loadSpeedFilterState().orbit;
  setLegendScheme(normalizeLegendScheme(params.get('legend') || ((window.peloraOrbitalTrack || orbitEnabled) ? 'safecast' : '')), { skipUrl: true });
  const dateRange = parseDateRangeParams(params);
  if (dateRange) {
    saveDateRangeState(dateRange);
  } else {
    clearDateRangeState();
  }
  const dateMode = params.get('dateMode');
  if (dateMode === 'year' || dateMode === 'month') {
    saveDateRangeMode(dateMode);
  }
  const playParam = currentUrlRequestsPlayback();
  if (playParam) {
    playbackShareActive = true;
    if (isTrackView) {
      requestTrackViewAutoplayFromUrl();
    } else {
      playbackAutoplayRequested = true;
    }
  }

  /* base layer from URL, browser memory, or default */
  const urlLayerName = params.has('layer') ? decodeURIComponent(params.get('layer')) : '';
  const layer = normalizeBaseLayerName(urlLayerName) ||
    (window.peloraOrbitalTrack ? 'Google Satellite' : null) ||
    loadStoredBaseLayerName() ||
    normalizeBaseLayerName(storedView && storedView.layer) ||
    normalizeBaseLayerName(defaultCfg.layer) ||
    'OpenStreetMap';

  /* read remaining params */
  const minLat = parseFloat(params.get('minLat'));
  const minLon = parseFloat(params.get('minLon'));
  const maxLat = parseFloat(params.get('maxLat'));
  const maxLon = parseFloat(params.get('maxLon'));
  const focusLat = parseFloat(params.get('focusLat'));
  const focusLon = parseFloat(params.get('focusLon'));
  const focusZoom = parseInt(params.get('focusZoom'), 10);
  const urlZoom = Number(params.get('zoom'));
  const hasUrlZoom = params.has('zoom') && Number.isFinite(urlZoom);
  const hasTrackViewBounds = !isNaN(minLat) && !isNaN(minLon) && !isNaN(maxLat) && !isNaN(maxLon);
  trackViewInitialViewportFallbackPending = isTrackView && shouldLimitTrackViewToViewport() && !hasTrackViewBounds && !trackBounds;

  if (hasTrackViewBounds) {
    const urlBounds = L.latLngBounds([minLat, minLon], [maxLat, maxLon]);
    if (isTrackView) {
      trackBounds = urlBounds;
      if (hasUrlZoom) {
        const safeUrlZoom = Math.max(1, Math.min(20, urlZoom));
        trackViewProgrammaticFitPending = true;
        trackViewInitialFitDone = true;
        suppressTrackViewReloadFor(900);
        clearTrackViewReloadTimer();
        map.setView(urlBounds.getCenter(), safeUrlZoom);
        setTimeout(function() {
          finishTrackViewProgrammaticMove();
        }, 250);
      } else {
        fitTrackViewBoundsToScreen(trackBounds);
      }
    } else {
      map.fitBounds(urlBounds);
    }
    adjustMarkerRadius();
  } else if (isTrackView && trackBounds) {
    fitTrackViewBoundsToScreen(trackBounds);
    adjustMarkerRadius();
  } else if (isTrackView && Number.isFinite(focusLat) && Number.isFinite(focusLon)) {
    const safeFocusZoom = Number.isFinite(focusZoom) ? Math.max(1, Math.min(18, focusZoom)) : Math.max(12, defaultCfg.zoom);
    trackViewProgrammaticFitPending = true;
    suppressTrackViewReloadFor(900);
    clearTrackViewReloadTimer();
    map.setView([focusLat, focusLon], safeFocusZoom);
    setTimeout(function() {
      finishTrackViewProgrammaticMove();
    }, 250);
    adjustMarkerRadius();
  } else if (storedView) {
    map.setView([storedView.lat, storedView.lon], storedView.zoom);
    adjustMarkerRadius();
  } else {
    map.setView([defaultCfg.lat, defaultCfg.lon], defaultCfg.zoom);
  }

  setBaseLayer(layer);
  autoLocateUser();
  if (isTrackView && playParam) {
    maybeAutoplayTrackViewPlayback();
  }
}

function updateUrl() {
  if (isTrackView && trackViewProgrammaticFitPending) {
    return;
  }
  const params = buildMapStateParams();
  var newUrl = `${window.location.pathname}?${params.toString()}`;

  window.history.replaceState({}, '', newUrl);
  saveMapViewState();
  scheduleShortLinkRefresh();
}

// Resolve a short link for the current map view so QR codes stay compact and
// readable across scanners that struggle with oversized URLs.
function resolveShortLinkForQr(fullURL) {
  const full = fullURL || buildCurrentShareURL();
  if (shortLinkBox && shortLinkBox.dataset && shortLinkBox.dataset.target === full) {
    return finalizeShortLink(full);
  }

  const payload = { url: full, commit: true };
  const options = {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload)
  };

  return fetch('/api/shorten', options)
    .then(response => {
      if (!response.ok) {
        throw new Error('shorten failed: ' + response.status);
      }
      return response.json();
    })
    .then(data => {
      if (!data || !data.short) {
        throw new Error('shorten response missing URL');
      }
      applyShortLink(data);
      return data.short;
    });
}

const QR_HAZARD_THRESHOLD_MICRO_SV_H = 0.30;
const QR_POSTER_WIDTH = 2480;
const QR_POSTER_HEIGHT = 1754;

let activeQrImageURL = '';
let activeQrPayloadURL = '';
let activeQrHazardPoster = false;
let activeQrObjectURL = '';

function buildQrImageURL(payloadURL, plain) {
  const params = new URLSearchParams();
  params.set('u', payloadURL);
  if (plain) {
    params.set('plain', '1');
  }
  return '/qrpng?' + params.toString();
}

function markerIsInCurrentQrSelection(marker, bounds) {
  if (!marker || !Number.isFinite(marker.doseRate) || marker.doseRate <= QR_HAZARD_THRESHOLD_MICRO_SV_H) {
    return false;
  }
  if (marker.layerGroupName && markerLayerGroups && markerLayerGroups[marker.layerGroupName]) {
    if (!markerLayerEnabled(marker.layerGroupName, loadSpeedFilterState())) {
      return false;
    }
  }
  let latLng = null;
  if (Number.isFinite(marker.markerLat) && Number.isFinite(marker.markerLon)) {
    latLng = L.latLng(marker.markerLat, marker.markerLon);
  } else if (typeof marker.getLatLng === 'function') {
    latLng = marker.getLatLng();
  }
  return !!latLng && bounds.contains(latLng);
}

function currentQrSelectionHasHazard() {
  if (!map || typeof map.getBounds !== 'function') {
    return false;
  }
  const bounds = map.getBounds();
  if (!bounds) {
    return false;
  }

  // Track pages keep the complete selected track in memory even during playback,
  // so inspect that source first instead of only the points rendered so far.
  if (isTrackView && Array.isArray(trackViewMarkers)) {
    const trackHasHazard = trackViewMarkers.some(function(marker) {
      if (!marker || !Number.isFinite(marker.doseRate) || marker.doseRate <= QR_HAZARD_THRESHOLD_MICRO_SV_H) {
        return false;
      }
      if (!Number.isFinite(marker.lat) || !Number.isFinite(marker.lon)) {
        return false;
      }
      return bounds.contains(L.latLng(marker.lat, marker.lon));
    });
    if (trackHasHazard) {
      return true;
    }
  }

  return Object.values(circleMarkers).some(function(marker) {
    return markerIsInCurrentQrSelection(marker, bounds);
  });
}

function currentQrSelectionDataReady() {
  if (markerSettledToken !== markerLoadToken) {
    return false;
  }
  if (!markerLayerState) {
    return true;
  }
  const state = loadSpeedFilterState();
  const activeLayerNames = markerLayerNames.filter(function(name) {
    return markerLayerEnabled(name, state);
  });
  if (markerLayerEnabled(markerLiveLayerName, state) && window.safecastRealtimeEnabled) {
    activeLayerNames.push(markerLiveLayerName);
  }
  return activeLayerNames.every(function(name) {
    const layerState = markerLayerState[name];
    return !layerState || (layerState.pendingStreams || 0) === 0;
  });
}

function waitForCurrentQrSelectionData() {
  if (currentQrSelectionDataReady()) {
    return Promise.resolve();
  }
  return new Promise(function(resolve) {
    function checkReady() {
      if (currentQrSelectionDataReady()) {
        resolve();
        return;
      }
      setTimeout(checkReady, 40);
    }
    checkReady();
  });
}

function loadQrPosterImage(url) {
  return new Promise(function(resolve, reject) {
    const image = new Image();
    image.onload = function() { resolve(image); };
    image.onerror = function() { reject(new Error('QR image load failed')); };
    image.src = url;
  });
}

function roundedPosterRect(ctx, x, y, width, height, radius) {
  const right = x + width;
  const bottom = y + height;
  ctx.beginPath();
  ctx.moveTo(x + radius, y);
  ctx.lineTo(right - radius, y);
  ctx.arcTo(right, y, right, y + radius, radius);
  ctx.lineTo(right, bottom - radius);
  ctx.arcTo(right, bottom, right - radius, bottom, radius);
  ctx.lineTo(x + radius, bottom);
  ctx.arcTo(x, bottom, x, bottom - radius, radius);
  ctx.lineTo(x, y + radius);
  ctx.arcTo(x, y, x + radius, y, radius);
  ctx.closePath();
}

function drawPosterTrefoil(ctx, cx, cy, outerRadius) {
  const innerRadius = outerRadius * 0.34;
  const halfBlade = Math.PI / 6;
  const centers = [-5 * Math.PI / 6, -Math.PI / 6, Math.PI / 2];
  ctx.fillStyle = '#ef1b13';
  centers.forEach(function(centerAngle) {
    const start = centerAngle - halfBlade;
    const end = centerAngle + halfBlade;
    ctx.beginPath();
    ctx.arc(cx, cy, innerRadius, start, end, false);
    ctx.lineTo(cx + Math.cos(end) * outerRadius, cy + Math.sin(end) * outerRadius);
    ctx.arc(cx, cy, outerRadius, end, start, true);
    ctx.closePath();
    ctx.fill();
  });
  ctx.beginPath();
  ctx.arc(cx, cy, outerRadius * 0.20, 0, Math.PI * 2);
  ctx.fill();
}

function drawFittedPosterText(ctx, text, x, y, maxWidth, maxFontSize) {
  const locale = currentAppLocale().split('-')[0];
  ctx.direction = (locale === 'ar' || locale === 'fa' || locale === 'he') ? 'rtl' : 'ltr';
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  ctx.fillStyle = '#111111';
  let fontSize = maxFontSize;
  while (fontSize > 30) {
    ctx.font = '800 ' + fontSize + 'px "Segoe UI", "Noto Sans", Arial, sans-serif';
    if (ctx.measureText(text).width <= maxWidth) {
      break;
    }
    fontSize -= 2;
  }
  ctx.fillText(text, x, y);
}

async function buildHazardQrPosterBlob(payloadURL) {
  const qrImage = await loadQrPosterImage(buildQrImageURL(payloadURL, true));
  const canvas = document.createElement('canvas');
  canvas.width = QR_POSTER_WIDTH;
  canvas.height = QR_POSTER_HEIGHT;
  const ctx = canvas.getContext('2d');
  if (!ctx) {
    throw new Error('Canvas is unavailable');
  }

  ctx.fillStyle = '#ffffff';
  ctx.fillRect(0, 0, canvas.width, canvas.height);

  // A4 landscape composition: equal panels, a symmetric equilateral warning
  // triangle on the left, and a plain scannable QR on white on the right.
  ctx.strokeStyle = '#111111';
  ctx.lineWidth = 14;
  roundedPosterRect(ctx, 55, 55, canvas.width - 110, canvas.height - 110, 55);
  ctx.stroke();

  const dividerX = canvas.width / 2;
  ctx.beginPath();
  ctx.moveTo(dividerX, 105);
  ctx.lineTo(dividerX, canvas.height - 105);
  ctx.stroke();

  const posterCenterY = canvas.height / 2;
  const leftCenterX = dividerX / 2;

  // Keep the warning sign geometrically symmetric and vertically centered.
  // The smaller inner artwork leaves a generous safety margin from all three
  // triangle edges, including for long translated labels.
  const triangleWidth = 960;
  const triangleHeight = triangleWidth * Math.sqrt(3) / 2;
  const triangleTopY = Math.round(posterCenterY - triangleHeight / 2);
  const triangleBaseY = triangleTopY + triangleHeight;
  const triangleLeftX = leftCenterX - triangleWidth / 2;
  const triangleRightX = leftCenterX + triangleWidth / 2;

  ctx.beginPath();
  ctx.moveTo(leftCenterX, triangleTopY);
  ctx.lineTo(triangleRightX, triangleBaseY);
  ctx.lineTo(triangleLeftX, triangleBaseY);
  ctx.closePath();
  ctx.fillStyle = '#fff200';
  ctx.fill();
  ctx.strokeStyle = '#ef1b13';
  ctx.lineWidth = 56;
  ctx.lineJoin = 'round';
  ctx.stroke();

  drawPosterTrefoil(ctx, leftCenterX, triangleTopY + triangleHeight * 0.46 + 90, 155);
  drawFittedPosterText(
    ctx,
    translate('qr_hazard_radioactivity'),
    leftCenterX,
    triangleBaseY - 120,
    650,
    64
  );

  const rightCenterX = dividerX + (canvas.width - dividerX) / 2;
  const qrSize = 880;
  const qrX = Math.round(rightCenterX - qrSize / 2);
  const qrY = Math.round(posterCenterY - qrSize / 2);
  ctx.imageSmoothingEnabled = false;
  ctx.drawImage(qrImage, qrX, qrY, qrSize, qrSize);
  ctx.imageSmoothingEnabled = true;

  const qrUnderlineY = qrY + qrSize + 70;
  ctx.strokeStyle = '#111111';
  ctx.lineWidth = 10;
  ctx.beginPath();
  ctx.moveTo(dividerX + 125, qrUnderlineY);
  ctx.lineTo(canvas.width - 125, qrUnderlineY);
  ctx.stroke();

  drawFittedPosterText(
    ctx,
    translate('qr_hazard_scan'),
    rightCenterX,
    qrUnderlineY + 115,
    canvas.width - dividerX - 250,
    72
  );

  return new Promise(function(resolve, reject) {
    canvas.toBlob(function(blob) {
      if (!blob) {
        reject(new Error('Poster encoding failed'));
        return;
      }
      resolve(blob);
    }, 'image/png');
  });
}

function showQrModal(qrImageURL, payloadURL, hazardPoster, ownedObjectURL) {
  if (activeQrObjectURL && activeQrObjectURL !== qrImageURL) {
    URL.revokeObjectURL(activeQrObjectURL);
  }
  activeQrObjectURL = ownedObjectURL ? qrImageURL : '';
  activeQrImageURL = qrImageURL;
  activeQrPayloadURL = payloadURL;
  activeQrHazardPoster = !!hazardPoster;

  const modal = document.getElementById('qrModal');
  const image = document.getElementById('qrModalImage');
  if (!modal || !image) {
    window.open(qrImageURL, '_blank', 'noopener,noreferrer');
    return;
  }
  modal.classList.toggle('qr-hazard-poster', activeQrHazardPoster);
  image.src = qrImageURL;
  image.dataset.payload = payloadURL;
  modal.style.display = 'flex';
  modal.setAttribute('aria-hidden', 'false');
}

function hideQrModal() {
  const modal = document.getElementById('qrModal');
  if (!modal) return;
  modal.style.display = 'none';
  modal.setAttribute('aria-hidden', 'true');
}

function showQrForPayload(payloadURL, hazardPoster) {
  if (!hazardPoster) {
    showQrModal(buildQrImageURL(payloadURL, false), payloadURL, false, false);
    return Promise.resolve();
  }
  return buildHazardQrPosterBlob(payloadURL)
    .then(function(blob) {
      const posterURL = URL.createObjectURL(blob);
      showQrModal(posterURL, payloadURL, true, true);
    })
    .catch(function(error) {
      console.warn('Hazard QR poster generation failed:', error);
      showQrModal(buildQrImageURL(payloadURL, false), payloadURL, false, false);
    });
}

function openServerPoster() {
  waitForCurrentQrSelectionData().then(function() {
    if (typeof updateUrl === 'function') { try { updateUrl(); } catch(_){} }

    // Capture the URL and hazard classification in the same event turn. The
    // short-link request may take time, but the warning state must always match
    // the exact map selection encoded by that URL.
    const selection = {
      fullURL: buildCurrentShareURL(),
      hazard: currentQrSelectionHasHazard(),
    };

    return resolveShortLinkForQr(selection.fullURL)
      .then(function(shortURL) {
        const payload = shortURL || selection.fullURL;
        return showQrForPayload(payload, selection.hazard);
      })
      .catch(function() {
        return showQrForPayload(selection.fullURL, selection.hazard);
      });
  }).catch(function(error) {
    console.warn('QR selection preparation failed:', error);
  });
}

async function downloadQrImage() {
  if (!activeQrImageURL) return;
  const filename = 'chicha-isotope-map-qr.png';
  let fileHandle = null;

  if (shouldUseDesktopQrSavePicker()) {
    try {
      fileHandle = await window.showSaveFilePicker({
        suggestedName: filename,
        types: [{
          description: 'PNG image',
          accept: { 'image/png': ['.png'] }
        }]
      });
    } catch (error) {
      if (isUserCancelledFileAction(error)) {
        return;
      }
      console.warn('QR save picker failed:', error);
    }
  }

  const response = await fetch(activeQrImageURL, { cache: 'no-store' });
  if (!response.ok) {
    throw new Error('QR download failed: ' + response.status);
  }
  const blob = await response.blob();
  if (fileHandle) {
    try {
      await writeBlobToFileHandle(fileHandle, blob);
      return;
    } catch (error) {
      console.warn('QR file write failed:', error);
    }
  }

  const file = (typeof File === 'function') ? new File([blob], filename, { type: blob.type || 'image/png' }) : null;
  if (shouldUseNativeQrShare(file)) {
    try {
      await navigator.share({
        files: [file],
        title: translate('qr_modal_title'),
        text: activeQrPayloadURL || window.location.href
      });
      return;
    } catch (error) {
      if (isUserCancelledFileAction(error)) {
        return;
      }
      console.warn('QR image share failed:', error);
    }
  }

  downloadQrBlobWithAnchor(blob, filename);
}

function shouldUseDesktopQrSavePicker() {
  if (typeof window.showSaveFilePicker !== 'function') {
    return false;
  }
  return !isLikelyTouchOnlyDevice();
}

function isLikelyTouchOnlyDevice() {
  const hasTouch = navigator.maxTouchPoints && navigator.maxTouchPoints > 0;
  const coarsePointer = window.matchMedia && window.matchMedia('(pointer: coarse)').matches;
  const finePointer = window.matchMedia && window.matchMedia('(pointer: fine)').matches;
  return Boolean(hasTouch && coarsePointer && !finePointer);
}

function shouldUseNativeQrShare(file) {
  if (!file || !navigator.share || !navigator.canShare) {
    return false;
  }
  if (!isLikelyTouchOnlyDevice()) {
    return false;
  }
  try {
    return navigator.canShare({ files: [file] });
  } catch (_) {
    return false;
  }
}

function isUserCancelledFileAction(error) {
  return error && error.name === 'AbortError';
}

async function writeBlobToFileHandle(fileHandle, blob) {
  const writable = await fileHandle.createWritable();
  try {
    await writable.write(blob);
  } catch (error) {
    try { await writable.abort(); } catch (_) {}
    throw error;
  }
  await writable.close();
}

function downloadQrBlobWithAnchor(blob, filename) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.rel = 'noopener';
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  setTimeout(function () { URL.revokeObjectURL(url); }, 30000);
}

function printQrImage() {
  if (!activeQrImageURL) return;
  const qrPrintImageURL = activeQrImageURL;
  const hazardPoster = activeQrHazardPoster;
  const printWidth = hazardPoster ? '297mm' : '210mm';
  const printHeight = hazardPoster ? '210mm' : '297mm';
  const printPageSize = hazardPoster ? 'A4 landscape' : 'A4 portrait';
  const printPageMargin = hazardPoster ? '8mm' : '10mm';
  const printImageMaxWidth = hazardPoster ? '281mm' : '180mm';
  const printImageMaxHeight = hazardPoster ? '194mm' : '257mm';
  const iframe = document.createElement('iframe');
  iframe.style.position = 'fixed';
  iframe.style.left = '-10000px';
  iframe.style.top = '0';
  iframe.style.width = printWidth;
  iframe.style.height = printHeight;
  iframe.style.border = '0';
  iframe.style.background = '#ffffff';
  iframe.setAttribute('aria-hidden', 'true');

  function removeQrPrintFrame() {
    if (iframe.parentNode) {
      iframe.parentNode.removeChild(iframe);
    }
  }

  function openQrImageFallback(error) {
    if (error) {
      console.warn('QR image print failed:', error);
    }
    removeQrPrintFrame();
    window.open(qrPrintImageURL, '_blank', 'noopener,noreferrer');
  }

  document.body.appendChild(iframe);

  try {
    const printWindow = iframe.contentWindow;
    const printDocument = iframe.contentDocument || (printWindow ? printWindow.document : null);
    if (!printWindow || !printDocument) {
      openQrImageFallback();
      return;
    }

    printDocument.open();
    printDocument.write(`<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>${escapeHtml(translate('qr_modal_title'))}</title>
  <style>
    @page { size: ${printPageSize}; margin: ${printPageMargin}; }
    html,
    body {
      width: 100%;
      height: 100%;
      margin: 0;
      padding: 0;
      background: #ffffff;
    }
    body {
      display: flex;
      align-items: center;
      justify-content: center;
      overflow: hidden;
    }
    img {
      display: block;
      width: auto;
      height: auto;
      max-width: ${printImageMaxWidth};
      max-height: ${printImageMaxHeight};
      object-fit: contain;
      image-rendering: pixelated;
    }
    @media print {
      html,
      body {
        width: 100%;
        height: 100%;
      }
      img {
        max-width: ${printImageMaxWidth};
        max-height: ${printImageMaxHeight};
      }
    }
  </style>
</head>
<body>
  <img id="qrPrintImage" alt="">
</body>
</html>`);
    printDocument.close();

    const printImage = printDocument.getElementById('qrPrintImage');
    if (!printImage) {
      openQrImageFallback();
      return;
    }

    function printLoadedQrImage() {
      try {
        printWindow.focus();
        printWindow.print();
      } catch (error) {
        openQrImageFallback(error);
        return;
      }
      setTimeout(removeQrPrintFrame, 1500);
    }

    printImage.onload = function () {
      setTimeout(printLoadedQrImage, 50);
    };
    printImage.onerror = function () {
      openQrImageFallback();
    };
    printImage.src = qrPrintImageURL;
    if (printImage.complete && printImage.naturalWidth > 0) {
      setTimeout(printLoadedQrImage, 50);
    }
  } catch (error) {
    openQrImageFallback(error);
  }
}

function bindQrModalControls() {
  const modal = document.getElementById('qrModal');
  const closeButtons = [
    document.getElementById('qrModalClose'),
    document.getElementById('qrModalCloseFooter')
  ];
  closeButtons.forEach(function (button) {
    if (!button) return;
    button.addEventListener('click', hideQrModal);
  });
  const downloadButton = document.getElementById('qrModalDownload');
  if (downloadButton) {
    downloadButton.addEventListener('click', function () {
      downloadQrImage().catch(function (error) {
        console.warn('QR image save failed:', error);
        if (activeQrImageURL) {
          window.open(activeQrImageURL, '_blank', 'noopener,noreferrer');
        }
      });
    });
  }
  const printButton = document.getElementById('qrModalPrint');
  if (printButton) {
    printButton.addEventListener('click', printQrImage);
  }
  if (modal) {
    modal.addEventListener('click', function (event) {
      if (event.target === modal) {
        hideQrModal();
      }
    });
  }
  document.addEventListener('keydown', function (event) {
    if (event.key === 'Escape') {
      hideQrModal();
    }
  });
}

function bindDesktopExternalLinkRouting() {
  if (desktopExternalLinkRoutingBound || !window.desktopWebViewMode) {
    return;
  }
  desktopExternalLinkRoutingBound = true;
  document.addEventListener('click', function(event) {
    const anchorNode = event.target && event.target.closest ? event.target.closest('a[href]') : null;
    if (!anchorNode) {
      return;
    }
    const hrefValue = anchorNode.getAttribute('href') || '';
    if (!/^https?:\/\//i.test(hrefValue)) {
      return;
    }
    try {
      const targetURL = new URL(hrefValue, window.location.href);
      if (targetURL.origin === window.location.origin) {
        return;
      }
      event.preventDefault();
      fetch('/desktop/open-external', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ url: targetURL.href })
      }).catch(function() {
        window.open(targetURL.href, '_blank', 'noopener,noreferrer');
      });
    } catch (error) {
      // Ignore invalid URLs and keep default browser behavior.
    }
  }, true);
}

function initializeUIElements() {
  map.getContainer().addEventListener('click', function(event) {
    if (!spatialMapWanted) return;
    const zoomControl = event.target.closest('.leaflet-control-zoom-in, .leaflet-control-zoom-out');
    if (!zoomControl) return;
    event.preventDefault();
    event.stopPropagation();
    spatialMapSession?.view.zoomBy(zoomControl.classList.contains('leaflet-control-zoom-in') ? 1 : -1);
  }, true);
  bindDesktopExternalLinkRouting();
  bindQrModalControls();
  document.getElementById('mapViewModeButton')?.addEventListener('click', function() {
    mapViewModeExplicit = true;
    syncSpatialMap(!spatialMapWanted);
    updateUrl();
  });
  var locateButton = document.getElementById('locateButton');
  if (locateButton) {
    locateButton.addEventListener('click', function () {
      centerMapToLocation();
    });
  }
  var qrButton = document.getElementById('qrButton');
  if (qrButton) {
    qrButton.addEventListener('click', function () {
      openServerPoster();
    });
  }
  var backToAllButton = document.getElementById('backToAllButton');
  if (backToAllButton) {
    backToAllButton.addEventListener('click', function () {
      var params = (typeof getCurrentUrlParams === 'function') ? getCurrentUrlParams() : '';
      window.location.href = '/' + params;
    });
  }

  // Keep the download button aligned with the current track state even if
  // the DOM was injected before listeners finished binding.
  refreshDownloadLink();
  createTrackViewPlaybackControl();

  if (shortLinkBox) {
    const hint = translate('short_link_tooltip');
    shortLinkBox.removeAttribute('title');
    shortLinkBox.setAttribute('aria-label', hint);
    shortLinkBox.addEventListener('click', () => {
      copyShortLinkToClipboard();
    });
    shortLinkBox.addEventListener('mouseleave', () => {
      if (shortLinkBox.classList.contains('copied')) {
        resetShortLinkCopiedState();
      }
      if (document.activeElement === shortLinkBox) {
        shortLinkBox.blur();
      }
    });
    shortLinkBox.addEventListener('blur', () => {
      if (shortLinkBox.classList.contains('copied')) {
        resetShortLinkCopiedState();
      }
    });
  }

  // Respect focus state before requesting short links so intermediate zoom
  // steps do not bombard /api/shorten. Waiting for the focus grace period
  // keeps the backend in sync with intentional sharing.
  window.addEventListener('focus', handleShortLinkFocus);
  window.addEventListener('blur', handleShortLinkBlur);
  if (typeof document.hasFocus === 'function' && document.hasFocus()) {
    handleShortLinkFocus();
  }

  scheduleShortLinkRefresh();

}

function centerMapToLocation() {
  if (navigator.geolocation) {
    navigator.geolocation.getCurrentPosition(
      function(position) {
        var userLat = position.coords.latitude;
        var userLon = position.coords.longitude;

        setStoredUserCenter(userLat, userLon);
        map.setView([userLat, userLon], Math.max(12, defaultCfg.zoom));
        saveMapViewState();

        L.marker([userLat, userLon]).addTo(map)
          .bindPopup(translate("your_location")).openPopup();
      },
      async function(error) {
        switch(error.code) {
          case error.PERMISSION_DENIED:
            alert(translate("location_permission_denied"));
            break;
          case error.POSITION_UNAVAILABLE:
            alert(translate("location_unavailable"));
            break;
          case error.TIMEOUT:
            alert(translate("location_timeout"));
            break;
          default:
            alert(translate("location_error"));
            break;
        }
        const ipGuess = await requestGeoIPFallback();
        if (ipGuess) {
          setStoredUserCenter(ipGuess.lat, ipGuess.lon);
          map.setView([ipGuess.lat, ipGuess.lon], Math.max(12, defaultCfg.zoom));
          saveMapViewState();
        }
      }
    );
  } else {
    alert(translate("geolocation_not_supported"));
    requestGeoIPFallback().then(guess => {
      if (guess) {
        setStoredUserCenter(guess.lat, guess.lon);
        map.setView([guess.lat, guess.lon], Math.max(12, defaultCfg.zoom));
        saveMapViewState();
      }
    });
  }
}


      let backgroundRefreshTimer = null;
      function startBackgroundImportRefresh() {
        if (backgroundRefreshTimer) {
          clearInterval(backgroundRefreshTimer);
        }
        let rounds = 0;
        backgroundRefreshTimer = setInterval(() => {
          updateMarkers(true);
          rounds += 1;
          if (rounds >= 24) {
            clearInterval(backgroundRefreshTimer);
            backgroundRefreshTimer = null;
          }
        }, 5000);
      }

      function uploadFiles() {
        const fileInput  = document.getElementById('fileInput');
        const files      = fileInput.files;
        if (!files.length) {
          alert(translate('select_files'));
          return;
        }

        const fileOverlay          = document.getElementById('fileOverlay');
        const fileProgressContainer = document.getElementById('fileProgressContainer');
        fileProgressContainer.innerHTML = '';
        fileOverlay.style.display  = 'flex';

        /* counter and URL of last track */
        let completedUploads = 0;
        const totalFiles     = files.length;
        let lastTrackURL     = null;
        let pendingSpectrumSummary = '';
        let pendingSpectrumManualPoint = false;

        /* Create an XHR for each file but redirect only once */
        [...files].forEach(file => {
          /* --- visual progress elements --- */
          const fileBlock        = document.createElement('div');
          fileBlock.className    = 'file-progress';
          const fileName         = document.createElement('div');
          fileName.className     = 'file-name';
          fileName.innerText     = file.name;
          const progressBar      = document.createElement('div');
          progressBar.className  = 'progress-bar';
          const progressBarInner = document.createElement('div');
          progressBarInner.className = 'progress-bar-inner';
          progressBar.appendChild(progressBarInner);
          const serverProcessing = document.createElement('div');
          serverProcessing.className = 'server-processing';
          serverProcessing.innerText = translate('waiting_for_server');
          fileBlock.append(fileName, progressBar, serverProcessing);
          fileProgressContainer.appendChild(fileBlock);
          /* ------------------------------------------------- */

          const xhr = new XMLHttpRequest();
          xhr.open('POST', '/upload', true);

          /* file upload progress */
          xhr.upload.onprogress = e => {
            if (e.lengthComputable) {
              const percent = (e.loaded / e.total) * 100;
              progressBarInner.style.width = percent + '%';
            }
          };

          /* handle server response */
          xhr.onload = () => {
            if (xhr.status === 200) {
              const response = JSON.parse(xhr.responseText);
              if (response.status === 'success') {
                lastTrackURL               = (response.trackURL && response.trackURL !== '/') ? response.trackURL : null;   // remember
                serverProcessing.innerText = translate('processing_complete');
                serverProcessing.style.color = 'green';
                if (response.spectrumNeedsManualPoint) {
                  pendingSpectrumManualPoint = true;
                  pendingSpectrumSummary = response.spectrumQualitative || 'qualitative composition: isotopes detected';
                  window.__pendingSpectrumContext = response.spectrumContext || null;
                }
              } else if (response.status === 'processing') {
                lastTrackURL               = null;
                serverProcessing.innerText = translate('processing_complete');
                serverProcessing.style.color = 'green';
                startBackgroundImportRefresh();
              } else {
                serverProcessing.innerText = translate('error_processing_files');
                serverProcessing.style.color = 'red';
              }
            } else {
              serverProcessing.innerText = translate('error_during_upload');
              serverProcessing.style.color = 'red';
            }

            /* increment counter and redirect when done */
              completedUploads++;
            if (completedUploads === totalFiles) {
              setTimeout(() => {
                fileOverlay.style.display = 'none';
                /* redirect to last successfully processed track */
                if (pendingSpectrumManualPoint) {
                  showSpectrumResultModal(window.__pendingSpectrumContext, pendingSpectrumSummary);
                } else if (lastTrackURL) {
                  window.location.href = lastTrackURL;
                } else {
                  updateMarkers(true);   // keep the map open for background imports
                }
              }, 700);
            }
          };

          /* send file */
            const formData = new FormData();
          formData.append('files[]', file);
          xhr.send(formData);
        });
      }

      function uploadFilesNativeDesktop() {
        const fileOverlay = document.getElementById('fileOverlay');
        const fileProgressContainer = document.getElementById('fileProgressContainer');
        fileProgressContainer.innerHTML = '';
        fileOverlay.style.display = 'flex';
        const fileRowsByName = new Map();

        function ensureFileRow(fileNameText) {
          if (fileRowsByName.has(fileNameText)) {
            return fileRowsByName.get(fileNameText);
          }
          const fileBlock = document.createElement('div');
          fileBlock.className = 'file-progress';
          const fileName = document.createElement('div');
          fileName.className = 'file-name';
          fileName.innerText = fileNameText;
          const progressBar = document.createElement('div');
          progressBar.className = 'progress-bar';
          const progressBarInner = document.createElement('div');
          progressBarInner.className = 'progress-bar-inner';
          progressBarInner.style.width = '0%';
          progressBar.appendChild(progressBarInner);
          const serverProcessing = document.createElement('div');
          serverProcessing.className = 'server-processing';
          serverProcessing.innerText = translate('waiting_for_server');
          fileBlock.append(fileName, progressBar, serverProcessing);
          fileProgressContainer.appendChild(fileBlock);
          const rowState = { fileBlock, fileName, progressBarInner, serverProcessing };
          fileRowsByName.set(fileNameText, rowState);
          return rowState;
        }

        function applyFileProgress(eventPayload) {
          const eventFileName = (eventPayload.fileName || '').trim();
          if (!eventFileName) return;
          const rowState = ensureFileRow(eventFileName);
          const percentValue = Number.isFinite(eventPayload.percent) ? eventPayload.percent : null;
          if (percentValue !== null) {
            rowState.progressBarInner.style.width = Math.max(0, Math.min(100, percentValue)) + '%';
          }
          if (eventPayload.status === 'done' || eventPayload.status === 'success') {
            rowState.serverProcessing.innerText = translate('processing_complete');
            rowState.serverProcessing.style.color = 'green';
            return;
          }
          if (eventPayload.status === 'error') {
            rowState.serverProcessing.innerText = translate('error_processing_files');
            rowState.serverProcessing.style.color = 'red';
            return;
          }
          rowState.serverProcessing.innerText = translate('waiting_for_server');
          rowState.serverProcessing.style.color = '';
        }

        function promptNativeManualSpectrumPlacement(payload) {
          if (!payload || !payload.spectrumNeedsManualPoint) {
            return false;
          }
          const summary = payload.spectrumQualitative || 'qualitative composition: isotopes detected';
          showSpectrumResultModal(payload.spectrumContext || null, summary);
          return true;
        }

        function finalizeNativeUpload(payload) {
          if (!payload || payload.status === 'cancelled') {
            fileOverlay.style.display = 'none';
            return;
          }
          if (payload.status === 'success' && promptNativeManualSpectrumPlacement(payload)) {
            setTimeout(() => {
              fileOverlay.style.display = 'none';
            }, 700);
            return;
          }
          if (payload.status === 'success' && payload.trackURL && payload.trackURL !== '/') {
            setTimeout(() => {
              fileOverlay.style.display = 'none';
              window.location.href = payload.trackURL;
            }, 700);
            return;
          }
          if (payload.status === 'processing') {
            startBackgroundImportRefresh();
            setTimeout(() => {
              fileOverlay.style.display = 'none';
              updateMarkers(true);
            }, 700);
            return;
          }
          throw new Error('native upload returned unexpected payload');
        }

        function markGlobalNativeUploadError() {
          const fallbackRow = ensureFileRow(translate('upload_button'));
          fallbackRow.serverProcessing.innerText = translate('error_during_upload');
          fallbackRow.serverProcessing.style.color = 'red';
          setTimeout(() => {
            fileOverlay.style.display = 'none';
          }, 900);
        }

        fetch('/desktop/upload-native', { method: 'POST' })
          .then(async response => {
            if (!response.ok) {
              throw new Error('native upload request failed');
            }
            const contentType = (response.headers.get('content-type') || '').toLowerCase();
            if (contentType.includes('application/json')) {
              const payload = await response.json();
              finalizeNativeUpload(payload);
              return;
            }
            if (!response.body) {
              throw new Error('native upload stream unavailable');
            }

            const reader = response.body.getReader();
            const decoder = new TextDecoder();
            let bufferedText = '';
            let finalResult = null;

            while (true) {
              const readerResult = await reader.read();
              if (readerResult.done) break;
              bufferedText += decoder.decode(readerResult.value, { stream: true });
              const lines = bufferedText.split('\n');
              bufferedText = lines.pop() || '';
              lines.forEach(line => {
                const trimmedLine = line.trim();
                if (!trimmedLine) return;
                const parsed = JSON.parse(trimmedLine);
                if (parsed.type === 'file') {
                  applyFileProgress(parsed);
                  return;
                }
                if (parsed.type === 'result') {
                  finalResult = parsed;
                  return;
                }
                if (parsed.type === 'error') {
                  throw new Error(parsed.message || 'native upload processing failed');
                }
              });
            }

            if (finalResult) {
              finalizeNativeUpload(finalResult);
              return;
            }
            throw new Error('native upload finished without result');
          })
          .catch(() => {
            markGlobalNativeUploadError();
          });
      }

      function showSpectrumResultModal(spectrumContext, qualitativeSummaryText) {
        const contextObject = (spectrumContext && typeof spectrumContext === 'object') ? spectrumContext : {};
        const candidateTracks = Array.isArray(contextObject.candidate_tracks) ? contextObject.candidate_tracks : [];
        const modal = document.createElement('div');
        modal.style.position = 'fixed';
        modal.style.left = '0';
        modal.style.top = '0';
        modal.style.right = '0';
        modal.style.bottom = '0';
        modal.style.zIndex = '99999';
        modal.style.background = 'rgba(0,0,0,0.55)';
        modal.style.display = 'flex';
        modal.style.alignItems = 'center';
        modal.style.justifyContent = 'center';
        const panel = document.createElement('div');
        panel.style.background = '#fff';
        panel.style.color = '#111';
        panel.style.maxWidth = '680px';
        panel.style.width = '92%';
        panel.style.maxHeight = '80vh';
        panel.style.overflow = 'auto';
        panel.style.borderRadius = '12px';
        panel.style.padding = '16px';

        const title = document.createElement('h3');
        title.textContent = 'Spectrum analysis result';
        panel.appendChild(title);

        const composition = document.createElement('div');
        composition.innerHTML = `<strong>Qualitative isotopes:</strong> ${escapeHtml(qualitativeSummaryText || 'isotopes detected')}`;
        panel.appendChild(composition);

        const componentText = String(contextObject.component_text || '').trim();
        if (componentText) {
          const componentBox = document.createElement('div');
          componentBox.style.marginTop = '8px';
          componentBox.innerHTML = `<strong>Estimated components:</strong> ${escapeHtml(componentText)}`;
          panel.appendChild(componentBox);
        }

        const explanationText = String(contextObject.explanation || '').trim();
        if (explanationText) {
          const explanationBox = document.createElement('div');
          explanationBox.style.marginTop = '8px';
          explanationBox.innerHTML = `<strong>Interpretation:</strong> ${escapeHtml(explanationText)}`;
          panel.appendChild(explanationBox);
        }

        const groupChecks = Array.isArray(contextObject.group_checks) ? contextObject.group_checks : [];
        if (groupChecks.length > 0) {
          const groupTitle = document.createElement('h4');
          groupTitle.style.marginTop = '14px';
          groupTitle.textContent = 'Group confirmation';
          panel.appendChild(groupTitle);
          groupChecks.slice(0, 6).forEach(function(groupCheck) {
            const groupRow = document.createElement('div');
            groupRow.style.marginTop = '4px';
            const confidencePercent = Math.round(Number(groupCheck.confidence || 0) * 100);
            const statusText = groupCheck.isConfirmed ? 'confirmed' : 'not confirmed';
            groupRow.textContent = `${groupCheck.displayName || groupCheck.groupID}: ${statusText} (${confidencePercent}%)`;
            panel.appendChild(groupRow);
          });
        }

        if (contextObject.start_unix && contextObject.end_unix) {
          const timeBox = document.createElement('div');
          timeBox.style.marginTop = '8px';
          timeBox.innerHTML = `<strong>Measurement window:</strong> ${escapeHtml(formatDateTime(contextObject.start_unix))} → ${escapeHtml(formatDateTime(contextObject.end_unix))}`;
          panel.appendChild(timeBox);
        }

        const actions = document.createElement('div');
        actions.style.marginTop = '14px';
        actions.style.display = 'flex';
        actions.style.flexWrap = 'wrap';
        actions.style.gap = '8px';

        const pointButton = document.createElement('button');
        pointButton.textContent = 'Choose point on map';
        pointButton.onclick = function() {
          document.body.removeChild(modal);
          promptSpectrumManualPointSelection(qualitativeSummaryText, contextObject.start_unix || 0, contextObject.end_unix || 0);
        };
        actions.appendChild(pointButton);

        const areaButton = document.createElement('button');
        areaButton.textContent = 'Select area on map';
        areaButton.onclick = function() {
          document.body.removeChild(modal);
          promptSpectrumAreaSelection(qualitativeSummaryText, contextObject.start_unix || 0, contextObject.end_unix || 0);
        };
        actions.appendChild(areaButton);
        panel.appendChild(actions);

        if (candidateTracks.length > 0) {
          const listTitle = document.createElement('h4');
          listTitle.style.marginTop = '16px';
          listTitle.textContent = 'Possible track candidates';
          panel.appendChild(listTitle);
          candidateTracks.forEach(function(trackCandidate) {
            const row = document.createElement('div');
            row.style.marginTop = '8px';
            row.style.border = '1px solid #ddd';
            row.style.borderRadius = '8px';
            row.style.padding = '8px';

            const trackMeta = document.createElement('div');
            const overlapSeconds = Number(trackCandidate.overlapSec || 0);
            const overlapMinutes = Math.round(overlapSeconds / 60);
            const centerDeltaSeconds = Number(trackCandidate.centerDeltaSec || 0);
            const centerDeltaMinutes = Math.round(centerDeltaSeconds / 60);
            let candidateLabel = `Track ${trackCandidate.trackID}`;
            if (trackCandidate.trackStartUnix && trackCandidate.trackEndUnix) {
              candidateLabel += ` · ${formatDateTime(trackCandidate.trackStartUnix)} → ${formatDateTime(trackCandidate.trackEndUnix)}`;
            }
            candidateLabel += ` · overlap ${overlapMinutes} min · center delta ${centerDeltaMinutes} min`;
            trackMeta.textContent = candidateLabel;
            row.appendChild(trackMeta);

            const actionRow = document.createElement('div');
            actionRow.style.display = 'flex';
            actionRow.style.gap = '8px';
            actionRow.style.marginTop = '6px';

            const attachButton = document.createElement('button');
            attachButton.textContent = `Attach to ${trackCandidate.trackID}`;
            attachButton.onclick = function() {
              fetch('/api/spectrum/attach-track', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                  trackID: trackCandidate.trackID,
                  qualitative: qualitativeSummaryText,
                  startUnix: contextObject.start_unix || 0,
                  endUnix: contextObject.end_unix || 0
                })
              }).then(function(response) {
                if (!response.ok) {
                  throw new Error('attach-track failed');
                }
                return response.json();
              })
                .then(function(payload) {
                  if (payload && payload.status === 'success' && payload.trackURL) {
                    window.location.href = payload.trackURL;
                    return;
                  }
                  updateMarkers(true);
                })
                .catch(function() {
                  alert('Unable to attach spectrum to this track candidate.');
                });
            };
            actionRow.appendChild(attachButton);

            const previewButton = document.createElement('button');
            previewButton.textContent = 'Preview candidate';
            previewButton.onclick = function() {
              const hasBounds = Number.isFinite(Number(trackCandidate.minLat)) &&
                Number.isFinite(Number(trackCandidate.minLon)) &&
                Number.isFinite(Number(trackCandidate.maxLat)) &&
                Number.isFinite(Number(trackCandidate.maxLon));
              if (hasBounds && map) {
                map.fitBounds([
                  [Number(trackCandidate.minLat), Number(trackCandidate.minLon)],
                  [Number(trackCandidate.maxLat), Number(trackCandidate.maxLon)]
                ]);
              }
            };
            actionRow.appendChild(previewButton);

            row.appendChild(actionRow);
            panel.appendChild(row);
          });
        }

        const manualTrackTitle = document.createElement('h4');
        manualTrackTitle.style.marginTop = '16px';
        manualTrackTitle.textContent = 'Attach to specific track ID';
        panel.appendChild(manualTrackTitle);

        const manualTrackRow = document.createElement('div');
        manualTrackRow.style.display = 'flex';
        manualTrackRow.style.gap = '8px';
        manualTrackRow.style.alignItems = 'center';

        const manualTrackInput = document.createElement('input');
        manualTrackInput.type = 'text';
        manualTrackInput.placeholder = 'e.g. safecast-70845';
        manualTrackInput.style.flex = '1';
        manualTrackRow.appendChild(manualTrackInput);

        const manualTrackAttachButton = document.createElement('button');
        manualTrackAttachButton.textContent = 'Attach by track ID';
        manualTrackAttachButton.onclick = function() {
          const selectedTrackID = String(manualTrackInput.value || '').trim();
          if (!selectedTrackID) {
            alert('Please enter a track ID.');
            return;
          }
          fetch('/api/spectrum/attach-track', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              trackID: selectedTrackID,
              qualitative: qualitativeSummaryText,
              startUnix: contextObject.start_unix || 0,
              endUnix: contextObject.end_unix || 0
            })
          })
          .then(function(response) {
            if (!response.ok) {
              throw new Error('attach-track failed');
            }
            return response.json();
          })
          .then(function(payload) {
            if (payload && payload.status === 'success' && payload.trackURL) {
              window.location.href = payload.trackURL;
              return;
            }
            updateMarkers(true);
          })
          .catch(function() {
            alert('Unable to attach spectrum to this track ID.');
          });
        };
        manualTrackRow.appendChild(manualTrackAttachButton);
        panel.appendChild(manualTrackRow);

        const closeButton = document.createElement('button');
        closeButton.style.marginTop = '12px';
        closeButton.textContent = 'Close';
        closeButton.onclick = function() {
          if (document.body.contains(modal)) {
            document.body.removeChild(modal);
          }
          updateMarkers(true);
        };
        panel.appendChild(closeButton);
        modal.appendChild(panel);
        document.body.appendChild(modal);
      }

      function promptSpectrumManualPointSelection(qualitativeSummaryText, startUnix, endUnix) {
        if (!map) {
          alert('Spectrum uploaded but map is not ready for manual placement.');
          return;
        }
        alert('Spectrum was uploaded but no time-matched track was found. Click one point on the map to save this spectrum.');
        const clickHandler = function(event) {
          map.off('click', clickHandler);
          fetch('/api/spectrum/manual-point', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              lat: event.latlng.lat,
              lon: event.latlng.lng,
              qualitative: qualitativeSummaryText,
              startUnix: startUnix || 0,
              endUnix: endUnix || 0
            })
          })
          .then(function(response) { return response.json(); })
          .then(function(payload) {
            if (payload && payload.status === 'success' && payload.trackURL) {
              window.location.href = payload.trackURL;
              return;
            }
            updateMarkers(true);
          })
          .catch(function() {
            updateMarkers(true);
          });
        };
        map.on('click', clickHandler);
      }

      function promptSpectrumAreaSelection(qualitativeSummaryText, startUnix, endUnix) {
        if (!map) {
          alert('Map is not ready for area selection.');
          return;
        }
        alert('Click two points on the map to define area rectangle.');
        let firstPoint = null;
        const areaClickHandler = function(event) {
          if (!firstPoint) {
            firstPoint = event.latlng;
            return;
          }
          map.off('click', areaClickHandler);
          const minLat = Math.min(firstPoint.lat, event.latlng.lat);
          const maxLat = Math.max(firstPoint.lat, event.latlng.lat);
          const minLon = Math.min(firstPoint.lng, event.latlng.lng);
          const maxLon = Math.max(firstPoint.lng, event.latlng.lng);
          fetch('/api/spectrum/attach-area', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              minLat: minLat,
              minLon: minLon,
              maxLat: maxLat,
              maxLon: maxLon,
              qualitative: qualitativeSummaryText,
              startUnix: startUnix || 0,
              endUnix: endUnix || 0
            })
          }).then(function(response) { return response.json(); })
            .then(function() { updateMarkers(true); })
            .catch(function() { updateMarkers(true); });
        };
        map.on('click', areaClickHandler);
      }


      // Synchronize UI theme with map tiles and remember the choice for the session.
      document.addEventListener('DOMContentLoaded', function () {
        var sw = document.getElementById('themeSwitch');
        if (!sw) return;
        var params = new URLSearchParams(window.location.search);
        var urlTheme = normalizeThemePreference(params.get('theme'));
        if (urlTheme) {
          saveForcedThemePreference(urlTheme);
        }
        var automaticThemeTimer = null;

        function applyTheme(theme) {
          document.documentElement.dataset.theme = theme; // switch CSS variables
          if (window.osmLayer && typeof window.osmLayer.setTheme === 'function') {
            window.osmLayer.setTheme(theme);
          }
          sw.checked = theme === 'dark';
          if (typeof refreshThemedNewIcons === 'function') {
            refreshThemedNewIcons();
          }
          // Keep the address bar synced so shared links preserve the theme choice.
          if (typeof updateUrl === 'function') {
            updateUrl();
          }
        }

        function scheduleAutomaticThemeRefresh() {
          if (automaticThemeTimer) {
            clearTimeout(automaticThemeTimer);
            automaticThemeTimer = null;
          }
          if (loadForcedThemePreference()) return;

          var now = new Date();
          var nextBoundary = new Date(now.getTime());
          if (now.getHours() < 6) {
            nextBoundary.setHours(6, 0, 0, 0);
          } else if (now.getHours() < 20) {
            nextBoundary.setHours(20, 0, 0, 0);
          } else {
            nextBoundary.setDate(nextBoundary.getDate() + 1);
            nextBoundary.setHours(6, 0, 0, 0);
          }

          var delay = Math.max(1000, nextBoundary.getTime() - now.getTime());
          automaticThemeTimer = setTimeout(function () {
            automaticThemeTimer = null;
            if (!loadForcedThemePreference()) {
              applyTheme(getAutomaticThemeByLocalTime(new Date()));
              scheduleAutomaticThemeRefresh();
            }
          }, delay);
        }

        var storedTheme = loadForcedThemePreference();
        var initialTheme = storedTheme ? storedTheme : getAutomaticThemeByLocalTime(new Date());
        applyTheme(initialTheme); // set initial state
        scheduleAutomaticThemeRefresh();

        sw.addEventListener('change', function () {
          var newTheme = this.checked ? 'dark' : 'light';
          applyTheme(newTheme);
          saveForcedThemePreference(newTheme);
          scheduleAutomaticThemeRefresh();
        });

        var toggleBox = document.getElementById('themeToggle');
        if (toggleBox) {
          toggleBox.querySelectorAll('[data-theme-choice]').forEach(function(button) {
            button.addEventListener('click', function(ev) {
              ev.preventDefault();
              var nextTheme = button.getAttribute('data-theme-choice') === 'dark' ? 'dark' : 'light';
              sw.checked = nextTheme === 'dark';
              sw.dispatchEvent(new Event('change'));
            });
          });
          toggleBox.addEventListener('keydown', function (ev) {
            if (ev.key === 'Enter' || ev.key === ' ') {
              ev.preventDefault();
              sw.checked = !sw.checked;
              sw.dispatchEvent(new Event('change'));
            }
          });
        }
      });


  // ALARA translations own their HTML; Safecast rows follow the active scale.
  function buildLegendHTML() {
    if (normalizeLegendScheme(currentLegendScheme) === legendSchemeSafecast) {
      var description = translate('legend_safecast_description');
      if (!description || description === 'legend_safecast_description') {
        description = 'This is the traditional radiation level color scale adopted by safecast.org in 2013 and used consistently on their maps since then. Users of safecast.org find it intuitive. The wide color range allows subtle differences to be distinguished instantly at a glance, and the logarithmic scale helps users easily see relatively small differences in radiation levels near natural background while also displaying levels several orders of magnitude higher.';
      }
      var safecastRows = schemeSafecastHex.slice().reverse().map(function(stop) {
        return '<div class="legend-panel-row" style="margin:0 0 0.45em 0;">' +
          '<span class="legend-square" style="background:' + escapeHtml(stop.color) + ';"></span>' +
          escapeHtml(String(stop.uRh)) + ' µR/h</div>';
      }).join('');
      return '<p style="margin:0 0 1em 0;"><strong>Safecast</strong></p>' +
        '<p style="margin:0 0 1em 0;">' + escapeHtml(description) + '</p>' +
        safecastRows;
    }
    return translate('legend_full');
  }

  // Display the full legend text in current language.
  // Exposed so marker popups reuse the same modal.
  function openLegendModal() {
    var html = buildLegendHTML();
    var box = document.getElementById('legendText');
    if (box) box.innerHTML = html;
    var modal = document.getElementById('legendModal');
    if (modal) modal.style.display = 'flex';
  }

  // Build HTML for info modal from translation text
  function buildInfoHTML(txt) {
    return txt.split('\n\n').map(function(p){
      return '<p style="margin:0 0 1em 0;">' + p.split('\n').join('<br>') + '</p>';
    }).join('');
  }

  // Turn license mentions into modal triggers so readers stay on the map page.
  function decorateLicenseLinks(txt) {
    if (typeof txt !== 'string' || !txt) {
      return txt;
    }
    var withMitAnchor = txt.replace(/<a[^>]*href=\u0022\/LICENSE\u0022[^>]*>([\s\S]*?)<\/a>/gi, function(_, label) {
      return '<a href="#" class="license-link" data-license="mit">' + label + '</a>';
    });
    var withCc0Anchor = withMitAnchor.replace(/Creative Commons 1\.0(\s*\(CC0\))?/gi, function(match) {
      return '<a href="#" class="license-link" data-license="cc0">' + match + '</a>';
    });
    return withCc0Anchor;
  }

  // Open a specific license modal based on the identifier requested by the user.
  // We fetch the source file lazily so embedded binaries stay in sync with
  // the repository licenses even when served offline.
  function openLicenseModal(code) {
    if (!code) return;
    var selector = '.license-modal[data-license="' + code + '"]';
    var modal = document.querySelector(selector);
    if (!modal) return;

    var body = modal.querySelector('[data-license-url]');
    if (body) {
      var loadedState = body.getAttribute('data-license-loaded');
      var loadingState = body.getAttribute('data-license-loading');
      if (loadedState !== 'true' && loadingState !== 'true') {
        var url = body.getAttribute('data-license-url');
        if (url) {
          body.textContent = 'Loading…';
          body.setAttribute('data-license-loading', 'true');

          var handleSuccess = function(text) {
            body.textContent = text;
            body.setAttribute('data-license-loaded', 'true');
            body.setAttribute('data-license-loading', 'false');
          };

          var handleError = function(err) {
            if (window.console && console.error) {
              console.error('Failed to load license text for', code, err);
            }
            body.textContent = 'Unable to load the license text. Please download it from the repository.';
            body.setAttribute('data-license-loaded', 'error');
            body.setAttribute('data-license-loading', 'false');
          };

          if (window.fetch) {
            fetch(url, { cache: 'no-store' })
              .then(function(resp) {
                if (!resp.ok) {
                  throw new Error('HTTP ' + resp.status);
                }
                return resp.text();
              })
              .then(handleSuccess)
              .catch(handleError);
          } else {
            var xhr = new XMLHttpRequest();
            xhr.open('GET', url, true);
            xhr.onreadystatechange = function() {
              if (xhr.readyState === 4) {
                if (xhr.status >= 200 && xhr.status < 300) {
                  handleSuccess(xhr.responseText);
                } else {
                  handleError(new Error('HTTP ' + xhr.status));
                }
              }
            };
            xhr.onerror = function() { handleError(new Error('network error')); };
            xhr.send();
          }
        }
      }
    }

    modal.style.display = 'flex';
  }

  // Close the provided license modal so the overlay disappears cleanly.
  function closeLicenseModal(modal) {
    if (modal) {
      modal.style.display = 'none';
    }
  }

  // Example definitions stay in code so translations only supply human text.
  const apiExamples = [
    { key: 'root', method: 'api_method_get', methodFallback: 'GET', path: '/api', url: '/api' },
    { key: 'latest', method: 'api_method_get', methodFallback: 'GET', path: '/api/latest', url: '/api/latest?lat=35.6804&lon=139.7690&radius_m=1500&limit=20' },
    { key: 'tracks', method: 'api_method_get', methodFallback: 'GET', path: '/api/tracks', url: '/api/tracks?limit=25' },
    { key: 'track_index', method: 'api_method_get', methodFallback: 'GET', path: '/api/tracks/index/{number}', url: '/api/tracks/index/1' },
    { key: 'archive', method: 'api_method_get', methodFallback: 'GET', path: '/api/json/{frequency}.tgz', url: '/api/json/weekly.tgz' }
  ];

  // Build the localized API quickstart cards so the modal keeps site styling.
  function buildApiHTML() {
    var html = [];
    var intro = translate('api_intro');
    if (intro && intro !== 'api_intro') {
      html.push('<p class="api-intro">' + intro + '</p>');
    }
    var note = translate('api_examples_note');
    if (note && note !== 'api_examples_note') {
      html.push('<p class="api-note">' + note + '</p>');
    }
    var heading = translate('api_examples_heading');
    if (heading && heading !== 'api_examples_heading') {
      html.push('<h4 class="api-heading">' + heading + '</h4>');
    }
    html.push('<div class="api-grid">');
    apiExamples.forEach(function(example) {
      var title = translate('api_example_' + example.key + '_title');
      var desc = translate('api_example_' + example.key + '_desc');
      var linkText = translate('api_example_' + example.key + '_link');
      var noteText = translate('api_example_' + example.key + '_note');
      var methodLabel = translate(example.method);
      if (typeof methodLabel !== 'string' || methodLabel === example.method) {
        methodLabel = example.methodFallback;
      }
      html.push('<article class="api-card">');
      html.push('<div class="api-card-head">');
      html.push('<span class="api-method">' + methodLabel + '</span>');
      html.push('<span class="api-path">' + example.path + '</span>');
      html.push('</div>');
      if (title && title !== 'api_example_' + example.key + '_title') {
        html.push('<h5 class="api-card-title">' + title + '</h5>');
      }
      if (desc && desc !== 'api_example_' + example.key + '_desc') {
        html.push('<p class="api-card-desc">' + desc + '</p>');
      }
      if (linkText && linkText !== 'api_example_' + example.key + '_link') {
        html.push('<a class="api-card-link" href="' + example.url + '" target="_blank" rel="noopener">' + linkText + '</a>');
      }
      if (noteText && noteText !== 'api_example_' + example.key + '_note') {
        html.push('<p class="api-card-note">' + noteText + '</p>');
      }
      html.push('</article>');
    });
    html.push('</div>');
    var more = translate('api_more_docs');
    var moreLink = translate('api_more_docs_link_label');
    if (more && more !== 'api_more_docs') {
      var suffix = '';
      if (moreLink && moreLink !== 'api_more_docs_link_label') {
        suffix = ' <a href="/api/docs" target="_blank" rel="noopener">' + moreLink + '</a>';
      }
      html.push('<p class="api-more">' + more + suffix + '</p>');
    }
    return html.join('');
  }

  // Open modal with legal, source or license text
  function openInfoModal(topic) {
    if (topic === 'api') {
      var boxApi = document.getElementById('infoText');
      if (boxApi) {
        boxApi.innerHTML = buildApiHTML();
      }
      var headApi = document.getElementById('infoTitle');
      if (headApi) {
        headApi.textContent = translate('api_title');
      }
      var modalApi = document.getElementById('infoModal');
      if (modalApi) {
        modalApi.style.display = 'flex';
        modalApi.setAttribute('aria-hidden', 'false');
      }
      return;
    }
    var box = document.getElementById('infoText');
    var infoText = translate(topic + '_full');
    if (topic === 'legal' && typeof window.supportEmail === 'string' && window.supportEmail.trim() !== '') {
      infoText += '\n\n' + translate('legal_contact') + ' ' + window.supportEmail.trim();
    }
    if (topic === 'sources') {
      var poweredTemplate = translate('sources_powered_by');
      var version = (typeof window.chichaVersion === 'string') ? window.chichaVersion : '';
      // Keep data source attribution anchored to the upstream repository for consistency.
      var githubURL = 'https://matveynator.github.io/chicha-isotope-map';
      var githubLink = githubURL ? '<a href=\"' + githubURL + '\" target=\"_blank\" rel=\"noopener noreferrer\">GitHub</a>' : 'GitHub';
      if (poweredTemplate && poweredTemplate !== 'sources_powered_by') {
        // Localize the attribution line so every language keeps the upstream credit.
        var poweredText = poweredTemplate.replace('{version}', version).replace('{github}', githubLink);
        infoText += '\n\n' + poweredText;
      }
    }
    if (topic === 'license') {
      infoText = decorateLicenseLinks(infoText);
    }
    if (box) box.innerHTML = buildInfoHTML(infoText);
    var head = document.getElementById('infoTitle');
    if (head) head.textContent = translate(topic + '_title');
    var modal = document.getElementById('infoModal');
    if (modal) {
      modal.style.display = 'flex';
      modal.setAttribute('aria-hidden', 'false');
    }
  }

  function closeInfoModal() {
    var modal = document.getElementById('infoModal');
    if (!modal) {
      return;
    }
    modal.style.display = 'none';
    modal.setAttribute('aria-hidden', 'true');
  }

  // Use event delegation because popups are created dynamically.
  document.addEventListener('click', function(ev) {
    // open legend modal when risk link clicked
    if (ev.target.classList.contains('risk-link')) {
      ev.preventDefault();
      openLegendModal();
    }
    // Use closest so clicks on inner elements still open the chart.
    const chartButton = ev.target.closest('.live-chart-link');
    if (chartButton) {
      ev.preventDefault();
      const dataset = chartButton.dataset;
      if (!dataset.device) return;
      const fallback = {
        device: dataset.device,
        name: dataset.name || '',
        transport: dataset.transport || '',
        tube: dataset.tube || '',
        country: dataset.country || '',
        lat: dataset.lat || '',
        lon: dataset.lon || '',
      };
      openLiveModal(dataset.device, fallback);
    }
    // switch to track view when any nested part of the track pill is clicked
    const trackLink = ev.target.closest('.track-link');
    if (trackLink) {
      ev.preventDefault();
      viewTrack(trackLink.dataset.track, {
        lat: parseFloat(trackLink.dataset.lat),
        lon: parseFloat(trackLink.dataset.lon),
      });
    }
    // open info modal for attribution links
    if (ev.target.classList.contains('attr-link')) {
      ev.preventDefault();
      openInfoModal(ev.target.dataset.info);
    }
    if (ev.target.classList.contains('license-link')) {
      ev.preventDefault();
      openLicenseModal(ev.target.dataset.license);
    }
  });

  (function(){
    var el = document.getElementById('legend');
    if (el) {
      var legendMobileQuery = window.matchMedia ? window.matchMedia('(max-width: 767px)') : null;
      el.addEventListener('click', function(event) {
        if (legendMobileQuery && legendMobileQuery.matches && !el.classList.contains('is-expanded')) {
          event.preventDefault();
          el.classList.add('is-expanded');
          return;
        }
        openLegendModal();
      });
      document.addEventListener('click', function(event) {
        if (!legendMobileQuery || !legendMobileQuery.matches || !el.classList.contains('is-expanded')) {
          return;
        }
        if (!el.contains(event.target)) {
          el.classList.remove('is-expanded');
        }
      });
    }
    // Close on backdrop click (UX nicety)
    var modal = document.getElementById('legendModal');
    if (modal) {
      modal.addEventListener('click', function(e){
        if (e.target === modal) modal.style.display = 'none';
      });
    }
    var infoModal = document.getElementById('infoModal');
    if (infoModal) {
      infoModal.addEventListener('click', function(e){
        if (e.target === infoModal) closeInfoModal();
      });
    }
    [
      document.getElementById('infoModalClose'),
      document.getElementById('infoModalCloseFooter')
    ].forEach(function(buttonNode) {
      if (buttonNode) {
        buttonNode.addEventListener('click', closeInfoModal);
      }
    });
    var licenseModals = document.querySelectorAll('.license-modal');
    if (licenseModals && licenseModals.length) {
      for (var i = 0; i < licenseModals.length; i++) {
        (function(modalEl){
          modalEl.addEventListener('click', function(e){
            if (e.target === modalEl) closeLicenseModal(modalEl);
          });
        })(licenseModals[i]);
      }
    }
    var licenseCloseButtons = document.querySelectorAll('.license-modal-close');
    if (licenseCloseButtons && licenseCloseButtons.length) {
      for (var j = 0; j < licenseCloseButtons.length; j++) {
        (function(btn){
          btn.addEventListener('click', function(){
            var modalEl = btn;
            while (modalEl && (!modalEl.classList || !modalEl.classList.contains('license-modal'))) {
              modalEl = modalEl.parentNode;
            }
            closeLicenseModal(modalEl);
          });
        })(licenseCloseButtons[j]);
      }
    }
    var liveModal = document.getElementById('liveModal');
    if (liveModal) {
      liveModal.addEventListener('click', function(e){
        if (e.target === liveModal) hideLiveModal();
      });
    }
    var liveClose = document.getElementById('liveModalClose');
    if (liveClose) {
      liveClose.addEventListener('click', function(){ hideLiveModal(); });
    }
    var liveRangeButtons = document.querySelectorAll('.live-range-button');
    if (liveRangeButtons && liveRangeButtons.length) {
      liveRangeButtons.forEach(function(button) {
        button.addEventListener('click', function() {
          const rangeKey = button.dataset ? button.dataset.range : '';
          if (!rangeKey) return;
          setActiveLiveRange(rangeKey);
        });
      });
    }
  })();
