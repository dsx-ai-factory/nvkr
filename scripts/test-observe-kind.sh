#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Prerequisites: repository Go version, kind v0.31.0, kubectl, jq, sha256sum,
# and a working container provider. Install kind with:
#   go install sigs.k8s.io/kind@v0.31.0
# For Podman: KIND_EXPERIMENTAL_PROVIDER=podman bash scripts/test-observe-kind.sh
# Reports stay private on this machine; never upload the temporary root.
set -euo pipefail
umask 077

repo=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)
cd "$repo"
export GOTOOLCHAIN=local
export GOMAXPROCS=${GOMAXPROCS:-2}
for tool in go kind kubectl jq sha256sum; do
  command -v "$tool" >/dev/null || { echo "Missing prerequisite: $tool" >&2; exit 1; }
done
[[ $(go env GOVERSION) == "go$(cat .go-version)" ]] || { echo 'Use the repository Go version.' >&2; exit 1; }
[[ $(kind version) == 'kind v0.31.0 '* ]] || { echo 'Install kind v0.31.0 as documented above.' >&2; exit 1; }

root=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-observe-kind.XXXXXXXX")
root=$(cd "$root" && pwd -P)
private="$root/private"
reports="$root/reports"
mkdir "$private" "$reports"
cluster="observe-$(basename "$root" | tr '[:upper:].' '[:lower:]-')"
cluster_attempted=false
cleanup() {
  local result=$?
  trap - EXIT INT TERM
  # No background processes: all tools are foreground children joined by Bash.
  # Try deletion even after partial cluster creation; never delete another cluster.
  if [[ $cluster_attempted == true ]]; then
    if ! kind delete cluster --name "$cluster" >"$private/cleanup.log" 2>&1; then
      echo "Cluster cleanup failed; private recovery files retained at $private" >&2
      exit 1
    fi
  fi
  rm -rf -- "$private"
  echo "Private diagnostic reports: $reports"
  exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Explicit kubeconfig prevents kind/kubectl from changing the caller's context.
cluster_attempted=true
if ! kind create cluster --name "$cluster" --kubeconfig "$private/admin.kubeconfig" --wait 120s >"$private/create.log" 2>&1; then
  echo 'kind cluster creation failed; no live observation acceptance established.' >&2
  exit 1
fi
admin() { kubectl --kubeconfig "$private/admin.kubeconfig" --context "kind-$cluster" --request-timeout=30s "$@"; }
reader() { kubectl --kubeconfig "$private/reader.kubeconfig" --context observe --request-timeout=30s "$@"; }

# These are native manifests from registry.k8s.io/pause's 3.10 and 3.9 indexes,
# checked against the public registry on 2026-12-15. Native pins avoid treating
# an index digest as an independently observed platform-child digest.
architecture=$(admin get nodes -o json | jq -er '[.items[].status.nodeInfo.architecture] | unique | select(length == 1) | .[0]')
case "$architecture" in
  amd64)
    before=sha256:7c38f24774e3cbd906d2d33c38354ccf787635581c122965132c9bd309754d4a
    after=sha256:8d4106c88ec0bd28001e34c975d65175d994072d65341f62a8ab0754b0fafe10
    ;;
  arm64)
    before=sha256:e50b7059b633caf3c1449b8da680d11845cda4506b513ee7a2de00725f0a34a7
    after=sha256:3ec98b8452dc8ae265a6917dfb81587ac78849e520d5dbba6de524851d20eca6
    ;;
  *) echo 'Only AMD64 and ARM64 nodes are supported.' >&2; exit 1 ;;
esac
image=registry.k8s.io/pause

admin apply -f - >"$private/setup.log" <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: observe-test
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: observer
  namespace: observe-test
automountServiceAccountToken: false
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: observe-reader
rules:
  - apiGroups: [""]
    resources: [namespaces]
    resourceNames: [kube-system]
    verbs: [get]
  - apiGroups: [""]
    resources: [nodes]
    verbs: [list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: observe-reader
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: observe-reader
subjects:
  - kind: ServiceAccount
    name: observer
    namespace: observe-test
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: observe-pods
  namespace: observe-test
rules:
  - apiGroups: [""]
    resources: [pods]
    verbs: [get, list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: observe-pods
  namespace: observe-test
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: observe-pods
subjects:
  - kind: ServiceAccount
    name: observer
    namespace: observe-test
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: observed
  namespace: observe-test
spec:
  replicas: 1
  # Ensure no terminating old Pod can overlap the single-row observation.
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: observe-kind
  template:
    metadata:
      labels:
        app: observe-kind
    spec:
      automountServiceAccountToken: false
      terminationGracePeriodSeconds: 1
      containers:
        - name: pause
          image: $image@$before
          resources:
            requests:
              cpu: 10m
              memory: 8Mi
            limits:
              memory: 32Mi
EOF

go build -o "$private/nvkr" ./cmd/nvkr

# TokenRequest supplies a short-lived embedded token, without creating or reading
# a Secret. Build JSON using jq rather than interpolating credential YAML.
admin -n observe-test create token observer --duration=15m >"$private/token"
admin config view --raw --minify -o json | jq --rawfile token "$private/token" '{
  apiVersion: "v1", kind: "Config", "current-context": "observe",
  clusters: [{name: "observe", cluster: .clusters[0].cluster}],
  contexts: [{name: "observe", context: {cluster: "observe", user: "observer", namespace: "observe-test"}}],
  users: [{name: "observer", user: {token: ($token | rtrimstr("\n"))}}]
}' >"$private/reader.kubeconfig"
chmod 600 "$private/reader.kubeconfig"
pin="sha256:$(sha256sum "$private/reader.kubeconfig" | cut -d' ' -f1)"
cluster_uid=$(admin get namespace kube-system -o jsonpath='{.metadata.uid}')
[[ -n $cluster_uid ]]

# Actual API reads check the grants; actual denied reads check isolation. Avoid
# granting the observer authorization-review/create permission just to test RBAC.
reader get namespace kube-system -o name >"$private/allowed.log"
reader get nodes -o name >>"$private/allowed.log"
reader -n observe-test get pods -o name >>"$private/allowed.log"
expect_forbidden() {
  if reader "$@" >"$private/denied.log" 2>&1; then
    echo 'Read-only scope unexpectedly permitted a forbidden operation.' >&2
    exit 1
  fi
  grep -q 'Forbidden' "$private/denied.log"
}
expect_forbidden -n observe-test get secrets
expect_forbidden -n kube-system get pods
expect_forbidden -n observe-test delete deployment observed

observe() {
  # A fresh, credential-free process environment makes this test independent of
  # ambient proxy, registry, signing and Kubernetes client overrides. The library
  # itself still enforces admission; it does not clear the caller's environment.
  env -i PATH="$PATH" HOME="$private" "$private/nvkr" observe "$@"
}
assert_report() {
  local name=$1 report=$2
  shift 2
  if ! jq -e "$@" "$report" >/dev/null; then
    echo "Assertion failed: $name" >&2
    jq '{Assertion, Coverage, Gaps: [.Gaps[]? | .Code], Containers: [.Containers[]? | {Status, Digest}]}' "$report" >&2 || true
    exit 1
  fi
}
expect_observe_failure() {
  local name=$1 expected_exit=$2 namespace=$3 uid=$4 status=0
  observe --kubeconfig "$private/reader.kubeconfig" --kubeconfig-digest "$pin" \
    --context observe --namespace "$namespace" --selector app=observe-kind \
    --expected-cluster-uid "$uid" --collection-timeout 30s --timeout 60s \
    --format json --out-dir "$reports/$name" || status=$?
  if [[ $status != "$expected_exit" ]]; then
    echo "$name: expected exit $expected_exit, got $status" >&2
    exit 1
  fi
  if [[ -f $reports/$name/observation.json ]]; then
    assert_report "$name incomplete" "$reports/$name/observation.json" \
      '(.Assertion != "live-observed") or (.Coverage != "complete")'
  fi
}
expect_observe_failure denied 57 kube-system "$cluster_uid"
expect_observe_failure wrong-target 22 observe-test "wrong-$cluster_uid"

capture() {
  local stage=$1 expected=$2
  admin -n observe-test rollout status deployment/observed --timeout=120s >"$private/rollout.log"
  observe --kubeconfig "$private/reader.kubeconfig" --kubeconfig-digest "$pin" \
    --context observe --namespace observe-test --selector app=observe-kind \
    --expected-cluster-uid "$cluster_uid" --collection-timeout 30s --timeout 60s \
    --format json --out-dir "$reports/$stage"
  # The variables in this expression belong to jq.
  # shellcheck disable=SC2016
  assert_report "$stage live observation" "$reports/$stage/observation.json" --arg expected "$expected" --arg image "$image@$expected" --arg uid "$cluster_uid" '
    .Assertion == "live-observed" and .Coverage == "complete" and
    .Live.ClusterUID == $uid and .Live.Scope.Namespaces == ["observe-test"] and
    .Live.Scope.PodLabelSelector == "app=observe-kind" and
    all(.Live.Lists[]; .Complete) and ((.Gaps // []) | length == 0) and
    (.Containers | length == 1) and
    all(.Containers[]; .Namespace == "observe-test" and .Container == "pause" and
      .ContainerType == "regular" and .Status == "observed" and
      .RequestedImage == $image and .Digest == $expected and
      (.RuntimeImageID | contains($expected)) and (.PodUID | length > 0))
  '

  # Export only the reviewed workload-image fields into the admitted AICR input
  # shape. This is a reporter-created capture, never a serialized live receipt.
  jq '{apiVersion: "aicr.run/v1", kind: "Snapshot", metadata: {timestamp: .CapturedAt},
    measurements: [{type: "K8s", subtypes: [{subtype: "workload-images",
      data: {coverage: .Coverage}, items: [.Containers[] | {
        context: {namespace: .Namespace, pod: .Pod, "pod-uid": .PodUID,
          container: .Container, "container-type": .ContainerType,
          node: .Node.Name, "node-uid": .Node.UID, "node-os": .Node.OS,
          "node-architecture": .Node.Architecture},
        data: {"requested-image": .RequestedImage, "runtime-image-id": .RuntimeImageID, status: .Status}
      }]}]}]}' "$reports/$stage/observation.json" >"$private/$stage-capture.json"
  observe --snapshot "$private/$stage-capture.json" --format json --out-dir "$reports/$stage-import"
  # shellcheck disable=SC2016
  assert_report "$stage snapshot import" "$reports/$stage-import/observation.json" --slurpfile live "$reports/$stage/observation.json" '
    .Assertion == "reporter-asserted" and .Coverage == "complete" and
    .Live == null and .Containers == $live[0].Containers and .Source.Length > 0
  '
}

capture before "$before"
admin -n observe-test set image deployment/observed "pause=$image@$after" >"$private/update.log"
capture after "$after"

# Freeze the before expectation, then require the new observation to disagree.
# This checks observation sensitivity, not an authenticated ComparisonReport.
jq -en --arg before "$before" --arg after "$after" \
  --slurpfile first "$reports/before/observation.json" \
  --slurpfile second "$reports/after/observation.json" '
  $first[0].Containers[0].Digest as $a | $second[0].Containers[0].Digest as $b |
  if $a == $before and $b == $after and $a != $b then
    {observationChanged: true, before: $a, after: $b,
     authenticatedReleaseComparison: "not exercised"}
  else error("controlled image change was not observed") end
' >"$reports/observed-change.json"
if [[ -n $(find "$reports" \( \( -type d ! -perm 700 \) -o \( ! -type d ! -perm 600 \) \) -print) ]]; then
  echo 'Diagnostic permissions are not private.' >&2
  exit 1
fi
echo 'Live observation, snapshot import and controlled digest change passed.'
echo 'Authenticated Release comparison was not exercised; no signing or publication was performed.'
