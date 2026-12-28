# Architecture

`schedsift` is one standard-library Go file, `plugin/scripts/schedsift.go`, plus a skill that tells Claude when and how to run it.

## What the runtime prints

With `GODEBUG=schedtrace=N`, the runtime's `sysmon` thread prints one line every N ms:

    SCHED 2052ms: gomaxprocs=10 idleprocs=0 threads=11 spinningthreads=0 needspinning=1 idlethreads=0 runqueue=42 [5 0 4 4 0 3 4 0 4 4]

`runqueue` is the global run queue and the bracketed list holds each P's local run queue. Go 1.27 writes the list with spaces inside the brackets and adds `schedticks=[...]`. With `scheddetail=1`, the line ends with `gcwaiting=... sysmonwait=...` instead of the list, and one line per P (`P0: ... runqsize=N ...`), per M and per G follows.

With `gctrace=1`, every collection prints:

    gc 63 @0.824s 8%: 46+10+1.6 ms clock, 460+0.1/1.2/0+16 ms cpu, 74->93->39 MB, 87 MB goal, 0 MB stacks, 0 MB globals, 10 P

The fields are: cycle number, seconds since start, percent of CPU spent in GC since start, wall time of stop-the-world sweep termination + concurrent mark + stop-the-world mark termination, CPU times, heap at start -> heap at end -> live heap, heap goal, and `(forced)` for `runtime.GC` calls. Go 1.22.12 and 1.27.4 print the same `gc` format.

## Flow

1. **Read.** One file or standard input. Empty, NUL bytes or invalid UTF-8 are refused. Docker json-file records are decoded and their string log fields concatenated in order before any further checks. Mixed or malformed records are refused, as is non-text decoded content.
2. **Failed runs.** `failedRun` looks for a `# import/path` line followed (skipping trace lines) by a compiler error, and, after the last trace line, a goroutine traceback, `fatal error:`, a signal, `exit status N` or `signal: killed`. A traceback with trace lines after it is a recovered panic and is left alone.
3. **Parse.** Every line is matched for `SCHED` or `gc` after an optional prefix that ends in a space. A matching line that doesn't parse completely is refused, as is a file that ends partway through a trace line or inside a `scheddetail` block that lacks P lines. `SCHED` times must increase and `gc` numbers must go up by one, or the log has several processes or missing lines.
4. **Analyze.** At least 3 samples or 3 cycles are needed for a part to be checked; if neither part has enough, the input is refused. `schedFindings` and `gcFindings` apply the rules in the README; `docs/decisions/0003-thresholds.md` gives the reasons.
5. **Report.** A header with what was checked, the findings with line numbers, and notes for parts not checked and forced GCs. Exit 1 with `-fail` when there are findings.

## Why the checks are strict

The tool exists to say whether a program is healthy, so a log it misreads must not come out as "No findings". See `docs/decisions/0002-refuse-untrusted-input.md`.
