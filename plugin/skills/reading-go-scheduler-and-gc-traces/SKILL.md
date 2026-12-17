---
name: reading-go-scheduler-and-gc-traces
description: Reads the lines a Go program prints with GODEBUG=schedtrace=1000,gctrace=1 (SCHED lines and gc lines on standard error) and reports CPU saturation, GOMAXPROCS above a container or Kubernetes CPU limit, OS threads piling up, GC CPU cost, a heap held at GOMEMLIMIT, live heap growth and long GC stop-the-world pauses, with line numbers. Refuses logs that are cut off, mixed from several processes (go run, go test), from a crashed run or from a failed build. Use when the user asks why a Go service is slow, throttled or CPU starved, whether GOMAXPROCS matches the CPU limit, why a Go program has many OS threads, whether GC or GOMEMLIMIT is costing CPU, or pastes or points to schedtrace or gctrace output.
---

# Reading Go scheduler and GC traces

The Go runtime prints a `SCHED` line every N ms with `GODEBUG=schedtrace=N` and a `gc` line per collection with `gctrace=1`, on standard error. The bundled tool reads a saved log of one process and reports what the lines show. It reads one file and never runs the user's program.

## Get a trace

If the user has no trace yet, suggest how to make one, and don't run their service yourself without asking:

    go build -o server ./cmd/server
    GODEBUG=schedtrace=1000,gctrace=1 ./server 2> trace.txt

- Run the built binary, never `go run` or `go test`: `GODEBUG` then also traces the go command and compiler, and the log mixes processes.
- In Kubernetes: set `GODEBUG` in the container's `env`, then `kubectl logs POD > trace.txt`. Timestamps from `--timestamps` are fine.
- Run it under the load in question for at least a few samples (a minute at `schedtrace=1000` is a good start). `scheddetail=1` is supported but prints a lot.
- Ask for the container's CPU limit (`resources.limits.cpu`) if there is one.

## Run

    go run "${CLAUDE_PLUGIN_ROOT}/scripts/schedsift.go" -cpus 2 trace.txt

`-cpus` is the CPU limit (`0.5`, `2`); leave it out if there is none. `-` reads standard input. `-fail` exits 1 on findings, for CI.

Exit code 2 means the log can't be trusted and nothing was checked. Say why from the message and don't guess a result. Common causes: `go run` mixing processes (build and run the binary), a crash at the end (read the panic first), a build failure, a file cut off, or a last gc line cut when the program exited (if the run ended normally, the user can delete that line).

## Read the result

1. **CPU saturated.** Goroutines waited for a P. Expected for a batch job. For a server, ask for a CPU profile (`go tool pprof http://HOST/debug/pprof/profile`) to see where CPU goes, and check the CPU limit.
2. **GOMAXPROCS above the CPU limit.** The process is throttled by its quota. Fix: on Go 1.25+, set `go 1.25` or later in the main module's `go.mod` (check what else that changes with the user), or set `GOMAXPROCS` to the limit rounded up in the container env. Don't edit manifests without asking.
3. **OS threads piling up.** Goroutines in blocking syscalls or cgo, or locked with `runtime.LockOSThread`. Ask for a goroutine dump (`/debug/pprof/goroutine?debug=2` or SIGQUIT) and look for goroutines in syscall or locked to a thread.
4. **GC CPU high.** Ask for an allocation profile (`-sample_index=alloc_space`). Raising `GOGC` or setting `GOMEMLIMIT` trades memory for CPU; say that it does.
5. **Heap held at a memory limit.** `GOMEMLIMIT` close to the live heap, or a low `GOGC`. Raise the limit or find what holds memory (`inuse_space` heap profile).
6. **Live heap grew.** The output says whether it was still growing at the end. Not proof of a leak: suggest two heap profiles minutes apart compared with `-diff_base`.
7. **Long GC stop-the-world pauses.** Often CPU throttling: check finding 2 and the limit.

## Report

1. Say which parts were checked (scheduler, GC) and over what time span, and what was not checked.
2. List the findings with the line numbers given and one next step for each.
3. If there are no findings, say it applies to this log only, under the load it was captured with.

## Don't

- Don't claim a cause the trace can't show. Findings say where to look, not why.
- Don't call a service healthy from a refused log or a part marked "not checked".
- Don't change `GOMAXPROCS`, `GOGC`, `GOMEMLIMIT`, `go.mod` or manifests without asking.
