#!/usr/bin/env python3
"""Test the native step deadline bound, the resource sampler, and their workflow contract."""

import io
from contextlib import redirect_stdout
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
import unittest

import native_step as step

ROOT = Path(__file__).resolve().parent.parent
WORKFLOW = ROOT / ".github" / "workflows" / "ci.yml"


def workflow_step(name):
    """Return the text of one workflow step, from its name line to the next step."""
    text = WORKFLOW.read_text(encoding="utf-8")
    match = re.search(rf"^      - name: {re.escape(name)}\n(.*?)(?=^      - name: |\Z)", text, re.M | re.S)
    if not match:
        raise AssertionError(f"The CI workflow has no step named {name!r}.")
    return match.group(1)


class BoundTests(unittest.TestCase):
    def test_budget_is_kept_when_the_step_has_time(self):
        self.assertEqual(step.bounded_timeout(30 * 60, 105 * 60), 30 * 60)

    def test_timeout_is_lowered_so_go_test_returns_before_the_deadline(self):
        remaining = 50 * 60
        timeout = step.bounded_timeout(60 * 60, remaining)
        self.assertLess(timeout, 60 * 60)
        self.assertLessEqual(step.kill_seconds(timeout) + step.RESERVE_SECONDS, remaining)
        self.assertGreater(step.kill_seconds(timeout + 1) + step.RESERVE_SECONDS, remaining)

    def test_kill_time_follows_the_go_command(self):
        self.assertEqual(step.kill_seconds(60), 60 + 60 + 6)
        self.assertEqual(step.kill_seconds(1800), 1800 + 180 + 180)

    def test_result_never_exceeds_the_budget(self):
        for budget in (60, 600, 1800, 3600):
            for remaining in (400, 3000, 6300, 20400):
                try:
                    timeout = step.bounded_timeout(budget, remaining)
                except ValueError:
                    continue
                self.assertLessEqual(timeout, budget)
                self.assertGreaterEqual(timeout, step.MINIMUM_TIMEOUT_SECONDS)

    def test_no_time_left_is_an_error(self):
        for remaining in (-30, 0, 200):
            with self.assertRaisesRegex(ValueError, "not enough"):
                step.bounded_timeout(30 * 60, remaining)

    def test_duration_accepts_go_units_and_rejects_other_text(self):
        self.assertEqual(step.parse_duration("45s"), 45)
        self.assertEqual(step.parse_duration("30m"), 1800)
        self.assertEqual(step.parse_duration("2h"), 7200)
        for text in ("", "0m", "30", "1.5h", "30m5s", "-5m", " 30m"):
            with self.assertRaises(ValueError, msg=text):
                step.parse_duration(text)

    def test_command_prints_a_go_duration_and_fails_without_time(self):
        script = Path(step.__file__)
        ample = subprocess.run([sys.executable, str(script), "timeout", "--budget", "30m", "--deadline", str(int(time.time()) + 6300)],
                               capture_output=True, text=True, check=False)
        self.assertEqual((ample.returncode, ample.stdout), (0, "1800s\n"), ample.stderr)
        late = subprocess.run([sys.executable, str(script), "timeout", "--budget", "30m", "--deadline", str(int(time.time()) + 100)],
                              capture_output=True, text=True, check=False)
        self.assertEqual((late.returncode, late.stdout), (1, ""))
        self.assertIn("not enough", late.stderr)


class Clock:
    def __init__(self):
        self.now = 1000.0

    def __call__(self):
        return self.now

    def sleep(self, seconds):
        self.now += seconds


def record(free, memory, commit):
    return {"time": "2026-12-01T00:00:00Z", "free": {"C:": free}, "memory": memory, "commit": commit,
            "tests": 1, "top": [("go.exe", 100 << 20)]}


class WatchTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.output = self.root / "evidence" / "resources.log"
        self.stop = self.root / "stop"

    def run_watch(self, deadline, samples, take=None):
        clock = Clock()

        def default_take(paths):
            if len(clock_records) == 2:
                self.stop.touch()
            value = samples[len(clock_records)]
            clock_records.append(value)
            return value

        clock_records = []
        with redirect_stdout(io.StringIO()) as console:
            records = step.watch(self.output, self.stop, clock.now + deadline, 60, ["."], take=take or default_take,
                                 clock=clock, sleep=clock.sleep)
        return records, console.getvalue(), clock

    def test_watch_stops_on_the_stop_file_and_writes_a_summary(self):
        samples = [record(9 << 30, 4 << 30, 8 << 30), record(2 << 30, 3 << 30, 1 << 30), record(5 << 30, 1 << 30, 6 << 30)]
        records, console, clock = self.run_watch(3600, samples)
        self.assertEqual(len(records), 3)
        self.assertLess(clock.now, 1000 + 3600)
        lines = self.output.read_text(encoding="utf-8").splitlines()
        self.assertEqual(console.splitlines(), lines)
        self.assertEqual(len(lines), 4)
        self.assertTrue(lines[0].startswith("resources 2026-12-01T00:00:00Z free C:=9.0G memory=4096M commit=8192M tests=1 top=go.exe:100M"))
        self.assertEqual(lines[-1], "resources summary samples=3 lowest-free C:=2.0G lowest-memory=1024M lowest-commit=1024M")

    def test_watch_stops_at_the_deadline(self):
        taken = []

        def take(paths):
            taken.append(paths)
            return record(1 << 30, None, None)

        records, _, clock = self.run_watch(150, [], take=take)
        self.assertEqual(len(records), 3)
        self.assertEqual(clock.now, 1000 + 150)
        summary = self.output.read_text(encoding="utf-8").splitlines()[-1]
        self.assertEqual(summary, "resources summary samples=3 lowest-free C:=1.0G lowest-memory=n/a lowest-commit=n/a")

    def test_real_sample_on_this_host(self):
        line = step.render(step.sample([str(ROOT), tempfile.gettempdir()]))
        self.assertRegex(line, r"^resources \S+Z free \S+=\d+\.\dG")
        self.assertIn(" tests=", line)


class Completed:
    def __init__(self, returncode, stdout="", stderr=""):
        self.returncode, self.stdout, self.stderr = returncode, stdout, stderr


class GoWorkDirectoryTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.env = self.root / "github-env"

    def test_journal_state_reads_the_fsutil_result(self):
        calls = []

        def run(result):
            def call(command, **options):
                calls.append(command)
                return result
            return call

        journal = Completed(0, "Usn Journal ID   : 0x01dd3d5ff90f4844\n")
        none = Completed(1, "Error 1179: The volume change journal is not active.\n")
        denied = Completed(1, "Error:  Access is denied.\n")
        self.assertIs(step.journal_state("D:\\a\\_temp", run=run(journal)), True)
        self.assertIs(step.journal_state("D:\\a\\_temp", run=run(none)), False)
        self.assertIsNone(step.journal_state("D:\\a\\_temp", run=run(denied)))
        self.assertEqual(calls[0], ["fsutil", "usn", "queryjournal", "D:"])

    def test_journal_state_is_unknown_without_a_drive_or_fsutil(self):
        def missing(command, **options):
            raise FileNotFoundError("fsutil")

        self.assertIsNone(step.journal_state("/tmp", run=lambda command, **options: Completed(0)))
        self.assertIsNone(step.journal_state("D:\\a\\_temp", run=missing))

    def test_a_volume_without_a_journal_gets_the_go_work_directory(self):
        with redirect_stdout(io.StringIO()) as console:
            chosen = step.set_go_tmpdir(self.root, self.env, journal=lambda path: False)
        self.assertEqual(chosen, self.root / "go-tmp")
        self.assertTrue(chosen.is_dir())
        self.assertEqual(self.env.read_text(encoding="utf-8"), f"GOTMPDIR={chosen}\n")
        self.assertIn("no change journal", console.getvalue())

    def test_a_journaled_or_unknown_volume_keeps_the_default_and_warns(self):
        for state in (True, None):
            with redirect_stdout(io.StringIO()) as console:
                chosen = step.set_go_tmpdir(self.root, self.env, journal=lambda path, state=state: state)
            self.assertIsNone(chosen)
            self.assertFalse(self.env.exists())
            self.assertFalse((self.root / "go-tmp").exists())
            self.assertTrue(console.getvalue().startswith("::warning::"), console.getvalue())


def workflow_jobs():
    """Return each job of the CI workflow as {name: text}."""
    text = WORKFLOW.read_text(encoding="utf-8")
    body = text[text.index("\njobs:\n"):]
    return {match.group(1): match.group(2) for match in re.finditer(r"^  ([a-z0-9-]+):\n(.*?)(?=^  [a-z0-9-]+:\n|\Z)", body, re.M | re.S)}


class GoWorkDirectoryContractTests(unittest.TestCase):
    STEP = ("      - name: Keep Go work files off the change journal\n"
            "        if: runner.os == 'Windows'\n")
    COMMAND = 'python scripts/native_step.py go-tmpdir --base "$RUNNER_TEMP" --env-file "$GITHUB_ENV"'
    GO = re.compile(r"\bgo (test|mod|build|run|list|vet)\b|app_shards\.py run")

    def test_every_windows_go_job_moves_go_work_files_before_it_runs_go(self):
        jobs = {name: text for name, text in workflow_jobs().items()
                if "windows-" in text and "uses: actions/setup-go@" in text}
        self.assertEqual(sorted(jobs), ["app-test", "recovery-test", "test"])
        for name, text in jobs.items():
            with self.subTest(job=name):
                start = text.find(self.STEP)
                self.assertGreater(start, text.index("uses: actions/setup-go@"))
                self.assertIn(self.COMMAND, text[start:start + 1000])
                self.assertLess(start, self.GO.search(text).start())


class WorkflowContractTests(unittest.TestCase):
    def setUp(self):
        self.step = workflow_step("Run native tests")

    def test_deadline_minutes_match_the_step_limit(self):
        limit = re.search(r"^        timeout-minutes: (.+)$", self.step, re.M)
        minutes = re.search(r"^          STARPORT_NATIVE_STEP_MINUTES: (.+)$", self.step, re.M)
        self.assertIsNotNone(limit)
        self.assertIsNotNone(minutes)
        self.assertEqual(limit.group(1), minutes.group(1))
        self.assertIn("step_deadline=$(( $(date +%s) + STARPORT_NATIVE_STEP_MINUTES * 60 ))", self.step)

    def test_every_group_takes_its_timeout_from_the_deadline(self):
        self.assertIn('timeout=$(python scripts/native_step.py timeout --budget "$budget" --deadline "$step_deadline") || return 1', self.step)
        self.assertIn('go test -json -count=1 -timeout "$timeout"', self.step)
        calls = re.findall(r"^\s*run_native_tests (\S+) (\S+)", self.step, re.M)
        self.assertEqual([group for group, _ in calls], ["storage", "catalog", "app", "remaining"])
        for group, budget in calls:
            step.parse_duration(budget)
        self.assertEqual(re.findall(r"-timeout [0-9]", self.step), [])

    def test_windows_sampler_writes_to_the_evidence_and_stops(self):
        self.assertIn("python scripts/native_step.py watch --output native-catalog/resources.log", self.step)
        self.assertIn("trap 'touch .native-resources-stop; wait \"$watch_pid\" || true", self.step)

    def test_evidence_upload_runs_after_a_failed_or_timed_out_step(self):
        upload = workflow_step("Retain native test evidence")
        self.assertRegex(upload, r"(?m)^        if: always\(\)$")
        self.assertIn("path: native-catalog/", upload)


if __name__ == "__main__":
    unittest.main()
