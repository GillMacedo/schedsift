# schedsift: read Go schedtrace and gctrace output and find CPU, thread and GC trouble

[![CI](https://github.com/GillMacedo/schedsift/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/schedsift/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for Go developers whose service is slow or throttled and who want to know whether it is short of CPU, running with GOMAXPROCS above its container CPU limit, piling up OS threads, or spending its time in garbage collection. Run the binary with `GODEBUG=schedtrace=1000,gctrace=1`, save standard error, and `schedsift` reads the lines the Go runtime printed and says what they show, with line numbers. A log it can't trust (empty, cut off, from a crashed run or a failed build, or with several processes mixed together) is refused with exit code 2 instead of being called healthy.**

The Go runtime can print a line about its scheduler every N milliseconds (`schedtrace`) and a line for every garbage collection (`gctrace`). Both work in production, need no code change and no profiler, and are documented only briefly in the [runtime package docs](https://pkg.go.dev/runtime#hdr-Environment_Variables). The lines are dense (`SCHED 2052ms: gomaxprocs=10 idleprocs=0 threads=11 ... runqueue=53 [2 1 2 ...]`, `gc 63 @0.824s 8%: 46+10+1.6 ms clock, ...`) and a service prints thousands of them. `schedsift` turns them into a short list of findings.

## What you can ask Claude

- "Here is the stderr of our Go service with schedtrace on. Is it CPU starved?"
- "Our pod has a CPU limit of 2. Is GOMAXPROCS set right?"
- "Why does this Go program have 200 OS threads?"
- "Is the GC eating our CPU, or is GOMEMLIMIT too tight?"
- "Does this gctrace output look like a memory leak?"

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/schedsift
    claude plugin install schedsift@schedsift-marketplace

Or as a CLI with Go 1.22 or newer. It has no dependencies:

    go install github.com/GillMacedo/schedsift/plugin/scripts@v0.1.0

That installs a binary named `scripts`; `go build -o schedsift ./plugin/scripts` in a clone gives it its own name.

## How to use it

1. Build your program and run the binary itself with tracing on, saving standard error. Don't use `go run` or `go test` for this: `GODEBUG` then also traces the go command and the compiler, and their lines mix with yours.

        go build -o server ./cmd/server
        GODEBUG=schedtrace=1000,gctrace=1 ./server 2> trace.txt

   In Kubernetes, set `GODEBUG` in the container's `env` and save `kubectl logs POD > trace.txt` (with or without `--timestamps`).

2. Read it, and pass the container's CPU limit if it has one:

        schedsift -cpus 2 trace.txt

## Examples

`examples/workload` is a small made-up Go program with one mode per kind of trouble. `scripts/capture-examples.sh` ran each mode in a Linux container with 10 CPUs and a CPU limit of 4 (a cgroup quota of 400000/100000), with `GODEBUG=schedtrace=500,gctrace=1`, and saved standard error in `examples/traces/`. Runs vary, so a new capture gives different numbers.

### GOMAXPROCS above a CPU limit

The workload's `go.mod` says `go 1.22`, so even when built with Go 1.27 it keeps the old default of one P per CPU the machine has (10) and ignores the container's limit of 4. Eight goroutines per P (80 here) hash and allocate:

    $ go run ./plugin/scripts -cpus 4 examples/traces/cpu.txt
    schedsift: examples/traces/cpu.txt
      scheduler: 11 SCHED samples, 0ms to 5056ms, gomaxprocs=10, CPU limit 4
      GC: 295 cycles, gc 1 to gc 295, 0.002s to 4.995s

    2 findings

    GOMAXPROCS above the CPU limit: gomaxprocs=10 with a limit of 4 CPUs
      11 of 11 samples had gomaxprocs above 4, first at 0ms (line 1)
      Up to 10 threads run Go code at once, so a busy program uses its CPU quota early in each period and is throttled for the rest, which shows as latency spikes and long GC pauses. On Linux, Go 1.25 and later set GOMAXPROCS from the container's CPU limit when the main module's go.mod says go 1.25 or later and GOMAXPROCS and GODEBUG containermaxprocs aren't overriding it. Otherwise set GOMAXPROCS=4 in the environment.

    Long GC stop-the-world pauses: 11 cycles with a pause of 10ms or more
      gc 63 at 0.824s: 46ms + 1.6ms stopped (line 65)
      gc 204 at 3.539s: 35ms + 0.063ms stopped (line 212)
      gc 75 at 1.139s: 33ms + 0.1ms stopped (line 78)
      and 8 more
      Every goroutine stopped for that long. Common causes are CPU throttling under a container limit (check gomaxprocs with -cpus), an overloaded host, and very many goroutines.

The same program and load with `GOMAXPROCS=4` had no pause of 10ms or more:

    $ go run ./plugin/scripts -cpus 4 examples/traces/cpu-gomaxprocs4.txt
    schedsift: examples/traces/cpu-gomaxprocs4.txt
      scheduler: 11 SCHED samples, 0ms to 5045ms, gomaxprocs=4, CPU limit 4
      GC: 1447 cycles, gc 1 to gc 1447, 0.005s to 4.999s

    No findings in the parts that were checked.

This is one run of each, not a benchmark.

### OS threads piling up

Every 20ms a goroutine locks its OS thread with `runtime.LockOSThread` and blocks:

    $ go run ./plugin/scripts examples/traces/threads.txt
    schedsift: examples/traces/threads.txt
      scheduler: 11 SCHED samples, 0ms to 5061ms, gomaxprocs=10

    1 finding

    OS threads piling up: 227 threads for gomaxprocs=10
      threads=227 at 5061ms (line 11), 7 at 0ms, 227 at the end (5061ms)
      still at its highest in the last sample
      Each goroutine blocked in a system call or cgo call, or locked to its thread with runtime.LockOSThread, holds its own OS thread. A goroutine dump shows which goroutines are in a syscall or locked to a thread. The program crashes when it reaches the thread limit (10000 by default, see debug.SetMaxThreads).

    GC not checked: no gc lines. Add gctrace=1 to GODEBUG, or the program ran no GC.

### A heap held at GOMEMLIMIT

A 120 MB cache filled in the first second, run with `GOMEMLIMIT=150MiB`:

    $ go run ./plugin/scripts examples/traces/cache-limit.txt
    schedsift: examples/traces/cache-limit.txt
      scheduler: 11 SCHED samples, 0ms to 5050ms, gomaxprocs=10
      GC: 15 cycles, gc 1 to gc 15, 0.014s to 4.885s

    2 findings

    Heap held at a memory limit: the GC goal stayed within 25% of the live heap
      8 of the last 8 cycles with at least 8 MB live; tightest: gc 8, 120 MB live, 139 MB goal (line 11)
      1.9 GC cycles per second in the second half of the log
      With the default GOGC=100 the goal is about twice the live heap. A goal this close means GOMEMLIMIT is near the live heap or GOGC is set low, so the GC runs far more often. If the live heap keeps growing, GC takes more and more CPU before memory runs out. Raise the limit, or find what holds the memory with a heap profile (inuse_space).

    Live heap grew: median 6 MB in the first quarter of cycles, 120 MB in the last
      gc 1 to gc 15 (0.014s to 4.885s), live heap after the last cycle 120 MB
      level in the last quarter: 120 MB to 120 MB
      Memory still reachable after GC kept growing. That is normal while caches warm up, and a leak if it never levels off. Compare two heap profiles taken some minutes apart (go tool pprof -diff_base) to see what grew.

`examples/traces/grow.txt` is a slow leak (1 MB more every 50ms), reported as "still growing in the last quarter".

### A real program

`gofmt` from the Go 1.27.4 distribution, listing unformatted files under `src/runtime`, `src/net` and `src/crypto`, traced every 50ms. It is a batch job that uses every P it has, so a saturated scheduler is what it should show:

    $ go run ./plugin/scripts examples/traces/gofmt.txt
    schedsift: examples/traces/gofmt.txt
      scheduler: 9 SCHED samples, 0ms to 456ms, gomaxprocs=4
      GC: 45 cycles, gc 1 to gc 45, 0.003s to 0.468s

    2 findings

    CPU saturated: every P busy with goroutines waiting in 7 of 9 samples
      from 50ms to 400ms; most waiting: 275 runnable goroutines for 4 Ps at 111ms (line 17)
      Goroutines were ready to run but waited for a P. That is expected for a batch job using all its CPU; in a server it adds latency to every request. If this was normal load for a server, it needs more CPU or less CPU work: a CPU profile shows where it goes. If the program has a CPU limit, compare gomaxprocs with it using -cpus.

    GC CPU high: 12% of CPU time since the program started went to GC
      gc 45 at 0.468s (line 54); 45 cycles in this log
      The program allocates fast for its heap size. A heap profile (alloc_space) shows where. If memory allows, a higher GOGC or a GOMEMLIMIT with GOGC=off trades memory for less GC work.

### A healthy server stays quiet

The workload serving HTTP to one client every 2ms with `GOMAXPROCS=4`, checked against the limit of 4:

    $ go run ./plugin/scripts -fail -cpus 4 examples/traces/serve.txt
    schedsift: examples/traces/serve.txt
      scheduler: 20 SCHED samples, 0ms to 9612ms, gomaxprocs=4, CPU limit 4
      GC: 4 cycles, gc 1 to gc 4, 2.216s to 9.324s

    No findings in the parts that were checked.

`examples/traces/recovered.txt` is the same server where one handler panicked and `net/http` recovered and logged the traceback. The program kept running, so it is not treated as a crash, and there are no findings.

### Input it won't trust

These files are real output of failed or mixed runs. Each is refused with exit code 2 and nothing on standard output:

    $ go run ./plugin/scripts tests/testdata/bad/go-run.txt 2>&1 | head -n 1
    schedsift: nothing was checked: tests/testdata/bad/go-run.txt: line 3: SCHED time goes from 0ms (line 1) to 0ms, so the log holds more than one process or run. go run and go test trace the go command and compiler too: build the binary and run it alone, or split the log

    $ go run ./plugin/scripts tests/testdata/bad/crash.txt 2>&1 | head -n 1
    schedsift: nothing was checked: tests/testdata/bad/crash.txt: line 55: the program crashed or failed (panic: assignment to entry in nil map). A run that ended this way can't be judged; read the crash first

    $ go run ./plugin/scripts tests/testdata/bad/build-failed.txt 2>&1 | head -n 1
    schedsift: nothing was checked: tests/testdata/bad/build-failed.txt: line 128 is a Go build error, so the program didn't build: ./main.go:4:2: undefined: undefinedCall

    $ go run ./plugin/scripts tests/testdata/bad/cut.txt 2>&1 | head -n 1
    schedsift: nothing was checked: tests/testdata/bad/cut.txt: line 14: SCHED line is malformed or cut off: unexpected "runque"

## Usage

    schedsift [-json] [-fail] [-cpus N] FILE
    schedsift -version

- `FILE` is a saved log, or `-` for standard input. Lines may have a prefix such as a timestamp, as long as a space comes before `SCHED` or `gc`. Other lines are ignored.
- `-cpus N`: the program's CPU limit, such as a Kubernetes `limits.cpu` of `2` or `0.5`. Without it, GOMAXPROCS isn't checked.
- `-fail`: exit 1 when there are findings.
- `-json` (also `--json`): write one JSON object instead of the text report.

Exit codes: 0 done, 1 with `-fail` when there are findings, 2 when the input can't be trusted. `go run` turns every non-zero exit code into 1, so build the tool if you need to tell them apart.

### JSON output

    schedsift -json -fail examples/traces/threads.txt

`header` lists the input and the parts checked. Each item in `findings` has a
`title`, an `evidence` list (including line numbers) and `advice`. Read `notes`
for skipped checks and forced GC cycles. All four lists are arrays, even when
empty (`[]`). The example writes a report and exits 1 because of `-fail`; without
that flag it writes the same report and exits 0. Refused input still exits 2
with a diagnostic on stderr and **nothing** on stdout, not an empty report.

## What it reports

| Finding | When | From |
|---|---|---|
| CPU saturated | In at least 2 samples and a quarter of all samples, `idleprocs=0` and at least as many runnable goroutines waiting (global plus per-P queues) as there are Ps | `schedtrace` |
| GOMAXPROCS above the CPU limit | `gomaxprocs` is higher than the `-cpus` limit rounded up, or 2 if that's higher (the same rule Go 1.25+ uses on Linux) | `schedtrace` and `-cpus` |
| OS threads piling up | `threads` above 2 × gomaxprocs + 20 | `schedtrace` |
| GC CPU high | The last gc line says 10% or more of CPU time since the start went to GC | `gctrace` |
| Heap held at a memory limit | In at least 3 and half of the later cycles with 8 MB or more live, the heap goal was under 1.25 × the live heap (GOGC=100 aims for about 2 ×) | `gctrace` |
| Live heap grew | With 10 or more cycles, the median live heap of the last quarter of cycles is at least twice that of the first quarter and 16 MB more. It says whether it was still growing at the end | `gctrace` |
| Long GC stop-the-world pauses | A stop-the-world phase of 10ms or more | `gctrace` |

It also notes forced GC cycles (`runtime.GC` or `debug.FreeOSMemory`). The thresholds are fixed; `docs/decisions/0003-thresholds.md` explains them. A part with fewer than 3 samples or cycles is reported as not checked. If neither part can be checked, the exit code is 2.

### What it refuses

- An empty file, binary data, or a file with no trace lines (such as `go test` output).
- A trace line that doesn't parse, a file that ends partway through a trace line, and a `scheddetail` block with fewer P lines than `gomaxprocs`.
- `SCHED` times that don't increase or gc numbers that go back: more than one process, as with `go run` or two runs in one file.
- A gap in gc numbers: lines are missing.
- A build failure (`# package` followed by a compiler error).
- A crash at the end of the log: a goroutine traceback (with its `panic:` line), `fatal error:`, a signal, or `exit status N`. A traceback followed by more trace lines is a recovered panic and is not refused.

## Limits

- **One process per file.** It can't separate several processes in one log; it refuses them.
- **The last gc line can be cut off by the runtime itself.** If a program exits while the runtime is printing a gc line, the line is incomplete. `schedsift` can't tell that from a cut file, so it refuses it and says so. Delete the line if the run ended normally.
- **Some endings look normal.** A log cut exactly at the end of a line looks like a shorter run, and a program that exits with an error code without printing anything looks like one that finished. Check how the run ended.
- **Samples are snapshots.** `schedtrace` shows the state once per interval, so short bursts between samples are missed. A lower interval (such as `schedtrace=100`) sees more.
- **It doesn't know the CPU limit** unless you pass `-cpus`, and it doesn't read cgroups or manifests.
- **Thresholds are rules of thumb.** A finding says where to look next (a CPU or heap profile, a goroutine dump), not what the cause is.
- **Not tested** on Windows or macOS, with Go versions other than 1.22.12 and 1.27.4, on logs from a real production service, in Kubernetes, through `go install ...@v0.1.0` (that needs the published repo), or in a live Claude Code session.

## FAQ

**How do I turn on schedtrace and gctrace?** Set `GODEBUG=schedtrace=1000,gctrace=1` in the program's environment. The number is the interval in milliseconds. The lines go to standard error. Add `scheddetail=1` for per-P detail; `schedsift` reads that too.

**Why does my Go program have more threads than GOMAXPROCS?** GOMAXPROCS limits threads running Go code at once. Goroutines in blocking system calls, cgo calls, or locked with `runtime.LockOSThread` each hold another thread.

**Does Go set GOMAXPROCS from the Kubernetes CPU limit?** On Linux, Go 1.25 and later do, if the main module's `go.mod` says `go 1.25` or later and neither `GOMAXPROCS` nor `GODEBUG=containermaxprocs=0` is set. Older versions use the number of CPUs on the node. The example above shows a `go 1.22` module built with Go 1.27 running with `gomaxprocs=10` under a limit of 4.

**Is it safe to run GODEBUG=schedtrace in production?** Each sample takes the scheduler lock briefly and prints one line (with `scheddetail=1`, one line per P, thread and goroutine, which can be large). gctrace prints one line per GC. `schedsift` doesn't measure their cost.

**Does it send my logs anywhere?** No. It reads one file or standard input and prints to the terminal. It has no network code.

**How is this different from stuckgo, gcscope or pprof?** [stuckgo](https://github.com/GillMacedo/stuckgo) reads goroutine dumps. gcscope is a live terminal view of GC cycles. pprof and `go tool trace` need profiles from the running program. `schedsift` reads the plain `GODEBUG` lines you may already have in your logs, after the fact.

## Tested on

- **The example program** in all its modes, captured with `scripts/capture-examples.sh`. The integration tests in `tests/` run it again on every `make test` with `GOMAXPROCS` set, so they don't depend on the machine: a healthy server with `-fail` (exit 0), a recovered handler panic (exit 0), spinning goroutines (CPU saturated), `GOMAXPROCS=8` against `-cpus 2` and `-cpus 8`, locked threads, a growing heap, a `GOMEMLIMIT`, and a crash, `go run` with `GODEBUG`, a build failure with and without `GODEBUG`, and failing `go test` output (all exit 2).
- **A real program:** `gofmt` from Go 1.27.4, as above.
- **Go 1.22.12 and 1.27.4** output, plain, with `scheddetail=1`, and with `kubectl --timestamps` style prefixes added, in `plugin/scripts/testdata/`. All tests pass on Go 1.27.4 and Go 1.22.12 on linux/arm64.
- **Bad input,** each with and without `-fail` and `-cpus`: empty and blank files, random bytes, NUL bytes, gzip data, plain text, JSON, failing `go test` output, one sample, two runs in one file, a gc line dropped from the middle, a missing `scheddetail` P line, impossible numbers, a gc line cut the way a program exit cuts it, crashes, `exit status`, `signal: killed`, a missing file and a directory, and real traces cut at every byte.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/schedsift/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `schedsift` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
