# schedsift plugin

This plugin adds the `reading-go-scheduler-and-gc-traces` skill to Claude Code. When a Go program is slow, throttled, or using too much memory, Claude asks for (or reads) the output of the program run with `GODEBUG=schedtrace=1000,gctrace=1` and runs the bundled `scripts/schedsift.go` with `go run`. It reports CPU saturation, GOMAXPROCS above a CPU limit, OS threads piling up, GC CPU cost, a heap held at a memory limit, live heap growth and long stop-the-world pauses, and refuses logs it can't trust. It needs Go 1.22 or newer. See the repository README for examples and limits.

Install it with `claude plugin marketplace add GillMacedo/schedsift` and then `claude plugin install schedsift@schedsift-marketplace`.
