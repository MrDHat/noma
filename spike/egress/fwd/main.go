// Command fwd is the in-workspace half of the egress spike. Stock tools send
// proxy credentials as Basic auth from HTTPS_PROXY's userinfo, but iron-proxy's
// tenancy mode wants "Proxy-Authorization: Bearer <tenant token>". fwd listens
// on 127.0.0.1:3128, fetches the workspace's tenant token from the control
// plane, and relays each proxy request to iron-proxy with that header added.
// In Noma, noma-agent would do this and get the token over the agent API.
package main

import (
	"bufio"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

var (
	upstream = os.Getenv("FWD_UPSTREAM") // iron-proxy tunnel listener, host:port
	tokenURL = os.Getenv("FWD_TOKEN_URL")

	mu    sync.Mutex
	token string
	until time.Time
)

func main() {
	l, err := net.Listen("tcp", "127.0.0.1:3128")
	if err != nil {
		log.Fatal(err)
	}
	for {
		c, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go handle(c)
	}
}

func current() (string, error) {
	mu.Lock()
	defer mu.Unlock()
	if token != "" && time.Now().Before(until) {
		return token, nil
	}
	// The token URL is the one direct route the workspace has besides the proxy.
	resp, err := http.Post(tokenURL, "text/plain", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	token, until = strings.TrimSpace(string(b)), time.Now().Add(50*time.Minute)
	return token, nil
}

// handle reads the client's request head, adds the bearer header, forwards
// the head to iron-proxy and then splices both directions.
func handle(c net.Conn) {
	defer c.Close() //nolint:errcheck
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	tok, err := current()
	if err != nil {
		log.Printf("tenant token: %v", err)
		_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	req.Header.Del("Proxy-Authorization")
	req.Header.Set("Proxy-Authorization", "Bearer "+tok)
	u, err := net.Dial("tcp", upstream)
	if err != nil {
		log.Printf("dial proxy: %v", err)
		return
	}
	defer u.Close() //nolint:errcheck
	if req.Method == http.MethodConnect {
		// Write the CONNECT head by hand: Request.Write would add a path.
		head := "CONNECT " + req.Host + " HTTP/1.1\r\nHost: " + req.Host + "\r\nProxy-Authorization: Bearer " + tok + "\r\n\r\n"
		if _, err := io.WriteString(u, head); err != nil {
			return
		}
	} else if err := req.WriteProxy(u); err != nil {
		return
	}
	go func() { _, _ = io.Copy(u, br); _ = u.(*net.TCPConn).CloseWrite() }()
	_, _ = io.Copy(c, u)
}
