# 0001: One standard-library Go file, run as a skill

**Decision:** all logic lives in `plugin/scripts/schedsift.go`, with no dependencies, and Claude runs it with `go run` from a skill. It isn't an MCP server.

**Why:** anyone reading Go runtime traces has Go. `go run` needs no install step, and the same file works as a CLI in CI. An agent only needs to run one command on a file and read text, which a skill covers.

**Cost:** the file is long. Splitting it into packages would make `go run` of a single path harder.
