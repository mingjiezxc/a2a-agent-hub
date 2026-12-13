#!/usr/bin/env bash
# .102-only prerequisite: the restored substrate release was installed without
# the kagent controller as an authorization bootstrap owner, so every
# AgentTemplate reconcile fails with "lacks can_get".
#
# The .49 production values contain:
#   ateApi.authorization.bootstrapOwners:
#     - spiffe://cluster.local/ns/kagent/sa/kagent-controller
#     - system:serviceaccount:ate-system:ate-client
# This script adds the missing owner to the running ate-api-server Deployment
# (Helm values drift is documented in the README; re-apply with `helm upgrade`
# once the chart values are fixed).
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-/opt/stacks/headlamp/kube/k3s.yaml}"
NS=ate-system
TMP="$(mktemp)"
trap 'rm -f "$TMP"' EXIT

kubectl -n "$NS" get deploy ate-api-server -o json > "$TMP"
python3 - "$TMP" <<'PY'
import json
import sys

path = sys.argv[1]
with open(path) as fh:
    deployment = json.load(fh)

containers = deployment["spec"]["template"]["spec"].get("containers", [])
container = next((c for c in containers if c.get("name") == "ate-api-server"), None)
if container is None:
    container = containers[0]

owners = [
    "spiffe://cluster.local/ns/kagent/sa/kagent-controller",
    "system:serviceaccount:ate-system:ate-client",
]

def dedupe(values):
    seen = set()
    out = []
    for value in values:
        if value and value not in seen:
            seen.add(value)
            out.append(value)
    return out

args = list(container.get("args") or [])
merged = []
found = False
i = 0
while i < len(args):
    arg = args[i]
    if arg == "--authz-bootstrap-owners" and i + 1 < len(args):
        existing = [part for part in args[i + 1].split(",") if part]
        merged.append("--authz-bootstrap-owners=" + ",".join(dedupe(existing + owners)))
        found = True
        i += 2
        continue
    if arg.startswith("--authz-bootstrap-owners="):
        existing = [part for part in arg.split("=", 1)[1].split(",") if part]
        merged.append("--authz-bootstrap-owners=" + ",".join(dedupe(existing + owners)))
        found = True
    else:
        merged.append(arg)
    i += 1

if not found:
    merged.append("--authz-bootstrap-owners=" + ",".join(owners))
container["args"] = merged

with open(path, "w") as fh:
    json.dump(deployment, fh)
PY

kubectl replace -f "$TMP" >/dev/null
kubectl -n "$NS" rollout status deploy/ate-api-server --timeout=180s

# Verify the merged owner list is actually present on the live object.
if ! kubectl -n "$NS" get deploy ate-api-server -o jsonpath='{..args}' \
  | grep -q 'spiffe://cluster.local/ns/kagent/sa/kagent-controller'; then
  echo "kagent-controller owner was not applied" >&2
  exit 1
fi
echo "substrate authorization bootstrap owners updated"
