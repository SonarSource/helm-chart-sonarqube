"""The failure collector runs the workflow's shell script with the gh API interface."""
import json
import os
import subprocess
from pathlib import Path

import yaml


REPO_ROOT = Path(__file__).parents[3]
FAKE_GH = """#!/usr/bin/env python3
import json
import sys

args = sys.argv[1:]
assert args.pop(0) == "api", args
with_value = {"--jq", "-q", "--method", "-X", "--header", "-H", "--field", "-F", "--raw-field", "-f"}
without_value = {"--paginate", "--silent", "--slurp", "--include", "-i", "--verbose"}
while args:
    arg = args.pop(0)
    if arg in with_value:
        args.pop(0)
    elif arg.startswith("-") and arg not in without_value:
        sys.stderr.write(f"unknown shorthand flag: '{arg.lstrip('-')}' in {arg}\\n")
        sys.exit(1)
for job in [
    {"name": "Plan", "conclusion": "success"},
    {"name": "Test release/2025.4 sonarqube", "conclusion": "failure"},
    {"name": "Test master sonarqube-dce", "conclusion": "success"},
]:
    print(json.dumps(job, separators=(",", ":")))
"""
FAKE_PRERELEASE = """import argparse
import json
import os
from pathlib import Path

parser = argparse.ArgumentParser()
parser.add_argument("command", choices=["failures"])
parser.add_argument("--jobs", required=True, type=Path)
parser.add_argument("--run-url", required=True)
args = parser.parse_args()
jobs = [json.loads(line) for line in args.jobs.read_text().splitlines()]
failed = [job["name"] for job in jobs if job["conclusion"] == "failure"]
message = "Pre-release tests failed:\\n" + "\\n".join(failed) + "\\n" + args.run_url
with open(os.environ["GITHUB_OUTPUT"], "a") as output:
    output.write("message=" + json.dumps(message) + "\\n")
"""


def test_the_collect_step_of_the_workflow_lists_the_failed_jobs(tmp_path):
    workflow = yaml.safe_load((REPO_ROOT / ".github/workflows/prerelease.yml").read_text())
    step = next(step for step in workflow["jobs"]["failures"]["steps"]
                if step.get("name") == "Name the failed jobs")
    bin_dir = tmp_path / "bin"
    bin_dir.mkdir()
    gh = bin_dir / "gh"
    gh.write_text(FAKE_GH)
    gh.chmod(0o755)
    prerelease = tmp_path / ".github/workflows/scripts/prerelease.py"
    prerelease.parent.mkdir(parents=True)
    prerelease.write_text(FAKE_PRERELEASE)
    output = tmp_path / "github_output"
    run_url = "https://github.com/o/r/actions/runs/1"
    env = {**os.environ, "PATH": f"{bin_dir}{os.pathsep}{os.environ['PATH']}",
           "GH_TOKEN": "dummy", "RUN_URL": run_url, "GITHUB_REPOSITORY": "o/r",
           "GITHUB_RUN_ID": "1", "GITHUB_RUN_ATTEMPT": "1", "RUNNER_TEMP": str(tmp_path),
           "GITHUB_OUTPUT": str(output)}

    result = subprocess.run(["bash", "-e"], input=step["run"], cwd=tmp_path, env=env,
                            capture_output=True, text=True)

    assert result.returncode == 0, result.stderr
    message = json.loads(output.read_text().split("=", 1)[1])
    assert message == f"Pre-release tests failed:\nTest release/2025.4 sonarqube\n{run_url}"
