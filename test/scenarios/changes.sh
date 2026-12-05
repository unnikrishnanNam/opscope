#!/usr/bin/env bash
# Makes the Change log's scenario changes (README.md, "Change log"), each the
# way its tool makes it: kubectl as a person would run it, and Helm, Argo CD
# and the HPA played by their field managers.
#
#   changes.sh live      while Opscope watches
#   changes.sh stopped   while Opscope is stopped
#   changes.sh churn 15  pods coming and going for 15 minutes, to measure
#
# It only runs against a kind cluster.
set -euo pipefail

context=$(kubectl config current-context)
if [[ $context != kind-* ]]; then
  echo "refusing to run against $context: use a throwaway kind cluster" >&2
  exit 1
fi
here=$(cd "$(dirname "$0")" && pwd)
ns=changes-test
k() { kubectl -n "$ns" "$@"; }
step() {
  echo "$(date -u +%H:%M:%S) $*"
  sleep 3 # one change at a time, a few seconds apart
}

worker() {
  python3 - "$here/changes.yaml" <<'EOF'
import sys
docs = open(sys.argv[1]).read().split("\n---\n")
print(next(d for d in docs if "name: worker" in d))
EOF
}

case ${1:-} in
live)
  step "kubectl edit: the memory limit 128Mi → 64Mi"
  env EDITOR="sed -i.bak -e s/128Mi/64Mi/" kubectl -n "$ns" edit deployment/shop >/dev/null

  step "kubectl set image: a tag that doesn't exist"
  k set image deployment/shop shop=nginx:no-such-tag >/dev/null

  step "kubectl rollout undo: back to the image that works"
  k rollout undo deployment/shop >/dev/null
  k rollout status deployment/shop --timeout=180s >/dev/null

  step "Helm changes a ConfigMap key"
  cat <<EOF | kubectl apply --server-side --force-conflicts --field-manager=helm -f - >/dev/null
apiVersion: v1
kind: ConfigMap
metadata:
  name: shop-config
  namespace: $ns
  annotations: {meta.helm.sh/release-name: shop, meta.helm.sh/release-namespace: $ns}
data:
  LOG_LEVEL: debug
  FEATURE_CART: "off"
EOF

  step "kubectl rollout restart: the pods start with the new ConfigMap"
  k rollout restart deployment/shop >/dev/null
  k rollout status deployment/shop --timeout=180s >/dev/null

  step "Argo CD breaks the Service's selector"
  cat <<EOF | kubectl apply --server-side --force-conflicts --field-manager=argocd-controller -f - >/dev/null
apiVersion: v1
kind: Service
metadata:
  name: shop
  namespace: $ns
  annotations: {argocd.argoproj.io/tracking-id: "shop:/Service:$ns/shop"}
spec:
  selector: {app: shopp}
  ports:
    - {name: http, port: 80, targetPort: http}
EOF

  step "the HPA scales up"
  k patch deployment/shop --subresource=scale --type=merge -p '{"spec":{"replicas":3}}' \
    --field-manager=kube-controller-manager >/dev/null

  step "kubectl patch: a Secret key added"
  k patch secret/shop-db --type=merge -p '{"stringData":{"api-token":"not-a-real-token"}}' >/dev/null

  step "kubectl delete, then apply: worker deleted and made again"
  k delete deployment/worker --wait=true >/dev/null
  worker | kubectl apply -f - >/dev/null
  ;;
stopped)
  step "kubectl scale: shop 3 → 2"
  k scale deployment/shop --replicas=2 >/dev/null
  step "kubectl patch: a ConfigMap key changed"
  k patch configmap/shop-config --type=merge -p '{"data":{"FEATURE_CART":"on"}}' >/dev/null
  step "kubectl delete: worker"
  k delete deployment/worker --wait=true >/dev/null
  step "kubectl create: a ConfigMap"
  k create configmap extra --from-literal=MODE=test >/dev/null
  ;;
churn)
  # changes.sh churn MINUTES: changes-churn.yaml, with the fleet restarted
  # every three minutes.
  minutes=${2:-15}
  kubectl apply -f "$here/changes-churn.yaml" >/dev/null
  end=$(($(date +%s) + minutes * 60))
  while (($(date +%s) < end)); do
    sleep 180
    step "kubectl rollout restart: fleet"
    k rollout restart deployment/fleet >/dev/null
  done
  k delete cronjob/tick deployment/fleet >/dev/null
  ;;
*)
  echo "usage: $0 live|stopped|churn [minutes]" >&2
  exit 2
  ;;
esac
