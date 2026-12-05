#!/usr/bin/env bash
# Records the objects the changes tests read: each case is an object
# before and after one real change, made the way people and tools make it.
#
#   kind create cluster --name opscope-changes --kubeconfig /tmp/opscope-changes.kubeconfig
#   KUBECONFIG=/tmp/opscope-changes.kubeconfig backend/internal/changes/testdata/record.sh
#
# It only runs against a kind cluster, and makes everything in the
# changes-test namespace. The values in it are made up.
set -euo pipefail

context=$(kubectl config current-context)
if [[ $context != kind-* ]]; then
  echo "refusing to run against $context: use a throwaway kind cluster" >&2
  exit 1
fi

here=$(cd "$(dirname "$0")" && pwd)
ns=changes-test
k() { kubectl -n "$ns" "$@"; }

# get saves an object as JSON.
get() { k get "$1" -o json --show-managed-fields >"$2"; }

# record CASE KIND/NAME COMMAND...: the object before and after COMMAND.
record() {
  local name=$1 obj=$2
  shift 2
  mkdir -p "$here/$name"
  sleep 2 # managedFields times have one-second resolution
  get "$obj" "$here/$name/before.json"
  "$@" >/dev/null
  sleep 1
  get "$obj" "$here/$name/after.json"
  echo "recorded $name"
}

deployment() { # deployment IMAGE LOG_LEVEL [env order reversed]
  local env='[{"name":"LOG_LEVEL","value":"'"$2"'"},{"name":"DB_HOST","valueFrom":{"configMapKeyRef":{"name":"web-config","key":"db_host"}}},{"name":"DB_PASSWORD","valueFrom":{"secretKeyRef":{"name":"web-db","key":"password"}}}]'
  if [[ ${3:-} == reversed ]]; then
    env='[{"name":"DB_PASSWORD","valueFrom":{"secretKeyRef":{"name":"web-db","key":"password"}}},{"name":"DB_HOST","valueFrom":{"configMapKeyRef":{"name":"web-config","key":"db_host"}}},{"name":"LOG_LEVEL","value":"'"$2"'"}]'
  fi
  cat <<EOF
{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"$ns","labels":{"app":"web"}},
 "spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}},"template":{"metadata":{"labels":{"app":"web"}},
  "spec":{"containers":[{"name":"web","image":"$1","env":$env,
   "ports":[{"name":"http","containerPort":80}],
   "resources":{"requests":{"cpu":"50m","memory":"64Mi"},"limits":{"memory":"256Mi"}},
   "readinessProbe":{"httpGet":{"path":"/","port":"http"},"periodSeconds":5}}]}}}}
EOF
}

kubectl create namespace "$ns" --dry-run=client -o yaml | kubectl apply -f - >/dev/null
k create configmap web-config --from-literal=db_host=db.internal --from-literal=LOG_FORMAT=json \
  --from-literal=FEATURE_X=off --dry-run=client -o yaml | kubectl apply -f - >/dev/null
k create secret generic web-db --from-literal=password=not-a-real-password --from-literal=user=app \
  --dry-run=client -o yaml | kubectl apply -f - >/dev/null
deployment nginx:1.27.0 info | kubectl apply -f - >/dev/null
k rollout status deployment/web --timeout=180s >/dev/null

# kubectl edit, with an editor that lowers the memory limit.
record kubectl-edit deployment/web \
  env EDITOR="sed -i.bak -e s/256Mi/128Mi/" kubectl -n "$ns" edit deployment/web
# kubectl apply of a changed manifest: LOG_LEVEL info → debug.
record kubectl-apply deployment/web \
  sh -c "$(declare -f deployment); ns=$ns; deployment nginx:1.27.0 debug | kubectl apply -f -"
record kubectl-set-image deployment/web \
  kubectl -n "$ns" set image deployment/web web=nginx:1.27.1
# Only status moves while the rollout finishes: from just after set image
# to the end of the rollout.
mkdir -p "$here/status-only"
cp "$here/kubectl-set-image/after.json" "$here/status-only/before.json"
k rollout status deployment/web --timeout=180s >/dev/null
get deployment/web "$here/status-only/after.json"
echo "recorded status-only"
record kubectl-scale deployment/web \
  kubectl -n "$ns" scale deployment/web --replicas=3
record kubectl-rollout-restart deployment/web \
  kubectl -n "$ns" rollout restart deployment/web
k rollout status deployment/web --timeout=180s >/dev/null
# The HPA scales through the scale subresource as kube-controller-manager.
record hpa-scaling deployment/web \
  kubectl -n "$ns" patch deployment/web --subresource=scale --type=merge -p '{"spec":{"replicas":4}}' \
  --field-manager=kube-controller-manager
# The same env in a different order: not a change.
reversed=$(deployment nginx:1.27.1 debug reversed | python3 -c \
  'import json,sys; print(json.dumps(json.load(sys.stdin)["spec"]["template"]["spec"]["containers"][0]["env"]))')
record env-reordered deployment/web \
  kubectl -n "$ns" patch deployment/web --type=json \
  -p '[{"op":"replace","path":"/spec/template/spec/containers/0/env","value":'"$reversed"'}]'

record configmap-keys configmap/web-config \
  kubectl -n "$ns" patch configmap/web-config --type=json -p \
  '[{"op":"replace","path":"/data/LOG_FORMAT","value":"text"},{"op":"remove","path":"/data/FEATURE_X"},{"op":"add","path":"/data/FEATURE_Y","value":"on"}]'
record secret-key-added secret/web-db \
  kubectl -n "$ns" patch secret/web-db --type=merge -p '{"stringData":{"api-token":"not-a-real-token"}}'

# Argo CD syncs with server-side apply as argocd-controller, with its
# tracking annotation.
argo() {
  cat <<EOF
{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"shop","namespace":"$ns",
  "labels":{"app.kubernetes.io/instance":"shop"},
  "annotations":{"argocd.argoproj.io/tracking-id":"shop:apps/Deployment:$ns/shop"}},
 "spec":{"replicas":1,"selector":{"matchLabels":{"app":"shop"}},"template":{"metadata":{"labels":{"app":"shop"}},
  "spec":{"containers":[{"name":"shop","image":"$1"}]}}}}
EOF
}
argo nginx:1.27.0 | kubectl apply --server-side --field-manager=argocd-controller -f - >/dev/null
record argocd-sync deployment/shop \
  sh -c "$(declare -f argo); ns=$ns; argo nginx:1.27.1 | kubectl apply --server-side --field-manager=argocd-controller -f -"

# A Helm upgrade of a small chart: a new image tag and a CPU limit.
chart=$(mktemp -d)
mkdir -p "$chart/templates"
cat >"$chart/Chart.yaml" <<EOF
apiVersion: v2
name: cart
version: 0.1.0
EOF
cat >"$chart/templates/deployment.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata:
  name: cart
  labels: {app.kubernetes.io/instance: "{{ .Release.Name }}", app.kubernetes.io/managed-by: Helm}
spec:
  replicas: 1
  selector: {matchLabels: {app: cart}}
  template:
    metadata: {labels: {app: cart}}
    spec:
      containers:
        - name: cart
          image: "nginx:{{ .Values.tag }}"
          resources: {limits: {cpu: "{{ .Values.cpu }}"}}
EOF
helm upgrade --install cart "$chart" -n "$ns" --set tag=1.27.0 --set cpu=200m >/dev/null
record helm-upgrade deployment/cart \
  helm upgrade cart "$chart" -n "$ns" --set tag=1.27.1 --set cpu=500m
rm -rf "$chart"

# A pod the ReplicaSet controller made, for a creation's actor.
k get pods -l app=web -o json --show-managed-fields | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin)["items"][0]))' \
  >"$here/pod-created.json"
echo "recorded pod-created"
# A cordon, on the node.
node=$(kubectl get nodes -o name | head -1)
mkdir -p "$here/node-cordon"
kubectl get "$node" -o json --show-managed-fields >"$here/node-cordon/before.json"
sleep 2
kubectl cordon "${node#node/}" >/dev/null
sleep 1
kubectl get "$node" -o json --show-managed-fields >"$here/node-cordon/after.json"
kubectl uncordon "${node#node/}" >/dev/null
echo "recorded node-cordon"
