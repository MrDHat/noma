// Command fakegh stands in for the services the egress spike talks to,
// over HTTPS with a certificate from a test "public" CA:
//
//   - github.com: git smart HTTP (clone and push) through git-http-backend,
//     accepting only the real token as the basic-auth password.
//   - api.github.com: GET /user, accepting only "token <real>" or "Bearer <real>".
//   - mcp.example.test: an MCP server (Streamable HTTP, JSON-RPC) that wants an
//     OAuth access token, and its token endpoint (refresh_token grant).
//   - api.anthropic.test: a model-API look-alike with a WebSocket echo, to see
//     whether vendor traffic is passed through or terminated.
//
// It logs the credential each request carried, so the spike can show the
// upstream got the real value and never a stand-in.
package main

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

var (
	realGitHub  = os.Getenv("REAL_GITHUB_TOKEN")
	realRefresh = os.Getenv("REAL_MCP_REFRESH_TOKEN")
	clientID    = os.Getenv("MCP_CLIENT_ID")

	mu           sync.Mutex
	accessTokens = map[string]time.Time{} // minted OAuth access tokens
)

func eq(a, b string) bool { return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("/", route)
	srv := &http.Server{Addr: ":443", Handler: mux}
	log.Fatal(srv.ListenAndServeTLS(os.Getenv("TLS_CERT"), os.Getenv("TLS_KEY")))
}

func route(w http.ResponseWriter, r *http.Request) {
	host := strings.Split(r.Host, ":")[0]
	switch host {
	case "github.com":
		gitHost(w, r)
	case "api.github.com":
		apiGitHub(w, r)
	case "mcp.example.test":
		mcpHost(w, r)
	case "api.anthropic.test":
		anthropic(w, r)
	default:
		http.Error(w, "unknown host "+host, http.StatusNotFound)
	}
}

func gitHost(w http.ResponseWriter, r *http.Request) {
	_, pass, ok := r.BasicAuth()
	log.Printf("github.com %s %s auth=%s", r.Method, r.URL.Path, describe(pass, ok))
	if !eq(pass, realGitHub) {
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`)
		http.Error(w, "bad credentials", http.StatusUnauthorized)
		return
	}
	h := &cgi.Handler{
		Path: "/usr/lib/git-core/git-http-backend",
		Env:  []string{"GIT_PROJECT_ROOT=/repos", "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=x-access-token"},
	}
	h.ServeHTTP(w, r)
}

func apiGitHub(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	tok := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(auth, "token "), "Bearer "))
	log.Printf("api.github.com %s %s auth=%s", r.Method, r.URL.Path, describe(tok, auth != ""))
	if !eq(tok, realGitHub) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"message":"Bad credentials"}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/user":
		fmt.Fprint(w, `{"login":"noma-spike","id":1,"type":"User"}`)
	case r.Method == http.MethodDelete:
		fmt.Fprint(w, `{"deleted":true}`)
	default:
		fmt.Fprint(w, `{}`)
	}
}

// mcpHost serves the OAuth token endpoint and an MCP server.
func mcpHost(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/oauth/token" {
		_ = r.ParseForm()
		rt := r.PostForm.Get("refresh_token")
		cid := r.PostForm.Get("client_id")
		if u, _, ok := r.BasicAuth(); ok {
			cid = u
		}
		log.Printf("oauth token grant=%s refresh=%s client=%s", r.PostForm.Get("grant_type"), describe(rt, rt != ""), cid)
		if r.PostForm.Get("grant_type") != "refresh_token" || !eq(rt, realRefresh) || cid != clientID {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		at := fmt.Sprintf("mcp-access-%d", time.Now().UnixNano())
		mu.Lock()
		accessTokens[at] = time.Now().Add(10 * time.Minute)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":600}`, at)
		return
	}
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	mu.Lock()
	exp, ok := accessTokens[auth]
	mu.Unlock()
	log.Printf("mcp %s %s auth=%s", r.Method, r.URL.Path, describe(auth, auth != ""))
	if !ok || time.Now().After(exp) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="https://mcp.example.test/.well-known/oauth-protected-resource"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	log.Printf("mcp jsonrpc method=%s tool=%s", req.Method, req.Params.Name)
	var result any
	switch req.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fake-tracker", "version": "0"}}
	case "tools/list":
		result = map[string]any{"tools": []map[string]any{
			{"name": "search_issues", "description": "search", "inputSchema": map[string]any{"type": "object"}},
			{"name": "delete_project", "description": "destructive", "inputSchema": map[string]any{"type": "object"}},
		}}
	case "tools/call":
		result = map[string]any{"content": []map[string]any{{"type": "text", "text": "ran " + req.Params.Name}}}
	default:
		result = map[string]any{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func anthropic(w http.ResponseWriter, r *http.Request) {
	log.Printf("api.anthropic.test %s %s auth=%s", r.Method, r.URL.Path, describe(r.Header.Get("x-api-key"), r.Header.Get("x-api-key") != ""))
	if r.URL.Path == "/ws" {
		websocket.Handler(func(c *websocket.Conn) { _, _ = io.Copy(c, c) }).ServeHTTP(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"type":"message","content":[{"type":"text","text":"hello"}]}`)
}

// describe names a credential without printing it: real, a stand-in, or
// something else, plus a short fingerprint.
func describe(v string, present bool) string {
	switch {
	case !present || v == "":
		return "none"
	case eq(v, realGitHub), eq(v, realRefresh):
		return "REAL"
	case strings.HasPrefix(v, "mcp-access-"):
		return "REAL-oauth-access-token"
	case strings.HasPrefix(v, "noma_"):
		return "STAND-IN(" + v[:12] + "…)"
	}
	return "other(" + base64.RawStdEncoding.EncodeToString([]byte(v))[:6] + "…)"
}
