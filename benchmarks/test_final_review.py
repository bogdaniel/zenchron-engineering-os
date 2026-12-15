"""Regression checks for final_review.py (#962): run with python3 -m unittest benchmarks/test_final_review.py.

A stub claude on PATH stands in for the reviewer, so no model is called.
"""
import json, os, runpy, shutil, subprocess, sys, tempfile, unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPT = os.path.join(HERE, "final_review.py")


def git(*args, cwd):
    subprocess.run(["git", *args], cwd=cwd, check=True, capture_output=True)


class FinalReviewTest(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        root = self.dir.name
        self.repo = os.path.join(root, "repo")
        os.mkdir(self.repo)
        git("init", "-q", "-b", "main", cwd=self.repo)
        with open(os.path.join(self.repo, "f"), "w") as handle:
            handle.write("x\n")
        git("add", ".", cwd=self.repo)
        git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "c", cwd=self.repo)
        self.commit = subprocess.run(["git", "rev-parse", "HEAD"], cwd=self.repo, check=True,
                                     capture_output=True, text=True).stdout.strip()
        self.bin = os.path.join(root, "bin")
        os.mkdir(self.bin)
        self.out = os.path.join(root, "out.json")

    def tearDown(self):
        self.dir.cleanup()

    def review(self, envelope, exit_code=0):
        stub = os.path.join(self.bin, "claude")
        with open(stub, "w") as handle:
            handle.write("#!/bin/sh\ncat <<'EOF'\n%s\nEOF\nexit %d\n" % (envelope, exit_code))
        os.chmod(stub, 0o755)
        env = dict(os.environ, PATH=self.bin + os.pathsep + os.environ["PATH"])
        return subprocess.run([sys.executable, SCRIPT, "small-fix", "direct", "1", self.repo, self.commit,
                               self.commit, self.out], env=env, capture_output=True, text=True)

    @staticmethod
    def envelope(result, is_error=False, **fields):
        return json.dumps({"type": "result", "subtype": "success", "is_error": is_error, "result": result, **fields})

    def recorded(self):
        with open(self.out) as handle:
            return json.load(handle)

    def test_valid_verdicts_are_recorded(self):
        for verdict, findings in [("accept", []), ("accept", [{"severity": "low", "title": "t"}]),
                                  ("block", [{"severity": "high", "title": "t"}]),
                                  ("block", [{"severity": "medium", "title": "t"}, {"severity": "low", "title": "u"}])]:
            run = self.review(self.envelope(json.dumps({"verdict": verdict, "findings": findings})))
            self.assertEqual(run.returncode, 0, run.stderr)
            record = self.recorded()
            self.assertEqual(record["outcome"], "reviewed")
            self.assertEqual(record["review"]["verdict"], verdict)

    # The prompt asks for block exactly when a high or medium finding exists.
    def test_verdicts_that_contradict_their_findings_are_refused(self):
        for verdict, findings in [("accept", [{"severity": "high", "title": "t"}]),
                                  ("accept", [{"severity": "medium", "title": "t"}]),
                                  ("block", []), ("block", [{"severity": "low", "title": "t"}])]:
            run = self.review(self.envelope(json.dumps({"verdict": verdict, "findings": findings})))
            self.assertNotEqual(run.returncode, 0, (verdict, findings))
            self.assertNotIn("review", self.recorded(), (verdict, findings))

    # A failed re-review must not leave an earlier acceptance at the output path: the file records this attempt.
    def test_failed_reviews_replace_the_previous_review_with_the_failure(self):
        accept = json.dumps({"verdict": "accept", "findings": []})
        for name, envelope, exit_code in [
            ("nonzero exit", self.envelope(accept, is_error=True), 1),
            ("error envelope", self.envelope(accept, is_error=True), 0),
            ("nonzero exit, clean envelope", self.envelope(accept), 1),
            ("incomplete result", self.envelope("I ran out of turns"), 0),
            ("unknown verdict", self.envelope(json.dumps({"verdict": "maybe", "findings": []})), 0),
            ("findings not a list", self.envelope(json.dumps({"verdict": "accept", "findings": "none"})), 0),
            ("bad severity", self.envelope(json.dumps({"verdict": "block", "findings": [{"severity": "huge"}]})), 0),
            ("not json", "garbage", 0),
            ("prose around the verdict", self.envelope("Looks fine. " + accept), 0),
            ("envelope without subtype", json.dumps({"type": "result", "is_error": False, "result": accept}), 0),
            ("envelope of another type", self.envelope(accept, type="assistant"), 0),
            ("error subtype", self.envelope(accept, subtype="error_max_turns"), 0),
            ("result not text", self.envelope({"verdict": "accept", "findings": []}), 0),
        ]:
            first = self.review(self.envelope(accept))
            self.assertEqual(first.returncode, 0, first.stderr)
            run = self.review(envelope, exit_code)
            self.assertNotEqual(run.returncode, 0, name)
            record = self.recorded()
            self.assertEqual(record["outcome"], "failed", name)
            self.assertNotIn("review", record, name)
            self.assertTrue(record["error"], name)

    def review_case(self, case):
        env = dict(os.environ, PATH=self.bin + os.pathsep + os.environ["PATH"])
        return subprocess.run([sys.executable, SCRIPT, case, "direct", "1", self.repo, self.commit, self.commit,
                               self.out], env=env, capture_output=True, text=True)

    # A setup failure (here an unreadable case) is this attempt's failure: the earlier verdict leaves the output path
    # and is kept beside it as a previous attempt.
    def test_setup_failure_replaces_the_previous_review_and_keeps_it_aside(self):
        accept = json.dumps({"verdict": "accept", "findings": []})
        first = self.review(self.envelope(accept))
        self.assertEqual(first.returncode, 0, first.stderr)
        run = self.review_case("no-such-case")
        self.assertNotEqual(run.returncode, 0)
        record = self.recorded()
        self.assertEqual(record["outcome"], "failed")
        self.assertNotIn("review", record)
        self.assertTrue(record["error"])
        with open(self.out + ".1.previous") as handle:
            self.assertEqual(json.load(handle)["review"]["verdict"], "accept")

    # Every earlier attempt is kept, in order, whatever the next attempt's outcome.
    def test_reviewer_failure_keeps_every_previous_attempt(self):
        accept = json.dumps({"verdict": "accept", "findings": []})
        self.assertEqual(self.review(self.envelope(accept)).returncode, 0)
        self.assertNotEqual(self.review("garbage").returncode, 0)
        self.assertNotEqual(self.review("garbage").returncode, 0)
        self.assertEqual(self.recorded()["outcome"], "failed")
        outcomes = []
        for index in (1, 2):
            with open("%s.%d.previous" % (self.out, index)) as handle:
                outcomes.append(json.load(handle)["outcome"])
        self.assertEqual(outcomes, ["reviewed", "failed"])

    # The reviewer's timeout is this attempt's failure, not a crash that leaves the earlier verdict at the output path.
    def test_reviewer_timeout_is_recorded_as_failed(self):
        self.assertEqual(self.review(self.envelope(json.dumps({"verdict": "accept", "findings": []}))).returncode, 0)
        real_run = subprocess.run

        def run(command, *args, **kwargs):
            if command[0] == "claude":
                raise subprocess.TimeoutExpired(command, 1800)
            return real_run(command, *args, **kwargs)

        argv = [SCRIPT, "small-fix", "direct", "1", self.repo, self.commit, self.commit, self.out]
        with mock.patch("subprocess.run", side_effect=run), mock.patch.object(sys, "argv", argv):
            with self.assertRaises(SystemExit) as exited:
                runpy.run_path(SCRIPT, run_name="__main__")
        self.assertTrue(exited.exception.code)
        record = self.recorded()
        self.assertEqual(record["outcome"], "failed")
        self.assertNotIn("review", record)
        self.assertIn("timed out", record["error"])

    # A missing claude binary is this attempt's failure too.
    def test_missing_reviewer_is_recorded_as_failed(self):
        self.assertEqual(self.review(self.envelope(json.dumps({"verdict": "accept", "findings": []}))).returncode, 0)
        only_git = os.path.join(self.dir.name, "only-git")
        os.mkdir(only_git)
        os.symlink(shutil.which("git"), os.path.join(only_git, "git"))
        run = subprocess.run([sys.executable, SCRIPT, "small-fix", "direct", "1", self.repo, self.commit, self.commit,
                              self.out], env=dict(os.environ, PATH=only_git), capture_output=True, text=True)
        self.assertNotEqual(run.returncode, 0)
        record = self.recorded()
        self.assertEqual(record["outcome"], "failed")
        self.assertNotIn("review", record)
        self.assertIn("claude", record["error"])


if __name__ == "__main__":
    unittest.main()
