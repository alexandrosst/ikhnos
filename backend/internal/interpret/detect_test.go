package interpret

import (
	"strings"
	"testing"

	"ikhnos/internal/model"
)

type nodeAndKind struct {
	n    *N
	k    string
	conf string
}

// pair is a node whose kind was decided with medium confidence: a real vote in the far-edge count.
func pair(key, kind string) nodeAndKind { return nodeAndKind{node(key, nil), kind, "medium"} }

// pairConf is a node whose kind has the given confidence ("vm" at "low" is the default, not a vote).
func pairConf(key, kind, conf string) nodeAndKind { return nodeAndKind{node(key, nil), kind, conf} }

func withKinds(pairs ...nodeAndKind) ([]*N, map[string]nodeKindResult) {
	nodes := make([]*N, len(pairs))
	kinds := map[string]nodeKindResult{}
	for i, p := range pairs {
		nodes[i] = p.n
		if p.k != "" {
			kinds[p.n.Key] = nodeKindResult{kind: p.k, kindEv: ev("test", p.conf, "")}
		}
	}
	return nodes, kinds
}

var sure = ev("node providerID", "high", "")
var onPrem = ev("no cloud providerID on any node", "low", "")

func TestTierForCloudProviders(t *testing.T) {
	for _, provider := range []string{"AWS", "Google Cloud", "Azure", "DigitalOcean", "Linode", "Scaleway", "OVHcloud", "Hetzner Cloud"} {
		tier, ev := tierFor(provider, sure, nil, nil)
		if tier != "cloud" {
			t.Errorf("%s: tier = %s, want cloud", provider, tier)
		}
		if ev.Confidence == "" {
			t.Errorf("%s: expected evidence", provider)
		}
	}
	// Hetzner's dedicated-server line is not a cloud API: renting a physical box doesn't make it one.
	if tier, _ := tierFor("Hetzner Robot", sure, nil, nil); tier == "cloud" {
		t.Error("Hetzner Robot (dedicated servers) should not be classified as cloud")
	}
}

func TestTierForFarEdgeUnanimous(t *testing.T) {
	nodes, kinds := withKinds(pair("a", "edge-device"), pair("b", "edge-device"), pair("c", "edge-device"))
	tier, ev := tierFor("On-prem", onPrem, nodes, kinds)
	if tier != "far-edge" {
		t.Errorf("tier = %s, want far-edge", tier)
	}
	if ev.Confidence != "medium" {
		t.Errorf("confidence = %s, want medium when every node agrees", ev.Confidence)
	}
}

func TestTierForFarEdgeMajorityWithControlPlaneBox(t *testing.T) {
	// Five Pis and one x86 control-plane box the probe called bare metal: a realistic small far-edge lab,
	// not a cloud/DC cluster, and shouldn't be swamped by one node.
	nodes, kinds := withKinds(pair("a", "edge-device"), pair("b", "edge-device"), pair("c", "edge-device"), pair("d", "edge-device"), pair("e", "edge-device"), pair("f", "bare-metal"))
	tier, ev := tierFor("On-prem", onPrem, nodes, kinds)
	if tier != "far-edge" {
		t.Errorf("tier = %s, want far-edge (5 of 6 nodes are edge devices)", tier)
	}
	if ev.Confidence != "low" {
		t.Errorf("confidence = %s, want low when not every node agrees", ev.Confidence)
	}
}

func TestTierForUnknownKindNodesDoNotBlockFarEdge(t *testing.T) {
	// A node whose kind is not known at all is left out of the count entirely, not treated as a
	// bare-metal/vm counterexample.
	nodes, kinds := withKinds(pair("a", "edge-device"), pair("b", "edge-device"), pair("c", ""))
	tier, _ := tierFor("On-prem", onPrem, nodes, kinds)
	if tier != "far-edge" {
		t.Errorf("tier = %s, want far-edge (the only known kinds are edge-device)", tier)
	}
}

func TestTierForDefaultsToEdge(t *testing.T) {
	nodes, kinds := withKinds(pair("a", "vm"), pair("b", "bare-metal"))
	tier, ev := tierFor("On-prem", onPrem, nodes, kinds)
	if tier != "edge" {
		t.Errorf("tier = %s, want edge", tier)
	}
	if ev.Confidence != "low" {
		t.Errorf("confidence = %s, want low - this is the shared, honestly-uncertain default", ev.Confidence)
	}
}

func TestTierForNoNodesDefaultsToEdge(t *testing.T) {
	if tier, _ := tierFor("On-prem", onPrem, nil, nil); tier != "edge" {
		t.Errorf("tier = %s, want edge", tier)
	}
}

func TestDetectProviderSplitsHetznerCloudFromRobot(t *testing.T) {
	cloud, _ := detectProvider([]*N{node("a", func(n *N) { n.ProviderId = "hcloud://123" })}, "")
	if cloud != "Hetzner Cloud" {
		t.Errorf("provider = %s, want Hetzner Cloud", cloud)
	}
	robot, _ := detectProvider([]*N{node("a", func(n *N) { n.ProviderId = "hrobot://456" })}, "")
	if robot != "Hetzner Robot" {
		t.Errorf("provider = %s, want Hetzner Robot", robot)
	}
}

func TestTierForDefaultKindDoesNotVoteAgainstFarEdge(t *testing.T) {
	// One Pi and one x86 control-plane box without a probe. The box's "vm" is only the low-confidence
	// default, which says nothing about the machine: it used to count as a known kind and halve the vote
	// (1 of 2 is not a majority), so the cluster fell back to edge. It is left out now, and the tier says so.
	nodes, kinds := withKinds(pair("pi", "edge-device"), pairConf("box", "vm", "low"))
	tier, ev := tierFor("On-prem", onPrem, nodes, kinds)
	if tier != "far-edge" || ev.Confidence != "low" {
		t.Fatalf("tier = %s (%s), want far-edge at low", tier, ev.Confidence)
	}
	if ev.Signal != "1 of 2 nodes are edge devices" || !strings.Contains(ev.Detail, "1 node has no known kind") {
		t.Errorf("evidence = %+v, want it to count all nodes and say one was left out", ev)
	}
	// Only default kinds: nothing votes, so the edge default stands.
	nodes, kinds = withKinds(pairConf("a", "vm", "low"), pairConf("b", "vm", "low"))
	if tier, _ := tierFor("On-prem", onPrem, nodes, kinds); tier != "edge" {
		t.Errorf("tier = %s, want edge when no node's kind is known", tier)
	}
	// A vm the probe or a cloud providerID decided is a real vote against.
	nodes, kinds = withKinds(pair("pi", "edge-device"), pairConf("vm", "vm", "high"))
	if tier, _ := tierFor("On-prem", onPrem, nodes, kinds); tier != "edge" {
		t.Errorf("tier = %s, want edge when a decided vm halves the vote", tier)
	}
}

func TestTierForFarEdgeConfidenceFollowsTheNodeKinds(t *testing.T) {
	// Unanimous edge devices give the weakest of their confidences, and never more than medium.
	nodes, kinds := withKinds(pairConf("a", "edge-device", "high"), pairConf("b", "edge-device", "low"))
	if tier, ev := tierFor("On-prem", onPrem, nodes, kinds); tier != "far-edge" || ev.Confidence != "low" {
		t.Errorf("tier = %s (%s), want far-edge at low when one edge device is itself a low guess", tier, ev.Confidence)
	}
	nodes, kinds = withKinds(pairConf("a", "edge-device", "high"), pairConf("b", "edge-device", "high"))
	if tier, ev := tierFor("On-prem", onPrem, nodes, kinds); tier != "far-edge" || ev.Confidence != "medium" {
		t.Errorf("tier = %s (%s), want far-edge at medium: the kinds are inferred, so agreement is capped", tier, ev.Confidence)
	}
}

func TestTierForCloudGuessedFromRegion(t *testing.T) {
	guess := ev("node label topology.kubernetes.io/region=us-east-1", "low", "looks like AWS's region naming")
	nodes, kinds := withKinds(pairConf("a", "vm", "low"))
	tier, e := tierFor("AWS", guess, nodes, kinds)
	if tier != "cloud" || e.Confidence != "low" || e.Signal != guess.Signal {
		t.Errorf("tier = %s %+v, want cloud at low resting on the region label", tier, e)
	}
	// Edge boards are a positive sign of the place; a region name is not, so the boards win.
	nodes, kinds = withKinds(pair("a", "edge-device"), pair("b", "edge-device"))
	if tier, _ := tierFor("AWS", guess, nodes, kinds); tier != "far-edge" {
		t.Errorf("tier = %s, want far-edge: a region name does not outweigh edge boards", tier)
	}
	// A providerID is not a guess: the cloud wins outright.
	if tier, e := tierFor("AWS", sure, nodes, kinds); tier != "cloud" || e.Confidence != "medium" {
		t.Errorf("tier = %s (%s), want cloud at medium from a providerID", tier, e.Confidence)
	}
}

func TestTierForPrivateCloudsAndDedicatedServersAreEdge(t *testing.T) {
	for _, p := range []string{"Hetzner Robot", "VMware vSphere", "OpenStack", "Local (kind)"} {
		if tier, _ := tierFor(p, sure, nil, nil); tier != "edge" {
			t.Errorf("%s: tier = %s, want edge (on-prem)", p, tier)
		}
	}
}

func TestGuessCloudFromRegion(t *testing.T) {
	cases := []struct{ label, value, want string }{
		{"topology.kubernetes.io/region", "us-east-1", "AWS"},
		{"topology.kubernetes.io/region", "us-gov-west-1", "AWS"},
		{"topology.kubernetes.io/zone", "eu-central-1b", "AWS"},
		{"topology.kubernetes.io/region", "europe-west4", "Google Cloud"},
		{"topology.kubernetes.io/zone", "us-central1-a", "Google Cloud"},
		{"topology.kubernetes.io/region", "eastus", "Azure"},
		{"topology.kubernetes.io/zone", "westeurope-2", "Azure"},
		{"topology.kubernetes.io/region", "germanywestcentral", "Azure"},
		{"topology.kubernetes.io/region", "fra1", "DigitalOcean"},
		{"topology.kubernetes.io/region", "fsn1", "Hetzner Cloud"},
		{"topology.kubernetes.io/zone", "nbg1-dc3", "Hetzner Cloud"},
		{"failure-domain.beta.kubernetes.io/region", "ap-southeast-2", "AWS"},
		{"failure-domain.beta.kubernetes.io/zone", "asia-east1-c", "Google Cloud"},
		// Names a person gives their own places, which must not read as a cloud.
		{"topology.kubernetes.io/region", "eu-west", ""},
		{"topology.kubernetes.io/region", "us-east", ""},
		{"topology.kubernetes.io/region", "home", ""},
		{"topology.kubernetes.io/region", "athens-dc1", ""},
		{"topology.kubernetes.io/zone", "rack-2", ""},
		{"topology.kubernetes.io/region", "europe", ""},
		{"some.other/label", "us-east-1", ""},
	}
	for _, c := range cases {
		n := node("a", func(n *N) { n.Labels[c.label] = c.value })
		got, e, ok := guessCloudFromRegion([]*N{n}, "")
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s=%s: guessed %q, want %q", c.label, c.value, got, c.want)
			continue
		}
		if ok && (e.Confidence != "low" || !strings.Contains(e.Signal, c.value) || !strings.Contains(e.Detail, "guess")) {
			t.Errorf("%s=%s: evidence %+v, want a low guess that names the label", c.label, c.value, e)
		}
	}
}

func TestDetectProviderFallsBackToRegionGuessOnlyWithoutProviderID(t *testing.T) {
	labelled := func(mod func(n *N)) []*N {
		return []*N{node("a", func(n *N) {
			n.Labels["topology.kubernetes.io/region"] = "eu-central-1"
			if mod != nil {
				mod(n)
			}
		})}
	}
	// k3s on an EC2 VM: no cloud providerID, an AWS region label.
	p, e := detectProvider(labelled(func(n *N) { n.ProviderId = "k3s://a" }), "")
	if p != "AWS" || e.Confidence != "low" {
		t.Errorf("provider = %s (%s), want a low AWS guess", p, e.Confidence)
	}
	// A providerID decides, whatever the label says.
	if p, e := detectProvider(labelled(func(n *N) { n.ProviderId = "hcloud://1" }), ""); p != "Hetzner Cloud" || e.Confidence != "high" {
		t.Errorf("provider = %s (%s), want Hetzner Cloud from the providerID", p, e.Confidence)
	}
	// Nothing at all: on-prem.
	if p, _ := detectProvider([]*N{node("a", nil)}, ""); p != "On-prem" {
		t.Errorf("provider = %s, want On-prem", p)
	}
	// The connecting address is mentioned, never decisive.
	if _, e := detectProvider(labelled(nil), "203.0.113.7"); !strings.Contains(e.Detail, "public address") {
		t.Errorf("detail = %q, want the public egress mentioned", e.Detail)
	}
	if _, e := detectProvider(labelled(nil), "10.1.2.3"); !strings.Contains(e.Detail, "private address") {
		t.Errorf("detail = %q, want the private egress mentioned", e.Detail)
	}
	if _, e := detectProvider(labelled(nil), "100.72.0.9"); !strings.Contains(e.Detail, "private address") {
		t.Errorf("detail = %q, want a carrier-grade NAT address treated as private", e.Detail)
	}
}

func TestNodeRole(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		taints []string
		role   model.NodeRole
		signal string
	}{
		{"control-plane label", map[string]string{"node-role.kubernetes.io/control-plane": ""}, nil, "control-plane", "node label node-role.kubernetes.io/control-plane"},
		{"legacy master label", map[string]string{"node-role.kubernetes.io/master": ""}, nil, "control-plane", "node label node-role.kubernetes.io/master"},
		// k3s labels every server, a single-node one included, with both role labels set to "true".
		{"k3s single-node server", map[string]string{"node-role.kubernetes.io/control-plane": "true", "node-role.kubernetes.io/master": "true", "node-role.kubernetes.io/etcd": "true"}, nil, "control-plane", "node label node-role.kubernetes.io/control-plane"},
		{"taint only", nil, []string{"node-role.kubernetes.io/control-plane:NoSchedule"}, "control-plane", "node taint node-role.kubernetes.io/control-plane:NoSchedule"},
		{"legacy master taint with a value", nil, []string{"node-role.kubernetes.io/master=true:NoSchedule"}, "control-plane", "node taint node-role.kubernetes.io/master=true:NoSchedule"},
		{"unrelated taint", nil, []string{"dedicated=gpu:NoSchedule"}, "worker", "no control-plane label or taint"},
		{"worker label", map[string]string{"node-role.kubernetes.io/worker": ""}, nil, "worker", "no control-plane label or taint"},
	}
	for _, c := range cases {
		n := node("a", func(n *N) {
			for k, v := range c.labels {
				n.Labels[k] = v
			}
			n.Taints = c.taints
		})
		role, e := nodeRole(n)
		if role != c.role || e.Signal != c.signal {
			t.Errorf("%s: role=%s signal=%q, want %s %q", c.name, role, e.Signal, c.role, c.signal)
		}
	}
}

func TestManagedControlPlane(t *testing.T) {
	label := ev("node label eks.amazonaws.com/nodegroup", "high", "")
	cases := []struct {
		name          string
		dist          string
		provider      string
		provEv        model.Evidence
		nodes, cps    int
		managed       bool
		conf, contain string
	}{
		{"EKS, workers only", DistEKS, "AWS", sure, 3, 0, true, "high", "EKS runs the control plane"},
		{"GKE, workers only", DistGKE, "Google Cloud", sure, 2, 0, true, "high", "GKE runs the control plane"},
		{"another distribution on a public cloud, workers only", DistUnknown, "DigitalOcean", sure, 2, 0, true, "low", "managed Kubernetes"},
		{"kubeadm on EC2 with its own control plane", DistKubeadm, "AWS", sure, 3, 1, false, "", ""},
		{"a cloud guessed from a region name is not enough", DistK3s, "AWS", ev("region", "low", ""), 1, 0, false, "", ""},
		{"on-prem without control-plane nodes", DistUnknown, "On-prem", onPrem, 2, 0, false, "", ""},
		{"no nodes seen", DistEKS, "AWS", sure, 0, 0, false, "", ""},
	}
	for _, c := range cases {
		cp, e, ok := managedControlPlane(c.dist, label, c.provider, c.provEv, c.nodes, c.cps)
		if ok != c.managed || (ok && (cp != model.ControlPlaneManaged || string(e.Confidence) != c.conf || !strings.Contains(e.Detail, c.contain))) {
			t.Errorf("%s: got %q %+v %v", c.name, cp, e, ok)
		}
	}
}
