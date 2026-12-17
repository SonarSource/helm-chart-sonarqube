"""Point a chart's CI scenarios at the pre-release images, in a copy of the chart.

Usage:
    prerelease_values.py --chart DIR --builds JSON --output DIR

--builds maps each edition built for the line to its version, e.g.
{"community": "27.1.0.137309", "enterprise": "2027.1.0.137309"}; the images are
sonarqube-prerelease:<version>-<edition>, loaded into the cluster beforehand.

For each ci/*.yaml of the chart, writes <output>/<name>/ (the chart with only that scenario)
and prints one JSON line: the scenario, the editions its images need and the version the
server must report. Each scenario keeps its settings; only the SonarQube images change:
- sonarqube-dce: the application and search nodes run the Data Center build;
- sonarqube, `edition:` set: that edition's build;
- sonarqube, Community Build: the Community Build build, or, on a line that releases none,
  the Developer build in its place.
"""

import argparse
import json
import shutil
import sys
from pathlib import Path

import yaml

REPOSITORY = 'sonarqube-prerelease'


class ValuesError(Exception):
    pass


def image(edition, builds, suffix=''):
    if edition not in builds:
        raise ValuesError(f'no {edition} build for this line')
    return {'repository': REPOSITORY, 'tag': f'{builds[edition]}-{edition}{suffix}', 'pullPolicy': 'Never'}


def retarget(chart, values, builds):
    """The scenario's values with the pre-release images, the editions used and the expected version."""
    values = dict(values or {})
    if chart == 'sonarqube-dce':
        for key, suffix in (('ApplicationNodes', '-app'), ('searchNodes', '-search')):
            node = dict(values.get(key) or {})
            node['image'] = {**(node.get('image') or {}), **image('datacenter', builds, suffix)}
            values[key] = node
        return values, ['datacenter'], builds['datacenter']
    if chart != 'sonarqube':
        raise ValuesError(f"unknown chart '{chart}'")
    community = values.get('community') or {}
    if community.get('enabled'):
        if 'community' in builds:
            edition = 'community'
        else:
            edition = 'developer'
            values['community'] = {**community, 'enabled': False}
            values['edition'] = edition
    elif values.get('edition') in ('developer', 'enterprise'):
        edition = values['edition']
    else:
        raise ValuesError('the scenario sets neither community.enabled nor edition: developer or enterprise')
    values['image'] = {**(values.get('image') or {}), **image(edition, builds)}
    return values, [edition], builds[edition]


def prepare(chart_dir, builds, output):
    """One chart copy per scenario; returns the plan, one entry per scenario."""
    chart = chart_dir.name
    scenarios = sorted((chart_dir / 'ci').glob('*.yaml'))
    if not scenarios:
        raise ValuesError(f'{chart_dir}/ci has no values file')
    plan = []
    for scenario in scenarios:
        values, editions, version = retarget(chart, yaml.safe_load(scenario.read_text()), builds)
        target = output / scenario.stem / chart
        shutil.rmtree(target, ignore_errors=True)
        shutil.copytree(chart_dir, target, ignore=shutil.ignore_patterns('ci'))
        (target / 'ci').mkdir()
        (target / 'ci' / scenario.name).write_text(yaml.safe_dump(values, sort_keys=False))
        plan.append({'scenario': scenario.name, 'chart_dir': str(target), 'editions': editions, 'version': version})
    return plan


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument('--chart', type=Path, required=True)
    parser.add_argument('--builds', required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args(argv)
    try:
        plan = prepare(args.chart, json.loads(args.builds), args.output)
    except ValuesError as error:
        print(f'::error::{args.chart}: {error}', file=sys.stderr)
        return 1
    for entry in plan:
        print(json.dumps(entry))
    return 0


if __name__ == '__main__':
    sys.exit(main())
