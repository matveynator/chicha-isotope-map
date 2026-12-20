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
  const emptyTerrainTiles = new Set();
  let terrainRevision = 0;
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
    options.counter?.('terrain-requested');
    window.peloraProfilerRepeat?.('terrain',level+'/'+x+'/'+y);
    options.counter?.('terrain-inflight-peak',requestsInFlight,true);
    return fetch('/api/cesium-terrain/' + level + '/' + x + '/' + y, {signal: abort.signal})
      .then(async function(response) {
        const heights = new Float32Array(65 * 65);
        options.counter?.('terrain-http-'+response.status);
        if (response.status === 204) {
          if (emptyTerrainTiles.size >= 512) emptyTerrainTiles.delete(emptyTerrainTiles.values().next().value);
          emptyTerrainTiles.add(level + '/' + x + '/' + y);
          return geometry(heights, level);
        }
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
        terrainRevision++;
        return geometry(heights, level);
      }).catch(function(error){options.counter?.(error.name==='AbortError'?'terrain-cancelled':'terrain-failed');throw error;}).finally(function() { requestsInFlight--; });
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
  // Count actual Cesium render callbacks, not display refresh FPS. In
  // request-render mode long gaps can be intentional idle time.
  let previousFrame=0;
  let renderStarted = 0;
  let collectionUpdateCount = 0;
  let collectionUpdateMilliseconds = 0;
  const stopRenderStart = options.counter ? scene.preUpdate.addEventListener(function() {
    renderStarted = performance.now();
  }) : null;
  const stopDiagnostics=options.counter?scene.postRender.addEventListener(function(){
    const now=performance.now();
    if (renderStarted) options.counter('cesium-scene-update-render-ms', now - renderStarted);
    if (collectionUpdateCount) {
      options.counter('cesium-collection-updates', collectionUpdateCount);
      options.counter('cesium-collection-update-ms', collectionUpdateMilliseconds);
      collectionUpdateCount = 0;
      collectionUpdateMilliseconds = 0;
    }
    options.counter('cesium-rendered-frames');
    if(previousFrame&&now-previousFrame<250){
      options.counter('cesium-active-frame-interval-count');
      options.counter('cesium-active-frame-interval-ms',now-previousFrame);
      options.counter('cesium-active-frame-interval-peak',now-previousFrame,true);
    }
    previousFrame=now;
    options.counter('cesium-primitives-peak',primitiveByMarker.size,true);
    options.counter('cesium-pending-peak',pending.size,true);
    options.counter('cesium-awaiting-terrain-peak',awaitingTerrain.size,true);
  }):null;
  const stopFirstFrame = scene.postRender.addEventListener(function() {
    stopFirstFrame();
    options.ready?.();
  });
  const removeFirstRenderListener = scene.postRender.addEventListener(function() {
    if (primitiveByMarker.size) {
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
  textureContext.arc(16, 16, 15, 0, Math.PI * 2);
  textureContext.fillStyle = '#fff';
  textureContext.fill();
  const pointer = new CesiumAPI.ScreenSpaceEventHandler(scene.canvas);
  let frame = 0;
  let imagery;
  let disposed = false;
  let sharedFrame;
  let zoomFrame = 0;
  let terrainZoom;
  let viewportTerrainRevision = 0;
  const markerPerspective = new CesiumAPI.NearFarScalar(500, 1, 2000000, 0.85);
  const minimumMarkerDistance = 2000;
  const markerDistanceDisplay = new CesiumAPI.DistanceDisplayCondition(0, minimumMarkerDistance);

  function markerDiameter(marker) {
    return marker.options.radius * 2;
  }

  function absoluteMarkerDiameter(marker) {
    // Cesium added the old one-pixel outline on each side of the point.
    return markerDiameter(marker) + 2;
  }

  function setImagery(layer) {
    if (imagery) scene.imageryLayers.remove(imagery);
    imagery = scene.imageryLayers.addImageryProvider(new CesiumAPI.UrlTemplateImageryProvider({
      url: layer.url, maximumLevel: layer.maximumLevel
    }));
    scene.requestRender();
  }

  function rangeForZoom(zoom, latitude = 0) {
    const groundResolution = 156543.03392804097 * Math.max(0.01, Math.cos(latitude)) / Math.pow(2, zoom);
    const frameHeight = sharedFrame?.[1] ?? container.clientHeight;
    return groundResolution * frameHeight / (2 * Math.tan(scene.camera.frustum.fovy / 2));
  }

  function setView(center, zoom) {
    cancelZoom();
    const coordinates = CesiumAPI.Cartographic.fromDegrees(center.lng, Math.max(-90, Math.min(90, center.lat)));
    coordinates.height = scene.globe.getHeight(coordinates) ?? 0;
    const target = scene.globe.ellipsoid.cartographicToCartesian(coordinates);
    scene.camera.lookAt(target, new CesiumAPI.HeadingPitchRange(scene.camera.heading || 0,
      -Math.PI / 2, Math.max(1, rangeForZoom(zoom, CesiumAPI.Math.toRadians(center.lat)))));
    scene.camera.lookAtTransform(CesiumAPI.Matrix4.IDENTITY);
    updateMarkerDistanceLimit();
    scene.requestRender();
  }

  function fitElevatedTrack(bounds) {
    const {MinLat, MaxLat, West, East, MaxAltitudeM} = bounds;
    const latitude = (MinLat + MaxLat) / 2;
    const longitude = ((West + East) / 2 + 540) % 360 - 180;
    const closestToEquator = Math.max(MinLat, Math.min(0, MaxLat));
    const angularRadius = CesiumAPI.Math.toRadians((MaxLat - MinLat +
      (East - West) * Math.cos(CesiumAPI.Math.toRadians(closestToEquator))) / 2);
    // Bound the lateral extent of the entire track in the nadir-facing camera.
    const lateralExtent = (scene.globe.ellipsoid.maximumRadius + MaxAltitudeM) *
      Math.sin(Math.min(Math.PI / 2, angularRadius));
    const frustum = scene.camera.frustum;
    const narrowHalfAngle = Math.tan(frustum.fovy / 2) * Math.min(1, frustum.aspectRatio);
    const clearance = Math.max(250, MaxAltitudeM * 0.08, lateralExtent / (0.85 * narrowHalfAngle));
    restoreCamera([longitude, latitude, MaxAltitudeM + clearance, 0, -90, 0]);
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
    cancelZoom();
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

  function nearbyTerrainHeight() {
    const position = scene.camera.positionCartographic;
    const height = scene.globe.getHeight(position) ?? 0;
    const clearance = position.height - height;
    return clearance > 0 && clearance <= minimumMarkerDistance ? height : 0;
  }

  // Allow a wider footprint than a top-down view while keeping low, shallow
  // views from querying the full tangent distance to the Earth's horizon.
  function markerDistanceLimit() {
    const camera = scene.camera;
    const footprintScale = 5 + 6 * Math.tan(camera.frustum.fovy / 2);
    return Math.max(minimumMarkerDistance, camera.positionCartographic.height * footprintScale);
  }

  function groundWithinMarkerRange(pixel, ellipsoid, distanceSquared) {
    const camera = scene.camera;
    const surface = camera.pickEllipsoid(pixel, ellipsoid);
    if (!surface || CesiumAPI.Cartesian3.distanceSquared(surface, camera.positionWC) > distanceSquared) return null;
    return surface;
  }

  function ellipsoidAtHeight(ellipsoid, height) {
    if (!height) return ellipsoid;
    const {x, y, z} = ellipsoid.radii;
    return new CesiumAPI.Ellipsoid(x + height, y + height, z + height);
  }

  function cancelZoom() {
    cancelAnimationFrame(zoomFrame);
    zoomFrame = 0;
    terrainZoom = undefined;
  }

  function clearanceHeight(position) {
    if (coveredByTerrain(position)) return scene.globe.getHeight(position) ?? 9000;
    for (let level = 13; level >= 7; level--) {
      const tile = tilingScheme.positionToTileXY(position, level);
      if (tile && emptyTerrainTiles.has(level + '/' + tile.x + '/' + tile.y)) return 0;
    }
    return Math.max(scene.globe.getHeight(position) ?? 0, 9000);
  }

  function zoomBy(delta, waitForTerrain = true) {
    cancelZoom();
    const camera = scene.camera;
    const ellipsoid = scene.globe.ellipsoid;
    const start = CesiumAPI.Cartesian3.clone(camera.positionWC);
    const direction = CesiumAPI.Cartesian3.clone(camera.directionWC);
    const offset = new CesiumAPI.Cartesian3();
    const ray = new CesiumAPI.Ray(start, direction);
    const ground = scene.globe.pick(ray, scene);
    const intersection = CesiumAPI.IntersectionTests.rayEllipsoid(ray, ellipsoid);
    const distance = ground ? CesiumAPI.Cartesian3.distance(start, ground) :
      intersection?.start || Math.max(10, camera.positionCartographic.height);
    const travel = (1 - 2 ** -delta) * distance;
    const orientation = {heading: camera.heading, pitch: camera.pitch, roll: camera.roll};
    let started;
    let previousFraction = 0;
    function positionAt(fraction) {
      CesiumAPI.Cartesian3.multiplyByScalar(direction, travel * fraction, offset);
      return CesiumAPI.Cartesian3.add(start, offset, offset);
    }
    function animate(now) {
      started ??= now;
      const progress = Math.min(1, (now - started) / 280);
      const fraction = progress * progress * (3 - 2 * progress);
      const next = positionAt(fraction);
      const position = ellipsoid.cartesianToCartographic(next);
      const segment = new CesiumAPI.Ray(positionAt(previousFraction), delta > 0 ? direction : CesiumAPI.Cartesian3.negate(direction, new CesiumAPI.Cartesian3()));
      const obstacle = scene.globe.pick(segment, scene);
      if (!position || (travel > 0 && position.height < clearanceHeight(position) + 2) ||
          (obstacle && CesiumAPI.Cartesian3.distance(segment.origin, obstacle) <= Math.abs(travel) * (fraction - previousFraction) + 2)) {
        zoomFrame = 0;
        if (waitForTerrain && position && position.height < 9002 && clearanceHeight(position) === 9000) terrainZoom = delta;
        viewportChanged();
        return;
      }
      camera.setView({destination: positionAt(fraction), orientation, endTransform: CesiumAPI.Matrix4.IDENTITY});
      previousFraction = fraction;
      scene.requestRender();
      if (progress < 1) zoomFrame = requestAnimationFrame(animate);
      else {
        zoomFrame = 0;
        viewportChanged();
      }
    }
    zoomFrame = requestAnimationFrame(animate);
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
    return {rectangle, anchorHit};
  }

  function footprintBounds(rectangle) {
    const degrees = CesiumAPI.Math.toDegrees;
    const west = degrees(rectangle.west);
    return {minLat: degrees(rectangle.south), minLon: west,
      maxLat: degrees(rectangle.north), maxLon: west + degrees(rectangle.width)};
  }

  function footprintZoom(rectangle, width, height, distance, centerLatitude) {
    const latitudeNearestEquator = Math.max(rectangle.south, Math.min(rectangle.north, 0));
    const radius = scene.globe.ellipsoid.maximumRadius;
    const footprintResolution = Math.max(rectangle.height / height,
      rectangle.width * Math.cos(latitudeNearestEquator) / width) * radius;
    const distanceZoom = Math.log2(rangeForZoom(0, centerLatitude) / Math.max(1, distance));
    const areaZoom = Math.log2(156543.03392804097 * Math.max(.01, Math.cos(centerLatitude)) / footprintResolution);
    return Math.min(20, Math.max(1, Math.floor(Math.min(distanceZoom, areaZoom))));
  }

  // Compare neighboring rays to measure the ground scale of the projection.
  // Empty sky contributes neither to the depth percentiles nor to raw coverage.
  function perspectiveSamples(ellipsoid, width, height, limit, referenceWidth, referenceHeight) {
    const samples = [];
    const distanceSquared = limit ** 2;
    const camera = scene.camera;
    const globeEllipsoid = scene.globe.ellipsoid;
    const pixel = new CesiumAPI.Cartesian2();
    const ray = new CesiumAPI.Ray();
    // Mesh picks are more expensive than ellipsoid intersections. The denser
    // reference samples are only needed while no terrain tiles are available.
    const divisions = tileCoverage.size ? 6 : 8;
    for (let row = 1; row < divisions; row++) {
      for (let column = 1; column < divisions; column++) {
        pixel.x = width * column / divisions;
        pixel.y = height * row / divisions;
        const terrainHit = tileCoverage.size ? scene.globe.pick(camera.getPickRay(pixel, ray), scene) : undefined;
        const terrainPosition = terrainHit && globeEllipsoid.cartesianToCartographic(terrainHit);
        const hasTerrain = terrainPosition && coveredByTerrain(terrainPosition);
        const surface = hasTerrain ? terrainHit : groundWithinMarkerRange(pixel, ellipsoid, distanceSquared);
        if (!surface) continue;
        const distance = CesiumAPI.Cartesian3.distance(surface, camera.positionWC);
        if (distance > limit) continue;
        const position = hasTerrain ? terrainPosition : globeEllipsoid.cartesianToCartographic(surface);
        // Use the local ground height for scale. Comparing two mesh hits can
        // measure across an occluding ridge instead of across the same surface.
        const localEllipsoid = hasTerrain ? ellipsoidAtHeight(globeEllipsoid, position.height) : ellipsoid;
        pixel.x += width / referenceWidth;
        const horizontal = groundWithinMarkerRange(pixel, localEllipsoid, distanceSquared);
        pixel.x -= width / referenceWidth;
        pixel.y += height / referenceHeight;
        const vertical = groundWithinMarkerRange(pixel, localEllipsoid, distanceSquared);
        if (!horizontal || !vertical) continue;
        const horizontalScale = CesiumAPI.Cartesian3.distance(surface, horizontal);
        const verticalScale = CesiumAPI.Cartesian3.distance(surface, vertical);
        const resolution = Math.max(horizontalScale, verticalScale);
        const areaScale = Math.sqrt(horizontalScale * verticalScale);
        const zoom = Math.round(Math.log2(156543.03392804097 * Math.max(.01, Math.cos(position.latitude)) / areaScale));
        samples.push({distance, resolution, zoom, position, localEllipsoid});
      }
    }
    return samples.sort((left, right) => left.distance - right.distance);
  }

  function perspectiveDetails(samples, width, height, coverage, overviewZoom) {
    if (!samples.length) return [];
    const median = Math.floor(samples.length / 2);
    const near = samples[Math.floor(.1 * (samples.length - 1))];
    const far = samples[Math.floor(.9 * (samples.length - 1))];
    const resolutions = samples.map(sample => sample.resolution).sort((first, second) => first - second);
    const nearResolution = resolutions[Math.floor(.1 * (resolutions.length - 1))];
    const farResolution = resolutions[Math.floor(.9 * (resolutions.length - 1))];
    if (far.distance < 1.4 * near.distance && farResolution < 1.4 * nearResolution) {
      if (samples[median].resolution <= 16) return [{bounds: footprintBounds(coverage), zoom: 20, raw: true}];
      return [];
    }
    const details = [];
    function appendRegion(sample, zoom, raw) {
      const positions = samples.filter(candidate => candidate.distance <= sample.distance &&
        (!raw || candidate.resolution <= 16)).map(candidate => candidate.position);
      const rectangle = CesiumAPI.Rectangle.fromCartographicArray(positions);
      const estimated = sampleVisibleRectangle(sample.localEllipsoid, width, height, sample.distance ** 2)?.rectangle;
      if (estimated) CesiumAPI.Rectangle.union(rectangle, estimated, rectangle);
      if (rectangle.width > 0 && rectangle.height > 0) details.push({bounds: footprintBounds(rectangle), zoom, raw});
    }
    const rawSample = samples.slice(0, median + 1).filter(sample => sample.resolution <= 16).at(-1);
    if (rawSample) appendRegion(rawSample, 20, true);
    for (const [percentile, representative] of [[.65, .25], [.85, .72]]) {
      const edge = samples[Math.floor(percentile * (samples.length - 1))];
      const scale = samples[Math.floor(representative * (samples.length - 1))];
      const zoom = Math.min(20, Math.max(overviewZoom, scale.zoom));
      if (zoom > overviewZoom) appendRegion(edge, zoom, false);
    }
    return details;
  }

  function cameraView(groundHeight = nearbyTerrainHeight()) {
    const camera = scene.camera;
    const ellipsoid = scene.globe.ellipsoid;
    const width = scene.canvas.clientWidth;
    const height = scene.canvas.clientHeight;
    if (!width || !height) return null;
    const limit = markerDistanceLimit();
    // At low altitude a ray can meet the terrain well before sea level.
    // Sample at the local terrain height without raycasting the terrain mesh
    // for every footprint and resolution sample.
    const surfaceEllipsoid = ellipsoidAtHeight(ellipsoid, groundHeight);
    const footprint = sampleVisibleRectangle(surfaceEllipsoid, width, height, limit ** 2);
    const [referenceWidth, referenceHeight] = sharedFrame || [width, height];
    const samples = perspectiveSamples(surfaceEllipsoid, width, height, limit, referenceWidth, referenceHeight);
    const sampledTerrain = samples.length ? CesiumAPI.Rectangle.fromCartographicArray(samples.map(sample => sample.position)) : null;
    const rectangle = footprint?.rectangle || sampledTerrain;
    if (!rectangle) return null;
    if (footprint && sampledTerrain) CesiumAPI.Rectangle.union(rectangle, sampledTerrain, rectangle);
    if (rectangle.width <= 0 || rectangle.height <= 0) return null;
    const centerPixel = new CesiumAPI.Cartesian2(width / 2, height / 2);
    const aim = tileCoverage.size ? scene.globe.pick(camera.getPickRay(centerPixel), scene) : undefined;
    const target = aim && CesiumAPI.Cartesian3.distanceSquared(aim, camera.positionWC) <= limit ** 2
      ? aim : groundWithinMarkerRange(centerPixel, surfaceEllipsoid, limit ** 2);
    const center = target ? ellipsoid.cartesianToCartographic(target) : camera.positionCartographic;
    if (target && !CesiumAPI.Rectangle.contains(rectangle, center)) {
      // Local relief can put the real crosshair hit outside the reference
      // surface's footprint. Include that visible point in the query.
      CesiumAPI.Rectangle.union(rectangle, CesiumAPI.Rectangle.fromCartographicArray([center]), rectangle);
    }
    const distance = target || footprint
      ? CesiumAPI.Cartesian3.distance(target || footprint.anchorHit, camera.positionWC)
      : samples[Math.floor(samples.length / 2)].distance;
    const equivalentZoom = Math.round(Math.log2(rangeForZoom(0, center.latitude) / Math.max(1, distance)));
    // Keep the 2D view near the camera if the crosshair points into the sky.
    const flatZoom = target ? equivalentZoom
      : Math.round(Math.log2(rangeForZoom(0, center.latitude) / Math.max(1, center.height - groundHeight)));
    const nearlyVertical = camera.pitch <= -CesiumAPI.Math.toRadians(80);
    const overviewZoom = nearlyVertical ? equivalentZoom : footprintZoom(rectangle, referenceWidth, referenceHeight, distance, center.latitude);
    const measurementZoom = Math.min(20, Math.max(1, overviewZoom));
    const degrees = CesiumAPI.Math.toDegrees;
    const view = {
      lat: degrees(center.latitude), lon: degrees(center.longitude),
      zoom: Math.min(20, Math.max(1, flatZoom)),
      measurementZoom,
      bounds: footprintBounds(rectangle)
    };
    view.details = perspectiveDetails(samples, width, height, rectangle, measurementZoom);
    return view;
  }

  function absolutePosition(measurement) {
    if (measurement.earthFixed && measurement.earthFixed.length === 3 && measurement.earthFixed.every(Number.isFinite)) {
      return CesiumAPI.Cartesian3.fromArray(measurement.earthFixed);
    }
    if (!Number.isFinite(measurement.ellipsoidHeight)) return null;
    if (measurement.transport === 'orbit') {
      return CesiumAPI.Cartesian3.fromDegrees(measurement.lon, measurement.lat, measurement.ellipsoidHeight);
    }
    const clearance = measurement.popupAltitude?.aboveGround;
    const explicitlyRelative = measurement.popupAltitude && !measurement.popupAltitude.groundEstimated;
    if (measurement.trackType !== 'plane' || (Number.isFinite(clearance) && clearance <= 0) ||
        (measurement.popupAltitude?.seaLevelEstimated && !explicitlyRelative)) return null;
    return CesiumAPI.Cartesian3.fromDegrees(measurement.lon, measurement.lat, measurement.ellipsoidHeight);
  }

  const playbackOccluder = new CesiumAPI.EllipsoidalOccluder(scene.globe.ellipsoid);
  const playbackPixel = new CesiumAPI.Cartesian2();
  const playbackDirection = new CesiumAPI.Cartesian3();
  function isOrbitalPlaybackPointVisible(marker) {
    const position = absolutePosition(marker);
    if (!position) return false;
    const camera = scene.camera;
    CesiumAPI.Cartesian3.subtract(position, camera.positionWC, playbackDirection);
    if (CesiumAPI.Cartesian3.dot(playbackDirection, camera.directionWC) <= 0) return false;
    playbackOccluder.cameraPosition = camera.positionWC;
    if (!playbackOccluder.isPointVisible(position)) return false;
    const pixel = CesiumAPI.SceneTransforms.worldToWindowCoordinates(scene, position, playbackPixel);
    return !!pixel && pixel.x >= 0 && pixel.y >= 0 &&
      pixel.x < scene.canvas.clientWidth && pixel.y < scene.canvas.clientHeight;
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
      if (options.counter) {
        const updateCollection = collection.update;
        collection.update = function(frameState) {
          const started = performance.now();
          try {
            return updateCollection.call(this, frameState);
          } finally {
            collectionUpdateCount++;
            collectionUpdateMilliseconds += performance.now() - started;
          }
        };
        options.counter('cesium-collections-created');
      }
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
        position, color, pixelSize: absoluteMarkerDiameter(marker), scaleByDistance: markerPerspective,
        outlineWidth: 0, id: marker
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

  function recolorMarker(marker, current) {
    const color = CesiumAPI.Color.fromCssColorString(options.color(marker.sourceMarker.doseRate)) || CesiumAPI.Color.WHITE;
    current.primitive.color = current.altitudeUnknown ? color.withAlpha(0.5) : color;
  }

  function recolorMarkers() {
    // Includes hidden retained primitives; queued primitives read the palette
    // when drawn. Request a single frame after all color attributes change.
    for (const [marker, current] of primitiveByMarker) recolorMarker(marker, current);
    scene.requestRender();
  }

  function restyle(marker) {
    const current = primitiveByMarker.get(marker);
    if (!current) return;
    const {primitive} = current;
    recolorMarker(marker, current);
    if (current.batch.absolute) primitive.pixelSize = absoluteMarkerDiameter(marker);
    else primitive.width = primitive.height = markerDiameter(marker);
    scene.requestRender();
  }

  pointer.setInputAction(function(event) {
    const result = scene.pick(event.position);
    const marker = result?.id;
    popup.hidden = !marker?.sourceMarker;
    if (popup.hidden) return;
    popup.innerHTML = options.popup(marker.sourceMarker);
  }, CesiumAPI.ScreenSpaceEventType.LEFT_CLICK);
  const stopTerrain = scene.globe.tileLoadProgressEvent.addEventListener(function(remaining) {
    options.counter?.('cesium-terrain-queue-peak',remaining,true);
    if(remaining===0)options.diagnostics?.('cesium-terrain-queue-empty');
    if (remaining !== 0) return;
    if (terrainZoom !== undefined) zoomBy(terrainZoom, false);
    else if (!zoomFrame && terrainRevision !== viewportTerrainRevision) viewportChanged();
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
    viewportTerrainRevision = terrainRevision;
    const started = options.counter ? performance.now() : 0;
    updateMarkerDistanceLimit();
    const view = cameraView();
    if (options.counter) {
      options.counter('cesium-camera-updates');
      options.counter('cesium-camera-update-ms', performance.now() - started);
    }
    options.moved(view);
  }

  const stopCamera = scene.camera.moveEnd.addEventListener(function() {
    options.diagnostics?.('cesium-camera-move-end');
    if (!zoomFrame) viewportChanged();
  });
  const cancelPointerZoom = () => cancelZoom();
  scene.canvas.addEventListener('pointerdown', cancelPointerZoom);
  scene.canvas.addEventListener('wheel', cancelPointerZoom);
  const resizeObserver = new ResizeObserver(function() {
    if (disposed) return;
    resizeCameraFrame();
    viewportChanged();
  });
  resizeObserver.observe(container.parentElement);
  const stopRenderError = scene.renderError.addEventListener(function(sceneWithError, error) {
    queueMicrotask(function() {
      if (!disposed) { options.counter?.('cesium-render-errors'); options.failed(error); }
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
    add: schedule, remove, restyle, recolorMarkers, setImagery, setView, fitElevatedTrack, cameraView, cameraState, restoreCamera,
    zoomBy, isOrbitalPlaybackPointVisible,
    destroy: function() {
      disposed = true;
      abort.abort();
      cancelZoom();
      stopFirstFrame();
      stopDiagnostics?.();
      stopRenderStart?.();
      removeFirstRenderListener();
      scene.canvas.removeEventListener('pointerdown', cancelPointerZoom);
      scene.canvas.removeEventListener('wheel', cancelPointerZoom);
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
