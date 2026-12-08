"""The trusted boundary of the change-testing workflow: what is collected, what the agent may ask for, and
what is published."""
import importlib.util
import json
import subprocess
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

import pytest

HARNESS = Path(__file__).parents[2] / ".github" / "change-testing"
spec = importlib.util.spec_from_file_location("change_testing", HARNESS / "executor.py")
ct = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ct)

CATALOG = ct.load_catalog(HARNESS / "environments.json")


def commit(repo, path, text, message):
    target = repo / path
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(text)
    subprocess.run(["git", "add", "-A"], cwd=repo, check=True)
    subprocess.run(["git", "commit", "-qm", message], cwd=repo, check=True)
    return subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo, text=True).strip()


def git(repo, *args):
    subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True)


@pytest.fixture
def repo(tmp_path, monkeypatch):
    git(tmp_path, "init", "-q", "-b", "master")
    git(tmp_path, "config", "user.email", "t@example.com")
    git(tmp_path, "config", "user.name", "t")
    commit(tmp_path, "README.md", "start\n", "start")
    git(tmp_path, "tag", "sonarqube-2026.5.1000-sonarqube-dce-2026.5.1000")
    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr(ct, "TRUSTED", tmp_path / "state")
    monkeypatch.setattr(ct, "STATE", tmp_path / "state/state.json")
    monkeypatch.setattr(ct, "ACTIONS_LOG", tmp_path / "state/actions.jsonl")
    monkeypatch.setattr(ct, "SECRETS", tmp_path / "secrets.json")
    monkeypatch.setattr(ct, "HARNESS", HARNESS)
    monkeypatch.setattr(ct, "CATALOG", HARNESS / "environments.json")
    return tmp_path


def no_fetch(_url):
    raise urllib.error.URLError("offline")


# ---- collect ------------------------------------------------------------------------------------

def test_collect_keeps_chart_changes_with_their_areas(repo):
    chart = commit(repo, "charts/sonarqube/templates/sonarqube-sts.yaml", "a\n", "SONAR-1 Grace period")
    commit(repo, "tests/unit-test/x_test.go", "t\n", "tests only")
    commit(repo, "google-cloud-marketplace-k8s-app/Dockerfile", "d\n", "marketplace only")
    policy = commit(repo, "charts/sonarqube-dce/templates/networkpolicy.yaml", "n\n", "SONAR-2 Policies")
    context = ct.collect(CATALOG, "sonarqube-2026.5.1000-sonarqube-dce-2026.5.1000", "HEAD", fetch=no_fetch)
    assert [c["sha"] for c in context["commits"]] == [chart, policy]
    assert context["commits"][0]["areas"] == ["sonarqube-chart"]
    assert context["commits"][1]["areas"] == ["sonarqube-dce-chart", "networking"]
    assert len(context["excluded_commits"]) == 2


def test_security_fixes_are_excluded_by_their_message_with_a_neutral_reason(repo):
    commit(repo, "charts/sonarqube/values.yaml", "x\n", "SONAR-33343 Fix SSF-1718")
    context = ct.collect(CATALOG, "sonarqube-2026.5.1000-sonarqube-dce-2026.5.1000", "HEAD", fetch=no_fetch)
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
    assert base == fork and release == "sonarqube-2026.5.1008-sonarqube-dce-2026.5.1008"
    assert "fork point" in reason


def test_only_public_tickets_are_read_without_credentials(repo):
    commit(repo, "charts/sonarqube/values.yaml", "x\n", "SONAR-7 Change, see SPE-9")
    asked = []

    def fetch(url):
        asked.append(url)
        return json.dumps({"fields": {"summary": "Change it", "issuetype": {"name": "Task"}, "description": None}})
    context = ct.collect(CATALOG, "sonarqube-2026.5.1000-sonarqube-dce-2026.5.1000", "HEAD", fetch=fetch)
    assert len(asked) == 1 and "/issue/SONAR-7?" in asked[0]
    assert context["commits"][0]["tickets"][0]["summary"] == "Change it"


# ---- values -------------------------------------------------------------------------------------

def test_values_are_allowlisted_keys_within_their_type():
    assert ct.check_values(CATALOG, "sonarqube", {"terminationGracePeriodSeconds": 120, "networkPolicy.enabled": True,
                                                  "sonarqubeFolder": "", "initContainers.resources.limits.memory": "256Mi"}) \
        == {"terminationGracePeriodSeconds": 120, "networkPolicy.enabled": True, "sonarqubeFolder": "",
            "initContainers.resources.limits.memory": "256Mi"}
    for values, message in (
            ({"extraVolumes": [{"name": "host", "hostPath": {"path": "/"}}]}, "not allowlisted"),
            ({"securityContext.privileged": True}, "not allowlisted"),
            ({"terminationGracePeriodSeconds": 99999}, "must be"),
            ({"terminationGracePeriodSeconds": True}, "must be"),
            ({"networkPolicy.enabled": "yes"}, "must be"),
            ({"sonarqubeFolder": "/etc"}, "must be"),
            ({"initContainers.resources.limits.memory": "1Gi; rm -rf /"}, "must be"),
            ("terminationGracePeriodSeconds=1", "must be an object")):
        with pytest.raises(ct.PlanError, match=message):
            ct.check_values(CATALOG, "sonarqube", values)


def test_dotted_values_become_nested_yaml():
    assert ct.nested({"a.b.c": 1, "a.d": True, "e": ""}) == {"a": {"b": {"c": 1}, "d": True}, "e": ""}


def test_profiles_are_taken_before_the_model_runs(repo):
    (repo / "charts/sonarqube/ci").mkdir(parents=True)
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("image:\n  tag: staging\n")
    (repo / "charts/sonarqube-dce/ci").mkdir(parents=True)
    (repo / "charts/sonarqube-dce/ci/ci-values.yaml").write_text("searchNodes: {}\n")
    ct.cmd_snapshot(type("Args", (), {"release": "", "skip_charts": True})())
    (repo / "charts/sonarqube/ci/ci-values.yaml").write_text("extraVolumes: [{hostPath: {path: /}}]\n")
    profiles = repo / "state/profiles"
    assert "staging" in (profiles / "sonarqube/ci.yaml").read_text()
    assert json.loads((profiles / "sonarqube-dce/small.overlay.yaml").read_text())["ApplicationNodes"]["replicaCount"] == 1


def test_an_instance_gets_its_own_namespace_database_and_release_name(repo):
    data = {"id": "sonarqube-3", "number": 3, "environment": "sonarqube", "version": "head", "profile": "minimal",
            "values": {"terminationGracePeriodSeconds": 60}, "port": 10003}
    instance = ct.Instance(CATALOG, data)
    files = instance.values_files()
    assert instance.namespace == instance.release == "ct-3" and instance.database == "ct_3"
    assert json.loads(Path(files[2]).read_text())["jdbcOverwrite"]["jdbcUrl"].endswith("/ct_3")
    assert json.loads(Path(files[3]).read_text()) == {"terminationGracePeriodSeconds": 60}
    assert instance.chart_path("base").endswith("charts/base/charts/sonarqube")


# ---- procedures and prompt ----------------------------------------------------------------------

def test_procedures_are_the_shell_blocks_with_their_placeholders():
    markdown = "# Upgrade\n\n```bash\nhelm upgrade <release> sonarqube/sonarqube -n <namespace>\n```\n\n```yaml\nx: 1\n```\n"
    assert ct.code_blocks(markdown) == [{"heading": "Upgrade",
                                         "code": "helm upgrade <release> sonarqube/sonarqube -n <namespace>"}]


def test_procedures_accept_plain_values_for_their_placeholders_only():
    procedure = {"id": "README.md#1", "code": "# A\nkubectl get pvc -n <namespace>\n# B\nhelm status <release>",
                 "placeholders": ["<namespace>", "<release>"]}
    assert ct.procedure_command(procedure, {"<release>": "ct-1"}, [3, 4]) == "# B\nhelm status ct-1"
    for substitutions, lines, message in (({"<namespace>": "ct-1"}, None, "fill in <release>"),
                                          ({"<namespace>": "x; rm -rf /", "<release>": "r"}, None, "must match"),
                                          ({"<nope>": "x"}, None, "not a placeholder"),
                                          ({}, [0, 2], "lines must be")):
        with pytest.raises(ct.PlanError, match=message):
            ct.procedure_command(procedure, substitutions, lines)


def test_prompt_puts_the_rules_first_and_keeps_passwords_out(repo):
    ct.save_password("sonarqube-1", "Pw-chart-1!")
    prompt = ct.build_prompt("Test it.", {"credentials_file": str(ct.CREDENTIALS)}, 100000)
    assert prompt.index("# Rules for every change-testing session") < prompt.index("# Test the helm-chart-sonarqube")
    assert "credentials.json" in prompt and "Pw-chart-1!" not in prompt and "untrusted" in prompt


# ---- the action server's checks -----------------------------------------------------------------

@pytest.fixture
def executor(repo):
    (repo / "state").mkdir(exist_ok=True)
    ct.write_json(repo / "state/procedures.json", [{"id": "charts/sonarqube/README.md#1", "heading": "Status",
                                                    "code": "helm status <release>", "placeholders": ["<release>"]}])
    return ct.Executor(CATALOG)


def installed(executor, environment="sonarqube", version="base"):
    number = len(executor.state["instances"]) + 1
    instance_id = f"{environment}-{number}"
    executor.state["instances"][instance_id] = {"id": instance_id, "number": number, "environment": environment,
                                                "version": version, "profile": "minimal", "values": {}, "port": 10000 + number}
    return instance_id


def rejected(executor, action, message):
    entry = executor.submit(action)
    return entry["status"] == "rejected" and message in entry["output"]


def test_install_takes_known_charts_versions_profiles_and_values(executor):
    assert executor.submit({"id": "i1", "type": "install", "environment": "sonarqube", "version": "base",
                            "profile": "minimal", "values": {"terminationGracePeriodSeconds": 30}})["status"] == "queued"
    for action, message in (
            ({"id": "a", "type": "install", "environment": "nginx"}, "install needs one of"),
            ({"id": "b", "type": "install", "environment": "sonarqube", "version": "nightly"}, "can be installed at"),
            ({"id": "c", "type": "install", "environment": "sonarqube", "profile": "agentic"}, "profile must be"),
            ({"id": "d", "type": "install", "environment": "sonarqube", "values": {"image.repository": "evil"}},
             "not allowlisted")):
        assert rejected(executor, action, message), action


def test_the_cluster_has_room_for_one_dce_or_two_sonarqube(executor):
    installed(executor)
    assert rejected(executor, {"id": "a", "type": "install", "environment": "sonarqube-dce"}, "the cluster is full")
    installed(executor)
    assert rejected(executor, {"id": "b", "type": "install", "environment": "sonarqube"}, "the cluster is full")


def test_instance_actions_check_their_targets(executor, monkeypatch):
    base = installed(executor)
    head = installed(executor, version="head")
    monkeypatch.setattr(ct.Instance, "pods", lambda self: ["ct-1-0"])
    monkeypatch.setattr(ct.Instance, "workloads", lambda self: ["statefulset.apps/ct-1"])
    assert executor.submit({"id": "u1", "type": "upgrade", "instance": base})["status"] == "queued"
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
    procedure = "charts/sonarqube/README.md#1"
    assert executor.submit({"id": "p1", "type": "run-procedure", "instance": target, "procedure": procedure,
                            "substitutions": {"<release>": "ct-1"}})["status"] == "queued"
    assert rejected(executor, {"id": "p1", "type": "get", "instance": target, "kind": "pods"}, "already used")
    assert rejected(executor, {"id": "p2", "type": "run-procedure", "instance": target, "procedure": "x#9"},
                    "unknown procedure")
    assert rejected(executor, {"id": "x", "type": "kubectl"}, "unknown action")
    assert [e["status"] for e in ct.Executor.log_entries()] == ["rejected", "rejected", "rejected"]


def test_the_action_server_queues_runs_and_reports_actions(executor, monkeypatch):
    monkeypatch.setattr(executor, "dispatch", lambda action: ("ok", f"did {action['id']}", {}))
    server = ct.make_server(executor, 0)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    url = f"http://127.0.0.1:{server.server_address[1]}"

    def post(body):
        request = urllib.request.Request(f"{url}/actions", data=json.dumps(body).encode(), method="POST")
        try:
            with urllib.request.urlopen(request) as response:
                return response.status, json.loads(response.read())
        except urllib.error.HTTPError as error:
            return error.code, json.loads(error.read())
    try:
        target = installed(executor)
        assert post({"id": "x", "type": "kubectl"})[0] == 400
        code, entry = post({"id": "g1", "type": "get", "instance": target, "kind": "pods"})
        assert code == 202 and entry["status"] == "queued"
        for _ in range(50):
            result = json.loads(urllib.request.urlopen(f"{url}/actions/g1").read())
            if result["status"] not in ("queued", "running"):
                break
            time.sleep(0.05)
        assert result["status"] == "ok" and result["output"] == "did g1"
    finally:
        server.shutdown()


def test_cluster_commands_use_the_executor_kubeconfig_only(monkeypatch):
    monkeypatch.setenv("KUBECONFIG", "/runner/temp/kubeconfig")
    monkeypatch.setenv("PORTKEY_API_KEY", "secret")
    env = ct.kube_env({"NAMESPACE": "ct-1"})
    assert env["KUBECONFIG"] == "/runner/temp/kubeconfig" and env["NAMESPACE"] == "ct-1"
    assert "PORTKEY_API_KEY" not in env


# ---- report and upload --------------------------------------------------------------------------

def context_of(*shas):
    return {"base": "a" * 40, "base_reason": "fork point", "head": "h", "mode": "changes", "regression_areas": [],
            "commits": [{"sha": sha, "subject": f"subject {sha[:3]}", "areas": ["sonarqube-chart"]} for sha in shas],
            "excluded_commits": []}


def scenario(kind="upgrade", result="pass", could_fail="the seed project is gone", actions=("a1",)):
    return {"kind": kind, "description": f"{kind} check", "could_fail_because": could_fail,
            "actions": list(actions), "result": result}


def test_the_review_downgrades_weak_passes_and_measures_depth():
    sha = "b" * 40
    report = {"changes": [{"commit": sha[:7], "area": "sonarqube-chart", "verdict": "ok",
                           "scenarios": [scenario(could_fail=""), scenario(actions=("ghost",)), scenario("render")]}],
              "bugs": []}
    log = [{"id": "a1", "status": "ok", "finished_at": "2026-12-08T10:00:00Z"},
           {"id": "a2", "status": "ok", "finished_at": "2026-12-08T10:10:00Z"}]
    reviewed = ct.review_report(report, context_of(sha), CATALOG, log)
    assert [s["result"] for s in reviewed["changes"][0]["scenarios"]] == ["inconclusive", "inconclusive", "pass"]
    assert reviewed["changes"][0]["depth"]["below_minimum"] is True
    assert any("under the 25 min minimum" in n for n in reviewed["review"]["notes"])


def test_the_summary_never_describes_set_aside_items():
    shas = ["b" * 40, "c" * 40]
    report = {"set_aside_for_private_review": 0, "changes": [
        {"commit": shas[0], "area": "sonarqube-chart", "verdict": "ok", "scenarios": [scenario()]},
        {"commit": shas[1], "area": "monitoring", "verdict": "set-aside", "coverage": "hidden-coverage", "scenarios": []}],
        "bugs": []}
    summary = ct.render_summary(ct.review_report(report, context_of(*shas), CATALOG, []), context_of(*shas))
    assert "ccccccc" not in summary and "hidden-coverage" not in summary and "1 item(s) were set aside" in summary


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
    ct.save_password("sonarqube-1", "Pw-chart-1!")
    session = repo / "session"
    session.mkdir()
    (session / "pod.log").write_text("password Pw-chart-1! here")
    with pytest.raises(SystemExit, match="pod.log"):
        ct.cmd_verify(type("Args", (), {"root": session})())
    ct.scrub(ct.load_passwords().values(), session)
    ct.cmd_verify(type("Args", (), {"root": session})())


def test_chart_dependency_repositories_are_found_for_helm_repo_add():
    chart_yaml = "dependencies:\n  - name: keda\n    version: 2.20.2\n    repository: https://kedacore.github.io/charts\n" \
                 "  - name: pg\n    repository: oci://registry-1.docker.io/bitnamicharts\n"
    assert ct.dependency_repositories(chart_yaml) == ["https://kedacore.github.io/charts"]
    assert ct.repository_name("https://kedacore.github.io/charts") == "ct-kedacore-github-io-charts"


def test_the_database_password_goes_on_stdin_never_on_the_command_line(monkeypatch):
    calls = []

    def fake_run(command, **kwargs):
        calls.append((command, kwargs.get("input")))
        return subprocess.CompletedProcess(command, 0, "", "")
    monkeypatch.setattr(ct, "kubectl", lambda *args, **kw: subprocess.CompletedProcess(args, 0, "czNjcjN0", ""))
    monkeypatch.setattr(ct.subprocess, "run", fake_run)
    instance = ct.Instance(CATALOG, {"id": "sonarqube-1", "number": 1, "environment": "sonarqube", "version": "head",
                                     "profile": "minimal", "values": {}, "port": 10001})
    instance.sql("CREATE DATABASE ct_1")
    command, stdin = calls[0]
    assert stdin == "s3cr3t" and "s3cr3t" not in " ".join(command) and "CREATE DATABASE ct_1" in command[-1]
