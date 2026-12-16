-- Supply schema, a real track/device, viewport bounds, zoom and known cursor on a test copy.
\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT id, doserate, date, lon, lat, countrate, zoom, speed, trackid, COALESCE(device_name, '')
FROM :"schema".markers
WHERE zoom = :'zoom' AND lat BETWEEN :'south' AND :'north'
  AND CASE WHEN :'west'::float8 > :'east'::float8
           THEN lon >= :'west' OR lon <= :'east' ELSE lon BETWEEN :'west' AND :'east' END
ORDER BY date, id LIMIT 32;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT id, doserate, date, lon, lat, countrate, zoom, speed, trackid, COALESCE(device_name, '')
FROM :"schema".markers
WHERE zoom = :'zoom' AND lat BETWEEN :'south' AND :'north'
  AND CASE WHEN :'west'::float8 > :'east'::float8
           THEN lon >= :'west' OR lon <= :'east' ELSE lon BETWEEN :'west' AND :'east' END
  AND (date, id) > (:'after_date', :'after_id')
ORDER BY date, id LIMIT 4096;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT trackid, min(date), max(date), count(*)
FROM :"schema".markers
WHERE date BETWEEN :'from_date' AND :'until_date' GROUP BY trackid;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT id, date, lat, lon, doserate, countrate, speed
FROM :"schema".markers WHERE trackid = :'track_id' AND zoom = 0 AND id > :'after_id'
ORDER BY id LIMIT 512;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT id, date, lat, lon, doserate, countrate, speed
FROM :"schema".markers WHERE zoom = 0 AND id > :'after_id'
ORDER BY id LIMIT 512;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT 1 FROM :"schema".markers WHERE lat = :'sample_lat' AND lon = :'sample_lon'
  AND date = :'after_date' AND doserate = :'sample_dose' LIMIT 1;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT id, device_id, transport, device_name, tube, country, value, unit, lat, lon, measured_at, extra
FROM :"schema".realtime_measurements
WHERE measured_at >= extract(epoch FROM statement_timestamp())::bigint - 86400
  AND lat BETWEEN :'south' AND :'north'
  AND CASE WHEN :'west'::float8 > :'east'::float8
           THEN lon >= :'west' OR lon <= :'east' ELSE lon BETWEEN :'west' AND :'east' END
ORDER BY device_id, fetched_at DESC;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT device_id, transport, value, unit, lat, lon, measured_at, fetched_at, extra
FROM :"schema".realtime_measurements WHERE device_id = :'device_id' AND measured_at >= :'from_date'
ORDER BY measured_at;

EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)
SELECT device_id FROM :"schema".realtime_measurements GROUP BY device_id HAVING max(fetched_at) <= :'until_date';

COMMIT;
