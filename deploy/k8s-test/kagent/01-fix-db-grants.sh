#!/usr/bin/env bash
# .102-only prerequisite: the restored kagent PostgreSQL has the roles but the
# 1.0.1 runtime role never received table/sequence grants, so the controller
# crash-loops on "permission denied for table agent_definition".
set -euo pipefail

export KUBECONFIG="${KUBECONFIG:-/opt/stacks/headlamp/kube/k3s.yaml}"

kubectl -n kagent exec deploy/kagent-postgresql -c postgresql -- psql -U postgres -d kagent -c "
GRANT USAGE ON SCHEMA kagent TO kagent_readwrite;
GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON ALL TABLES IN SCHEMA kagent TO kagent_readwrite;
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA kagent TO kagent_readwrite;
ALTER DEFAULT PRIVILEGES FOR ROLE kagent_owner IN SCHEMA kagent GRANT ALL PRIVILEGES ON TABLES TO kagent_readwrite;
ALTER DEFAULT PRIVILEGES FOR ROLE kagent_owner IN SCHEMA kagent GRANT ALL PRIVILEGES ON SEQUENCES TO kagent_readwrite;"

kubectl -n kagent rollout restart deploy/kagent-controller
kubectl -n kagent rollout status deploy/kagent-controller --timeout=180s
echo "kagent database grants updated"
