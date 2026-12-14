"""Regression checks for final_review.py (#962): run with python3 -m unittest benchmarks/test_final_review.py.

A stub claude on PATH stands in for the reviewer, so no model is called.
"""
import json, os, subprocess, sys, tempfile, unittest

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
    def envelope(result, is_error=False):
        return json.dumps({"type": "result", "is_error": is_error, "result": result})

    def test_valid_verdicts_are_recorded(self):
        for verdict, findings in [("accept", []), ("block", [{"severity": "high", "title": "t"}])]:
            run = self.review(self.envelope(json.dumps({"verdict": verdict, "findings": findings})))
            self.assertEqual(run.returncode, 0, run.stderr)
            with open(self.out) as handle:
                self.assertEqual(json.load(handle)["review"]["verdict"], verdict)

    def test_failed_reviews_record_nothing_and_keep_the_previous_file(self):
        with open(self.out, "w") as handle:
            handle.write("previous")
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
        ]:
            run = self.review(envelope, exit_code)
            self.assertNotEqual(run.returncode, 0, name)
            with open(self.out) as handle:
                self.assertEqual(handle.read(), "previous", name)


if __name__ == "__main__":
    unittest.main()
