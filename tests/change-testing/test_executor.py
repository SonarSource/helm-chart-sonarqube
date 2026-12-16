"""The trusted boundary of the change-testing workflow: what is collected, what the agent may ask for, and
what is published."""
import importlib.util
import io
import json
import subprocess
import threading
import time
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

import pytest

HARNESS = Path(__file__).parents[2] / ".github" / "change-testing"
spec = importlib.util.spec_from_file_location("change_testing", HARNESS / "executor.py")
ct = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ct)

CATALOG = ct.load_catalog(HARNESS / "environments.json")
OLD_RELEASE = "sonarqube-2026.5.1000-sonarqube-dce-2026.5.1000"


def commit(repo, path, text, message):
    target = repo / path
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(text)
    subprocess.run(["git", "add", "-A"], cwd=repo, check=True)
    subprocess.run(["git", "commit", "-qm", message], cwd=repo, check=True)
    return subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()


def git(repo, *args):
    subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True)


def done(stdout="", returncode=0, stderr=""):
    return subprocess.CompletedProcess([], returncode, stdout, stderr)


@pytest.fixture
def repo(tmp_path, monkeypatch):
    git(tmp_path, "init", "-q", "-b", "master")
    git(tmp_path, "config", "user.email", "t@example.com")
    git(tmp_path, "config", "user.name", "t")
    commit(tmp_path, "README.md", "start\n", "start")
    git(tmp_path, "tag", OLD_RELEASE)
    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr(ct, "TRUSTED", tmp_path / "state")
    monkeypatch.setattr(ct, "STATE", tmp_path / "state/state.json")
    monkeypatch.setattr(ct, "ACTIONS_LOG", tmp_path / "state/actions.jsonl")
    monkeypatch.setattr(ct, "SECRETS", tmp_path / "secrets.json")
    monkeypatch.setattr(ct, "HARNESS", HARNESS)
    monkeypatch.setattr(ct, "CATALOG", HARNESS / "environments.json")
    monkeypatch.delenv("GITHUB_OUTPUT", raising=False)
    monkeypatch.delenv("GITHUB_STEP_SUMMARY", raising=False)
    return tmp_path


def no_fetch(_url):
    raise urllib.error.URLError("offline")


# ---- collect ------------------------------------------------------------------------------------

def test_collect_keeps_chart_changes_with_their_areas(repo):
    chart = commit(repo, "charts/sonarqube/templates/sonarqube-sts.yaml", "a\n", "SONAR-1 Grace period")
    commit(repo, "tests/unit-test/x_test.go", "t\n", "tests only")
    commit(repo, "google-cloud-marketplace-k8s-app/Dockerfile", "d\n", "marketplace only")
    policy = commit(repo, "charts/sonarqube-dce/templates/networkpolicy.yaml", "n\n", "SONAR-2 Policies")
    context = ct.collect(CATALOG, OLD_RELEASE, "HEAD", fetch=no_fetch)
    assert [c["sha"] for c in context["commits"]] == [chart, policy]
    assert context["commits"][0]["areas"] == ["sonarqube-chart"]
    assert context["commits"][1]["areas"] == ["sonarqube-dce-chart", "networking"]
    assert len(context["excluded_commits"]) == 2


def test_a_mixed_commit_keeps_only_its_chart_files(repo):
    (repo / "charts/sonarqube").mkdir(parents=True)
    (repo / "charts/sonarqube/values.yaml").write_text("x: 1\n")
    (repo / ".github/workflows").mkdir(parents=True)
    (repo / ".github/workflows/ci.yml").write_text("on: push\n")
    git(repo, "add", "-A")
    git(repo, "commit", "-qm", "SONAR-4 Chart and CI")
    files = ct.collect(CATALOG, OLD_RELEASE, "HEAD", fetch=no_fetch)["commits"][0]["files"]
    assert files == ["A\tcharts/sonarqube/values.yaml"]


def test_security_fixes_are_excluded_by_their_message_with_a_neutral_reason(repo):
    commit(repo, "charts/sonarqube/values.yaml", "x\n", "SONAR-33343 Fix SSF-1718")
    context = ct.collect(CATALOG, OLD_RELEASE, "HEAD", fetch=no_fetch)
    assert context["commits"] == []
    assert context["excluded_commits"][0]["reason"] == ct.NEUTRAL_REASON


def test_the_cycle_starts_at_the_fork_of_the_newest_release_and_users_upgrade_from_it(repo):
    fork = commit(repo, "charts/sonarqube/Chart.yaml", "version: 1\n", "start of the 2026.6 cycle")
    git(repo, "checkout", "-q", "-b", "release/2026.5")
    time.sleep(1)  # lightweight tags are dated by their commit
    commit(repo, "charts/sonarqube/Chart.yaml", "version: 1.1\n", "patch release")
    git(repo, "tag", "sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008")
    git(repo, "checkout", "-q", "master")
    commit(repo, "charts/sonarqube/values.yaml", "x\n", "SONAR-3 A change of the cycle")
    base, reason, release = ct.resolve_base(CATALOG, "HEAD")
    assert base == fork
    assert release == "sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008"
    assert "fork point" in reason


@pytest.mark.parametrize("ref", ["--output=/tmp/x", "-n", "a..b", "", "x y", None])
def test_refs_that_git_could_read_as_options_are_refused(ref):
    with pytest.raises(SystemExit):
        ct.safe_ref(ref)


def test_only_public_tickets_are_read_without_credentials(repo):
    commit(repo, "charts/sonarqube/values.yaml", "x\n", "SONAR-7 Change, see SPE-9")
    asked = []

    def fetch(url):
        asked.append(url)
        return json.dumps({"fields": {"summary": "Change it", "issuetype": {"name": "Task"}, "description": {
            "type": "doc", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Why."}]}]}}})
    ticket = ct.collect(CATALOG, OLD_RELEASE, "HEAD", fetch=fetch)["commits"][0]["tickets"][0]
    assert len(asked) == 1
    assert "/issue/SONAR-7?" in asked[0]
    assert ticket == {"key": "SONAR-7", "type": "Task", "summary": "Change it", "description": "Why."}


def test_collect_stays_under_the_prompt_limit(repo):
    commit(repo, "charts/sonarqube/big.txt", "x" * 50000 + "\n", "big")
    catalog = {**CATALOG, "limits": {**CATALOG["limits"], "max_context_bytes": 10000}}
    context = ct.collect(catalog, OLD_RELEASE, "HEAD", fetch=no_fetch)
    assert len(json.dumps(context).encode()) <= 10000
    assert context["commits"][0]["diff_truncated"]


def test_cmd_collect_writes_the_context_and_the_outputs(repo, monkeypatch, capsys):
    commit(repo, "charts/sonarqube/values.yaml", "x\n", "SONAR-5 A change")
    monkeypatch.setattr(ct, "http_get", no_fetch)
    ct.cmd_collect(type("Args", (), {"base": OLD_RELEASE, "head": "HEAD"})())
    context = ct.read_json(ct.CONTEXT)
    assert context["mode"] == "changes"
    assert context["release"] == OLD_RELEASE
    assert "mode=changes" in capsys.readouterr().out


def test_regression_mode_tests_the_areas_tested_least_recently():
    history = {"runs": [{"date": "2026-12-01", "areas": ["sonarqube-chart"]},
                        {"date": "2026-12-05", "areas": ["networking"]}]}
    assert ct.pick_regression_areas(CATALOG, history, 2) == ["monitoring", "sonarqube-dce-chart"]


def test_history_is_read_only_from_this_repository_default_branch_runs(monkeypatch):
    archive = io.BytesIO()
    with zipfile.ZipFile(archive, "w") as zipped:
        zipped.writestr(ct.HISTORY, json.dumps({"runs": [{"date": "d", "bugs": [{"id": "b"}]}]}))
    runs = [{"id": 1, "head_branch": "master", "event": "pull_request", "repository": {"id": 9}, "head_repository": {"id": 9}},
            {"id": 2, "head_branch": "master", "event": "workflow_dispatch", "repository": {"id": 9},
             "head_repository": {"id": 666}},  # a fork's branch called master
            {"id": 3, "head_branch": "master", "event": "workflow_dispatch", "repository": {"id": 9},
             "head_repository": {"id": 9}}]
    asked = []

    def api(_repository, _token, path):
        asked.append(path)
        return {"workflow_runs": runs} if "/workflows/" in path else {"artifacts": [{"id": 30, "expired": False}]}
    monkeypatch.setattr(ct, "github_api", api)
    history = ct.load_history("o/r", "token", fetch_zip=lambda a: archive.getvalue(), branch="master")
    assert history["runs"][0]["bugs"] == [{"id": "b"}]
    assert asked[1] == "/actions/runs/3/artifacts?name=change-testing-history"


def test_the_temporary_file_is_never_a_planted_name(repo):
    target = repo / "executor.py"
    target.write_text("trusted")
    (repo / ct.WORK).mkdir(parents=True)
    for pid in range(1, 64):
        (repo / ct.WORK / f".credentials.json.{pid}.tmp").symlink_to(target)
    ct.write_atomic(ct.CREDENTIALS, "{}")
    assert target.read_text() == "trusted"
    assert oct((repo / ct.CREDENTIALS).stat().st_mode & 0o777) == "0o640"


def test_no_history_without_a_token_or_when_it_cannot_be_read(monkeypatch):
    def offline(*_):
        raise urllib.error.URLError("offline")
    monkeypatch.setattr(ct, "github_api", offline)
    assert ct.load_history("o/r", "token", branch="") == {"runs": []}
    assert ct.load_history("o/r", "token", branch="master") == {"runs": []}


# ---- values and instances -----------------------------------------------------------------------

def test_values_are_allowlisted_keys_within_their_type():
    values = {"terminationGracePeriodSeconds": 120, "networkPolicy.enabled": True, "sonarqubeFolder": "",
              "initContainers.resources.limits.memory": "256Mi"}
    assert ct.check_values(CATALOG, "sonarqube", values) == values


@pytest.mark.parametrize("values, message", [
    ({"extraVolumes": [{"name": "host", "hostPath": {"path": "/"}}]}, "not allowlisted"),
    ({"securityContext.privileged": True}, "not allowlisted"),
    ({"terminationGracePeriodSeconds": 99999}, "must be"),
    ({"terminationGracePeriodSeconds": True}, "must be"),
    ({"networkPolicy.enabled": "yes"}, "must be"),
    ({"sonarqubeFolder": "/etc"}, "must be"),
    ({"initContainers.resources.limits.memory": "1Gi; rm -rf /"}, "must be"),
    ("terminationGracePeriodSeconds=1", "must be an object"),
])
def test_values_outside_the_allowlist_are_refused(values, message):
    with pytest.raises(ct.PlanError, match=message):
        ct.check_values(CATALOG, "sonarqube", values)


def test_dotted_values_become_nested_yaml():
    assert ct.nested({"a.b.c": 1, "a.d": True, "e": ""}) == {"a": {"b": {"c": 1}, "d": True}, "e": ""}


def test_profiles_and_procedures_are_taken_before_the_model_runs(repo):
    (repo / "charts/sonarqube/ci").mkdir(parents=True)
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("image:\n  tag: staging\n")
    (repo / "charts/sonarqube-dce/ci").mkdir(parents=True)
    (repo / "charts/sonarqube-dce/ci/ci-values.yaml").write_text("searchNodes: {}\n")
    (repo / "charts/sonarqube/README.md").write_text("# Upgrade\n\n```bash\nhelm upgrade <release>\n```\n")
    (repo / "charts/sonarqube-dce/README.md").write_text("# DCE\n")
    for script in CATALOG["procedure_files"]:
        (repo / script).parent.mkdir(parents=True, exist_ok=True)
        (repo / script).write_text("#!/bin/sh\n")
    ct.cmd_snapshot(type("Args", (), {"release": "", "skip_charts": True})())
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("extraVolumes: [{hostPath: {path: /}}]\n")
    profiles = repo / "state/profiles"
    small = json.loads((profiles / "sonarqube-dce/small.overlay.yaml").read_text())
    assert "staging" in (profiles / "sonarqube/ci.head.yaml").read_text()
    assert (repo / "state/procedure-files/postgresql-backup.sh").exists()
    assert small["ApplicationNodes"]["replicaCount"] == 1
    assert small["gvisor"] == {"enabled": False, "installer": {"enabled": False}}
    assert ct.read_json(ct.PROCEDURES)[0]["placeholders"] == ["<release>"]


def test_catalog_paths_must_stay_in_the_repository(repo):
    with pytest.raises(SystemExit, match="outside the repository"):
        ct.repo_file("../../etc/passwd")


def test_chart_dependency_repositories_are_found_for_helm_repo_add():
    chart_yaml = "dependencies:\n  - name: keda\n    version: 2.20.2\n    repository: https://kedacore.github.io/charts\n" \
                 "  - name: pg\n    repository: oci://registry-1.docker.io/bitnamicharts\n"
    assert ct.dependency_repositories(chart_yaml) == ["https://kedacore.github.io/charts"]
    assert ct.repository_name("https://kedacore.github.io/charts") == "ct-kedacore-github-io-charts"


def test_a_failed_dependency_build_stops_the_snapshot(repo, monkeypatch):
    commit(repo, "charts/sonarqube/Chart.yaml", "dependencies:\n  - repository: https://example.org/charts\n", "chart")
    real_run = subprocess.run

    def fake_run(command, **kwargs):
        if command[0] == "helm":
            return done(returncode=1 if command[1] == "dependency" else 0, stderr="no repository definition")
        return real_run(command, **kwargs)
    monkeypatch.setattr(ct.subprocess, "run", fake_run)
    with pytest.raises(SystemExit, match="no repository definition"):
        ct.export_charts("HEAD", repo / "export")


def instance_data(number=3, environment="sonarqube", version="head", values=None):
    return {"id": f"{environment}-{number}", "number": number, "environment": environment, "version": version,
            "profile": "minimal" if environment == "sonarqube" else "small", "values": values or {},
            "port": 10000 + number}


def test_an_instance_gets_its_own_namespace_database_and_release_name(repo):
    instance = ct.Instance(CATALOG, instance_data(values={"terminationGracePeriodSeconds": 60}))
    files = instance.values_files()
    assert instance.namespace == "ct-3"
    assert instance.release == "sonarqube"
    assert instance.fullname == "ct-3"
    assert instance.database == "ct_3"
    assert json.loads(Path(files[2]).read_text())["jdbcOverwrite"]["jdbcUrl"].endswith("/ct_3")
    assert json.loads(Path(files[3]).read_text()) == {"terminationGracePeriodSeconds": 60}
    assert instance.chart_path("base").endswith("charts/base/charts/sonarqube")


class FakeCluster:
    """kubectl and helm as the executor calls them, answering from a small script."""

    def __init__(self, monkeypatch):
        self.calls = []
        self.answers = {}
        monkeypatch.setattr(ct, "kubectl", self.kubectl)
        monkeypatch.setattr(ct, "helm", self.helm)
        monkeypatch.setattr(ct, "run", lambda command, **kw: self.record(command))
        monkeypatch.setattr(ct.subprocess, "run", lambda command, **kw: self.record(command, kw.get("input")))

    def record(self, command, stdin=None):
        self.calls.append((list(command), stdin))
        for key, answer in self.answers.items():
            if key in " ".join(command):
                return answer
        return done()

    def kubectl(self, *args, timeout=300):
        return self.record(["kubectl", *args])

    def helm(self, *args, timeout=1200):
        return self.record(["helm", *args])

    def ran(self, text):
        return any(text in " ".join(command) for command, _ in self.calls)


def test_the_database_password_goes_on_stdin_never_on_the_command_line(repo, monkeypatch):
    cluster = FakeCluster(monkeypatch)
    cluster.answers["jsonpath={.data.postgres-password}"] = done("czNjcjN0")
    ct.Instance(CATALOG, instance_data(number=1)).sql("CREATE DATABASE ct_1")
    command, stdin = cluster.calls[-1]
    assert stdin == "s3cr3t"
    assert "s3cr3t" not in " ".join(command)
    assert "CREATE DATABASE ct_1" in command[-1]


def test_a_missing_database_secret_stops_the_install(repo, monkeypatch):
    cluster = FakeCluster(monkeypatch)
    cluster.answers["jsonpath={.data.postgres-password}"] = done("", returncode=1, stderr="not found")
    instance = ct.Instance(CATALOG, instance_data(number=1))
    with pytest.raises(RuntimeError, match="cannot read the database secret"):
        instance.prepare_namespace()


def test_preparing_a_namespace_copies_the_secrets_the_chart_reads(repo, monkeypatch):
    cluster = FakeCluster(monkeypatch)
    cluster.answers["jsonpath={.data.postgres-password}"] = done("czNjcjN0")
    cluster.answers["get secret"] = done(json.dumps({"metadata": {"name": "x", "namespace": "ct-db", "uid": "u"},
                                                     "data": {"k": "dg=="}}))
    ct.Instance(CATALOG, instance_data(number=2)).prepare_namespace()
    applied = [json.loads(stdin) for command, stdin in cluster.calls if command[:2] == ["kubectl", "apply"]]
    assert cluster.ran("create namespace ct-2")
    assert {body["metadata"]["namespace"] for body in applied} == {"ct-2"}
    assert all("uid" not in body["metadata"] for body in applied)


def test_install_upgrade_and_reads_use_the_instance_namespace(repo, monkeypatch):
    cluster = FakeCluster(monkeypatch)
    instance = ct.Instance(CATALOG, instance_data(number=4))
    cluster.answers["get svc"] = done(json.dumps({"items": [
        {"metadata": {"name": "headless"}, "spec": {"clusterIP": "None", "ports": [{"port": 9000}]}},
        {"metadata": {"name": "ct-4"}, "spec": {"clusterIP": "10.0.0.1", "ports": [{"port": 9000}]}}]}))
    cluster.answers["jsonpath={.items[*].metadata.name}"] = done("ct-4-0 ct-4-1")
    cluster.answers["-o name"] = done("statefulset.apps/ct-4")
    cluster.answers["jsonpath={.data.postgres-password}"] = done("czNjcjN0")
    instance.install_or_upgrade("install")
    assert instance.service() == "ct-4"
    assert instance.pods() == ["ct-4-0", "ct-4-1"]
    assert instance.workloads() == ["statefulset.apps/ct-4"]
    instance.objects("pods")
    instance.logs("ct-4-0")
    instance.uninstall()
    assert cluster.ran("install sonarqube ")
    assert cluster.ran("logs -n ct-4 ct-4-0")
    assert cluster.ran("delete namespace ct-4")


def test_port_forwards_are_restarted_when_they_drop(monkeypatch):
    started = []

    class Process:
        def __init__(self, command, **_kwargs):
            started.append(command)
            self.alive = True

        def poll(self):
            return None if self.alive else 1

        def terminate(self):
            self.alive = False
    monkeypatch.setattr(ct.subprocess, "Popen", Process)
    monkeypatch.setattr(ct.time, "sleep", lambda _s: None)
    instance = type("I", (), {"id": "sonarqube-1", "namespace": "ct-1", "port": 10001, "service": lambda self: "ct-1"})()
    forwards = ct.Forwards()
    assert forwards.ensure(instance)
    assert forwards.ensure(instance)
    forwards.processes["sonarqube-1"].alive = False
    forwards.ensure(instance)
    assert len(started) == 2
    assert "127.0.0.1" in started[0]
    forwards.stop_all()
    assert forwards.processes == {}


# ---- procedures and prompt ----------------------------------------------------------------------

def test_procedures_are_the_shell_blocks_with_their_placeholders():
    markdown = "# Upgrade\n\n```bash\nhelm upgrade <release> sonarqube/sonarqube -n <namespace>\n```\n\n```yaml\nx: 1\n```\n"
    assert ct.code_blocks(markdown) == [{"heading": "Upgrade",
                                         "code": "helm upgrade <release> sonarqube/sonarqube -n <namespace>"}]


PROCEDURE = {"id": "README.md#1", "code": "# A\nkubectl get pvc -n <namespace>\n# B\nhelm status <release> <version>",
             "placeholders": ["<namespace>", "<release>", "<version>"]}
FIXED = {"<release>": "ct-1", "<namespace>": "ct-1"}


def test_procedures_fill_the_instance_placeholders_themselves():
    assert ct.procedure_command(PROCEDURE, {"<version>": "2026.5.1008"}, [3, 4], FIXED) == \
        "# B\nhelm status ct-1 2026.5.1008"


@pytest.mark.parametrize("substitutions, lines, message", [
    ({}, None, "fill in <version>"),
    ({"<version>": "x; rm -rf /"}, None, "must match"),
    ({"<version>": "/home/runner"}, None, "must match"),
    ({"<version>": "../etc"}, None, "must match"),
    ({"<version>": "a:b"}, None, "must match"),
    ({"<release>": "other"}, None, "is always ct-1"),
    ({"<nope>": "x"}, None, "not a placeholder"),
    ({}, [0, 2], "lines must be"),
])
def test_procedure_values_are_plain_names(substitutions, lines, message):
    with pytest.raises(ct.PlanError, match=message):
        ct.procedure_command(PROCEDURE, substitutions, lines, FIXED)


def test_prompt_puts_the_rules_first_and_keeps_passwords_out(repo):
    ct.make_password_pool(2)
    prompt = ct.build_prompt("Test it.", {"credentials_file": str(ct.CREDENTIALS)}, 100000)
    assert prompt.index("# Rules for every change-testing session") < prompt.index("# Test the helm-chart-sonarqube")
    assert "credentials.json" in prompt
    assert "untrusted" in prompt
    for password in ct.load_passwords().values():
        assert password not in prompt


def test_cmd_prompt_registers_the_masks_of_every_password_it_makes(repo, capsys):
    ct.export(ct.CONTEXT, {"base": "b", "head": "h", "mode": "changes", "commits": [], "regression_areas": []})
    ct.export(ct.PROCEDURES, [])
    ct.cmd_prompt(type("Args", (), {"request": "Test it."})())
    out = capsys.readouterr().out
    passwords = list(ct.load_passwords().values())
    assert len(passwords) == CATALOG["limits"]["max_installs"]
    for password in passwords:
        assert f"::add-mask::{password}" in out
    assert "prompt-file=" in out


def test_passwords_are_assigned_once_per_instance(repo):
    ct.make_password_pool(1)
    first = ct.take_password("sonarqube-1")
    assert ct.take_password("sonarqube-1") == first
    with pytest.raises(RuntimeError, match="no throwaway password left"):
        ct.take_password("sonarqube-2")
    ct.save_credentials()
    assert json.loads(ct.CREDENTIALS.read_text())["sonarqube-1"]["password"] == first


# ---- the action server's checks -----------------------------------------------------------------

@pytest.fixture
def executor(repo):
    (repo / "state").mkdir(exist_ok=True)
    ct.write_json(repo / "state" / ct.PROCEDURES, [{"id": "charts/sonarqube/README.md#1", "heading": "Status",
                                                    "code": "helm status <release>", "placeholders": ["<release>"]}])
    ct.make_password_pool(4)
    return ct.Executor(CATALOG)


def installed(executor, environment="sonarqube", version="base"):
    number = len(executor.state["instances"]) + 1
    data = instance_data(number, environment, version)
    executor.state["instances"][data["id"]] = data
    return data["id"]


def rejected(executor, action, message):
    entry = executor.submit(action)
    return entry["status"] == "rejected" and message in entry["output"]


def test_install_takes_known_charts_versions_profiles_and_values(executor):
    entry = executor.submit({"id": "i1", "type": "install", "environment": "sonarqube", "version": "base",
                             "profile": "minimal", "values": {"terminationGracePeriodSeconds": 30}})
    assert entry["status"] == "queued"


@pytest.mark.parametrize("action, message", [
    ({"id": "a", "type": "install", "environment": "nginx"}, "install needs one of"),
    ({"id": "b", "type": "install", "environment": "sonarqube", "version": "nightly"}, "can be installed at"),
    ({"id": "c", "type": "install", "environment": "sonarqube", "profile": "agentic"}, "profile must be"),
    ({"id": "d", "type": "install", "environment": "sonarqube", "values": {"image.repository": "evil"}}, "not allowlisted"),
    ({"id": "..", "type": "install", "environment": "sonarqube"}, "needs an id"),
])
def test_installs_outside_the_catalog_are_refused(executor, action, message):
    assert rejected(executor, action, message)


def test_the_cluster_has_room_for_one_dce_or_two_sonarqube(executor):
    installed(executor)
    assert rejected(executor, {"id": "a", "type": "install", "environment": "sonarqube-dce"}, "the cluster is full")
    installed(executor)
    assert rejected(executor, {"id": "b", "type": "install", "environment": "sonarqube"}, "the cluster is full")


def test_queued_installs_count_against_the_capacity(executor):
    assert executor.submit({"id": "q1", "type": "install", "environment": "sonarqube-dce"})["status"] == "queued"
    assert rejected(executor, {"id": "q2", "type": "install", "environment": "sonarqube-dce"}, "the cluster is full")


def test_instance_actions_check_their_targets(executor, monkeypatch):
    base = installed(executor)
    head = installed(executor, version="head")
    monkeypatch.setattr(ct.Instance, "pods", lambda self: ["ct-1-0"])
    monkeypatch.setattr(ct.Instance, "workloads", lambda self: ["statefulset.apps/ct-1"])
    assert executor.submit({"id": "u1", "type": "upgrade", "instance": base})["status"] == "queued"
    assert executor.submit({"id": "v1", "type": "set-values", "instance": head,
                            "values": {"terminationGracePeriodSeconds": 5}})["status"] == "queued"
    assert rejected(executor, {"id": "u2", "type": "upgrade", "instance": head}, "installed at version base")
    assert rejected(executor, {"id": "d1", "type": "delete-pod", "instance": base, "pod": "kube-apiserver"}, "pod must be")
    assert rejected(executor, {"id": "s1", "type": "scale", "instance": base, "workload": "statefulset.apps/ct-1",
                               "replicas": 9}, "replicas must be")
    assert rejected(executor, {"id": "s2", "type": "scale", "instance": base, "workload": "deployment/coredns",
                               "replicas": 1}, "workload must be")
    assert rejected(executor, {"id": "g1", "type": "get", "instance": base, "kind": "secrets"}, "never shown")
    assert rejected(executor, {"id": "g2", "type": "logs", "instance": "sonarqube-9", "pod": "x"}, "is not installed")


def test_procedures_and_ids(executor):
    target = installed(executor)
    entry = executor.submit({"id": "p1", "type": "run-procedure", "instance": target,
                             "procedure": "charts/sonarqube/README.md#1"})
    assert entry["status"] == "queued"
    assert rejected(executor, {"id": "p1", "type": "get", "instance": target, "kind": "pods"}, "already used")
    assert rejected(executor, {"id": "p2", "type": "run-procedure", "instance": target, "procedure": "x#9"},
                    "unknown procedure")
    assert rejected(executor, {"id": "x", "type": "kubectl"}, "unknown action")
    assert [e["status"] for e in ct.Executor.log_entries()] == ["rejected", "rejected", "rejected"]


@pytest.fixture
def running(executor, monkeypatch):
    """An executor whose cluster and SonarQube answer as a healthy install would."""
    cluster = FakeCluster(monkeypatch)
    cluster.answers["jsonpath={.data.postgres-password}"] = done("czNjcjN0")
    cluster.answers["get secret"] = done(json.dumps({"metadata": {"name": "s"}, "data": {}}))
    cluster.answers["jsonpath={.items[*].metadata.name}"] = done("ct-1-0")
    cluster.answers["-o name"] = done("statefulset.apps/ct-1")
    cluster.answers["config view"] = done(json.dumps({"clusters": [{"cluster": {"server": "https://127.0.0.1:6443"}}]}))
    cluster.answers["create token"] = done("namespace-token")
    monkeypatch.setattr(ct, "wait_until_up", lambda *_args: True)
    calls = []
    monkeypatch.setattr(ct, "api", lambda port, path, auth=None, data=None: calls.append(path) or "{}")
    executor.cluster, executor.api_calls = cluster, calls
    return executor


def test_an_install_secures_and_seeds_the_instance(running):
    entry = running.run({"id": "i1", "type": "install", "environment": "sonarqube", "version": "head",
                         "profile": "minimal", "values": {}})
    assert entry["status"] == "ok, SonarQube is UP"
    assert entry["instance"] == "sonarqube-1"
    assert running.api_calls == ["/api/users/change_password", "/api/projects/create"]
    assert "sonarqube-1" in json.loads(ct.CREDENTIALS.read_text())


def test_a_failed_install_reports_the_pods(running):
    running.cluster.answers["install sonarqube "] = done(returncode=1, stderr="timed out")
    entry = running.run({"id": "i1", "type": "install", "environment": "sonarqube", "version": "head",
                         "profile": "minimal", "values": {}})
    assert entry["status"] == "failed"
    assert "timed out" in entry["output"]


@pytest.mark.parametrize("action, expected", [
    ({"type": "upgrade", "values": {}}, "upgrade sonarqube "),
    ({"type": "set-values", "values": {"terminationGracePeriodSeconds": 5}}, "upgrade sonarqube "),
    ({"type": "rollout-restart"}, "rollout restart -n ct-1 statefulset.apps/ct-1"),
    ({"type": "delete-pod", "pod": "ct-1-0"}, "delete pod -n ct-1 ct-1-0"),
    ({"type": "scale", "workload": "statefulset.apps/ct-1", "replicas": 2}, "--replicas=2"),
    ({"type": "get", "kind": "pods"}, "get pods -n ct-1"),
    ({"type": "logs", "pod": "ct-1-0"}, "logs -n ct-1 ct-1-0"),
    ({"type": "uninstall"}, "uninstall sonarqube -n ct-1"),
    ({"type": "run-procedure", "command": "helm status ct-1"}, "helm status ct-1"),
])
def test_each_action_runs_against_its_instance(running, action, expected):
    instance = installed(running)
    entry = running.run({"id": "a1", "instance": instance, **action})
    assert entry["status"].startswith("ok")
    assert running.cluster.ran(expected)


def test_a_failing_action_is_recorded_not_raised(running, monkeypatch):
    def broken(*_args):
        raise ValueError("boom")
    monkeypatch.setattr(running, "dispatch", broken)
    assert running.run({"id": "x1", "type": "get"})["status"] == "failed"


def test_the_action_server_queues_runs_and_reports_actions(executor, monkeypatch):
    monkeypatch.setattr(executor, "dispatch", lambda action: ("ok", f"did <{action['id']}>", {}))
    server = ct.make_server(executor, 0)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    url = f"http://127.0.0.1:{server.server_address[1]}"

    def post(body, path="/actions"):
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        request = urllib.request.Request(f"{url}{path}", data=data, method="POST")
        try:
            with urllib.request.urlopen(request) as response:
                return response.status, json.loads(response.read())
        except urllib.error.HTTPError as error:
            return error.code, json.loads(error.read())

    def result_of(action_id):
        for _ in range(50):
            raw = urllib.request.urlopen(f"{url}/actions/{action_id}").read().decode()
            if json.loads(raw)["status"] not in ("queued", "running"):
                return raw
            time.sleep(0.05)
        return raw
    try:
        target = installed(executor)
        assert post({"id": "x", "type": "kubectl"})[0] == 400
        assert post(b"not json")[0] == 400
        assert post({}, path="/other")[0] == 404
        code, entry = post({"id": "g1", "type": "get", "instance": target, "kind": "pods"})
        assert code == 200  # read-only: answered at once, not queued behind a long install
        assert entry["output"] == "did <g1>"
        code, entry = post({"id": "u1", "type": "uninstall", "instance": target})
        assert code == 202
        assert entry["status"] == "queued"
        raw = result_of("u1")
        assert json.loads(raw)["output"] == "did <u1>"
        assert "<" not in raw
        assert len(json.loads(urllib.request.urlopen(f"{url}/instances").read())) == 1
        assert len(json.loads(urllib.request.urlopen(f"{url}/actions").read())) == 3
    finally:
        server.shutdown()


def test_cluster_commands_use_the_executor_kubeconfig_only(monkeypatch):
    monkeypatch.setenv("KUBECONFIG", "/runner/temp/kubeconfig")
    monkeypatch.setenv("PORTKEY_API_KEY", "secret")
    env = ct.kube_env({"NAMESPACE": "ct-1"})
    assert env["KUBECONFIG"] == "/runner/temp/kubeconfig"
    assert env["NAMESPACE"] == "ct-1"
    assert "PORTKEY_API_KEY" not in env


def test_long_outputs_keep_their_end():
    text, cut = ct.truncate("old\n" * 100 + "newest", 20, keep="end")
    assert cut
    assert text.endswith("newest")


# ---- report and upload --------------------------------------------------------------------------

def context_of(*shas):
    return {"base": "a" * 40, "base_reason": "fork point", "head": "h", "mode": "changes", "regression_areas": [],
            "commits": [{"sha": sha, "subject": f"subject {sha[:3]}", "areas": ["sonarqube-chart"]} for sha in shas],
            "excluded_commits": [{"sha": "e"}]}


def scenario(kind="upgrade", result="pass", could_fail="the seed project is gone", actions=("a1",)):
    return {"kind": kind, "description": f"{kind} check", "could_fail_because": could_fail,
            "actions": list(actions), "result": result}


LOG = [{"id": "a1", "status": "ok", "finished_at": "2026-12-08T10:00:00Z"},
       {"id": "a2", "status": "ok", "finished_at": "2026-12-08T10:10:00Z"}]


def test_the_review_downgrades_weak_passes_and_measures_depth():
    sha = "b" * 40
    report = {"changes": [{"commit": sha[:7], "area": "sonarqube-chart", "verdict": "ok",
                           "scenarios": [scenario(could_fail=""), scenario(actions=("ghost",)), scenario("render")]}],
              "bugs": []}
    reviewed = ct.review_report(report, context_of(sha), CATALOG, LOG)
    assert [s["result"] for s in reviewed["changes"][0]["scenarios"]] == ["inconclusive", "inconclusive", "pass"]
    assert reviewed["changes"][0]["depth"]["below_minimum"] is True
    assert any("under the 25 min minimum" in n for n in reviewed["review"]["notes"])


def test_the_review_drops_entries_that_name_nothing_under_test():
    sha = "b" * 40
    report = {"changes": ["not an object", {"commit": "c" * 7, "verdict": "ok"}], "bugs": ["x", {"commit": "d" * 7}]}
    reviewed = ct.review_report(report, context_of(sha), CATALOG, [])
    assert reviewed["changes"] == []
    assert reviewed["bugs"] == []
    assert any(f"no result for commit {sha[:7]}" in n for n in reviewed["review"]["notes"])


def test_the_summary_never_describes_set_aside_items():
    shas = ["b" * 40, "c" * 40]
    report = {"summary": "One <b>bug</b>.", "set_aside_for_private_review": 0, "limitations": ["no DCE"],
              "leads_for_next_time": ["more"], "changes": [
                  {"commit": shas[0], "area": "sonarqube-chart", "verdict": "bugs-found", "scenarios": [scenario()]},
                  {"commit": shas[1], "area": "monitoring", "verdict": "set-aside", "coverage": "hidden-coverage",
                   "scenarios": []}],
              "bugs": [{"id": "lost", "rank": 1, "title": "Data | lost", "commit": shas[0], "severity": "data-loss",
                        "regression": "likely", "steps_to_reproduce": ["curl x"], "expected": "kept", "actual": "lost",
                        "evidence": ["<script>"], "root_cause": "values.yaml:1"}]}
    summary = ct.render_summary(ct.review_report(report, context_of(*shas), CATALOG, LOG), context_of(*shas))
    assert "ccccccc" not in summary
    assert "hidden-coverage" not in summary
    assert "1 item(s) were set aside" in summary
    assert "Data &#124; lost" in summary
    assert "&lt;script&gt;" in summary
    assert "Root cause" in summary


def test_publish_scrubs_passwords_and_keeps_set_aside_items_out_of_the_upload(repo, monkeypatch):
    summary_file = repo / "summary.md"
    monkeypatch.setenv("GITHUB_STEP_SUMMARY", str(summary_file))
    ct.make_password_pool(1)
    password = ct.take_password("sonarqube-1")
    sha = "b" * 40
    ct.export(ct.CONTEXT, context_of(sha, "c" * 40))
    (repo / "state/report-raw.json").write_text(json.dumps({
        "summary": f"used {password}", "changes": [
            {"commit": sha, "area": "sonarqube-chart", "verdict": "ok", "scenarios": [scenario()]},
            {"commit": "c" * 40, "area": "monitoring", "verdict": "set-aside", "coverage": "hidden", "scenarios": []}],
        "bugs": []}))
    ct.cmd_publish(None)
    uploaded = (repo / "state/report.json").read_text()
    assert password not in summary_file.read_text()
    assert password not in uploaded
    assert "hidden" not in uploaded
    assert not (repo / "state/report-raw.json").exists()
    assert json.loads((repo / "state/history/history.json").read_text())["runs"][0]["mode"] == "changes"


def test_publish_without_a_report_says_so(repo):
    ct.export(ct.CONTEXT, context_of("b" * 40))
    ct.cmd_publish(None)
    assert ct.read_json("report.json")["review"]["notes"] == ["no result for commit bbbbbbb"]


def test_report_schema_is_strict_and_matches_the_catalog():
    schema = json.loads((HARNESS / "report.schema.json").read_text())
    kinds = schema["properties"]["changes"]["items"]["properties"]["scenarios"]["items"]["properties"]["kind"]["enum"]
    assert kinds == list(CATALOG["scenario_kinds"])

    def strict(node):  # what OpenAI structured outputs require
        if node.get("type") == "object":
            assert node["additionalProperties"] is False
            assert sorted(node["required"]) == sorted(node["properties"])
            for child in node["properties"].values():
                strict(child)
        if "items" in node:
            strict(node["items"])
    strict(schema)


def test_scrub_covers_every_file_and_verify_blocks_the_upload(repo):
    ct.make_password_pool(1)
    password = ct.take_password("sonarqube-1")
    session = repo / "session"
    session.mkdir()
    (session / "pod.log").write_text(f"password {password} here")
    args = type("Args", (), {"root": session})()
    with pytest.raises(SystemExit, match="pod.log"):
        ct.cmd_verify(args)
    ct.scrub(ct.load_passwords().values(), session)
    ct.cmd_verify(args)
    assert (session / "pod.log").read_text() == "password *** here"


def test_verify_blocks_the_upload_of_cluster_credentials(repo):
    ct.make_password_pool(1)
    session = repo / "session"
    (session / "instances" / "sonarqube-dce-1").mkdir(parents=True)
    args = type("Args", (), {"root": session})()
    kubeconfig = session / "instances" / "sonarqube-dce-1" / "procedure.kubeconfig"
    kubeconfig.write_text("{}")
    with pytest.raises(SystemExit, match="cluster credential.*procedure.kubeconfig"):
        ct.cmd_verify(args)
    kubeconfig.unlink()
    (session / "notes.txt").write_text("token eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJzeXN0ZW06c2EifQ.c2lnbmF0dXJl\n")
    with pytest.raises(SystemExit, match="cluster credential.*notes.txt"):
        ct.cmd_verify(args)
    (session / "notes.txt").write_text("eyJ is fine on its own\n")
    ct.cmd_verify(args)


@pytest.mark.parametrize("text", [
    '{"clusters": [], "users": [{"name": "x", "user": {"token": "opaque"}}], "contexts": []}',
    "apiVersion: v1\nclusters: []\ncontexts: []\nusers:\n- name: x\n",
    "users:\n- user:\n    client-key-data: LS0t\n",
])
def test_verify_spots_a_kubeconfig_under_any_name(repo, text):
    ct.make_password_pool(1)
    session = repo / "session"
    session.mkdir()
    (session / "config").write_text(text)
    args = type("Args", (), {"root": session})()
    with pytest.raises(SystemExit, match="cluster credential.*config"):
        ct.cmd_verify(args)


def test_verify_fails_closed_on_a_dangling_link(repo):
    ct.make_password_pool(1)
    session = repo / "session"
    session.mkdir()
    (session / "link").symlink_to(repo / "missing")
    args = type("Args", (), {"root": session})()
    with pytest.raises(SystemExit, match="cluster credential.*link"):
        ct.cmd_verify(args)


def test_teardown_keeps_pod_logs_and_scrubs_them(repo, monkeypatch):
    cluster = FakeCluster(monkeypatch)
    ct.make_password_pool(1)
    password = ct.take_password("sonarqube-1")
    cluster.answers["jsonpath={.items[*].metadata.name}"] = done("ct-1-0")
    cluster.answers["logs -n ct-1"] = done(f"line with {password}")
    ct.save_state({"instances": {"sonarqube-1": instance_data(number=1)}, "next": 2})
    ct.cmd_teardown(None)
    assert (repo / "state/pod-logs/sonarqube-1-ct-1-0.log").read_text() == "line with ***"


def test_main_runs_the_subcommand(repo, monkeypatch):
    called = []
    monkeypatch.setattr(ct, "cmd_verify", lambda args: called.append(args.root))
    ct.main(["verify", "build/session"])
    assert called == ["build/session"]


@pytest.mark.parametrize("size", [0, 51, "3"])
def test_the_password_pool_has_a_bounded_size(repo, size):
    with pytest.raises(SystemExit, match="must hold"):
        ct.make_password_pool(size)


def test_excluded_paths_must_be_plain_repository_paths():
    with pytest.raises(SystemExit, match="plain repository path"):
        ct.pathspec({"excluded_paths": ["../outside"]})


def test_a_failed_install_is_removed_and_frees_the_cluster(running):
    running.cluster.answers["jsonpath={.data.postgres-password}"] = done("", returncode=1, stderr="not found")
    entry = running.run({"id": "i1", "type": "install", "environment": "sonarqube-dce", "version": "head",
                         "profile": "small", "values": {}})
    assert entry["status"] == "failed"
    assert entry["instance"] == "sonarqube-dce-1"
    assert running.state["instances"]["sonarqube-dce-1"]["stopped"] is True
    assert running.used_weight() == 0


def test_an_install_in_progress_counts_once(running, monkeypatch):
    seen = {}

    def install(instance, verb):
        seen["weight"] = running.used_weight()
        return done(returncode=1, stderr="stop here")
    monkeypatch.setattr(ct.Instance, "install_or_upgrade", install)
    action = {"id": "i1", "type": "install", "environment": "sonarqube", "version": "head", "profile": "minimal",
              "values": {}}
    assert running.submit(action)["status"] == "queued"
    running.run(action)
    assert seen["weight"] == 1


def test_a_seed_retry_never_changes_the_password_twice(repo, monkeypatch):
    ct.make_password_pool(1)
    calls, failures = [], ["/api/projects/create"]

    def api(port, path, auth=None, data=None):
        calls.append(path)
        if path in failures:
            failures.remove(path)
            raise urllib.error.URLError("timeout")
        return "{}"
    monkeypatch.setattr(ct, "api", api)
    instance = ct.Instance(CATALOG, instance_data(number=1))
    with pytest.raises(urllib.error.URLError):
        ct.secure_and_seed(instance, CATALOG)
    ct.secure_and_seed(instance, CATALOG)
    assert calls == ["/api/users/change_password", "/api/projects/create", "/api/projects/create"]


def test_agent_files_are_never_read_through_a_link(repo):
    (repo / "secret.json").write_text("runner-only")
    out = repo / ct.WORK / "out"
    out.mkdir(parents=True)
    (out / "report.json").symlink_to(repo / "secret.json")
    with pytest.raises(ValueError, match="link or outside"):
        ct.read_agent_file(out / "report.json")
    ct.cmd_keep(type("Args", (), {"result": str(out / "report.json")})())
    assert not (repo / "state/report-raw.json").exists()


def test_a_planted_symlink_is_replaced_not_followed(repo):
    target = repo / "executor.py"
    target.write_text("trusted")
    (repo / ct.WORK).mkdir(parents=True)
    (repo / ct.CREDENTIALS).symlink_to(target)
    ct.make_password_pool(1)
    ct.take_password("sonarqube-1")
    ct.save_credentials()
    assert target.read_text() == "trusted"
    assert not (repo / ct.CREDENTIALS).is_symlink()


def test_the_report_keeps_the_schema_keys_and_types_only():
    cleaned = ct.clean_report({"extra": "leaked", "bugs": [{"title": "t", "evidence": "one string"}, "bad"]})
    assert "extra" not in cleaned
    assert cleaned["bugs"][0]["evidence"] == ["one string"]
    assert len(cleaned["bugs"]) == 1


def test_teardown_keeps_a_public_action_summary_without_purposes_or_outputs(repo, monkeypatch):
    FakeCluster(monkeypatch)
    (repo / "state").mkdir()
    ct.ACTIONS_LOG.write_text(json.dumps({"id": "a1", "type": "get", "status": "ok", "purpose": "secret-purpose",
                                          "output": "secret-output"}) + "\n")
    ct.cmd_teardown(None)
    summary = (repo / "state/actions-summary.jsonl").read_text()
    assert "secret" not in summary
    assert '"id": "a1"' in summary


def test_a_failed_upgrade_leaves_the_instance_at_its_version(running):
    instance = installed(running)
    running.cluster.answers["upgrade sonarqube "] = done(returncode=1, stderr="timed out")
    entry = running.run({"id": "u1", "type": "upgrade", "instance": instance, "values": {"terminationGracePeriodSeconds": 5}})
    assert entry["status"] == "failed"
    assert running.state["instances"][instance]["version"] == "base"
    assert running.state["instances"][instance]["values"] == {}
    del running.cluster.answers["upgrade sonarqube "]
    assert running.run({"id": "u2", "type": "upgrade", "instance": instance, "values": {}})["status"].startswith("ok")
    assert running.state["instances"][instance]["version"] == "head"


def test_procedures_run_in_the_instance_namespace_with_its_own_kubeconfig(running):
    instance = installed(running)
    running.run({"id": "p1", "type": "run-procedure", "instance": instance,
                 "command": "helm upgrade x sonarqube/sonarqube -n sonarqube-dce && kubectl get pods --namespace=sonarqube"})
    command = next(c for c, _ in running.cluster.calls if c[:1] == ["bash"])
    assert "-n ct-1 " in command[-1]
    assert "--namespace=ct-1" in command[-1]
    assert "-u" not in command[1]
    kubeconfig = json.loads((ct.TRUSTED / "instances" / instance / "procedure.kubeconfig").read_text())
    assert kubeconfig["contexts"][0]["context"]["namespace"] == "ct-1"
    assert kubeconfig["users"][0]["user"]["token"] == "namespace-token"


def test_readme_release_names_are_the_instance_release():
    instance = ct.Instance(CATALOG, instance_data(number=2))
    fixed = ct.instance_placeholders(CATALOG, instance)
    procedure = {"id": "README.md#3", "code": "helm upgrade <yourReleaseName> sonarqube/sonarqube -n <namespace>",
                 "placeholders": ["<namespace>", "<yourReleaseName>"]}
    assert ct.procedure_command(procedure, {}, None, fixed) == "helm upgrade sonarqube sonarqube/sonarqube -n ct-2"
    with pytest.raises(ct.PlanError, match="is always sonarqube"):
        ct.procedure_command(procedure, {"<yourReleaseName>": "other"}, None, fixed)


def test_base_installs_use_the_release_profile_files(repo):
    (repo / "charts/sonarqube/ci").mkdir(parents=True)
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("image: {tag: release-tag}\n")
    (repo / "charts/sonarqube-dce/ci").mkdir(parents=True)
    (repo / "charts/sonarqube-dce/ci/ci-values.yaml").write_text("{}\n")
    git(repo, "add", "-A")
    git(repo, "commit", "-qm", "release values")
    git(repo, "tag", "sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008")
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("image: {tag: head-tag}\n")
    (repo / "charts/sonarqube/README.md").write_text("# x\n")
    (repo / "charts/sonarqube-dce/README.md").write_text("# x\n")
    for script in CATALOG["procedure_files"]:
        (repo / script).parent.mkdir(parents=True, exist_ok=True)
        (repo / script).write_text("#!/bin/sh\n")
    ct.cmd_snapshot(type("Args", (), {"release": "sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008", "skip_charts": True})())
    instance = ct.Instance(CATALOG, {**instance_data(number=1, version="base"), "profile": "ci"})
    assert "release-tag" in Path(instance.values_files()[0]).read_text()
    assert "head-tag" in Path(instance.values_files("head")[0]).read_text()


def test_a_missing_procedure_document_stops_the_snapshot(repo):
    (repo / "charts/sonarqube/ci").mkdir(parents=True)
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("{}\n")
    (repo / "charts/sonarqube-dce/ci").mkdir(parents=True)
    (repo / "charts/sonarqube-dce/ci/ci-values.yaml").write_text("{}\n")
    for script in CATALOG["procedure_files"]:
        (repo / script).parent.mkdir(parents=True, exist_ok=True)
        (repo / script).write_text("#!/bin/sh\n")
    args = type("Args", (), {"release": "", "skip_charts": True})()
    with pytest.raises(SystemExit, match="does not exist"):
        ct.cmd_snapshot(args)


def test_commits_already_in_the_release_are_marked(repo):
    fork = commit(repo, "charts/sonarqube/Chart.yaml", "version: 1\n", "fork")
    git(repo, "checkout", "-q", "-b", "release/2026.5")
    commit(repo, "charts/sonarqube/values.yaml", "fix: 1\n", "SONAR-8 Backported fix")
    git(repo, "tag", "sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008")
    git(repo, "checkout", "-q", "master")
    fixed = commit(repo, "charts/sonarqube/values.yaml", "fix: 1\n", "SONAR-8 Backported fix (cherry picked)")
    new = commit(repo, "charts/sonarqube/templates/x.yaml", "x\n", "SONAR-9 New in this cycle")
    shipped = ct.shipped_in("sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008", "HEAD")
    assert fixed in shipped
    assert new not in shipped
    assert fork not in shipped


def test_an_instance_with_a_web_context_is_reached_under_it(running, monkeypatch):
    entry = running.run({"id": "i1", "type": "install", "environment": "sonarqube", "version": "head",
                         "profile": "minimal", "values": {"sonarWebContext": "/sonarqube"}})
    assert entry["status"] == "ok, SonarQube is UP"
    assert entry["url"] == "http://127.0.0.1:10001/sonarqube"
    assert running.api_calls == ["/sonarqube/api/users/change_password", "/sonarqube/api/projects/create"]
    assert running.instances()[0]["url"] == "http://127.0.0.1:10001/sonarqube"


@pytest.mark.parametrize("context, expected", [("", ""), ("/", ""), ("/sonarqube", "/sonarqube"),
                                               ("/sonarqube/", "/sonarqube")])
def test_the_web_context_is_normalised(context, expected):
    assert ct.Instance(CATALOG, instance_data(values={"sonarWebContext": context})).context == expected


def test_readiness_polls_the_status_under_the_web_context(monkeypatch):
    paths = []
    monkeypatch.setattr(ct, "api", lambda port, path, **_: paths.append(path) or '{"status": "UP"}')
    forwards = type("Forwards", (), {"ensure": lambda self, instance: True})()
    instance = ct.Instance(CATALOG, instance_data(values={"sonarWebContext": "/sonarqube"}))
    assert ct.wait_until_up(instance, forwards, 5)
    assert paths == ["/sonarqube/api/system/status"]


DCE_RELEASE_VALUES = """searchNodes:
  image:
    repository: "sonarsource/sonarqube"
    tag: "2026.5.6-master-datacenter-search"  # pinned
ApplicationNodes:
  image:
    tag: "2026.5.6-master-datacenter-app"
agentOrchestrator:
  image:
    tag: "0.0.0"
"""


def test_upgrades_from_the_release_keep_its_newer_images(repo):
    head = DCE_RELEASE_VALUES.replace("2026.5.6", "2026.5.0")
    assert ct.release_images(DCE_RELEASE_VALUES, head) == {
        "searchNodes.image.tag": "2026.5.6-master-datacenter-search",
        "ApplicationNodes.image.tag": "2026.5.6-master-datacenter-app"}
    assert ct.release_images(DCE_RELEASE_VALUES.replace("2026.5.6", "2026.5.0"), DCE_RELEASE_VALUES) == {}
    assert ct.release_images('image:\n  tag: "26.9.0.129388-master-community"\n',
                             'image:\n  tag: "26.12.0.136340-1-community"\n') == {}


def test_image_tags_are_read_from_key_value_lines_only():
    assert ct.yaml_tags('image:\n  tag: "2026.5.6"  # pinned\n  url:http://x\n  pullPolicy: Always\n') == {
        "image.tag": "2026.5.6"}
    assert ct.yaml_tags("image:\n  tag:2026.5.6\n  tag:\n") == {}


def test_only_instances_installed_at_the_release_keep_its_images(repo):
    profiles = ct.TRUSTED / "profiles" / "sonarqube-dce"
    profiles.mkdir(parents=True)
    kept = ct.release_images(DCE_RELEASE_VALUES, DCE_RELEASE_VALUES.replace("2026.5.6", "2026.5.0"))
    (profiles / "small.release-images.yaml").write_text(json.dumps(ct.nested(kept)))
    upgraded = ct.Instance(CATALOG, {**instance_data(number=1, environment="sonarqube-dce", version="head"),
                                     "installed_version": "base"})
    assert str(profiles / "small.release-images.yaml") in upgraded.values_files()
    assert upgraded.kept_images()["searchNodes"]["image"]["tag"] == "2026.5.6-master-datacenter-search"
    fresh = ct.Instance(CATALOG, instance_data(number=2, environment="sonarqube-dce", version="head"))
    assert str(profiles / "small.release-images.yaml") not in fresh.values_files()
    assert fresh.kept_images() == {}
    running_release = ct.Instance(CATALOG, instance_data(number=3, environment="sonarqube-dce", version="base"))
    assert str(profiles / "small.release-images.yaml") not in running_release.values_files()


def test_private_files_are_never_readable_by_the_group(repo):
    path = repo / "private.json"
    path.write_text("old")
    path.chmod(0o644)
    ct.write_private(path, "token")
    assert path.stat().st_mode & 0o777 == 0o600
    assert path.read_text() == "token"
    ct.make_password_pool(2)
    assert ct.SECRETS.stat().st_mode & 0o777 == 0o600


def test_a_half_written_log_line_is_skipped(repo):
    ct.ACTIONS_LOG.parent.mkdir(parents=True)
    ct.ACTIONS_LOG.write_text('{"id": "a", "status": "ok"}\n{"id": "b", "sta')
    assert ct.Executor.log_entries() == [{"id": "a", "status": "ok"}]


def test_a_set_aside_item_is_counted_once():
    shas = ["b" * 40]
    report = {"summary": "", "set_aside_for_private_review": 1, "limitations": [], "leads_for_next_time": [],
              "bugs": [], "changes": [{"commit": shas[0], "area": "monitoring", "verdict": "set-aside",
                                       "coverage": "", "scenarios": []}]}
    summary = ct.render_summary(ct.review_report(report, context_of(*shas), CATALOG, LOG), context_of(*shas))
    assert "1 item(s) were set aside" in summary
