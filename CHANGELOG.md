# Changelog

All notable changes are documented here, in [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. This project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-17
### Added
- Reads `GODEBUG=schedtrace` lines (plain and `scheddetail=1`) and `gctrace=1` lines from a saved log or standard input, with or without a prefix such as a timestamp
- Reports CPU saturation, GOMAXPROCS above a `-cpus` limit, OS threads piling up, GC CPU of 10% or more, a heap goal held near the live heap, live heap growth, and GC stop-the-world pauses of 10ms or more
- Refuses empty, binary, cut-off or malformed logs, logs that mix processes, logs with missing gc lines, crashed runs and build failures with exit code 2
- `-fail` exits 1 on findings
- Claude Code plugin with the `reading-go-scheduler-and-gc-traces` skill
