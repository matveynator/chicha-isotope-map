/* global Cesium */
'use strict';

// The scene receives Earth-fixed Cartesian positions independently of dose,
// transport membership and measurement time.
function createPeloraCesiumScene(container, options) {
  const CesiumAPI = window.Cesium;
  const abort = new AbortController();
  const tilingScheme = new CesiumAPI.GeographicTilingScheme();
  const terrain = new CesiumAPI.CustomHeightmapTerrainProvider({
    width: 65, height: 65, tilingScheme,
    callback: function() { return new Float32Array(65 * 65); }
  });
  const tileCoverage = new Map();
  let requestsInFlight = 0;
  function geometry(heights, level) {
    return new CesiumAPI.HeightmapTerrainData({
      buffer: heights, width: 65, height: 65, childTileMask: level >= 13 ? 0 : 15
    });
  }
  terrain.requestTileGeometry = function(x, y, level) {
    if (level < 7) return Promise.resolve(geometry(new Float32Array(65 * 65), level));
    const concurrency = options.measurementsLoading?.() ? 1 : 4;
    if (requestsInFlight >= concurrency) return undefined;
    requestsInFlight++;
    return fetch('/api/cesium-terrain/' + level + '/' + x + '/' + y, {signal: abort.signal})
      .then(async function(response) {
        const heights = new Float32Array(65 * 65);
        if (response.status === 204) return geometry(heights, level);
        if (!response.ok) throw new Error('Terrain HTTP ' + response.status);
        const bytes = await response.arrayBuffer();
        if (bytes.byteLength !== heights.byteLength) throw new Error('Invalid terrain tile size');
        const samples = new DataView(bytes);
        const coverage = new Uint8Array(heights.length);
        for (let index = 0; index < heights.length; index++) {
          const height = samples.getFloat32(index * 4, true);
          if (Number.isFinite(height)) {
            heights[index] = height;
            coverage[index] = 1;
          }
        }
        if (tileCoverage.size >= 512) tileCoverage.delete(tileCoverage.keys().next().value);
        tileCoverage.set(level + '/' + x + '/' + y, coverage);
        return geometry(heights, level);
      }).finally(function() { requestsInFlight--; });
  };

  function coveredByTerrain(cartographic) {
    for (let level = 13; level >= 7; level--) {
      const tile = tilingScheme.positionToTileXY(cartographic, level);
      const coverage = tile && tileCoverage.get(level + '/' + tile.x + '/' + tile.y);
      if (!coverage) continue;
      const rectangle = tilingScheme.tileXYToRectangle(tile.x, tile.y, level);
      const column = Math.min(63, Math.max(0, Math.floor(64 * (cartographic.longitude - rectangle.west) / rectangle.width)));
      const row = Math.min(63, Math.max(0, Math.floor(64 * (rectangle.north - cartographic.latitude) / rectangle.height)));
      const sample = row * 65 + column;
      return coverage[sample] && coverage[sample + 1] && coverage[sample + 65] && coverage[sample + 66];
    }
    return false;
  }
  // The application displays engine and imagery attribution in its map controls.
  CesiumAPI.CreditDisplay.cesiumCredit = new CesiumAPI.Credit('');
  const widget = new CesiumAPI.CesiumWidget(container, {
    baseLayer: false, terrainProvider: terrain, skyBox: false, skyAtmosphere: false,
    scene3DOnly: true, requestRenderMode: true, maximumRenderTimeChange: Infinity,
    showRenderLoopErrors: false, msaaSamples: 1
  });
  const scene = widget.scene;
  const removeFirstRenderListener = scene.postRender.addEventListener(function() {
    if (primitiveByMarker.size) {
      options.markerFrame?.();
      removeFirstRenderListener();
    }
  });
  scene.globe.depthTestAgainstTerrain = true;
  const latestBatches = new Map();
  const batchesByLayer = new Map();
  const layerVisibility = new Map();
  const primitiveByMarker = new Map();
  const pending = new Map();
  const awaitingTerrain = new Set();
  const popup = document.createElement('div');
  popup.className = 'leaflet-popup-content cesium-measurement-popup';
  popup.hidden = true;
  container.appendChild(popup);
  const markerTexture = document.createElement('canvas');
  markerTexture.width = markerTexture.height = 32;
  const textureContext = markerTexture.getContext('2d');
  textureContext.beginPath();
  textureContext.arc(16, 16, 14, 0, Math.PI * 2);
  textureContext.fillStyle = '#fff';
  textureContext.fill();
  textureContext.strokeStyle = '#222';
  textureContext.lineWidth = 2;
  textureContext.stroke();
  const pointer = new CesiumAPI.ScreenSpaceEventHandler(scene.canvas);
  let frame = 0;
  let imagery;
  let disposed = false;

  function setImagery(layer) {
    if (imagery) scene.imageryLayers.remove(imagery);
    imagery = scene.imageryLayers.addImageryProvider(new CesiumAPI.UrlTemplateImageryProvider({
      url: layer.url, maximumLevel: layer.maximumLevel
    }));
    scene.requestRender();
  }

  function rangeForZoom(zoom) {
    const groundResolution = 156543.03392804097 / Math.pow(2, zoom);
    return groundResolution * container.clientHeight / (2 * Math.tan(scene.camera.frustum.fovy / 2));
  }

  function setView(center, zoom) {
    const target = CesiumAPI.Cartesian3.fromDegrees(center.lng, Math.max(-89.5, Math.min(89.5, center.lat)));
    scene.camera.lookAt(target, new CesiumAPI.HeadingPitchRange(scene.camera.heading || 0,
      -CesiumAPI.Math.toRadians(50), Math.max(50, rangeForZoom(zoom))));
    scene.camera.lookAtTransform(CesiumAPI.Matrix4.IDENTITY);
    scene.requestRender();
  }

  function cameraState() {
    const camera = scene.camera;
    const position = camera.positionCartographic;
    return [CesiumAPI.Math.toDegrees(position.longitude), CesiumAPI.Math.toDegrees(position.latitude), position.height,
      CesiumAPI.Math.toDegrees(camera.heading), CesiumAPI.Math.toDegrees(camera.pitch), CesiumAPI.Math.toDegrees(camera.roll)];
  }

  function restoreCamera(state) {
    const [longitude, latitude, height, heading, pitch, roll] = state;
    scene.camera.setView({
      destination: CesiumAPI.Cartesian3.fromDegrees(longitude, latitude, height),
      orientation: {
        heading: CesiumAPI.Math.toRadians(heading),
        pitch: CesiumAPI.Math.toRadians(pitch),
        roll: CesiumAPI.Math.toRadians(roll)
      },
      endTransform: CesiumAPI.Matrix4.IDENTITY
    });
    scene.requestRender();
  }

  function cameraView() {
    const bounds = scene.camera.computeViewRectangle();
    if (!bounds) return null;
    const ray = scene.camera.getPickRay(new CesiumAPI.Cartesian2(scene.canvas.clientWidth / 2, scene.canvas.clientHeight / 2));
    const surface = ray && scene.globe.pick(ray, scene);
    const center = surface
      ? tilingScheme.ellipsoid.cartesianToCartographic(surface)
      : new CesiumAPI.Cartographic((bounds.west + bounds.east) / 2, (bounds.south + bounds.north) / 2);
    const distance = surface
      ? CesiumAPI.Cartesian3.distance(surface, scene.camera.positionWC)
      : scene.camera.positionCartographic.height;
    const zoom = Math.round(Math.log2(rangeForZoom(0) / distance));
    return {
      bounds: {
        minLat: CesiumAPI.Math.toDegrees(bounds.south),
        minLon: CesiumAPI.Math.toDegrees(bounds.west),
        maxLat: CesiumAPI.Math.toDegrees(bounds.north),
        maxLon: CesiumAPI.Math.toDegrees(bounds.east)
      },
      lat: CesiumAPI.Math.toDegrees(center.latitude),
      lon: CesiumAPI.Math.toDegrees(center.longitude),
      zoom: Math.min(20, Math.max(1, zoom))};
  }

  function absolutePosition(measurement) {
    if (measurement.earthFixed && measurement.earthFixed.length === 3 && measurement.earthFixed.every(Number.isFinite)) {
      return CesiumAPI.Cartesian3.fromArray(measurement.earthFixed);
    }
    if (!Number.isFinite(measurement.ellipsoidHeight)) return null;
    const clearance = measurement.popupAltitude?.aboveGround;
    const explicitlyRelative = measurement.popupAltitude && !measurement.popupAltitude.groundEstimated;
    if (measurement.trackType !== 'plane' || (Number.isFinite(clearance) && clearance <= 0) ||
        (measurement.popupAltitude?.seaLevelEstimated && !explicitlyRelative)) return null;
    return CesiumAPI.Cartesian3.fromDegrees(measurement.lon, measurement.lat, measurement.ellipsoidHeight);
  }

  function batchFor(layerName, latitude, longitude, absolute) {
    const key = [layerName, Math.floor(latitude * 2), Math.floor(longitude * 2), absolute].join(':');
    let batch = latestBatches.get(key);
    // Appending can rebuild a Cesium collection's GPU buffer. Close each
    // batch at a fixed size so future updates only affect the current batch.
    if (!batch || batch.collection.length >= 512) {
      const collection = scene.primitives.add(absolute ? new CesiumAPI.PointPrimitiveCollection() : new CesiumAPI.BillboardCollection({scene}));
      collection.show = layerVisibility.get(layerName) !== false;
      batch = {key, collection, layerName, absolute};
      latestBatches.set(key, batch);
      if (!batchesByLayer.has(layerName)) batchesByLayer.set(layerName, new Set());
      batchesByLayer.get(layerName).add(batch);
    }
    return batch;
  }

  function drawMarker(marker) {
    const measurement = marker.sourceMarker;
    if (!measurement) return;
    const layerName = marker.layerGroupName || 'track';
    const color = CesiumAPI.Color.fromCssColorString(options.color(measurement.doseRate)) || CesiumAPI.Color.WHITE;
    const position = absolutePosition(measurement);
    if (position) {
      const region = CesiumAPI.Cartographic.fromCartesian(position);
      if (!region) return;
      const batch = batchFor(layerName, CesiumAPI.Math.toDegrees(region.latitude), CesiumAPI.Math.toDegrees(region.longitude), true);
      const primitive = batch.collection.add({
        position, color, pixelSize: marker.options.radius * 2,
        outlineColor: CesiumAPI.Color.DARKSLATEGRAY, outlineWidth: 1, id: marker
      });
      primitiveByMarker.set(marker, {batch, primitive});
      return;
    }
    if (!Number.isFinite(measurement.lat) || !Number.isFinite(measurement.lon)) return;
    const batch = batchFor(layerName, measurement.lat, measurement.lon, false);
    const clearance = measurement.popupAltitude?.aboveGround;
    const relative = measurement.trackType === 'plane' && !measurement.popupAltitude?.groundEstimated &&
      Number.isFinite(clearance) && clearance > 0;
    const covered = relative && coveredByTerrain(CesiumAPI.Cartographic.fromDegrees(measurement.lon, measurement.lat));
    const altitudeUnknown = measurement.trackType === 'plane' && (!Number.isFinite(clearance) || relative && !covered);
    if (relative && !covered) awaitingTerrain.add(marker);
    const primitive = batch.collection.add({
      position: CesiumAPI.Cartesian3.fromDegrees(measurement.lon, measurement.lat, covered ? clearance : 0),
      heightReference: covered ? CesiumAPI.HeightReference.RELATIVE_TO_TERRAIN : CesiumAPI.HeightReference.CLAMP_TO_TERRAIN,
      image: markerTexture,
      color: altitudeUnknown ? color.withAlpha(0.5) : color,
      width: marker.options.radius * 2, height: marker.options.radius * 2, id: marker
    });
    primitiveByMarker.set(marker, {batch, primitive, altitudeUnknown});
  }

  function flush() {
    frame = 0;
    const deadline = performance.now() + 4;
    for (const [marker, visible] of pending) {
      pending.delete(marker);
      const current = primitiveByMarker.get(marker);
      if (current) current.primitive.show = visible;
      else if (visible) drawMarker(marker);
      if (performance.now() >= deadline) break;
    }
    scene.requestRender();
    if (pending.size) frame = requestAnimationFrame(flush);
  }

  function schedule(marker, visible) {
    if (disposed) return;
    pending.set(marker, visible);
    if (!frame) frame = requestAnimationFrame(flush);
  }

  function remove(marker) {
    pending.delete(marker);
    awaitingTerrain.delete(marker);
    const current = primitiveByMarker.get(marker);
    if (!current) return;
    const {batch} = current;
    batch.collection.remove(current.primitive);
    primitiveByMarker.delete(marker);
    if (batch.collection.length === 0) {
      scene.primitives.remove(batch.collection);
      batchesByLayer.get(batch.layerName).delete(batch);
      if (latestBatches.get(batch.key) === batch) latestBatches.delete(batch.key);
    }
    scene.requestRender();
  }

  function restyle(marker) {
    const current = primitiveByMarker.get(marker);
    if (!current) return;
    const {primitive} = current;
    const color = CesiumAPI.Color.fromCssColorString(options.color(marker.sourceMarker.doseRate)) || CesiumAPI.Color.WHITE;
    primitive.color = current.altitudeUnknown ? color.withAlpha(0.5) : color;
    if (current.batch.absolute) primitive.pixelSize = marker.options.radius * 2;
    else primitive.width = primitive.height = marker.options.radius * 2;
    scene.requestRender();
  }

  pointer.setInputAction(function(event) {
    const result = scene.pick(event.position);
    const marker = result?.id;
    popup.hidden = !marker?.sourceMarker;
    if (popup.hidden) return;
    popup.innerHTML = options.popup(marker.sourceMarker);
    if (primitiveByMarker.get(marker)?.altitudeUnknown) {
      const unavailable = document.createElement('div');
      unavailable.textContent = options.altitudeUnavailable;
      popup.appendChild(unavailable);
    }
  }, CesiumAPI.ScreenSpaceEventType.LEFT_CLICK);
  const stopTerrain = scene.globe.tileLoadProgressEvent.addEventListener(function(remaining) {
    if (remaining !== 0) return;
    for (const marker of awaitingTerrain) {
      const measurement = marker.sourceMarker;
      if (!coveredByTerrain(CesiumAPI.Cartographic.fromDegrees(measurement.lon, measurement.lat))) continue;
      remove(marker);
      schedule(marker, true);
    }
  });
  const stopCamera = scene.camera.moveEnd.addEventListener(function() {
    options.moved(cameraView());
  });
  const stopRenderError = scene.renderError.addEventListener(function(sceneWithError, error) {
    queueMicrotask(function() {
      if (!disposed) options.failed(error);
    });
  });
  return {
    setLayerVisible: function(layerName, visible) {
      if (layerVisibility.get(layerName) === visible) return;
      layerVisibility.set(layerName, visible);
      const batches = batchesByLayer.get(layerName);
      if (batches) {
        for (const batch of batches) batch.collection.show = visible;
      }
      if (!popup.hidden) popup.hidden = true;
      scene.requestRender();
    },
    add: schedule, remove, restyle, setImagery, setView, cameraView, cameraState, restoreCamera,
    zoomBy: function(delta) {
      const view = cameraView();
      if (view) setView({lat: view.lat, lng: view.lon}, view.zoom + delta);
    },
    destroy: function() {
      disposed = true;
      abort.abort();
      stopCamera();
      stopRenderError();
      stopTerrain();
      if (frame) cancelAnimationFrame(frame);
      pointer.destroy();
      widget.destroy();
      popup.remove();
    }
  };
}
