package preflight

import (
	"context"
	"fmt"
	"net"
	"os"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// egressComponent labels the pod the NetworkPolicy check denies egress to.
const egressComponent = "preflight-egress"

// egressBaseline labels the pod that first shows the API is reachable
// without the policy; the policy does not select it.
const egressBaseline = "preflight-egress-baseline"

// checkNetworkPolicy shows a pod on a node can reach the Kubernetes API,
// then denies a second pod on the same node all egress and waits for it to
// confirm it lost that route. A cluster whose network plugin ignores
// NetworkPolicy fails here: workspace isolation would be off. The baseline
// keeps a node whose Service routing is broken from passing for one that
// enforces the policy.
func checkNetworkPolicy(ctx context.Context, kube kubernetes.Interface, o Options) error {
	node, err := runPod(ctx, kube, o, egressBaseline, "egress-reachable", "",
		"a pod could not reach the Kubernetes API before any policy applied, so NetworkPolicy enforcement can't be checked: fix the cluster's Service routing")
	if err != nil {
		return err
	}
	policies := kube.NetworkingV1().NetworkPolicies(o.Namespace)
	policy, err := policies.Create(ctx, &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "noma-preflight-deny-egress-"},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{
				"app.kubernetes.io/component": egressComponent,
			}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("create the NetworkPolicy check's policy: %w", err)
	}
	defer cleanup(func(ctx context.Context) error {
		return policies.Delete(ctx, policy.Name, metav1.DeleteOptions{})
	})
	_, err = runPod(ctx, kube, o, egressComponent, "egress-blocked", node,
		"a pod denied all egress by a NetworkPolicy could still reach the Kubernetes API: the cluster's network plugin must enforce NetworkPolicy")
	return err
}

// EgressReachable reports whether this pod reaches the Kubernetes API
// within wait.
func EgressReachable(wait time.Duration) bool {
	addr := apiAddr()
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(time.Second) {
		if conn, err := net.DialTimeout("tcp", addr, 2*time.Second); err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

// EgressBlocked waits up to wait for this pod to lose its route to the
// Kubernetes API, as the NetworkPolicy check's policy should make it. A
// policy can take a moment to apply to a new pod, so it needs several
// failed connections in a row.
func EgressBlocked(wait time.Duration) bool {
	addr := apiAddr()
	failed := 0
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			if failed++; failed == 3 {
				return true
			}
			continue
		}
		_ = conn.Close()
		failed = 0
		time.Sleep(time.Second)
	}
	return false
}

func apiAddr() string {
	return net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))
}
