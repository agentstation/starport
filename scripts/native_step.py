#!/usr/bin/env python3
"""Bound the native test step by its deadline and record runner resources.

Stalled Windows jobs left no log, and the always() evidence upload did not
run, so the runner agent stopped. A Go test timeout dump and the live console
are then the only evidence. This module owns both: a go test -timeout that the
step deadline bounds, and a sample of disk, memory, and processes once each
interval. It also keeps Go work files off a volume with a change journal, where
a Windows test binary can stall before it starts.
"""

import argparse
import csv
import io
import ntpath
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time

# Time that the step keeps after go test returns, for the failure output.
RESERVE_SECONDS = 120
MINIMUM_TIMEOUT_SECONDS = 60
DURATION = re.compile(r"([1-9][0-9]*)([smh])")
UNITS = {"s": 1, "m": 60, "h": 3600}


def parse_duration(text):
    match = DURATION.fullmatch(text)
    if not match:
        raise ValueError(f"Invalid test budget {text!r}: use a whole number of s, m, or h.")
    return int(match.group(1)) * UNITS[match.group(2)]


def kill_seconds(timeout):
    """Return the latest time at which go test returns for a test timeout.

    The go command (cmd/go/internal/test) kills a test binary at the timeout
    plus one minute or plus a tenth, whichever is longer. It then waits up to
    a tenth of the timeout, at least five seconds, for the output to close.
    """
    tenth = timeout / 10
    return timeout + max(60, tenth) + max(5, tenth)


def bounded_timeout(budget, remaining):
    """Return the largest timeout up to budget that ends inside remaining seconds."""
    low, high = 0, budget
    while low < high:
        middle = (low + high + 1) // 2
        if kill_seconds(middle) + RESERVE_SECONDS <= remaining:
            low = middle
        else:
            high = middle - 1
    if low < MINIMUM_TIMEOUT_SECONDS:
        raise ValueError(f"The step deadline leaves {max(0, int(remaining))} s, which is not enough for a test group.")
    return low


def free_space(paths):
    result = {}
    for path in paths:
        label = os.path.splitdrive(os.path.abspath(path))[0] or path
        if label not in result:
            result[label] = shutil.disk_usage(path).free
    return result


def memory():
    """Return available physical memory and available commit in bytes, or None."""
    if sys.platform == "win32":
        import ctypes

        class Status(ctypes.Structure):
            _fields_ = [("length", ctypes.c_ulong), ("load", ctypes.c_ulong),
                        ("total_physical", ctypes.c_ulonglong), ("available_physical", ctypes.c_ulonglong),
                        ("total_commit", ctypes.c_ulonglong), ("available_commit", ctypes.c_ulonglong),
                        ("total_virtual", ctypes.c_ulonglong), ("available_virtual", ctypes.c_ulonglong),
                        ("available_extended", ctypes.c_ulonglong)]

        status = Status(length=ctypes.sizeof(Status))
        if not ctypes.windll.kernel32.GlobalMemoryStatusEx(ctypes.byref(status)):
            raise OSError("GlobalMemoryStatusEx failed")
        return status.available_physical, status.available_commit
    if hasattr(os, "sysconf") and "SC_AVPHYS_PAGES" in os.sysconf_names:
        return os.sysconf("SC_AVPHYS_PAGES") * os.sysconf("SC_PAGE_SIZE"), None
    return None, None


def processes():
    """Return (name, resident bytes) for each process."""
    if sys.platform == "win32":
        output = subprocess.run(["tasklist", "/fo", "csv", "/nh"], capture_output=True, text=True, timeout=30, check=True).stdout
        rows = []
        for row in csv.reader(io.StringIO(output)):
            if len(row) >= 5:
                digits = re.sub(r"[^0-9]", "", row[4])
                rows.append((row[0], int(digits or 0) * 1024))
        return rows
    output = subprocess.run(["ps", "-axo", "rss=,comm="], capture_output=True, text=True, timeout=30, check=True).stdout
    rows = []
    for line in output.splitlines():
        size, _, name = line.strip().partition(" ")
        if size.isdigit():
            rows.append((os.path.basename(name.strip()), int(size) * 1024))
    return rows


def probe(name, function):
    try:
        return function()
    except Exception as error:  # A failed probe must not stop the sampler.
        print(f"resources probe {name} failed: {error}", file=sys.stderr, flush=True)
        return None


def sample(paths):
    """Return one sample as a dictionary. A failed probe leaves its field None."""
    found = probe("processes", processes)
    physical, commit = probe("memory", memory) or (None, None)
    return {
        "time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "free": probe("disk", lambda: free_space(paths)),
        "memory": physical,
        "commit": commit,
        "tests": None if found is None else sum(1 for name, _ in found if re.search(r"\.test(\.exe)?$", name)),
        "top": None if found is None else sorted(found, key=lambda row: -row[1])[:5],
    }


def journal_state(path, run=subprocess.run):
    """Return True when the volume of path has an NTFS change journal, False when it has none, or None when unknown."""
    drive = ntpath.splitdrive(path)[0]
    if not drive:
        return None
    try:
        result = run(["fsutil", "usn", "queryjournal", drive], capture_output=True, text=True, timeout=30, check=False)
    except (OSError, subprocess.SubprocessError):
        return None
    if result.returncode == 0:
        return True
    # Error 1179 is ERROR_JOURNAL_NOT_ACTIVE.
    if "1179" in f"{result.stdout}{result.stderr}":
        return False
    return None


def set_go_tmpdir(base, env_file, journal=journal_state):
    """Put go command work files under base when its volume has no change journal.

    On Windows runners, CreateProcess for a test binary that the go command has
    just rewritten can deadlock with the lazy writer when the volume keeps an
    NTFS change journal (golang/go#81368). The test binary then never starts,
    and the step stalls until its limit. The default work directory is under
    %TEMP% on C:, which keeps a journal. Return the directory, or None when the
    base volume keeps a journal or the state is unknown.
    """
    state = journal(str(base))
    if state is not False:
        reason = "keeps a change journal" if state else "has an unknown change journal state"
        print(f"::warning::The volume of {base} {reason}, so Go work files stay in the default directory. "
              "A Windows test binary can then stall before it starts (golang/go#81368).", flush=True)
        return None
    directory = Path(base) / "go-tmp"
    directory.mkdir(parents=True, exist_ok=True)
    with Path(env_file).open("a", encoding="utf-8") as stream:
        stream.write(f"GOTMPDIR={directory}\n")
    print(f"GOTMPDIR={directory}: the volume has no change journal.", flush=True)
    return directory


def mebibytes(value):
    return "n/a" if value is None else f"{value // (1 << 20)}M"


def render(record):
    free = "n/a" if record["free"] is None else " ".join(f"{label}={value / (1 << 30):.1f}G" for label, value in record["free"].items())
    top = "n/a" if record["top"] is None else ",".join(f"{name}:{mebibytes(size)}" for name, size in record["top"])
    tests = "n/a" if record["tests"] is None else record["tests"]
    return (f"resources {record['time']} free {free} memory={mebibytes(record['memory'])} "
            f"commit={mebibytes(record['commit'])} tests={tests} top={top}")


def summary(records):
    lowest = {}
    for record in records:
        for label, value in (record["free"] or {}).items():
            lowest[label] = min(value, lowest.get(label, value))
    memories = [r["memory"] for r in records if r["memory"] is not None]
    commits = [r["commit"] for r in records if r["commit"] is not None]
    free = " ".join(f"{label}={value / (1 << 30):.1f}G" for label, value in lowest.items()) or "n/a"
    return (f"resources summary samples={len(records)} lowest-free {free} "
            f"lowest-memory={mebibytes(min(memories, default=None))} lowest-commit={mebibytes(min(commits, default=None))}")


def watch(output, stop, deadline, interval, paths, take=sample, clock=time.time, sleep=time.sleep):
    """Write one sample per interval to stdout and output until stop exists or the deadline passes."""
    records = []
    output.parent.mkdir(parents=True, exist_ok=True)
    with output.open("a", encoding="utf-8") as stream:
        def emit(line):
            print(line, flush=True)
            stream.write(line + "\n")
            stream.flush()

        while not stop.exists() and clock() < deadline:
            record = take(paths)
            records.append(record)
            emit(render(record))
            wake = clock() + interval
            while not stop.exists() and clock() < min(wake, deadline):
                sleep(1)
        emit(summary(records))
    return records


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    commands = parser.add_subparsers(dest="command", required=True)
    bound = commands.add_parser("timeout", help="print a go test -timeout that ends before the step deadline")
    bound.add_argument("--budget", required=True, help="the group budget, such as 30m")
    bound.add_argument("--deadline", required=True, type=int, help="the step deadline in Unix seconds")
    sampler = commands.add_parser("watch", help="sample runner resources until the stop file exists")
    sampler.add_argument("--output", required=True, type=Path)
    sampler.add_argument("--stop", required=True, type=Path)
    sampler.add_argument("--deadline", required=True, type=int, help="the step deadline in Unix seconds")
    sampler.add_argument("--interval", type=int, default=60)
    work = commands.add_parser("go-tmpdir", help="set GOTMPDIR under a base directory whose volume has no change journal")
    work.add_argument("--base", required=True, type=Path)
    work.add_argument("--env-file", required=True, type=Path, help="the file that receives GOTMPDIR, such as $GITHUB_ENV")
    args = parser.parse_args(argv)
    if args.command == "go-tmpdir":
        set_go_tmpdir(args.base, args.env_file)
        return 0
    if args.command == "timeout":
        try:
            print(f"{bounded_timeout(parse_duration(args.budget), args.deadline - time.time())}s")
        except ValueError as error:
            print(error, file=sys.stderr)
            return 1
        return 0
    watch(args.output, args.stop, args.deadline, args.interval, [os.getcwd(), tempfile.gettempdir()])
    return 0


if __name__ == "__main__":
    sys.exit(main())
