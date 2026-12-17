# 0002: Refuse input that can't be trusted

**Decision:** empty or binary input, malformed or cut trace lines, logs that mix processes, gaps in gc numbers, crashes at the end of the log, build failures, and logs with too few samples all exit 2 with "nothing was checked" and nothing on standard output.

**Why:** the easy way to misuse a tool like this is to feed it the wrong log and read "No findings" as "healthy". Real examples found while building it: `GODEBUG` on `go run` traces the go command and every compiler process into the same stream; the build cache replays traced compiler output later; a program that exits during a collection leaves a half-written gc line; a crashed program's trace looks normal until it stops.

**Cost:** a log whose last gc line was cut by a normal exit is refused, and the user has to delete that line. A traceback followed by more trace lines is treated as a recovered panic, as `net/http` produces, and not refused.
