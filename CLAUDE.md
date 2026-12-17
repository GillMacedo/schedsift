# schedsift

Claude Code skill and Go CLI that reads the `SCHED` and `gc` lines a Go program prints with `GODEBUG=schedtrace=1000,gctrace=1` and reports CPU saturation, GOMAXPROCS above a CPU limit, OS threads piling up, GC CPU cost, a heap held at a memory limit, live heap growth and long stop-the-world pauses.

## Architecture
`plugin/scripts/schedsift.go` holds all the logic in one standard-library file, so `go run` needs no setup. `failedRun` refuses build failures and crashes first, `parse` reads `SCHED` lines (`parseSched`, plain and `scheddetail=1`), `gc` lines (`parseGC`) and checks order and completeness, `analyze` runs `schedFindings` and `gcFindings`, and `report.write` prints. `plugin/skills/reading-go-scheduler-and-gc-traces/SKILL.md` tells Claude when and how to run it. See `docs/architecture.md`.

## Commands
- `make test`: gofmt, vet, unit tests, and integration tests in `tests/`, which build the tool and `examples/workload`, run the workload with `GODEBUG` set, check what the tool reports, and run every `$ ` line in the README and compare its output
- `make lint`: plugin and marketplace validation
- `make demo`: run the examples
- `scripts/capture-examples.sh`: regenerate `examples/traces/` and `tests/testdata/bad/`; `scripts/capture-testdata.sh`: regenerate `plugin/scripts/testdata/` (downloads Go 1.22.12 once)

## Conventions
- Standard library only. The tool reads one file or standard input and writes only to standard output and standard error. No network, no running other programs.
- Input that can't be trusted exits 2 with "nothing was checked" and prints nothing on standard output. Never print "No findings" or exit 0 for such input. Add every new kind of bad input to `TestRefusedInputs`, `TestRefusedFiles` or the integration tests.
- Files in `examples/traces/`, `tests/testdata/bad/` and `plugin/scripts/testdata/` are real output. `examples/README.md` says what made each one. Don't edit them by hand.
- README examples are generated from real output. If output changes, update the README, or `TestReadmeExamples` fails.
- Code must build and pass tests on Go 1.22. Tests must not assume the host's CPU count or architecture: the integration tests set `GOMAXPROCS` themselves.

## Do and don't
- Do say which parts were checked. "No findings" covers that log only.
- Don't claim a root cause. Findings say where to look next.

## Definition of done
`make test` and `make lint` pass, and `ROADMAP.md`, the README and docs are updated when relevant.
