#!/bin/sh
# Regenerates examples/traces/ from real runs. Run from the repository root.
# The traces depend on the machine: the committed ones came from a container
# with 10 CPUs and a 4-CPU cgroup limit (see examples/README.md).
set -eu
out=examples/traces
bad=tests/testdata/bad
mkdir -p "$out" "$bad"
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
(cd examples/workload && go build -o "$bin/workload" .)
w=$bin/workload
trace() { GODEBUG=schedtrace=500,gctrace=1 "$@"; }

trace "$w" -mode cpu -d 5s 2> "$out/cpu.txt" > /dev/null
GOMAXPROCS=4 trace "$w" -mode cpu -d 5s 2> "$out/cpu-gomaxprocs4.txt" > /dev/null
trace "$w" -mode threads -d 5s 2> "$out/threads.txt" > /dev/null
trace "$w" -mode grow -d 8s 2> "$out/grow.txt" > /dev/null
GOMEMLIMIT=150MiB trace "$w" -mode cache -d 5s 2> "$out/cache-limit.txt" > /dev/null
GOMAXPROCS=4 trace "$w" -mode serve -d 10s 2> "$out/serve.txt" > /dev/null
GOMAXPROCS=4 trace "$w" -mode recovered -d 5s 2> "$out/recovered.txt" > /dev/null

# A real program: gofmt from the Go distribution, listing unformatted files.
goroot=$(go env GOROOT)
GODEBUG=schedtrace=50,gctrace=1 "$goroot/bin/gofmt" -l "$goroot/src/runtime" "$goroot/src/net" "$goroot/src/crypto" 2> "$out/gofmt.txt" > /dev/null

# Inputs schedsift must refuse, each from a real run.
trace "$w" -mode crash -d 4s 2> "$bad/crash.txt" > /dev/null || true
head -c 2000 "$out/cache-limit.txt" > "$bad/cut.txt"
# go run traces the go command and the compiler too, so processes mix.
GOCACHE=$bin/cache GODEBUG=schedtrace=200 go -C examples/workload run . -mode serve -d 2s > /dev/null 2> "$bad/go-run.txt" || true
# A build failure: the program doesn't compile.
mkdir -p "$bin/broken"
printf 'module example.com/broken\n\ngo 1.22\n' > "$bin/broken/go.mod"
printf 'package main\n\nfunc main() {\n\tundefinedCall()\n}\n' > "$bin/broken/main.go"
(cd "$bin/broken" && GOCACHE=$bin/cache GODEBUG=schedtrace=1000 go run . 2>&1 | sed "s#$bin/broken#.#g") > "$bad/build-failed.txt" || true
