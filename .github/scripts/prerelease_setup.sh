#!/usr/bin/env bash

set -euo pipefail

# Prepares the kind cluster for a line's kind tests as that line's own CI does: Istio, the
# pull secret, and the external PostgreSQL and agentic dependencies when the line has them.
# usage: prerelease_setup.sh LINE_DIR CHART  (DOCKER_USERNAME and DOCKER_PASSWORD set)
LINE_DIR="${1:?checkout of the line}"
CHART="${2:?sonarqube or sonarqube-dce}"
NAMESPACE="${NAMESPACE:-test}"
: "${DOCKER_USERNAME:?}" "${DOCKER_PASSWORD:?}"

helm repo add istio https://blob.istio.io/istio-release/charts
kubectl create namespace istio-system --dry-run=client -o yaml | kubectl apply -f -
helm upgrade -i istio-base istio/base -n istio-system --set defaultRevision=default --set global.proxy.holdApplicationUntilProxyStarts=true --wait
helm upgrade -i istiod istio/istiod --set global.proxy.holdApplicationUntilProxyStarts=true --set resources.requests.cpu=100m -n istio-system --wait
kubectl create namespace "${NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
kubectl label namespace "${NAMESPACE}" istio-injection=enabled --overwrite

if [[ -x "${LINE_DIR}/.github/scripts/setup_external_postgres.sh" ]]; then
  NAMESPACE="${NAMESPACE}" "${LINE_DIR}/.github/scripts/setup_external_postgres.sh"
fi

kubectl create secret docker-registry pullsecret --namespace "${NAMESPACE}" --docker-username="${DOCKER_USERNAME}" \
  --docker-password="${DOCKER_PASSWORD}" --dry-run=client -o yaml | kubectl apply -f -

if ! grep -qs agentic-ci-instance-secret "${LINE_DIR}/charts/${CHART}"/ci/*.yaml; then
  exit 0
fi
kubectl create secret generic agentic-ci-instance-secret --namespace "${NAMESPACE}" \
  --from-literal=instance-secret="$(openssl rand -hex 32)" --dry-run=client -o yaml | kubectl apply -f -
if [[ "${CHART}" == sonarqube ]]; then
  NAMESPACE="${NAMESPACE}" "${LINE_DIR}/.github/scripts/setup_s3mock.sh"
else
  # The DCE scenario turns the key derivation hook off: its Secrets are created here, as in build.yml.
  for consumer in orchestrator hunter sqs; do
    kubectl create secret generic "sonarqube-dce-ci-agentic-keys-${consumer}" --namespace "${NAMESPACE}" \
      --from-literal=orchestrator-to-hunter="$(openssl rand -hex 32)" \
      --from-literal=orchestrator-to-remediation="$(openssl rand -hex 32)" \
      --from-literal=remediation-to-sqs="$(openssl rand -hex 32)" \
      --from-literal=agentic-shared="$(openssl rand -hex 32)" \
      --dry-run=client -o yaml | kubectl apply -f -
  done
fi
