// Command cp is a throwaway stand-in for noma-server in the egress spike. It
// mints each workspace a tenant token for iron-proxy and answers iron-proxy's
// tenant config requests with that workspace's grants: which hosts it may
// reach and which stand-ins become which real credentials.
//
// In Noma proper the agent would get its token over the agent API (with the
// pod-bound service account token) and grants would come from the store.
package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	issuer   = "https://noma.local"
	audience = "iron-proxy"
)

// grant is what a workspace may reach and the credentials it gets there.
type grant struct {
	Hosts []string `json:"hosts"`
	// Rules are extra allowlist rules with methods or paths, passed through.
	Rules   []json.RawMessage `json:"rules"`
	Secrets []json.RawMessage `json:"secrets"`
	// Transforms carries credential transforms such as oauth_token.
	Transforms []json.RawMessage `json:"transforms"`
}

var (
	mu     sync.Mutex
	grants = map[string]grant{} // workspace -> grant, loaded from GRANTS_FILE
	key    ed25519.PrivateKey
)

func main() {
	seed, err := base64.StdEncoding.DecodeString(os.Getenv("CP_SEED"))
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("CP_SEED must be a base64 32-byte seed")
	}
	key = ed25519.NewKeyFromSeed(seed)
	if len(os.Args) > 1 && os.Args[1] == "pubkey" {
		der, _ := x509.MarshalPKIXPublicKey(key.Public())
		_ = pem.Encode(os.Stdout, &pem.Block{Type: "PUBLIC KEY", Bytes: der})
		return
	}
	loadGrants()
	proxyToken := os.Getenv("CP_PROXY_TOKEN")

	// POST /token?workspace=ws-a: a tenant token for that workspace.
	http.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		ws := r.URL.Query().Get("workspace")
		mu.Lock()
		_, ok := grants[ws]
		mu.Unlock()
		if !ok {
			http.Error(w, "unknown workspace", http.StatusNotFound)
			return
		}
		fmt.Fprint(w, mint(ws, time.Hour))
	})

	// POST /tenant-config: iron-proxy asking for a tenant's config.
	http.HandleFunc("/tenant-config", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+proxyToken {
			http.Error(w, "not the proxy", http.StatusUnauthorized)
			return
		}
		ws, err := subject(r.Header.Get("X-Iron-Tenant-Token"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		loadGrants() // re-read so grant edits show up without a restart
		mu.Lock()
		g, ok := grants[ws]
		mu.Unlock()
		if !ok {
			log.Printf("tenant-config %s: refused (no grant)", ws)
			http.Error(w, "no grant", http.StatusForbidden)
			return
		}
		rules := []map[string]any{}
		for _, h := range g.Hosts {
			rules = append(rules, map[string]any{"host": h})
		}
		all := []any{}
		for _, r := range rules {
			all = append(all, r)
		}
		for _, r := range g.Rules {
			all = append(all, r)
		}
		body := map[string]any{"rules": all, "secrets": nonNil(g.Secrets), "transforms": nonNil(g.Transforms)}
		raw, _ := json.Marshal(body)
		sum := sha256.Sum256(raw)
		body["config_hash"] = fmt.Sprintf("sha256:%x", sum)
		log.Printf("tenant-config %s: %d hosts, %d secrets, %d transforms", ws, len(g.Hosts), len(g.Secrets), len(g.Transforms))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func nonNil(v []json.RawMessage) []json.RawMessage {
	if v == nil {
		return []json.RawMessage{}
	}
	return v
}

func loadGrants() {
	b, err := os.ReadFile(os.Getenv("GRANTS_FILE"))
	if err != nil {
		log.Printf("read grants: %v", err)
		return
	}
	g := map[string]grant{}
	if err := json.Unmarshal(b, &g); err != nil {
		log.Printf("parse grants: %v", err)
		return
	}
	mu.Lock()
	grants = g
	mu.Unlock()
}

// mint returns an EdDSA JWT for the workspace.
func mint(ws string, ttl time.Duration) string {
	now := time.Now()
	h := b64(`{"alg":"EdDSA","typ":"JWT"}`)
	c, _ := json.Marshal(map[string]any{
		"iss": issuer, "aud": audience, "sub": ws,
		"iat": now.Unix(), "exp": now.Add(ttl).Unix(), "jti": fmt.Sprint(now.UnixNano()),
	})
	signing := h + "." + b64(string(c))
	return signing + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(signing)))
}

// subject verifies a token we minted and returns its workspace.
func subject(tok string) (string, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("malformed token")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(key.Public().(ed25519.PublicKey), []byte(parts[0]+"."+parts[1]), sig) {
		return "", fmt.Errorf("bad signature")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Sub string `json:"sub"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(raw, &c); err != nil || time.Now().Unix() > c.Exp {
		return "", fmt.Errorf("expired or unreadable token")
	}
	return c.Sub, nil
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
