"""Each CI scenario gets the pre-release images in its own chart copy, and keeps its other settings."""
import importlib.util
import json
from pathlib import Path

import pytest
import yaml

spec = importlib.util.spec_from_file_location("prerelease_values", Path(__file__).parents[1] / "prerelease_values.py")
values = importlib.util.module_from_spec(spec)
spec.loader.exec_module(values)

REPO_ROOT = Path(__file__).parents[3]
MASTER = {"community": "27.1.0.137309", "developer": "2027.1.0.137309", "enterprise": "2027.1.0.137309",
          "datacenter": "2027.1.0.137309"}
RELEASE = {"developer": "2026.1.10.136923", "enterprise": "2026.1.10.136923", "datacenter": "2026.1.10.136923"}


def chart(tmp_path, name, scenarios):
    root = tmp_path / "line" / name
    (root / "ci").mkdir(parents=True)
    (root / "templates").mkdir()
    (root / "Chart.yaml").write_text(f"name: {name}\nversion: 1.0.0\n")
    (root / "templates" / "x.yaml").write_text("{}\n")
    for file, content in scenarios.items():
        (root / "ci" / file).write_text(content)
    return root


def written(entry):
    return yaml.safe_load((Path(entry["chart_dir"]) / "ci" / entry["scenario"]).read_text())


def original(chart_name, scenario):
    return yaml.safe_load((REPO_ROOT / "charts" / chart_name / "ci" / scenario).read_text()) or {}


def live_scenarios(chart_name):
    return {path.name for path in (REPO_ROOT / "charts" / chart_name / "ci").glob("*.yaml")}


def without(mapping, *keys):
    return {key: value for key, value in (mapping or {}).items() if key not in keys}


def prerelease_image(original_image, tag):
    return {**(original_image or {}), "repository": "sonarqube-prerelease", "tag": tag, "pullPolicy": "Never"}


# These compare with the ci/ files as they are, so editing a scenario doesn't break them.
def test_master_scenarios_of_the_sonarqube_chart(tmp_path):
    plan = values.prepare(REPO_ROOT / "charts/sonarqube", MASTER, tmp_path / "out")
    assert {entry["scenario"] for entry in plan} == live_scenarios("sonarqube")
    for entry in plan:
        before, after = original("sonarqube", entry["scenario"]), written(entry)
        edition = "community" if (before.get("community") or {}).get("enabled") else before["edition"]
        assert entry["editions"] == [edition]
        assert entry["version"] == MASTER[edition]
        assert after["image"] == prerelease_image(before.get("image"), f"{MASTER[edition]}-{edition}")
        assert without(after, "image") == without(before, "image"), "the scenario's other settings stay"


def test_master_scenarios_of_the_dce_chart(tmp_path):
    plan = values.prepare(REPO_ROOT / "charts/sonarqube-dce", MASTER, tmp_path / "out")
    assert {entry["scenario"] for entry in plan} == live_scenarios("sonarqube-dce")
    for entry in plan:
        before, after = original("sonarqube-dce", entry["scenario"]), written(entry)
        assert entry["editions"] == ["datacenter"]
        assert entry["version"] == MASTER["datacenter"]
        for key, suffix in (("ApplicationNodes", "app"), ("searchNodes", "search")):
            node = before.get(key) or {}
            assert after[key]["image"] == prerelease_image(node.get("image"), f"{MASTER['datacenter']}-datacenter-{suffix}")
            assert without(after[key], "image") == without(node, "image")
        assert without(after, "ApplicationNodes", "searchNodes") == without(before, "ApplicationNodes", "searchNodes")


def test_each_scenario_gets_its_own_chart_copy_and_the_checkout_stays_untouched(tmp_path):
    before = (REPO_ROOT / "charts/sonarqube/ci/ci-values.yaml").read_text()
    plan = values.prepare(REPO_ROOT / "charts/sonarqube", MASTER, tmp_path / "out")
    for entry in plan:
        copy = Path(entry["chart_dir"])
        assert copy.name == "sonarqube"
        assert [p.name for p in (copy / "ci").iterdir()] == [entry["scenario"]]
        assert (copy / "Chart.yaml").read_text() == (REPO_ROOT / "charts/sonarqube/Chart.yaml").read_text()
        assert (copy / "templates").is_dir()
    assert (REPO_ROOT / "charts/sonarqube/ci/ci-values.yaml").read_text() == before


def test_a_line_without_community_build_runs_the_developer_build_in_that_scenario(tmp_path):
    root = chart(tmp_path, "sonarqube", {"ci-values.yaml": (
        'community:\n  enabled: true\n  buildNumber: "26.1.0.118079"\n'
        'image:\n  pullSecrets:\n    - name: pullsecret\n  repository: "sonarsource/sonarqube"\n'
        '  tag: "26.1.0.118079-master-community"\nmonitoringPasscode: "test"\n')})
    [entry] = values.prepare(root, RELEASE, tmp_path / "out")
    assert entry["editions"] == ["developer"]
    assert entry["version"] == "2026.1.10.136923"
    result = written(entry)
    assert result["community"]["enabled"] is False
    assert result["edition"] == "developer"
    assert result["image"]["tag"] == "2026.1.10.136923-developer"
    assert result["monitoringPasscode"] == "test"


def test_the_2025_4_dce_scenario_with_its_bundled_database(tmp_path):
    root = chart(tmp_path, "sonarqube-dce", {"cirrus-values.yaml": (
        "searchNodes:\n  replicaCount: 3\n  image:\n    repository: sonarsource/sonarqube\n"
        "    tag: 2025.4.12-master-datacenter-search\nApplicationNodes:\n  image:\n    repository: sonarsource/sonarqube\n"
        "    tag: 2025.4.12-master-datacenter-app\npostgresql:\n  enabled: true\n")})
    [entry] = values.prepare(root, {**RELEASE, "datacenter": "2025.4.13.136828"}, tmp_path / "out")
    result = written(entry)
    assert result["searchNodes"]["image"]["tag"] == "2025.4.13.136828-datacenter-search"
    assert result["ApplicationNodes"]["image"]["tag"] == "2025.4.13.136828-datacenter-app"
    assert result["postgresql"] == {"enabled": True}


def test_a_scenario_without_image_settings_gets_them(tmp_path):
    root = chart(tmp_path, "sonarqube", {"ci-values.yaml": "edition: developer\n"})
    [entry] = values.prepare(root, RELEASE, tmp_path / "out")
    assert written(entry)["image"] == {"repository": "sonarqube-prerelease", "tag": "2026.1.10.136923-developer",
                                       "pullPolicy": "Never"}


@pytest.mark.parametrize("scenario,message", [
    ("monitoringPasscode: test\n", "neither community.enabled nor edition"),
    ("edition: datacenter\n", "neither community.enabled nor edition"),
    ("", "neither community.enabled nor edition"),
])
def test_an_unknown_scenario_fails(tmp_path, scenario, message):
    root = chart(tmp_path, "sonarqube", {"ci-values.yaml": scenario})
    with pytest.raises(values.ValuesError, match=message):
        values.prepare(root, MASTER, tmp_path / "out")


def test_a_missing_build_fails(tmp_path):
    root = chart(tmp_path, "sonarqube", {"agentic-values.yaml": "edition: enterprise\n"})
    with pytest.raises(values.ValuesError, match="no enterprise build"):
        values.prepare(root, {"developer": "1.2.3.4"}, tmp_path / "out")


def test_a_chart_without_scenarios_fails(tmp_path):
    root = chart(tmp_path, "sonarqube", {})
    with pytest.raises(values.ValuesError, match="has no values file"):
        values.prepare(root, MASTER, tmp_path / "out")


def test_the_command_prints_one_line_per_scenario(tmp_path, capsys):
    assert values.main(["--chart", str(REPO_ROOT / "charts/sonarqube"), "--builds", json.dumps(MASTER),
                        "--output", str(tmp_path / "out")]) == 0
    lines = [json.loads(line) for line in capsys.readouterr().out.splitlines()]
    assert [entry["scenario"] for entry in lines] == sorted(live_scenarios("sonarqube"))


def test_the_command_reports_errors_as_annotations(tmp_path, capsys):
    root = chart(tmp_path, "sonarqube", {"ci-values.yaml": "{}\n"})
    assert values.main(["--chart", str(root), "--builds", "{}", "--output", str(tmp_path / "out")]) == 1
    assert "::error::" in capsys.readouterr().err
