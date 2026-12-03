#!/usr/bin/env bash
# The kind acceptance run of SDD section 11.2. It builds every image from
# source, installs the chart with Debezium and the helm test pod, deploys the
# example app, and runs the reference scenarios inside the cluster. It then
# breaks one expectation and requires exit 1 from the same pod.
#
# The script writes its own kubeconfig and refuses any other context, so it
# never touches a cluster in the default kubeconfig.
set -euo pipefail

CLUSTER="${CITADEL_E2E_CLUSTER:-citadel-e2e}"
NAMESPACE=citadel-e2e
RELEASE=e2e
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
PACK="$ROOT/examples/reference"

export KUBECONFIG="${CITADEL_E2E_KUBECONFIG:-/tmp/${CLUSTER}.kubeconfig}"

log() { printf '==> %s\n' "$*"; }

if ! kind get clusters | grep -qx "$CLUSTER"; then
  log "create the kind cluster $CLUSTER"
  kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" --wait 120s
fi
kind get kubeconfig --name "$CLUSTER" >"$KUBECONFIG"

context="$(kubectl config current-context)"
if [[ "$context" != "kind-$CLUSTER" ]]; then
  echo "refuse to run: the context is $context and must be kind-$CLUSTER" >&2
  exit 2
fi

log "build the images from source"
for component in event-trigger event-capture example-app citadel; do
  docker build -q -t "citadel-e2e/$component:e2e" -f "$ROOT/cmd/$component/Dockerfile" "$ROOT" >/dev/null
  kind load docker-image --name "$CLUSTER" "citadel-e2e/$component:e2e" >/dev/null
done

kubectl create namespace "$NAMESPACE" --dry-run=client -o yaml | kubectl apply -f - >/dev/null

# pack_configmaps writes the scenario pack of a directory into the ConfigMaps
# that deploy/kind/values-e2e.yaml mounts.
pack_configmaps() {
  local dir="$1"
  kubectl -n "$NAMESPACE" create configmap e2e-pack-config --from-file=citadel.yaml="$dir/citadel.yaml" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NAMESPACE" create configmap e2e-pack-scenarios --from-file="$dir/scenarios" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NAMESPACE" create configmap e2e-pack-payloads --from-file="$dir/payloads" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NAMESPACE" create configmap e2e-pack-wiremock-mappings --from-file="$dir/wiremock/mappings" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NAMESPACE" create configmap e2e-pack-wiremock-webhooks --from-file="$dir/wiremock/webhooks" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
  kubectl -n "$NAMESPACE" create configmap e2e-pack-contracts --from-file="$dir/contracts" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
}

log "load the reference pack"
pack_configmaps "$PACK"

# Debezium restarts until the example app creates the outbox table, so a
# helm --wait before the app exists never ends.
log "install the chart as $RELEASE in $NAMESPACE"
helm upgrade --install "$RELEASE" "$ROOT/deploy/helm/citadel-stack" \
  --namespace "$NAMESPACE" -f "$ROOT/deploy/kind/values-e2e.yaml" --timeout 5m >/dev/null

log "deploy the example app"
kubectl -n "$NAMESPACE" apply -f "$ROOT/deploy/kind/example-app.yaml" >/dev/null
for deployment in example-app "$RELEASE"-rabbitmq "$RELEASE"-app-db "$RELEASE"-wiremock \
  "$RELEASE"-event-trigger "$RELEASE"-event-capture "$RELEASE"-debezium; do
  kubectl -n "$NAMESPACE" rollout status deployment/"$deployment" --timeout 5m
done

# test_exit_code runs helm test and prints the exit code of the citadel pod.
test_exit_code() {
  helm test "$RELEASE" --namespace "$NAMESPACE" --timeout 5m >/dev/null 2>&1 || true
  kubectl -n "$NAMESPACE" get pod "$RELEASE-citadel-test" \
    -o jsonpath='{.status.containerStatuses[0].state.terminated.exitCode}'
}

log "run the reference scenarios with helm test"
code="$(test_exit_code)"
if [[ "$code" != "0" ]]; then
  kubectl -n "$NAMESPACE" logs "$RELEASE-citadel-test" || true
  echo "FAIL: the reference scenarios exited $code, want 0" >&2
  exit 1
fi
log "the reference scenarios passed with exit 0"

log "break one expectation and run again"
broken="$(mktemp -d)"
trap 'rm -rf "$broken"; pack_configmaps "$PACK"' EXIT
cp -R "$PACK/." "$broken/"
sed -i.bak 's/articleTitle: "Simulated Article for Integration Test"/articleTitle: "A title that the upstream never sent"/' \
  "$broken/scenarios/editorial-assignment-happy-path.yaml"
rm "$broken/scenarios/"*.bak
pack_configmaps "$broken"
code="$(test_exit_code)"
if [[ "$code" != "1" ]]; then
  kubectl -n "$NAMESPACE" logs "$RELEASE-citadel-test" || true
  echo "FAIL: the broken expectation exited $code, want 1" >&2
  exit 1
fi
log "the broken expectation failed with exit 1"
log "PASS"
