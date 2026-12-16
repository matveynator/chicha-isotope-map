#!/usr/bin/env bash
set -euo pipefail

# Build both binaries before shaping traffic. Run from the repository root.
# RTT, bandwidth and loss are optional for a local unshaped run.
baseline="${PELORA_BASELINE:-origin/main}"
repeats="${PELORA_BENCH_REPEATS:-25}"
rtt_ms="${PELORA_RTT_MS:-0}"
rate="${PELORA_RATE:-20mbit}"
loss="${PELORA_LOSS:-0}"
workdir="$(mktemp -d)"
trap 'rm -rf "$workdir"' EXIT
mkdir "$workdir/main"
baseline_revision="$(git rev-parse "$baseline")"
optimized_revision="$(git rev-parse HEAD)"
revision_flag=github.com/matveynator/chicha-isotope-map/pkg/profiler.BuildRevision
git archive "$baseline_revision" | tar -xf - -C "$workdir/main"
export CGO_ENABLED=0
(cd "$workdir/main" && go run ./scripts/precompress && go build -ldflags "-X $revision_flag=$baseline_revision" -o "$workdir/baseline" .)
go run ./scripts/precompress
go build -ldflags "-X $revision_flag=$optimized_revision" -o "$workdir/optimized" .
go test -c -o "$workdir/browser.test" .
export PELORA_BENCH_REPEATS="$repeats"
export PELORA_BENCH_VIEW="${PELORA_BENCH_VIEW:-both}"
printf 'Baseline %s\n' "$(git rev-parse "$baseline")"

for variant in baseline optimized; do
  export CHICHA_BROWSER_BINARY="$workdir/$variant"
  printf '\n%s\n' "$variant"
  if [[ "$rtt_ms" == 0 ]]; then
    "$workdir/browser.test" -test.v -test.run '^TestCesiumBrowser$' -test.timeout 30m
  else
    # Each packet crosses lo once. A request and its response cross it in
    # opposite directions, so add half of the profile RTT per crossing.
    sudo --preserve-env=CHICHA_BROWSER_BINARY,PELORA_BENCH_REPEATS,PELORA_BENCH_TRACKS,PELORA_BENCH_VIEW,PELORA_BENCH_PAN,PELORA_BENCH_RESUME,PELORA_BENCH_SCREENSHOT_DIRECTORY,PELORA_TEST_VIEWPORT_IMPORT,CHROME_BIN \
      unshare --net -- bash -c '
        set -euo pipefail
        ip link set lo mtu 1500 up
        ip addr replace 127.0.0.2/32 dev lo
        ethtool -K lo tso off gso off gro off
        tc qdisc add dev lo root handle 1: prio
        tc qdisc add dev lo parent 1:3 handle 30: netem delay "$1" rate "$2" loss "$3%" limit 5000
        tc filter add dev lo parent 1: protocol ip prio 1 u32 match ip dst 127.0.0.2/32 flowid 1:3
        tc filter add dev lo parent 1: protocol ip prio 2 u32 match ip src 127.0.0.2/32 flowid 1:3
        export PELORA_BENCH_HOST=127.0.0.2
        ping -c 3 -W 2 -I 127.0.0.1 "$PELORA_BENCH_HOST"
        tc -s qdisc show dev lo
        "$4" -test.v -test.run "^TestCesiumBrowser$" -test.timeout 30m
        tc -s qdisc show dev lo
      ' pelora-netem "$(awk -v rtt="$rtt_ms" 'BEGIN { printf "%.3fms", rtt/2 }')" "$rate" "$loss" "$workdir/browser.test"
  fi
done
