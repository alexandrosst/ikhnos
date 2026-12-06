// Package interpret turns raw agent facts into schema-v3 records. Rules live here,
// on the server, so they can improve without redeploying agents. Every detected value
// carries the signal that produced it and how sure we are.
package interpret

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
	"ikhnos/internal/model"
)

func ev(signal, conf, detail string) model.Evidence {
	return model.Evidence{Signal: signal, Confidence: model.Confidence(conf), Detail: detail}
}

// Distribution names, as shown in the UI.
const (
	DistK3s       = "k3s"
	DistRKE2      = "RKE2"
	DistK0s       = "k0s"
	DistEKS       = "EKS"
	DistGKE       = "GKE"
	DistAKS       = "AKS"
	DistOpenShift = "OpenShift"
	DistMicroK8s  = "MicroK8s"
	DistKind      = "kind"
	DistMinikube  = "minikube"
	DistTalos     = "Talos"
	DistDocker    = "Docker Desktop"
	DistKubeadm   = "kubeadm"
	DistUnknown   = "Kubernetes"
)

// detectDistribution combines the API server's version string, node labels and OS image.
// Order matters: the most specific, least spoofable signal wins.
func detectDistribution(c *ikhnosv1.ClusterFacts, nodes []*ikhnosv1.NodeFacts) (string, model.Evidence) {
	ver := ""
	if c != nil {
		ver = c.Version
	}
	switch {
	case strings.Contains(ver, "+k3s"):
		return DistK3s, ev("API version "+ver, "high", "version suffix +k3s")
	case strings.Contains(ver, "+rke2"):
		return DistRKE2, ev("API version "+ver, "high", "version suffix +rke2")
	case strings.Contains(ver, "+k0s"):
		return DistK0s, ev("API version "+ver, "high", "version suffix +k0s")
	case strings.Contains(ver, "-eks-"):
		return DistEKS, ev("API version "+ver, "high", "version contains -eks-")
	case strings.Contains(ver, "-gke."):
		return DistGKE, ev("API version "+ver, "high", "version contains -gke.")
	}
	has := func(match func(n *ikhnosv1.NodeFacts) (string, bool)) (string, bool) {
		for _, n := range nodes {
			if s, ok := match(n); ok {
				return s, true
			}
		}
		return "", false
	}
	label := func(key string) func(n *ikhnosv1.NodeFacts) (string, bool) {
		return func(n *ikhnosv1.NodeFacts) (string, bool) {
			_, ok := n.Labels[key]
			return "node label " + key, ok
		}
	}
	if s, ok := has(func(n *ikhnosv1.NodeFacts) (string, bool) {
		v := n.Labels["node.kubernetes.io/instance-type"]
		return "node label node.kubernetes.io/instance-type=" + v, v == "k3s"
	}); ok {
		return DistK3s, ev(s, "high", "")
	}
	if s, ok := has(func(n *ikhnosv1.NodeFacts) (string, bool) {
		return "node providerID " + n.ProviderId, strings.HasPrefix(n.ProviderId, "k3s://")
	}); ok {
		return DistK3s, ev(s, "medium", "")
	}
	for _, r := range []struct {
		dist, key string
	}{
		{DistOpenShift, "node.openshift.io/os_id"},
		{DistMicroK8s, "microk8s.io/cluster"},
		{DistMinikube, "minikube.k8s.io/name"},
		{DistAKS, "kubernetes.azure.com/cluster"},
		{DistEKS, "eks.amazonaws.com/nodegroup"},
		{DistGKE, "cloud.google.com/gke-nodepool"},
	} {
		if s, ok := has(label(r.key)); ok {
			return r.dist, ev(s, "high", "")
		}
	}
	if s, ok := has(func(n *ikhnosv1.NodeFacts) (string, bool) {
		return "node providerID " + n.ProviderId, strings.HasPrefix(n.ProviderId, "kind://")
	}); ok {
		return DistKind, ev(s, "high", "")
	}
	if s, ok := has(func(n *ikhnosv1.NodeFacts) (string, bool) {
		return "node OS image " + n.OsImage, strings.HasPrefix(n.OsImage, "Talos")
	}); ok {
		return DistTalos, ev(s, "high", "")
	}
	if len(nodes) == 1 && nodes[0].Name == "docker-desktop" {
		return DistDocker, ev("single node named docker-desktop", "medium", "")
	}
	if s, ok := has(func(n *ikhnosv1.NodeFacts) (string, bool) {
		_, ok := n.Annotations["kubeadm.alpha.kubernetes.io/cri-socket"]
		return "node annotation kubeadm.alpha.kubernetes.io/cri-socket", ok
	}); ok {
		return DistKubeadm, ev(s, "medium", "kubeadm-managed node; could also be a kubeadm-based product")
	}
	return DistUnknown, ev("no distribution-specific signal", "low", "")
}

var metalInstance = regexp.MustCompile(`\.metal(-[a-z0-9]+)?$`)

// providerIDs names the infrastructure behind a node's providerID scheme. It is a list, not a map, so the
// first match is the same on every run.
var providerIDs = []struct{ prefix, name string }{
	{"aws://", "AWS"}, {"gce://", "Google Cloud"}, {"azure://", "Azure"}, {"hcloud://", "Hetzner Cloud"},
	// hrobot:// is Hetzner's dedicated-server product (Robot), not the Cloud API: a rented physical
	// box, not a hyperscaler VM, so it is named and tiered differently from hcloud://.
	{"hrobot://", "Hetzner Robot"}, {"digitalocean://", "DigitalOcean"}, {"openstack://", "OpenStack"},
	{"vsphere://", "VMware vSphere"}, {"linode://", "Linode"}, {"scaleway://", "Scaleway"}, {"ovhcloud://", "OVHcloud"},
	{"kind://", "Local (kind)"},
}

// publicClouds are the providers whose clusters are in the cloud tier: a public cloud API created the
// machines, so nobody racked them on their own premises. Hetzner Robot (rented dedicated servers) and the
// private clouds (vSphere, OpenStack) are left out on purpose: they run on someone's own or rented hardware
// in a place they chose, which the edge tier describes better. The page keeps the same list
// (src/lib/places.ts PUBLIC_CLOUDS) and a test fails when the two differ.
var publicClouds = []string{"AWS", "Google Cloud", "Azure", "DigitalOcean", "Linode", "Scaleway", "OVHcloud", "Hetzner Cloud"}

func isPublicCloud(provider string) bool {
	for _, p := range publicClouds {
		if p == provider {
			return true
		}
	}
	return false
}

// providerFromID is the provider a providerID names, or "" when its scheme is not one of providerIDs (k3s://,
// none at all, or something this list does not know yet).
func providerFromID(id string) string {
	for _, p := range providerIDs {
		if strings.HasPrefix(id, p.prefix) {
			return p.name
		}
	}
	return ""
}

// detectProvider reads the cloud from providerID. With no providerID it falls back to a guess from the
// nodes' region labels (see guessCloudFromRegion), and then to on-prem.
func detectProvider(nodes []*ikhnosv1.NodeFacts, connectingIP string) (string, model.Evidence) {
	for _, n := range nodes {
		if p := n.ProviderId; providerFromID(p) != "" {
			return providerFromID(p), ev("node providerID "+scheme(p)+"…", "high", "")
		}
	}
	if name, e, ok := guessCloudFromRegion(nodes, connectingIP); ok {
		return name, e
	}
	return "On-prem", ev("no cloud providerID on any node", "low", "assumed on-prem or edge")
}

// cloudRegionNames are how the largest public clouds name their regions, each with the zone suffix that
// cloud adds ("us-east-1a", "europe-west4-b", "eastus-1", "fsn1-dc14"). A node carries such a name in its
// region or zone label when the cloud's controller set it, or when whoever installed Kubernetes on a cloud VM
// copied it there. OVHcloud ("gra") and Scaleway ("fr-par") are left out: their codes are too short or too
// generic to name a cloud on their own. The page's region table (src/data/cloud-regions.ts) is checked against
// these patterns by a test, so a region it knows is a region this guess knows.
var cloudRegionNames = []struct {
	provider string
	re       *regexp.Regexp
}{
	{"AWS", regexp.MustCompile(`^(us|eu|ap|sa|ca|me|af|il|mx|cn)(-gov)?-(central|north|south|east|west|northeast|southeast|northwest|southwest)-\d+[a-z]?$`)},
	{"Google Cloud", regexp.MustCompile(`^(us|europe|asia|australia|northamerica|southamerica|me|africa)-(central|north|south|east|west|northeast|southeast|northwest|southwest)\d+(-[a-z])?$`)},
	// Azure writes a direction and a geography together, either way round: "eastus2", "westeurope", "uksouth".
	{"Azure", regexp.MustCompile(`^((east|west|central|north|south|northcentral|southcentral|westcentral|southeast)(us|us2|us3|europe|asia|india)|(canada|brazil|uk|france|germany|germanywest|switzerland|norway|sweden|poland|italy|spain|uae|qatar|israel|southafrica|australia|japan|korea)(central|east|west|north|south|southeast))(-\d)?$`)},
	{"DigitalOcean", regexp.MustCompile(`^(nyc|sfo|ams|sgp|lon|fra|tor|blr|syd|atl)\d$`)},
	{"Hetzner Cloud", regexp.MustCompile(`^(fsn1|nbg1|hel1|ash|hil|sin)(-dc\d+)?$`)},
}

// regionLabels are the node labels that carry a region or zone name, the current ones before the legacy
// failure-domain ones; regions before zones because a region name is the plainer of the two.
var regionLabels = []string{
	"topology.kubernetes.io/region", "failure-domain.beta.kubernetes.io/region",
	"topology.kubernetes.io/zone", "failure-domain.beta.kubernetes.io/zone",
}

// cloudRegionOf is the public cloud whose region naming a label value follows, or "".
func cloudRegionOf(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, c := range cloudRegionNames {
		if c.re.MatchString(name) {
			return c.provider
		}
	}
	return ""
}

// guessCloudFromRegion recognises a cluster on cloud VMs that has no providerID - k3s or kubeadm installed by
// hand on an EC2 or Hetzner machine, say - from a region or zone label that follows a public cloud's naming. It
// is a guess from a name and says so: the evidence is low, so the page shows it as one and a person can correct
// it. The address the agent connects from is mentioned, not used to decide: a home or office connection is
// public too, and a cloud VM can reach the server over a private network.
func guessCloudFromRegion(nodes []*ikhnosv1.NodeFacts, connectingIP string) (string, model.Evidence, bool) {
	for _, key := range regionLabels {
		for _, n := range nodes {
			v := n.Labels[key]
			provider := cloudRegionOf(v)
			if provider == "" {
				continue
			}
			detail := "looks like " + provider + "'s region naming, but no node has a cloud providerID (Kubernetes installed by hand on a cloud VM looks like this); a guess from the name alone"
			switch ipScopeOf(connectingIP) {
			case "public":
				detail += ". The agent reaches the server from a public address, which fits a cloud VM but does not prove one"
			case "private":
				detail += ". The agent reaches the server from a private address, which neither confirms nor rules this out"
			}
			return provider, ev("node label "+key+"="+v, "low", detail), true
		}
	}
	return "", model.Evidence{}, false
}

// cgnat is the shared address space carriers put between a subscriber and the internet (RFC 6598): not
// routable on the internet, so as private as 10/8 for this purpose, though netip does not call it private.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// ipScopeOf is "public" or "private" for an address, or "" when there is none or it does not parse.
func ipScopeOf(ip string) string {
	a, err := netip.ParseAddr(ip)
	switch {
	case err != nil:
		return ""
	case a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || cgnat.Contains(a.Unmap()):
		return "private"
	}
	return "public"
}

type nodeKindResult struct {
	kind, hardware string
	kindEv         model.Evidence
	hwEv           *model.Evidence
	// Set only when a node probe reported on the machine.
	probed       bool
	virt         string
	virtEv       *model.Evidence
	connectivity string
	connEv       *model.Evidence
	battery      bool
}

func memGB(b int64) float64 { return float64(b) / (1 << 30) }

// detectNodeKind decides vm / bare-metal / edge-device from what the Kubernetes API exposes.
// Without a node probe (DMI, hypervisor flag) a plain x86 host on-prem is genuinely ambiguous,
// and the result says so with low confidence rather than guessing quietly.
func detectNodeKind(n *ikhnosv1.NodeFacts) nodeKindResult {
	inst := firstNonEmpty(n.Labels["node.kubernetes.io/instance-type"], n.Labels["beta.kubernetes.io/instance-type"])
	if inst == "k3s" {
		inst = ""
	}
	arm := strings.HasPrefix(n.Architecture, "arm")
	hw, hwEv := detectHardware(n)
	provider := providerFromID(n.ProviderId)

	// The node probe reads the machine itself, so when it has reported it decides - with one exception: a
	// public-cloud providerID means the cloud's API created this machine, so it is an instance in the cloud's
	// data centre and never an edge device, whatever a device tree or chassis type inside the VM claims.
	if n.Probe != nil {
		if r, ok := kindFromProbe(n, hw, hwEv); ok {
			if r.kind == "edge-device" && isPublicCloud(provider) {
				r.kind, r.kindEv = "vm", ev("cloud providerID "+scheme(n.ProviderId), "high", "a public-cloud instance is not an edge device, whatever the probe saw inside it")
			}
			return r
		}
	}

	// Node Feature Discovery, when the cluster runs it, reports the hypervisor flag directly.
	if v, ok := n.Labels["feature.node.kubernetes.io/cpu-cpuid.HYPERVISOR"]; ok {
		if v == "true" {
			return nodeKindResult{kind: "vm", hardware: hw, kindEv: ev("NFD label cpu-cpuid.HYPERVISOR=true", "high", "CPU reports a hypervisor"), hwEv: hwEv}
		}
		return nodeKindResult{kind: "bare-metal", hardware: hw, kindEv: ev("NFD label cpu-cpuid.HYPERVISOR absent/false", "high", "no hypervisor flag"), hwEv: hwEv}
	}
	switch {
	case provider == "AWS" && metalInstance.MatchString(inst):
		return nodeKindResult{kind: "bare-metal", hardware: hw, kindEv: ev("AWS instance type "+inst, "high", ".metal instance"), hwEv: hwEv}
	case provider == "Hetzner Robot":
		return nodeKindResult{kind: "bare-metal", hardware: hw, kindEv: ev("providerID hrobot://", "high", "Hetzner dedicated server"), hwEv: hwEv}
	// Public and private clouds alike hand out virtual machines. This comes before the ARM rules below, so
	// an ARM cloud instance (Graviton, Ampere, Hetzner CAX) is a VM however little memory it has.
	case isPublicCloud(provider), provider == "VMware vSphere", provider == "OpenStack":
		return nodeKindResult{kind: "vm", hardware: hw, kindEv: ev("cloud providerID "+scheme(n.ProviderId), "high", "cloud instances are virtual machines"), hwEv: hwEv}
	case provider == "Local (kind)":
		return nodeKindResult{kind: "vm", hardware: hw, kindEv: ev("providerID kind://", "medium", "a container standing in for a machine"), hwEv: hwEv}
	}
	// An edge board needs a positive sign of the board itself: a Raspberry Pi or Jetson kernel, or a board name
	// from GPU feature discovery. Without the probe, that is all the Kubernetes API can show.
	if arm && boardWords.MatchString(hw) {
		return nodeKindResult{kind: "edge-device", hardware: hw, kindEv: ev("hardware "+hw, "medium", "single-board computer"), hwEv: hwEv}
	}
	// A small ARM machine with no cloud provider used to be called an edge device on its memory size alone.
	// A small ARM cloud VM with k3s on it looks exactly the same, so this stays the low-confidence default
	// (which the tier rules do not count as a vote either way) and only says why it is worth a look.
	if arm && memGB(n.MemoryCapacityBytes) <= 16 && (n.ProviderId == "" || strings.HasPrefix(n.ProviderId, "k3s://")) {
		return nodeKindResult{kind: "vm", hardware: hw, kindEv: ev("ARM CPU, ≤16 GB memory, no cloud provider", "low", "an edge board or a small ARM VM; memory alone cannot tell them apart, the node probe can"), hwEv: hwEv}
	}
	return nodeKindResult{kind: "vm", hardware: hw, kindEv: ev("no hypervisor or hardware signal in the Kubernetes API", "low", "could be bare metal; the node probe can decide"), hwEv: hwEv}
}

// defaultKind is a kind nothing positive decided: the low-confidence "vm" detectNodeKind falls back to.
// It is not evidence about the machine, so it does not vote in the far-edge count.
func defaultKind(r nodeKindResult) bool {
	return r.kind == "" || (r.kind == "vm" && r.kindEv.Confidence == model.ConfidenceLow)
}

func detectHardware(n *ikhnosv1.NodeFacts) (string, *model.Evidence) {
	k := strings.ToLower(n.KernelVersion)
	switch {
	case strings.Contains(k, "tegra"):
		e := ev("kernel "+n.KernelVersion, "medium", "Tegra kernel")
		return "NVIDIA Jetson", &e
	case strings.Contains(k, "raspi"), strings.Contains(k, "rpt-rpi"), strings.HasSuffix(k, "-v8+"), strings.HasSuffix(k, "-v7l+"), strings.HasSuffix(k, "-v7+"):
		e := ev("kernel "+n.KernelVersion, "medium", "Raspberry Pi kernel")
		return "Raspberry Pi", &e
	}
	if p := n.Labels["nvidia.com/gpu.machine"]; p != "" {
		e := ev("GPU feature discovery machine="+p, "high", "")
		return p, &e
	}
	return "", nil
}

func scheme(p string) string {
	if i := strings.Index(p, "://"); i > 0 {
		return p[:i+3]
	}
	return p
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// Control-plane nodes carry a role label, and kubeadm and k0s also taint them so ordinary pods stay off. k3s
// and RKE2 servers carry the label (k3s sets both control-plane and master, even on a single-node server).
// Either one is enough; the evidence says which it was.
const (
	roleControlPlane = "node-role.kubernetes.io/control-plane"
	roleMaster       = "node-role.kubernetes.io/master"
)

func nodeRole(n *ikhnosv1.NodeFacts) (model.NodeRole, model.Evidence) {
	for _, k := range []string{roleControlPlane, roleMaster} {
		if _, ok := n.Labels[k]; ok {
			return model.NodeRoleControlPlane, ev("node label "+k, "high", "")
		}
	}
	for _, t := range n.Taints { // "key[=value]:Effect", as the agent writes them
		key, _, _ := strings.Cut(t, ":")
		key, _, _ = strings.Cut(key, "=")
		if key == roleControlPlane || key == roleMaster {
			return model.NodeRoleControlPlane, ev("node taint "+t, "high", "the role label is missing, but the taint is only put on control-plane nodes")
		}
	}
	return model.NodeRoleWorker, ev("no control-plane label or taint", "medium", "")
}

// managedControlPlane says when a cloud runs the cluster's control plane: none of its nodes is a control-plane
// node, and the cluster is a managed distribution (EKS, GKE, AKS) or runs on a public cloud. A self-run control
// plane shows up as nodes with the role label or taint; a managed one is hidden by the provider.
func managedControlPlane(dist string, distEv model.Evidence, provider string, provEv model.Evidence, nodes, controlPlanes int) (model.ControlPlane, model.Evidence, bool) {
	if nodes == 0 || controlPlanes > 0 {
		return "", model.Evidence{}, false
	}
	switch dist {
	case DistEKS, DistGKE, DistAKS:
		return model.ControlPlaneManaged, ev(distEv.Signal, string(distEv.Confidence), "no node is a control-plane node: "+dist+" runs the control plane"), true
	}
	if isPublicCloud(provider) && provEv.Confidence != model.ConfidenceLow {
		return model.ControlPlaneManaged, ev("provider "+provider+", no control-plane node", "low", "a cloud's managed Kubernetes hides its control plane like this; a self-run one would show its nodes"), true
	}
	return "", model.Evidence{}, false
}

func nodeStatus(n *ikhnosv1.NodeFacts) model.Status {
	switch {
	case !n.Ready:
		return "offline"
	case len(n.ProblemConditions) > 0:
		return "degraded"
	}
	return "healthy"
}

var confRank = map[model.Confidence]int{model.ConfidenceLow: 0, model.ConfidenceMedium: 1, model.ConfidenceHigh: 2}

// tierFor places a cluster on the ikhnos. It is a suggestion the UI lets a person override -
// see Cluster.overrides in the frontend model, which keeps a corrected tier even after rediscovery.
func tierFor(provider string, provEv model.Evidence, nodes []*ikhnosv1.NodeFacts, kinds map[string]nodeKindResult) (string, model.Evidence) {
	// A public cloud API (see publicClouds) created the machines: real VMs, not something anyone racked
	// themselves. A provider guessed only from a region name is weighed after the far-edge check below,
	// because single-board computers are a positive sign of the place and a region name is not.
	cloud := isPublicCloud(provider)
	if cloud && provEv.Confidence != model.ConfidenceLow {
		return "cloud", ev("provider "+provider, "medium", "hyperscaler or public cloud")
	}
	// far-edge: most or all nodes are edge devices (Pi/Jetson class boards, mini PCs - see detectNodeKind).
	// A cluster is rarely purely uniform: one node without a probe, or a slightly bigger box acting as
	// control plane at the same site, is common and shouldn't by itself demote the whole cluster back to
	// the generic "edge" bucket. A node whose kind is only the low-confidence default (see defaultKind) is
	// left out of the count rather than treated as evidence either way.
	edge, known := 0, 0
	weakest := model.ConfidenceMedium // the kinds are inferred themselves, so agreement is worth medium at most
	for _, n := range nodes {
		k := kinds[n.Key]
		if defaultKind(k) {
			continue
		}
		known++
		if k.kind == "edge-device" {
			edge++
			if confRank[k.kindEv.Confidence] < confRank[weakest] {
				weakest = k.kindEv.Confidence
			}
		}
	}
	unknown := len(nodes) - known
	switch {
	case known > 0 && edge == known && unknown == 0:
		return "far-edge", ev("every node is an edge device", string(weakest), "no bare-metal server or VM was seen among them")
	case known > 0 && edge*2 > known:
		detail := "the rest may be a control-plane box or gateway at the same site"
		if unknown > 0 {
			detail = fmt.Sprintf("%d %s no known kind (no node probe) and %s left out", unknown, plural(unknown, "node has", "nodes have"), plural(unknown, "was", "were"))
		}
		return "far-edge", ev(fmt.Sprintf("%d of %d nodes are edge devices", edge, len(nodes)), "low", detail)
	}
	if cloud {
		return "cloud", ev(provEv.Signal, "low", provEv.Detail)
	}
	return "edge", ev("not a public cloud", "low", "on-prem and edge share this default; open the cluster and set the tier if this is a data center")
}

// commonPodCIDR returns the smallest prefix covering all nodes' pod CIDRs.
func commonPodCIDR(nodes []*ikhnosv1.NodeFacts) string {
	var first netip.Prefix
	bits := 128
	n := 0
	var prefixes []netip.Prefix
	for _, nd := range nodes {
		for _, c := range nd.PodCidrs {
			p, err := netip.ParsePrefix(c)
			if err != nil || !p.Addr().Is4() {
				continue
			}
			prefixes = append(prefixes, p.Masked())
		}
	}
	if len(prefixes) == 0 {
		return ""
	}
	first = prefixes[0]
	bits = first.Bits()
	for _, p := range prefixes[1:] {
		b := commonBits(first.Addr(), p.Addr())
		if b < bits {
			bits = b
		}
		if p.Bits() < bits {
			bits = p.Bits()
		}
		n++
	}
	out, _ := first.Addr().Prefix(bits)
	return out.String()
}

func commonBits(a, b netip.Addr) int {
	x, y := a.As4(), b.As4()
	c := 0
	for i := 0; i < 4; i++ {
		d := x[i] ^ y[i]
		if d == 0 {
			c += 8
			continue
		}
		for m := byte(0x80); m != 0 && d&m == 0; m >>= 1 {
			c++
		}
		break
	}
	return c
}
