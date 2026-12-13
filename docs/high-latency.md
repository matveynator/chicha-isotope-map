# Pelora latency measurements

Run `scripts/benchmark-high-latency.sh` from the repository root with Go, Node.js and Chromium installed. Set `CHROME_BIN` if Chromium is outside `PATH`. `PELORA_BASELINE` defaults to `origin/main`. The harness uses the same deterministic SQLite data for both binaries, with up to 144,000 additional rows at zoom levels 0, 13 and 14. The PR smoke run uses 12 tracks and the full workflow uses 40. It runs each cold navigation with a cleared HTTP cache and origin storage, then immediately repeats it with both caches warm. Keep the hardware and browser build fixed across both revisions.

For an isolated Linux test, set `PELORA_RTT_MS`, `PELORA_RATE` and `PELORA_LOSS`. The script shapes traffic to and from the application loopback address inside a temporary network namespace. The Chromium control connection uses the unshaped loopback address. The harness forces online mode because Chromium reports a loopback-only namespace as offline. The browser and Go server communicate directly. Public basemap requests are blocked so results describe the Pelora origin and visible measurements. The harness therefore has no detailed-imagery timing. Its loopback HTTP traffic also excludes public DNS and the TLS handshake. Use the `High latency comparison` workflow for the supplied profiles. Set the sample count to 25 or more for p95 comparisons. Keep preliminary runs with fewer samples separate in the report.

Browser marks are enabled with `?perf=1`. Navigation and resource entries measure the transfer. `Server-Timing` describes HTML rendering and, through the SSE trailer, SQL call time, time to the first row, the first page, card enrichment and first marker flush. The browser Performance API exposes headers and marks. Inspect trailers with `curl --http2 --raw --include` or browser DevTools. The test harness estimates the first painted marker on the next animation frame. Cesium separately records the scene's first render containing a marker.

## Local browser comparison

Chromium on macOS, six cold and six warm navigations per build, direct loopback and the full synthetic fixture. Baseline `18da528` was compared with the first-frame fix in `ae9d259`. With six samples, p95 is the slowest sample. Transfer counts include document and observed same-origin resource responses. The detailed-imagery phase is outside this comparison.

| Metric | Baseline cold median / p95 | Optimized cold median / p95 | Baseline warm median / p95 | Optimized warm median / p95 |
| --- | ---: | ---: | ---: | ---: |
| Interface | 52 / 104 ms | 55 / 73 ms | 59 / 65 ms | 28 / 33 ms |
| First rendered marker | 682 / 3,209 ms | 397 / 2,125 ms | 446 / 727 ms | 316 / 685 ms |
| Visible markers complete | 7.14 / 8.83 s | 7.33 / 8.88 s | 6.88 / 8.81 s | 6.98 / 8.27 s |
| HTML body | 649 kB | 49 kB | 649 kB | 49 kB |
| Origin transfer | 9.09 MB | 2.10 MB | 9.08 MB | 0.79 MB |
| Resource timing entries | 41 | 40 | 42 | 39 |

Server CPU time across the browser run was 140.43 s on the baseline and 140.11 s after the change. RSS at completion was 156 MiB and 168 MiB respectively. The local medians for complete visible rendering increased by 0.19 s cold and 0.10 s warm. Treat the regional profiles as separate results.

## Transport comparison

Run `CGO_ENABLED=0 go -C scripts/transportbench run .`. This compares 4,000 independently decoded synthetic aviation records over real loopback TCP connections, with 25 runs per transport. Byte counts include HTTP or WebSocket framing through the terminal event. Socket reads are client read calls and depend on kernel coalescing. The benchmark excludes SQL, rendering and TLS.

| Transport | First marker median / p95 | Complete median / p95 | Received bytes | Socket reads |
| --- | ---: | ---: | ---: | ---: |
| Current JSON WebSocket | 0.41 / 1.17 ms | 25.03 / 30.43 ms | 998,155 | 431 |
| `permessage-deflate` WebSocket | 0.57 / 1.11 ms | 96.91 / 104.72 ms | 740,331 | 1,811 |
| Gzip SSE | 0.64 / 1.66 ms | 18.02 / 25.06 ms | 112,625 | 34 |

Map aviation uses `/stream_filtered_markers` with the same marker source and selection as `/ws/environment`. Existing WebSocket clients and playback can still use the original endpoint. Public release builds also precompress static resources with `go run ./scripts/precompress` before compilation. A regular `go build` works independently of that step.

## Linux server checks and BBR

Check the negotiated public protocol and repeated connections with `curl --http2` and Chrome, Firefox or Safari DevTools. TLS 1.3 tickets arrive after the initial handshake. For a terminal-only resumption check, save the first connection's session after it receives a ticket, reconnect using `openssl s_client -sess_in`, and verify that OpenSSL reports a reused session. Use the same SNI and ALPN list for both connections.

```sh
sysctl net.ipv4.tcp_congestion_control net.ipv4.tcp_available_congestion_control
sysctl net.ipv4.tcp_rmem net.ipv4.tcp_wmem net.ipv4.tcp_window_scaling net.ipv4.tcp_moderate_rcvbuf
ss -tiom state established '( sport = :443 )'
nstat -az TcpRetransSegs
```

Compare receive and send windows, RTT and retransmissions in `ss` during an actual transfer. A 350 ms path at 20 Mbit/s has a bandwidth-delay product of about 875,000 bytes. Keep kernel buffer autotuning active unless window measurements show a limit. For a CUBIC and BBR comparison, use an isolated Linux namespace or staging host, the same shaping and data, and new connections after each switch. Check the per-socket algorithm in `ss -ti` and compare throughput, p95 completion time, retransmissions and socket memory with slow and fast clients active together.

When `bbr` is listed as available, a temporary change and rollback on that host use the following commands. Save the original value first. Apply persistently only after evaluating both performance and resource use. This procedure is Linux-specific.

```sh
previous_cc=$(sysctl -n net.ipv4.tcp_congestion_control)
sudo sysctl -w net.ipv4.tcp_congestion_control=bbr
# Run the comparison here using new connections.
sudo sysctl -w "net.ipv4.tcp_congestion_control=$previous_cc"
```
