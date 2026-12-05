package collect

import (
	"sort"
	"strings"

	"ikhnos/internal/clip"
)

// The agent sends only labels and annotations it recognises. Everything else stays in the
// cluster. This is the privacy boundary for metadata: nothing the allow-list does not name
// (an annotation holding a URL with a token, for example) can leave the cluster.

var labelExact = map[string]bool{
	"app": true, "k8s-app": true,
	"kubernetes.io/arch": true, "kubernetes.io/os": true,
	"kubernetes.azure.com/cluster": true, "eks.amazonaws.com/nodegroup": true, "cloud.google.com/gke-nodepool": true,
	"argocd.argoproj.io/instance": true, "kustomize.toolkit.fluxcd.io/name": true, "helm.toolkit.fluxcd.io/name": true,
	"helm.sh/chart": true,
	// Service-mesh markers: whether a namespace or workload is meant to be in a mesh. Nothing else about the mesh's
	// configuration is read from labels.
	"istio-injection": true, "istio.io/rev": true, "istio.io/dataplane-mode": true,
	"sidecar.istio.io/inject": true, "kuma.io/sidecar-injection": true,
}

var labelPrefix = []string{
	"app.kubernetes.io/", "ikhnos.io/", "topology.kubernetes.io/", "failure-domain.beta.kubernetes.io/",
	"node.kubernetes.io/", "node-role.kubernetes.io/", "beta.kubernetes.io/",
	"feature.node.kubernetes.io/cpu-", "nvidia.com/gpu.", "microk8s.io/", "minikube.k8s.io/", "node.openshift.io/",
}

var annotationExact = map[string]bool{
	"meta.helm.sh/release-name": true, "meta.helm.sh/release-namespace": true,
	"argocd.argoproj.io/tracking-id":         true,
	"kubeadm.alpha.kubernetes.io/cri-socket": true,
	"flannel.alpha.coreos.com/backend-type":  true,
	// Service-mesh markers (see labelExact).
	"sidecar.istio.io/inject": true, "sidecar.istio.io/status": true, "ambient.istio.io/redirection": true,
	"linkerd.io/inject": true, "linkerd.io/proxy-version": true,
	"consul.hashicorp.com/connect-inject": true, "kuma.io/sidecar-injection": true,
}

// The prefixes hold the port lists a workload excludes from its proxy.
var annotationPrefix = []string{"ikhnos.io/", "traffic.sidecar.istio.io/", "config.linkerd.io/skip-"}

const (
	maxEntries  = 60
	maxValueLen = 128
)

func filterLabels(in map[string]string) map[string]string {
	return filter(in, labelExact, labelPrefix)
}

func filterAnnotations(in map[string]string) map[string]string {
	return filter(in, annotationExact, annotationPrefix)
}

// filter keeps the allowed entries of in, at most maxEntries of them with each value cut to maxValueLen. The keys are taken
// in sorted order, so that an object with more allowed entries than the cap reports the same ones on every pass instead of a
// different subset each time Go's map order changes (which would read as the object changing). A value is cut on a character
// boundary: half a character is invalid UTF-8, which proto.Marshal refuses, and that would fail the agent's whole sync.
func filter(in map[string]string, exact map[string]bool, prefixes []string) map[string]string {
	keys := make([]string, 0, len(in))
	for k := range in {
		if allowed(k, exact, prefixes) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) > maxEntries {
		keys = keys[:maxEntries]
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = clip.Bytes(in[k], maxValueLen)
	}
	return out
}

func allowed(k string, exact map[string]bool, prefixes []string) bool {
	if exact[k] {
		return true
	}
	for _, p := range prefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}
