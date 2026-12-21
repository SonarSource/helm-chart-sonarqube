#!/usr/bin/env bash

set -euo pipefail

# Runs a line's chart-testing install once per scenario prepared by prerelease_values.py, and checks
# that the server reports the version of the build under test before the release is removed.
# usage: prerelease_kind_test.sh LINE_DIR CHART PLAN_FILE
LINE_DIR="${1:?checkout of the line}"
CHART="${2:?sonarqube or sonarqube-dce}"
PLAN_FILE="${3:?output of prerelease_values.py}"
NAMESPACE="${NAMESPACE:-test}"
LOCAL_PORT="${LOCAL_PORT:-19000}"

# The chart's releases in the namespace, sorted; helm list shows every status.
releases() {
  helm list -n "${NAMESPACE}" -o json | jq -r --arg chart "${CHART}" \
    '.[] | select(.chart | test("^" + $chart + "-[0-9]")) | .name' | sort
}

server_version() {
  local release="${1}" service pid version=""
  service=$(kubectl get service -n "${NAMESPACE}" -l release="${release}" -o json | jq -r --arg chart "${CHART}" \
    '.items[] | select(.spec.selector.app == $chart and any(.spec.ports[]; .name == "http")) | .metadata.name' | head -n 1)
  [[ -n "${service}" ]] || { echo "no SonarQube service for release ${release}" >&2; return 1; }
  kubectl port-forward -n "${NAMESPACE}" "service/${service}" "${LOCAL_PORT}:http" > /dev/null &
  pid=$!
  for _ in $(seq 1 30); do
    version=$(curl -sf "http://localhost:${LOCAL_PORT}/api/server/version" || true)
    [[ -n "${version}" ]] && break
    sleep 2
  done
  kill "${pid}" 2> /dev/null || true
  wait "${pid}" 2> /dev/null || true
  echo "${version}"
}

remove() {
  local release="${1}" claims
  helm uninstall "${release}" -n "${NAMESPACE}" --wait --timeout 300s || true
  # By name, or by label: the Data Center search claims are named after fullnameOverride.
  claims=$(kubectl get pvc -n "${NAMESPACE}" -o json | jq -r --arg release "${release}" '.items[].metadata
    | select((.name | contains($release)) or .labels.release == $release
      or .labels["app.kubernetes.io/instance"] == $release) | "pvc/" + .name' || true)
  if [[ -n "${claims}" ]]; then
    # shellcheck disable=SC2086 # one claim per word
    kubectl delete -n "${NAMESPACE}" --wait=false --ignore-not-found ${claims} \
      || echo "::warning::could not delete the claims of release ${release}"
  fi
}

# A failed command fails its scenario only: the loop goes on with the next one.
failures=0
initial=$(releases) || initial=unknown
while read -r entry; do
  scenario=$(jq -r .scenario <<< "${entry}")
  chart_dir=$(jq -r .chart_dir <<< "${entry}")
  expected=$(jq -r .version <<< "${entry}")
  echo "::group::${CHART} ${scenario} (expects ${expected})"
  result=ok
  new=''
  if ! before=$(releases); then
    result="could not list the ${CHART} releases before the install"
  else
    if ! ct install --config "${LINE_DIR}/ct-${CHART}-test.yaml" --charts "${chart_dir}" --namespace "${NAMESPACE}" --skip-clean-up; then
      result="ct install failed"
    fi
    # The release this install created, not one an earlier scenario left behind.
    if after=$(releases); then
      new=$(comm -13 <(echo "${before}") <(echo "${after}") | grep . || true)
    elif [[ "${result}" == ok ]]; then
      result="could not list the ${CHART} releases after the install"
    fi
  fi
  release=$(head -n 1 <<< "${new}")
  if [[ "${result}" == ok && -z "${release}" ]]; then
    result="no ${CHART} release found after the install"
  elif [[ "${result}" == ok && "${new}" != "${release}" ]]; then
    result="more than one new ${CHART} release: ${new//$'\n'/ }"
  fi
  if [[ "${result}" == ok ]]; then
    actual=$(server_version "${release}") || actual=''
    [[ "${actual}" == "${expected}" ]] || result="server version is '${actual}', expected '${expected}'"
  fi
  for created in ${new}; do
    remove "${created}"
  done
  echo "::endgroup::"
  if [[ "${result}" == ok ]]; then
    echo "${CHART} ${scenario}: OK (${expected})"
  else
    echo "::error::${CHART} ${scenario}: ${result}"
    failures=$((failures + 1))
  fi
done < "${PLAN_FILE}"

# A release a scenario couldn't name (its listing failed) is removed here.
if [[ "${initial}" != unknown ]] && left=$(releases); then
  for created in $(comm -13 <(echo "${initial}") <(echo "${left}")); do
    remove "${created}"
  done
fi

[[ "${failures}" == 0 ]]
