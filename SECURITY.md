# Security

Report vulnerabilities through [GitHub's private vulnerability reporting](https://github.com/GillMacedo/schedsift/security/advisories/new), not in a public issue.

`schedsift` reads one file or standard input and prints a report. It doesn't run programs, use the network or write files. Logs can hold private data; the report quotes only trace numbers and, for refused input, the start of one log line. A wrong finding is a normal bug. A case where the tool reads, runs or sends something you didn't ask for is a security issue, so report that privately.
