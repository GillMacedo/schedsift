# Roadmap

## Available
- `-json` output for scripts and CI

## Next
- Read Docker's JSON log format (`{"log":"SCHED ...\n"}`) directly
- Split a log with several processes (restarts) into runs instead of refusing it
- Per-window findings for long logs, such as "saturated from 10:02 to 10:07"

## Later
- Read `runtime/metrics` snapshots as a second source
- Use `scheddetail=1` thread and goroutine lines (blocked threads, locked goroutines)
- Test on logs from real production services, on macOS and Windows, and in Kubernetes
