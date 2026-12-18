# 0003: Fixed thresholds

**Decision:** the rules use fixed numbers, set at the top of `schedsift.go`:

- **CPU saturated:** `idleprocs=0` and at least gomaxprocs runnable goroutines waiting, in at least 2 samples and 25% of samples. One busy sample is normal; a queue as long as the number of Ps in a quarter of samples means goroutines wait a full scheduling round regularly.
- **GOMAXPROCS above the limit:** above the limit rounded up, with a minimum of 2. This matches the Go runtime's own rule for cgroup limits (`defaultGOMAXPROCS` in `runtime/cgroup_linux.go`), so a Go 1.25+ program left at its default is never reported.
- **Threads:** more than 2 × gomaxprocs + 20. A healthy program has about gomaxprocs threads plus a few for `sysmon`, idle and template threads.
- **GC CPU:** 10% or more since start. The runtime aims for 25% during a mark phase, so 10% over a whole run means GC runs much of the time.
- **Memory limit:** goal under 1.25 × live heap in at least 3 and half of the second-half cycles with 8 MB or more live. With `GOGC=100` the goal is about 2 ×; under 8 MB, whole-MB rounding hides the ratio.
- **Growth:** median live heap of the last quarter of cycles at least 2 × that of the first quarter and 16 MB more, with at least 10 cycles.
- **Pauses:** a stop-the-world phase of 10 ms or more. Typical phases are well under 1 ms.
- **Slow samples:** a median gap of 5000 ms or more between SCHED samples adds a note (not a finding) that short CPU bursts between samples can be missed. The recommended interval is 1000 ms, so five times that means whole bursts fit between samples.

**Why:** flags for each threshold would make the skill harder to use and the results harder to compare. These were checked against the real traces in `examples/traces/`: each mode triggers its finding and the healthy server triggers none.

**Cost:** a program near a threshold may flip between runs. The README says findings point to where to look, not to a cause.
