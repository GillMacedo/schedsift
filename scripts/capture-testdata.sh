#!/bin/sh
# Regenerates plugin/scripts/testdata/ from real runs of examples/workload.
# Needs network access the first time, to download the Go 1.22.12 toolchain.
set -eu
td=plugin/scripts/testdata
mkdir -p "$td"
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
(cd examples/workload && go build -o "$bin/w127" . && GOTOOLCHAIN=go1.22.12 go build -o "$bin/w122" .)
for v in 127 122; do
	GOMAXPROCS=4 GODEBUG=schedtrace=200,gctrace=1 "$bin/w$v" -mode grow -d 3s 2> "$td/grow-go$v.txt" > /dev/null
	GOMAXPROCS=2 GODEBUG=schedtrace=300,scheddetail=1 "$bin/w$v" -mode spin -d 2s 2> "$td/detail-go$v.txt" > /dev/null
done
# Samples about 10 seconds apart, for the slow-schedtrace note. Takes 21s.
GOMAXPROCS=4 GODEBUG=schedtrace=10000,gctrace=1 "$bin/w127" -mode serve -d 21s 2> "$td/slow-schedtrace.txt" > /dev/null
# kubectl logs --timestamps puts an RFC 3339 time before every line.
awk '{ printf "2026-12-17T10:00:%02d.%06dZ %s\n", int(NR/60), NR, $0 }' "$td/grow-go127.txt" > "$td/timestamps.txt"
