#!/usr/bin/env python3
"""Wrap a captured text trace in Docker json-file records for test fixtures."""
import json
import sys
from datetime import datetime, timedelta, timezone

# Synthetic timestamps: the log content comes from the actual captured trace.
start = datetime(2026, 12, 17, tzinfo=timezone.utc)
with open(sys.argv[1], encoding="utf-8", newline="") as trace:
    for i, line in enumerate(trace):
        print(json.dumps({
            "log": line,
            "stream": "stderr",
            "time": (start + timedelta(milliseconds=i)).isoformat().replace("+00:00", "Z"),
        }, separators=(",", ":")))
