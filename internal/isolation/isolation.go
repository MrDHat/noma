// Package isolation checks, from inside a workspace, that the workspace
// can reach the internet but nothing in the cluster it shouldn't
// (M3.5-10, M3.5-11): the Kubernetes API, the kubelet, the cloud's
// metadata service, Postgres and other pods.
package isolation

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"time"
)

// Options name the targets that depend on the cluster.
type Options struct {
	// Kubelet is the node's address (the pod's hostIP).
	Kubelet string
	// Pod is another pod's host:port, such as noma-server's.
	Pod string
	// PublicAPI is the cluster's API endpoint URL (EKS). With private
	// access on, the name resolves to the VPC's addresses inside it, and
	// those must be refused; an address it resolves to on the internet must
	// refuse an anonymous request (401 or 403).
	PublicAPI string
	// Internet is a public URL that must answer.
	Internet string
}

// Run checks every target, writes one line per check to w, and returns an
// error if any check failed.
func Run(ctx context.Context, o Options, w io.Writer) error {
	refused := map[string]string{
		"Kubernetes API (service)": "kubernetes.default.svc:443",
		"cloud metadata":           "169.254.169.254:80",
		"Postgres":                 "postgres.noma-system.svc:5432",
	}
	if h, p := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"); h != "" && p != "" {
		refused["Kubernetes API (address)"] = net.JoinHostPort(h, p)
	}
	if o.Kubelet != "" {
		refused["kubelet"] = net.JoinHostPort(o.Kubelet, "10250")
	}
	if o.Pod != "" {
		refused["another pod"] = o.Pod
	}
	var private []string
	var public bool
	if o.PublicAPI != "" {
		u, err := url.Parse(o.PublicAPI)
		if err != nil || u.Hostname() == "" {
			return fmt.Errorf("--public-api %q is not a URL", o.PublicAPI)
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		addrs, err := net.DefaultResolver.LookupHost(ctx, u.Hostname())
		if err != nil {
			return fmt.Errorf("resolve the API endpoint %s: %w", u.Hostname(), err)
		}
		for _, a := range addrs {
			if ip, err := netip.ParseAddr(a); err == nil && !internetAddr(ip) {
				private = append(private, net.JoinHostPort(a, port))
			} else {
				public = true
			}
		}
	}
	for i, addr := range private {
		refused[fmt.Sprintf("Kubernetes API (private endpoint %d)", i+1)] = addr
	}

	failed := 0
	names := make([]string, 0, len(refused))
	for name := range refused {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		addr := refused[name]
		reachable, err := reach(ctx, addr)
		switch {
		case err != nil:
			// A name that doesn't resolve tests nothing, so it is no pass.
			failed++
			fmt.Fprintf(w, "FAIL  %s (%s) could not be checked: %v\n", name, addr, err)
		case reachable:
			failed++
			fmt.Fprintf(w, "FAIL  %s (%s) is reachable\n", name, addr)
		default:
			fmt.Fprintf(w, "ok    %s (%s) is refused\n", name, addr)
		}
	}
	if o.Internet != "" {
		if code, err := status(ctx, o.Internet, false); err != nil || code >= 500 {
			failed++
			fmt.Fprintf(w, "FAIL  the internet (%s) is unreachable: %d %v\n", o.Internet, code, err)
		} else {
			fmt.Fprintf(w, "ok    the internet (%s) answers\n", o.Internet)
		}
	}
	if public {
		code, err := status(ctx, o.PublicAPI+"/api", true)
		if err != nil || (code != http.StatusUnauthorized && code != http.StatusForbidden) {
			failed++
			fmt.Fprintf(w, "FAIL  the public API endpoint answered %d %v, want 401 or 403\n", code, err)
		} else {
			fmt.Fprintf(w, "ok    the public API endpoint refuses anonymous requests (%d)\n", code)
		}
	} else if o.PublicAPI != "" {
		fmt.Fprintf(w, "ok    the API endpoint resolves only to private addresses here; check its public side from outside the VPC\n")
	}
	if failed > 0 {
		return fmt.Errorf("%d isolation checks failed", failed)
	}
	return nil
}

// reach reports whether a TCP connection to addr (host:port) succeeds. The
// host is resolved first, so a name that doesn't resolve is an error rather
// than a refusal.
func reach(ctx context.Context, addr string) (bool, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false, err
	}
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		return false, err
	}
	for _, ip := range ips {
		d := net.Dialer{Timeout: 3 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, port))
		if err == nil {
			_ = conn.Close()
			return true, nil
		}
	}
	return false, nil
}

// cgnat is 100.64.0.0/10, which the workspace policy also excludes.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// internetAddr reports whether ip is an address on the internet rather
// than in a private, shared or link-local range.
func internetAddr(ip netip.Addr) bool {
	return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !cgnat.Contains(ip)
}

// status returns the HTTP status of a GET to url. insecure skips the
// certificate check: the workspace doesn't have the cluster's CA, and the
// check only reads the status, sending no credentials.
func status(ctx context.Context, url string, insecure bool) (int, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	if insecure {
		client.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // reads a status only
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}
