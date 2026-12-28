# Examples

- `workload/`: a made-up Go program (module `example.com/workload`, `go 1.22`) with one mode per kind of trouble: `serve` (an HTTP server with one client), `recovered` (the same, with one handler panic that `net/http` recovers), `cpu` (8 goroutines per P hashing and allocating), `spin` (the same without allocating), `threads` (a goroutine locks its OS thread every 20ms), `grow` (keeps 1 MB more every 50ms), `cache` (fills 120 MB in the first second) and `crash` (a nil map write halfway through).

`traces/`: standard error of the workload's binary, built with Go 1.27.4, run with `GODEBUG=schedtrace=500,gctrace=1` by `../scripts/capture-examples.sh` on linux/arm64 in a container with 10 CPUs and a cgroup CPU limit of 4, on 2026-12-17:

- `cpu.txt`: `-mode cpu`. `cpu-gomaxprocs4.txt`: the same with `GOMAXPROCS=4`.
- `threads.txt`: `-mode threads`.
- `threads-docker.jsonl`: the real `threads.txt` trace wrapped in Docker json-file records with synthetic timestamps. Regenerate it from the repository root with `python3 scripts/wrap-docker-log.py examples/traces/threads.txt > examples/traces/threads-docker.jsonl`.
- `grow.txt`: `-mode grow`, 8 seconds.
- `cache-limit.txt`: `-mode cache` with `GOMEMLIMIT=150MiB`.
- `serve.txt`: `-mode serve` with `GOMAXPROCS=4`, 10 seconds. `recovered.txt`: `-mode recovered` with `GOMAXPROCS=4`.
- `gofmt.txt`: `gofmt -l` from the Go 1.27.4 distribution over `src/runtime`, `src/net` and `src/crypto` of the same distribution, with `schedtrace=50`. Go is BSD-3-Clause licensed; the file holds only runtime trace lines.

`../tests/testdata/bad/`, made by the same script:

- `crash.txt`: `-mode crash`, which panics.
- `cut.txt`: the first 2000 bytes of `traces/cache-limit.txt`.
- `go-run.txt`: `GODEBUG=schedtrace=200 go run .` of the workload with an empty `GOCACHE`: the go command's and compiler's lines mix with the program's.
- `build-failed.txt`: `GODEBUG=schedtrace=1000 go run .` of a module that doesn't compile.

`../plugin/scripts/testdata/`, made by `../scripts/capture-testdata.sh` with Go 1.27.4 (`-go127`) and Go 1.22.12 (`-go122`): `grow` with `GOMAXPROCS=4` and `schedtrace=200,gctrace=1`, `spin` with `GOMAXPROCS=2` and `schedtrace=300,scheddetail=1`, and `timestamps.txt`, which is `grow-go127.txt` with a `kubectl logs --timestamps` style time added before each line.
