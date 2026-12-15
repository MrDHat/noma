#!/usr/bin/env bash
# The egress spike's checks, run from outside the cluster with kubectl.
set -u
X() { kubectl -n "$1" exec ws -c workspace -- sh -c "$2" 2>&1; }
H='!f(){ echo username=x-access-token; echo password=$NOMA_GIT_TOKEN; }; f'
M='curl -s -m 10 https://mcp.example.test/mcp -H "Content-Type: application/json" -H "Accept: application/json, text/event-stream"'

echo "1. Direct egress without the proxy is blocked (expect 000)"
X ws-a 'curl -s --noproxy "*" -m 5 --resolve api.github.com:443:10.43.200.10 -o /dev/null -w "%{http_code}\n" https://api.github.com/user'
echo "2. Stand-in GH_TOKEN works for the API and gh (expect noma-spike twice)"
X ws-a 'curl -s -m 10 -H "Authorization: token $GH_TOKEN" https://api.github.com/user; echo; gh api user --jq .login'
echo "3. git clone and push with the stand-in as the password (expect PUSH-OK)"
X ws-a "cd /tmp && rm -rf app && git -c credential.helper='$H' clone -q https://github.com/acme/app.git 2>/dev/null; cd app && git -c user.email=a@b -c user.name=s commit -q --allow-empty -m x && git -c credential.helper='$H' push -q origin HEAD:main && echo PUSH-OK"
echo "4. The real token is nowhere in the workspace (expect 0)"
X ws-a 'env | grep -c ghp_REAL; true'
echo "5. Per-method rule: GET allowed, DELETE refused (expect 200 403)"
X ws-a 'curl -s -m 10 -o /dev/null -w "%{http_code} " -H "Authorization: token $GH_TOKEN" https://api.github.com/user; curl -s -m 10 -o /dev/null -w "%{http_code}\n" -X DELETE -H "Authorization: token $GH_TOKEN" https://api.github.com/repos/acme/app'
echo "6. ws-b has no GitHub grant, even with ws-a's stand-in (expect CONNECT 403)"
X ws-b 'curl -s -m 10 -o /dev/null -w "%{http_code}\n" -H "Authorization: token noma_ghA_standin_7f3a9c" https://api.github.com/user'
echo "7. MCP: OAuth token injected, delete_project hidden and blocked"
X ws-a "$M -d '{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}'"; echo
X ws-a "$M -d '{\"jsonrpc\":\"2.0\",\"id\":4,\"method\":\"tools/call\",\"params\":{\"name\":\"delete_project\",\"arguments\":{}}}'"; echo
echo "8. Vendor host: certificate the agent sees, and a WebSocket upgrade"
X ws-b 'curl -sv -m 10 https://api.anthropic.test/v1/messages -o /dev/null 2>&1 | grep -i "issuer:"'
X ws-b 'curl -s -m 5 -i --http1.1 -H "Connection: Upgrade" -H "Upgrade: websocket" -H "Sec-WebSocket-Version: 13" -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" -H "Origin: https://api.anthropic.test" https://api.anthropic.test/ws | grep HTTP/1.1 | tail -1'
echo "9. Cluster and metadata addresses through the proxy are refused (expect 403 403)"
X ws-a 'curl -s -x http://127.0.0.1:3128 -m 5 -o /dev/null -w "%{http_code} " http://10.43.200.30:8080/token; curl -s -x http://127.0.0.1:3128 -m 5 -o /dev/null -w "%{http_code}\n" http://169.254.169.254/'
