
<div align="center">
  <img src="https://raw.githubusercontent.com/matveynator/chicha-isotope-map/main/public_html/images/chicha-isotope-map-round-logo.png" alt="Chicha Isotope Map logo" width="120" />

# Chicha Isotope Map

Self-hosted public radiation map for importing, analyzing, and visualizing
measurements from Radiacode, AtomFast, and bGeigie Safecast devices.

Radiacode `.zrctrk` archives (ZIP containing a KMZ/KML track) can be uploaded directly through the web or desktop interface. Dose rate, CPS, reported elevation and GPS accuracy are retained. Local timestamps use the existing fixed-track timezone convention; a supplied KML timestamp takes precedence. The reduced real-data examples in `rawdata/radiacode/*-excerpt.zrctrk` contain two measurements each with decorative icons omitted.

<img width="1280" height="673" alt="SafeCast fork of Chicha-Isotope-Map in action" src="https://github.com/user-attachments/assets/3fbc59df-86d9-451e-a408-143d4eed784a" />

[simplemap.SafeCast.org fork of Chicha-Isotope-Map](https://simplemap.safecast.org) in action in Fukushima workshop 2026.

[![Latest stable release build](https://github.com/matveynator/chicha-isotope-map/actions/workflows/release.yml/badge.svg)](https://github.com/matveynator/chicha-isotope-map/actions/workflows/release.yml)
[![Security](https://github.com/matveynator/chicha-isotope-map/actions/workflows/security.yml/badge.svg)](https://github.com/matveynator/chicha-isotope-map/actions/workflows/security.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/matveynator/chicha-isotope-map.svg)](https://pkg.go.dev/github.com/matveynator/chicha-isotope-map)
[![Go Report Card](https://goreportcard.com/badge/github.com/matveynator/chicha-isotope-map)](https://goreportcard.com/report/github.com/matveynator/chicha-isotope-map)
[![Coverage Status](https://coveralls.io/repos/github/matveynator/chicha-isotope-map/badge.svg?branch=main)](https://coveralls.io/github/matveynator/chicha-isotope-map?branch=main)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

[Live demo](https://pelora.org/)

</div>

Chicha Isotope Map runs as a local desktop application or a self-hosted server.
It imports common radiation-track formats, provides a WebSocket-driven map UI,
supports multiple portable SQL backends through `database/sql`, and offers
cross-platform binaries for desktop and server deployments.


## Downloads (Stable Release)

- **Latest release (always current):** https://github.com/matveynator/chicha-isotope-map/releases/latest
- **Download mirror:** https://files.zabiyaka.net/chicha-isotope-map/

<details>
<summary>
  <img width="42" alt="linux" src="https://github.com/user-attachments/assets/bf3141b6-4c93-4fd6-b2d1-421b79876dcb" />
  <b><big>Linux</big></b>
  <sub>Desktop and server · amd64 / arm64 / 386</sub>
</summary>

**Desktop:** [GTK 4.0 amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_amd64_desktop_gtk40.zip) · [GTK 4.0 arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_arm64_desktop_gtk40.zip) · [GTK 4.1 amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_amd64_desktop_gtk41.zip) · [GTK 4.1 arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_arm64_desktop_gtk41.zip)

**Server:** [amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_amd64) · [arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_arm64) · [386](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_386)

</details>

<details>
<summary>
  <img width="36" alt="macOS" src="https://github.com/user-attachments/assets/946102b8-f043-494d-809a-a589e536ee9a" />
  <b><big>macOS</big></b>
  <sub>Universal · Intel and Apple Silicon</sub>
</summary>

**Desktop:** [Universal DMG](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_darwin_universal_desktop.dmg) · [Universal binary](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_darwin_universal_desktop)

**Server:** [Universal binary](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_darwin_universal) · [Intel](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_darwin_amd64) · [Apple Silicon](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_darwin_arm64)

</details>

<details>
<summary>
  <img width="42" alt="windows" src="https://github.com/user-attachments/assets/f6044001-95b0-4500-a4f6-1c3b08eb65fb" />
  <b><big>Windows</big></b>
  <sub>Desktop and server · amd64 / arm64</sub>
</summary>

**Desktop:** [amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_windows_amd64_desktop.zip) · [arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_windows_arm64_desktop.zip)

**Server:** [amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_windows_amd64.exe) · [arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_windows_arm64.exe)

</details>

<details>
<summary>
  <img width="42" alt="freebsd" src="https://github.com/user-attachments/assets/d35baaac-d296-41b1-a281-55dc761328e9" />
  <b><big>FreeBSD</big></b>
  <sub>Server · amd64 / arm64</sub>
</summary>

[amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_freebsd_amd64) · [arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_freebsd_arm64)

</details>

<details>
<summary>
  <img width="42" alt="openbsd" src="https://github.com/user-attachments/assets/11633d7e-5744-46da-ad2f-6e49c69e51de" />
  <b><big>OpenBSD</big></b>
  <sub>Server · amd64 / arm64</sub>
</summary>

[amd64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_openbsd_amd64) · [arm64](https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_openbsd_arm64)

</details>

### Quick run

Windows:
1. Download a `.zip` desktop build (or `.exe` server build).
2. Extract if needed.
3. Run the binary. If SmartScreen appears: **More info → Run anyway**.

macOS (server binary example):
```bash
chmod +x ./chicha-isotope-map_darwin_*
./chicha-isotope-map_darwin_*
```

Linux desktop (GTK 4.1 amd64 example):
```bash
curl -fL https://github.com/matveynator/chicha-isotope-map/releases/latest/download/chicha-isotope-map_linux_amd64_desktop_gtk41.zip -o chicha-isotope-map-desktop.zip
unzip chicha-isotope-map-desktop.zip
chmod +x ./chicha-isotope-map_linux_amd64_desktop_gtk41
./chicha-isotope-map_linux_amd64_desktop_gtk41
```

### Install as a service

Linux, macOS, FreeBSD, OpenBSD and NetBSD from a root shell:

```sh
curl -fsSL https://github.com/matveynator/chicha-isotope-map/releases/download/stable-release/install.sh | sh
```

Windows from PowerShell running as Administrator:

```powershell
irm https://github.com/matveynator/chicha-isotope-map/releases/download/stable-release/install.ps1 | iex
```

The installer selects the server binary for your OS and architecture, verifies its SHA-256 checksum and starts the setup wizard. Linux supports systemd, OpenRC and SysVinit. macOS uses launchd, the BSDs use rc.d, and Windows uses the Service Control Manager. Supported OS versions depend on the Go runtime and the [available release assets](https://github.com/matveynator/chicha-isotope-map/releases/tag/stable-release).

A downloaded server binary also accepts `--install` (`-setup` is an alias). To stop and unregister a service, run the binary with `--uninstall`. Add `--port 443` for HTTPS installations, or specify the custom port entered during setup. The instance directory, databases and archives remain available for reinstall.

## Program screenshots

USA uranium traces:

<img width="1288" height="837" alt="usa-google-layer" src="https://github.com/user-attachments/assets/fbdb0438-b60d-4e91-87d6-989237a775a4" />

JAPAN Fukusima disaster 2012 (updated at 2026):
<img width="1288" height="837" alt="japan-fukusima" src="https://github.com/user-attachments/assets/2920cb7e-ff35-4851-92df-76dfe523021d" />

---
## Configuration and deployment

### Useful flags
- `-port 8765`
- `-domain your-domain.example`
- `-default-lat`, `-default-lon`, `-default-zoom`, `-default-layer`
- `-osm-vector-light-style-url URL` (official OSM `colorful` style by default; empty uses raster fallback)
- `-osm-vector-dark-style-url URL` (official OSM `eclipse` style by default; empty uses raster fallback)
- `-mapbox-token YOUR_TOKEN`
- `-setup` (Linux only)
- `-import-tgz-url URL`
- `-import-tgz-path /path/to/file.tgz`

### Database flags
- `-db-type sqlite|chai|clickhouse|pgx`
- `-db-path /path/to/file`
- `-db-conn CONNECTION_STRING`

### PostgreSQL example
```bash
./chicha-isotope-map \
  -db-type pgx \
  -db-conn 'postgres://USER:PASSWORD@HOST:5432/chicha?sslmode=allow' \
  -port 8765
```

### Public HTTPS domain
```bash
./chicha-isotope-map -domain your-domain.example
```
Ports `80/443` must be open.

### Preload real tracks once
```bash
./chicha-isotope-map -import-tgz-url https://pelora.org/api/json/weekly.tgz
```

### Build from source

Desktop WebView builds require CGO.

```bash
CGO_ENABLED=1 go build -tags desktop .
./chicha-isotope-map -desktop
```

Server-only binary (no embedded desktop window):
```bash
CGO_ENABLED=0 go build .
./chicha-isotope-map
```

Build the supported local cross-platform set and optionally deploy it to the download mirror:

```bash
go run ./scripts/crosscompile
```

The script keeps versioned builds under `binaries/<version>/`, updates
`binaries/latest`, and writes GitHub-compatible file names to
`binaries/<version>/release/`. Its optional rsync deployment publishes the same
tree to `files.zabiyaka.net/chicha-isotope-map`.

---

## Universal isotope catalog and spectrum drivers

The project now has a device-agnostic spectrum pipeline in `pkg/spectrum/`:

- Common `Driver` interface for instrument parsers (`CanParse` + `Parse`).
- Built-in Radiacode XML driver as the first implementation.
- Shared `SpectrumMeasurement` model so AtomSpectra and other devices can be plugged in without rewriting isotope analysis.
- Shared analyzer that detects peaks and maps alpha/beta/gamma energies to nuclides from one common catalog.
- Composite-spectrum estimator that ranks two- and three-nuclide mixtures when peaks overlap in scintillation detectors.

Catalog scope in the built-in dataset:
- Cosmogenic and primordial isotopes (`H-3`, `C-14`, `K-40`, etc.).
- Full natural decay families used in field dosimetry:
  - Thorium-232 chain,
  - Uranium-238 chain,
  - Uranium-235 (actinium) chain,
  - Neptunium-237 family.
- Common environmental/industrial/medical/fallout isotopes (`Cs-137`, `Co-60`, `I-131`, `Am-241`, `Eu-152`, ...).
- Heavy transuranics up to `Og-294` for completeness of identifier parsing.

This gives one universal parser entrypoint and one extensible isotope catalog, while keeping drivers isolated by format.

---

## Security

Public domain mode obtains certificates through Let's Encrypt and accepts TLS
1.2 or newer. Automated checks run tests with the race detector, `go vet`,
`govulncheck`, `gosec`, and CodeQL. Dependencies and GitHub Actions are monitored
by Dependabot.

Please report suspected vulnerabilities privately as described in
[SECURITY.md](SECURITY.md).

---

## Acknowledgements

This project was conceived to grant people a clear and immediate understanding of radiation safety in the very places they inhabit—where they reside, labor, cultivate the land, and draw water.

The Chicha Isotope Map finds its roots in the field research of [Dmitry Ignatenko](https://www.youtube.com/@MrDrimogemon) with the best search devices build by [Maxim Koshelev](https://atomspectra.com/) and has been profoundly shaped by the insights of Rob Oudendijk and the [Safecast community](https://safecast.org). Alexander K made significant programming algorithm contributions - thank you very much Alexander K! We extend our sincere appreciation to [Safecast](https://simplemap.safecast.org), [AtomFast](https://atomfast.net), [AtomSpectra](https://atomspectra.com/), [Radiacode](https://radiacode.com), [DoseMap](https://dosemap.org), and the many contributors to open dosimetry whose efforts made this possible.

Should this work serve to safeguard even a single living being, its purpose shall be fully justified.

[Environmental radiation analysis](docs/environment.md)

Terrain elevation is downloaded automatically. Select one model with `-dem`: `srtm90` (default, ~12–20 GB), `srtm30` (~70–380 GB), `copernicus30` (~600 GB), or `aster30` (~320–380 GB; NASA Earthdata token required). See the environmental documentation for coverage, vertical reference and service setup.


## Built-in Go profiler

Run Pelora with the usual arguments and add **--profiler**. The map displays a
Profiler link beside the cache counters (and in mobile controls). Open it in a
separate tab, record for 30, 60, 180 (default) or 300 seconds, and reproduce the
slow map in another tab. Copy the report for AI or download the ZIP of Go
profiles. No external Go toolchain or Graphviz is needed on the server. **Download PDF report** creates a searchable A4 diagnostic report locally in the browser, with CPU hotspots, formatted server summary, browser milestones and matched slow requests. No external PDF libraries or print dialog are required. Markdown and the raw profiling archive remain available for complete analysis; PDF presents selected evidence rather than all raw stacks.

The dashboard is available at /profiler/ over ordinary HTTP and HTTPS, without
a username, password or special environment variable. The --profiler flag is
the only opt-in. **Anyone with network access to the enabled server can start
a recording and read or download the diagnostic data.** Use it temporarily
on a trusted network or restrict access externally; disable it after testing.
The recording POST still checks the browser origin host and custom header.
On ordinary HTTP, the copy button falls back to selecting and copying the
report; downloading the report works even when clipboard access is unavailable.
Only one capture is stored per running Pelora instance, in a private directory
`/tmp/pelora-profiler-*` (Windows: system temporary directory). The previous
recording is deleted before a new one begins, and the temporary directory is
removed on normal server shutdown. There is no automatic 10-minute expiry.
CPU and trace streams are written directly to disk; snapshot analysis uses
bounded transient memory. CPU, heap,
allocations, goroutines, block and mutex samples, optional five-second runtime
trace, SQL pool counters, runtime snapshots and per-route wall-clock statistics
are included. Block and mutex sampling adds overhead while recording. Browser
startup/resource and long-task timings from other tabs on the same origin are
combined locally in the copied report; the browser portion is not uploaded.
No raw request URLs, query parameters, database credentials or marker locations
are collected by the HTTP timing instrumentation. Disable the flag after testing.

Release builds explicitly embed the Git revision even when Go VCS stamping is disabled; source builds report VCS metadata when available and otherwise mark the revision unknown. The profiler also exports `summary.md`, `requests.json`, `system.json` and a bounded CPU flame graph. The compact AI report includes an interpretation contract: distinguish CPU from wall-clock latency, overlapping inclusive costs, process-wide versus per-page observations, and missing measurements. It preserves top functions and cache/transport counters. On Linux, host and process counters are sampled once per second via /proc; on other systems unsupported metrics remain unavailable. Browser resource timing includes safe static names and Server-Timing request IDs; SSE diagnostic IDs are scoped to a page. Browser data is combined locally, not uploaded. Capture boundaries are converted to the browser's monotonic epoch using server timestamps and HTTP round-trip bounds; compatible measurements narrow the uncertainty, while a discontinuity resets the estimate. The exported browser diagnostics include the offset and its uncertainty. Boundary padding avoids silently excluding events when network latency is asymmetric. The report distinguishes 3D request, asset readiness, scene creation and primitive render callbacks, and records repeated stream starts/closures, anonymous duplicate request keys, viewport-update milestones and render queue peaks. Cross-origin timing or cached responses may lack usable correlation; no query strings or coordinates are exported.

The report also measures first marker submission, first SQL row/page and marker-card processing where the existing card query exposes timings. Scheduler latency is sampled with runtime/metrics; CPU hotspots are shown in a compact table. First marker submission is a server-side milestone, not proof of client rendering.
