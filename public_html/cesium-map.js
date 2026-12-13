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
  let measurementFrameRendered = false;
  function geometry(heights, level) {
    return new CesiumAPI.HeightmapTerrainData({
      buffer: heights, width: 65, height: 65, childTileMask: level >= 13 ? 0 : 15
    });
  }
  terrain.requestTileGeometry = function(x, y, level) {
    if (level < 7) return Promise.resolve(geometry(new Float32Array(65 * 65), level));
    const concurrency = options.measurementsLoading?.() ? Number(measurementFrameRendered) : 4;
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
      measurementFrameRendered = true;
      options.markerFrame?.();
      scene.requestRender();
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
  let sharedFrame;
  const markerPerspective = new CesiumAPI.NearFarScalar(500, 1, 2000000, 0.7);
  const markerDistanceDisplay = new CesiumAPI.DistanceDisplayCondition(0, 2000);

  function markerDiameter(marker) {
    return Math.max(3.5, marker.options.radius * 1.65);
  }

  function setImagery(layer) {
    if (imagery) scene.imageryLayers.remove(imagery);
    imagery = scene.imageryLayers.addImageryProvider(new CesiumAPI.UrlTemplateImageryProvider({
      url: layer.url, maximumLevel: layer.maximumLevel
    }));
    scene.requestRender();
  }

  function rangeForZoom(zoom) {
    const groundResolution = 156543.03392804097 / Math.pow(2, zoom);
    const frameHeight = sharedFrame?.[1] ?? container.clientHeight;
    return groundResolution * frameHeight / (2 * Math.tan(scene.camera.frustum.fovy / 2));
  }

  function setView(center, zoom) {
    const target = CesiumAPI.Cartesian3.fromDegrees(center.lng, Math.max(-90, Math.min(90, center.lat)));
    scene.camera.lookAt(target, new CesiumAPI.HeadingPitchRange(scene.camera.heading || 0,
      -CesiumAPI.Math.toRadians(50), Math.max(50, rangeForZoom(zoom))));
    scene.camera.lookAtTransform(CesiumAPI.Matrix4.IDENTITY);
    updateMarkerDistanceLimit();
    scene.requestRender();
  }

  function cameraState() {
    const camera = scene.camera;
    const position = camera.positionCartographic;
    return [CesiumAPI.Math.toDegrees(position.longitude), CesiumAPI.Math.toDegrees(position.latitude), position.height,
      CesiumAPI.Math.toDegrees(camera.heading), CesiumAPI.Math.toDegrees(camera.pitch), CesiumAPI.Math.toDegrees(camera.roll),
      ...(sharedFrame || [container.clientWidth, container.clientHeight])];
  }

  function resizeCameraFrame() {
    if (sharedFrame) {
      // Fit the original aspect ratio inside the recipient's screen so the
      // same camera exposes the same geographic footprint on any device.
      const [width, height] = sharedFrame;
      const parent = container.parentElement;
      const scale = Math.min(parent.clientWidth / width, parent.clientHeight / height);
      container.style.width = width * scale + 'px';
      container.style.height = height * scale + 'px';
      container.style.margin = 'auto';
    }
    widget.resize();
    if (sharedFrame) scene.camera.frustum.aspectRatio = sharedFrame[0] / sharedFrame[1];
  }

  function restoreCamera(state) {
    const [longitude, latitude, height, heading, pitch, roll, width, frameHeight] = state;
    if (width && frameHeight) {
      sharedFrame = [width, frameHeight];
      resizeCameraFrame();
    }
    scene.camera.setView({
      destination: CesiumAPI.Cartesian3.fromDegrees(longitude, latitude, height),
      orientation: {
        heading: CesiumAPI.Math.toRadians(heading),
        pitch: CesiumAPI.Math.toRadians(pitch),
        roll: CesiumAPI.Math.toRadians(roll)
      },
      endTransform: CesiumAPI.Matrix4.IDENTITY
    });
    updateMarkerDistanceLimit();
    scene.requestRender();
  }

  // Allow a wider footprint than a top-down view while keeping low, shallow
  // views from querying the full tangent distance to the Earth's horizon.
  function markerDistanceLimit() {
    const camera = scene.camera;
    const footprintScale = 5 + 6 * Math.tan(camera.frustum.fovy / 2);
    return Math.max(2000, camera.positionCartographic.height * footprintScale);
  }

  function groundWithinMarkerRange(pixel, ellipsoid, distanceSquared) {
    const camera = scene.camera;
    const surface = camera.pickEllipsoid(pixel, ellipsoid);
    if (!surface || CesiumAPI.Cartesian3.distanceSquared(surface, camera.positionWC) > distanceSquared) return null;
    return surface;
  }

  // Trace the part of the ellipsoid inside the camera frustum and the
  // measurement range. The globe itself can continue to the horizon.
  function sampleVisibleRectangle(ellipsoid, width, height, distanceSquared) {
    const camera = scene.camera;
    const nadir = ellipsoid.scaleToGeodeticSurface(camera.positionWC);
    const projectedNadir = nadir && CesiumAPI.SceneTransforms.worldToWindowCoordinates(scene, nadir);
    const anchor = projectedNadir
      ? new CesiumAPI.Cartesian2(Math.max(0, Math.min(width, projectedNadir.x)), Math.max(0, Math.min(height, projectedNadir.y)))
      : new CesiumAPI.Cartesian2(width / 2, height / 2);
    let anchorHit = groundWithinMarkerRange(anchor, ellipsoid, distanceSquared);
    if (!anchorHit) {
      // A sliver of nearby ground can remain in view during an upward tilt.
      for (let row = 0; row <= 4 && !anchorHit; row++) {
        for (let column = 0; column <= 4 && !anchorHit; column++) {
          anchor.x = width * column / 4;
          anchor.y = height * row / 4;
          anchorHit = groundWithinMarkerRange(anchor, ellipsoid, distanceSquared);
        }
      }
    }
    if (!anchorHit) return null;

    const positions = [ellipsoid.cartesianToCartographic(anchorHit)];
    let meetsRangeEdge = false;
    const screenPoint = new CesiumAPI.Cartesian2();
    for (let step = 0; step < 32; step++) {
      const edge = Math.floor(step / 8);
      const offset = (step % 8) / 8;
      const x = edge === 0 ? width * offset : edge === 1 ? width : edge === 2 ? width * (1 - offset) : 0;
      const y = edge === 0 ? 0 : edge === 1 ? height * offset : edge === 2 ? height : height * (1 - offset);
      screenPoint.x = x;
      screenPoint.y = y;
      let hit = groundWithinMarkerRange(screenPoint, ellipsoid, distanceSquared);
      if (!hit) {
        meetsRangeEdge = true;
        let inside = 0;
        let outside = 1;
        hit = anchorHit;
        for (let iteration = 0; iteration < 16; iteration++) {
          const fraction = (inside + outside) / 2;
          screenPoint.x = anchor.x + (x - anchor.x) * fraction;
          screenPoint.y = anchor.y + (y - anchor.y) * fraction;
          const intersection = groundWithinMarkerRange(screenPoint, ellipsoid, distanceSquared);
          if (intersection) {
            inside = fraction;
            hit = intersection;
          } else {
            outside = fraction;
          }
        }
      }
      positions.push(ellipsoid.cartesianToCartographic(hit));
    }
    const rectangle = CesiumAPI.Rectangle.fromCartographicArray(positions);
    if (meetsRangeEdge && rectangle.width < Math.PI * 2) {
      // The sampled limb is curved between rays. Keep the query conservative.
      const longitudeMargin = rectangle.width / 200;
      const latitudeMargin = rectangle.height / 200;
      rectangle.west = CesiumAPI.Math.negativePiToPi(rectangle.west - longitudeMargin);
      rectangle.east = CesiumAPI.Math.negativePiToPi(rectangle.east + longitudeMargin);
      rectangle.south = Math.max(-Math.PI / 2, rectangle.south - latitudeMargin);
      rectangle.north = Math.min(Math.PI / 2, rectangle.north + latitudeMargin);
    }
    for (const direction of [-1, 1]) {
      const latitude = direction * Math.PI / 2;
      const pole = ellipsoid.cartographicToCartesian(new CesiumAPI.Cartographic(0, latitude));
      if ((camera.positionWC.z - pole.z) * direction <= 0 ||
          CesiumAPI.Cartesian3.distanceSquared(pole, camera.positionWC) > distanceSquared ||
          CesiumAPI.Cartesian3.dot(CesiumAPI.Cartesian3.subtract(pole, camera.positionWC, new CesiumAPI.Cartesian3()), camera.directionWC) <= 0) continue;
      const pixel = CesiumAPI.SceneTransforms.worldToWindowCoordinates(scene, pole);
      if (!pixel || pixel.x < 0 || pixel.x > width || pixel.y < 0 || pixel.y > height) continue;
      rectangle.west = -Math.PI;
      rectangle.east = Math.PI;
      if (direction > 0) rectangle.north = latitude;
      else rectangle.south = latitude;
    }
    return rectangle;
  }

  function footprintBounds(rectangle) {
    const degrees = CesiumAPI.Math.toDegrees;
    const west = degrees(rectangle.west);
    return {minLat: degrees(rectangle.south), minLon: west,
      maxLat: degrees(rectangle.north), maxLon: west + degrees(rectangle.width)};
  }

  function footprintZoom(rectangle, width, height, distance) {
    const latitudeNearestEquator = Math.max(rectangle.south, Math.min(rectangle.north, 0));
    const radius = scene.globe.ellipsoid.maximumRadius;
    const footprintResolution = Math.max(rectangle.height / height,
      rectangle.width * Math.cos(latitudeNearestEquator) / width) * radius;
    const distanceZoom = Math.log2(rangeForZoom(0) / Math.max(1, distance));
    return Math.min(20, Math.max(1, Math.floor(Math.min(distanceZoom, Math.log2(156543.03392804097 / footprintResolution)))));
  }

  function cameraView() {
    const camera = scene.camera;
    const ellipsoid = scene.globe.ellipsoid;
    const width = scene.canvas.clientWidth;
    const height = scene.canvas.clientHeight;
    if (!width || !height || !camera.computeViewRectangle(ellipsoid)) return null;
    const limit = markerDistanceLimit();
    const rectangle = sampleVisibleRectangle(ellipsoid, width, height, limit ** 2);
    if (!rectangle || rectangle.width <= 0 || rectangle.height <= 0) return null;
    const surface = groundWithinMarkerRange(new CesiumAPI.Cartesian2(width / 2, height / 2), ellipsoid, limit ** 2);
    const center = surface ? ellipsoid.cartesianToCartographic(surface) : CesiumAPI.Rectangle.center(rectangle);
    const distance = CesiumAPI.Cartesian3.distance(surface || ellipsoid.cartographicToCartesian(center), camera.positionWC);
    const [referenceWidth, referenceHeight] = sharedFrame || [width, height];
    const measurementZoom = footprintZoom(rectangle, referenceWidth, referenceHeight, distance);
    const degrees = CesiumAPI.Math.toDegrees;
    const view = {
      lat: degrees(center.latitude), lon: degrees(center.longitude),
      zoom: Math.min(20, Math.max(1, Math.round(Math.log2(rangeForZoom(0) / Math.max(1, distance))))),
      measurementZoom,
      bounds: footprintBounds(rectangle)
    };
    const nearLimit = Math.max(100, 4 * camera.positionCartographic.height);
    if (nearLimit >= limit) return view;
    const near = sampleVisibleRectangle(ellipsoid, width, height, nearLimit ** 2);
    if (near && near.width > 0 && near.height > 0) {
      // The foreground is resolved at its own scale even when the upper part
      // of the frustum sees many kilometres of more distant terrain.
      const nearZoom = footprintZoom(near, referenceWidth, referenceHeight, Math.min(distance, nearLimit / 2));
      if (nearZoom > measurementZoom) view.detail = {bounds: footprintBounds(near), zoom: nearZoom};
    }
    return view;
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

  function batchFor(layerName, latitude, longitude, absolute, zoom) {
    // At low detail, larger geographic batches avoid a draw call for each
    // sparsely populated region of a globe-scale view.
    const cellSize = Math.min(8, Math.max(0.5, 2 ** (8 - zoom)));
    const key = [layerName, cellSize, Math.floor(latitude / cellSize), Math.floor(longitude / cellSize), absolute].join(':');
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
    const batchZoom = measurement.aggregateKey ? measurement.zoom : 14;
    if (position) {
      const region = CesiumAPI.Cartographic.fromCartesian(position);
      if (!region) return;
      const batch = batchFor(layerName, CesiumAPI.Math.toDegrees(region.latitude), CesiumAPI.Math.toDegrees(region.longitude), true, batchZoom);
      const primitive = batch.collection.add({
        position, color, pixelSize: markerDiameter(marker), scaleByDistance: markerPerspective,
        outlineColor: CesiumAPI.Color.DARKSLATEGRAY, outlineWidth: 1, id: marker
      });
      primitiveByMarker.set(marker, {batch, primitive});
      return;
    }
    if (!Number.isFinite(measurement.lat) || !Number.isFinite(measurement.lon)) return;
    const batch = batchFor(layerName, measurement.lat, measurement.lon, false, batchZoom);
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
      distanceDisplayCondition: measurement.trackType === 'plane' ? undefined : markerDistanceDisplay,
      width: markerDiameter(marker), height: markerDiameter(marker), scaleByDistance: markerPerspective, id: marker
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
    if (current.batch.absolute) primitive.pixelSize = markerDiameter(marker);
    else primitive.width = primitive.height = markerDiameter(marker);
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
      const current = primitiveByMarker.get(marker);
      if (!current) continue;
      const primitive = current.primitive;
      primitive.position = CesiumAPI.Cartesian3.fromDegrees(measurement.lon, measurement.lat, measurement.popupAltitude.aboveGround);
      primitive.heightReference = CesiumAPI.HeightReference.RELATIVE_TO_TERRAIN;
      current.altitudeUnknown = false;
      awaitingTerrain.delete(marker);
      restyle(marker);
    }
  });
  function updateMarkerDistanceLimit() {
    const far = Math.ceil(markerDistanceLimit() / 100) * 100;
    if (markerDistanceDisplay.far === far) return;
    markerDistanceDisplay.far = far;
    for (const [marker, current] of primitiveByMarker) {
      if (!current.batch.absolute && marker.sourceMarker.trackType !== 'plane') {
        current.primitive.distanceDisplayCondition = markerDistanceDisplay;
      }
    }
  }

  function viewportChanged() {
    updateMarkerDistanceLimit();
    options.moved(cameraView());
  }

  const stopCamera = scene.camera.moveEnd.addEventListener(viewportChanged);
  const resizeObserver = new ResizeObserver(function() {
    if (disposed) return;
    resizeCameraFrame();
    viewportChanged();
  });
  resizeObserver.observe(container.parentElement);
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
      resizeObserver.disconnect();
      stopRenderError();
      stopTerrain();
      if (frame) cancelAnimationFrame(frame);
      pointer.destroy();
      widget.destroy();
      popup.remove();
    }
  };
}
