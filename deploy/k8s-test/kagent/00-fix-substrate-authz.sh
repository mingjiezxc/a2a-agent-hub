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

container = deployment["spec"]["template"]["spec"]["containers"][0]
owners = [
    "spiffe://cluster.local/ns/kagent/sa/kagent-controller",
    "system:serviceaccount:ate-system:ate-client",
]
found = False
args = []
for arg in container["args"]:
    if arg.startswith("--authz-bootstrap-owners="):
        existing = [item for item in arg.split("=", 1)[1].split(",") if item]
        merged = existing + [item for item in owners if item not in existing]
        args.append("--authz-bootstrap-owners=" + ",".join(merged))
        found = True
    else:
        args.append(arg)
if not found:
    args.append("--authz-bootstrap-owners=" + ",".join(owners))
container["args"] = args
with open(path, "w") as fh:
    json.dump(deployment, fh)
PY

kubectl replace -f "$TMP" >/dev/null
kubectl -n "$NS" rollout status deploy/ate-api-server --timeout=180s
echo "substrate authorization bootstrap owners updated"
