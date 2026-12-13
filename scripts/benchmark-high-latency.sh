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
git archive "$baseline" | tar -xf - -C "$workdir/main"
export CGO_ENABLED=0
(cd "$workdir/main" && go build -o "$workdir/baseline" .)
go run ./scripts/precompress
go build -o "$workdir/optimized" .
go test -c -o "$workdir/browser.test" .
export PELORA_BENCH_REPEATS="$repeats"
printf 'Baseline %s\n' "$(git rev-parse "$baseline")"

for variant in baseline optimized; do
  export CHICHA_BROWSER_BINARY="$workdir/$variant"
  printf '\n%s\n' "$variant"
  if [[ "$rtt_ms" == 0 ]]; then
    "$workdir/browser.test" -test.v -test.run '^TestCesiumBrowser$' -test.timeout 30m
  else
    # Each packet crosses lo once. A request and its response cross it in
    # opposite directions, so add half of the profile RTT per crossing.
    sudo --preserve-env=CHICHA_BROWSER_BINARY,PELORA_BENCH_REPEATS,CHROME_BIN \
      unshare --net -- bash -c '
        set -euo pipefail
        ip link set lo mtu 1500 up
        ethtool -K lo tso off gso off gro off
        tc qdisc add dev lo root netem delay "$1" rate "$2" loss "$3%" limit 5000
        ping -c 3 -W 2 127.0.0.1
        tc -s qdisc show dev lo
        "$4" -test.v -test.run "^TestCesiumBrowser$" -test.timeout 30m
        tc -s qdisc show dev lo
      ' pelora-netem "$(awk -v rtt="$rtt_ms" 'BEGIN { printf "%.3fms", rtt/2 }')" "$rate" "$loss" "$workdir/browser.test"
  fi
done
