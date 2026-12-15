#!/usr/bin/env bash
# Brings up the egress spike on the current kubectl context (k3s or any
# cluster whose CNI enforces NetworkPolicy) and runs its checks.
set -euo pipefail
cd "$(dirname "$0")"
W=$(mktemp -d)
mkdir -p "$W/bin"
for c in cp fakegh fwd; do CGO_ENABLED=0 go build -o "$W/bin/$c" ./$c; done
cp Dockerfile "$W/" && docker build -q -t noma-spike:1 "$W" >/dev/null

C="$W/certs"; mkdir -p "$C"; cd "$C"
ec() { openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout "$1.key" -out "$1.crt" -days 30 -subj "/CN=$2" \
  -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign" 2>/dev/null; }
ec pubca "Spike Public Root CA"   # stands in for the public CAs real upstreams use
ec ironca "Noma Egress CA"        # the proxy's MITM CA
openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout fakegh.key -out fakegh.csr -subj "/CN=github.com" 2>/dev/null
printf "subjectAltName=DNS:github.com,DNS:api.github.com,DNS:mcp.example.test,DNS:api.anthropic.test\nextendedKeyUsage=serverAuth\n" > ext.cnf
openssl x509 -req -in fakegh.csr -CA pubca.crt -CAkey pubca.key -CAcreateserial -out fakegh.crt -days 30 -extfile ext.cnf 2>/dev/null
cat /etc/ssl/certs/ca-certificates.crt pubca.crt > proxy-trust.pem
cat pubca.crt ironca.crt > ws-trust.pem
export CP_SEED=$(head -c 32 /dev/urandom | base64) CP_PROXY_TOKEN=$(head -c 24 /dev/urandom | base64 | tr -d '/+=')
CP_SEED=$CP_SEED "$W/bin/cp" pubkey > cp.pub
cd - >/dev/null

kubectl create ns noma-system --dry-run=client -o yaml | kubectl apply -f -
kubectl -n noma-system create secret generic spike-certs --from-file="$C" --dry-run=client -o yaml | kubectl apply -f -
kubectl -n noma-system create configmap spike-cfg --from-file=deploy/grants.json --from-file=deploy/iron.yaml --dry-run=client -o yaml | kubectl apply -f -
envsubst < deploy/infra.yaml | kubectl apply -f -
for pair in ws-a:noma_ghA_standin_7f3a9c ws-b:noma_ghB_standin_0d21e4; do
  export WS=${pair%%:*} STANDIN=${pair#*:}
  kubectl create ns "$WS" --dry-run=client -o yaml | kubectl apply -f -
  kubectl -n "$WS" create secret generic ws-trust --from-file="$C/ws-trust.pem" --dry-run=client -o yaml | kubectl apply -f -
  envsubst < deploy/workspace.yaml | kubectl apply -f -
done
echo "Images must be loadable by the cluster (k3s: docker save noma-spike:1 ironsh/iron-proxy:latest | ctr -n k8s.io images import -)."
echo "Then run ./checks.sh."
