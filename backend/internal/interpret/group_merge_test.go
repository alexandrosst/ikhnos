package interpret

import (
	"strings"
	"testing"
	"time"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
	"ikhnos/internal/facts"
	"ikhnos/internal/model"
)

// clusterWith is the facts of a cluster that runs the given workloads (and has their namespaces).
func clusterWith(uid string, ws ...*W) *facts.State {
	s := facts.New()
	s.Cluster = &ikhnosv1.ClusterFacts{Uid: uid, Version: "v1.30.5"}
	for _, w := range ws {
		s.Namespaces[w.Namespace] = &ikhnosv1.NamespaceFacts{Key: w.Namespace, Name: w.Namespace}
		s.Workloads[w.Key] = w
	}
	return s
}

func workload(ns, name string, labels map[string]string) *W {
	return &W{Key: ns + "/Deployment/" + name, Namespace: ns, Kind: "Deployment", Name: name, Replicas: 1, ReadyReplicas: 1, Labels: labels, Annotations: map[string]string{}}
}

// interpretAll is what the hub does with its clusters: every cluster interpreted on its own, the suggestions
// put side by side and then merged.
func interpretAll(org string, clusters map[string]*facts.State, order []string) model.Topology {
	var all model.Topology
	for _, id := range order {
		t := Interpret(Input{OrgID: org, AgentID: "ag-" + id, ClusterID: id, Name: "name-" + id, State: clusters[id], Now: time.Unix(1700000000, 0)})
		all.Services = append(all.Services, t.Services...)
		all.Suggestions = append(all.Suggestions, t.Suggestions...)
	}
	all.Suggestions = MergeSuggestions(all.Suggestions)
	return all
}

// The report: three clusters, each running a workload labelled for application "shop". One suggestion, not
// three, proposing the three services, each where it runs, and every service hinting the one application.
func TestTheSameApplicationInThreeClustersIsOneSuggestion(t *testing.T) {
	shop := map[string]string{"ikhnos.io/application": "shop"}
	topo := interpretAll("org", map[string]*facts.State{
		"cl-a": clusterWith("a", workload("shop", "frontend", shop)),
		"cl-b": clusterWith("b", workload("shop", "frontend", shop), workload("payments", "pay", shop)),
		"cl-c": clusterWith("c", workload("store", "frontend", shop)),
	}, []string{"cl-a", "cl-b", "cl-c"})

	if len(topo.Suggestions) != 1 {
		t.Fatalf("want one suggestion for the one application, got %d: %+v", len(topo.Suggestions), topo.Suggestions)
	}
	s := topo.Suggestions[0]
	a := s.Apply.(model.CreateApplication)
	if s.ID != "sg-app-"+ApplicationID("org", "shop") || a.Application.ID != ApplicationID("org", "shop") || a.Application.Name != "shop" {
		t.Errorf("suggestion %s for application %s %q", s.ID, a.Application.ID, a.Application.Name)
	}
	if len(a.ServiceIDs) != 4 {
		t.Errorf("every cluster's services are proposed: %v", a.ServiceIDs)
	}
	for _, sv := range topo.Services {
		if sv.ApplicationHint != a.Application.ID {
			t.Errorf("%s in %s hints %s, want the one application %s", sv.Name, sv.ClusterID, sv.ApplicationHint, a.Application.ID)
		}
	}
	if len(a.Where) != 3 || a.Where[0].ClusterID != "cl-a" || a.Where[1].ClusterID != "cl-b" || a.Where[2].ClusterID != "cl-c" {
		t.Fatalf("where = %+v", a.Where)
	}
	if b := a.Where[1]; len(b.ServiceIDs) != 2 || strings.Join(b.Namespaces, ",") != "payments,shop" {
		t.Errorf("cluster b's part = %+v", b)
	}
	if !strings.Contains(s.Title, "4 services in 3 clusters") || !strings.Contains(s.Detail, "name-cl-b: 2 services in namespaces payments, shop") {
		t.Errorf("title %q, detail %q", s.Title, s.Detail)
	}
	if !strings.Contains(a.Application.Description, "name-cl-a, name-cl-b, name-cl-c") {
		t.Errorf("description %q", a.Application.Description)
	}
}

// A namespace of the same name in two clusters is one application too, and the stronger reading of a name (a
// label in one cluster) names the merged application rather than whichever cluster came first.
func TestTheStrongestReadingNamesTheMergedApplication(t *testing.T) {
	topo := interpretAll("org", map[string]*facts.State{
		"cl-a": clusterWith("a", workload("shop", "web", nil)),
		"cl-b": clusterWith("b", workload("apps", "cart", map[string]string{"app.kubernetes.io/part-of": "Shop"})),
	}, []string{"cl-a", "cl-b"})
	if len(topo.Suggestions) != 1 {
		t.Fatalf("suggestions = %+v", topo.Suggestions)
	}
	s := topo.Suggestions[0]
	a := s.Apply.(model.CreateApplication)
	if a.Application.Name != "Shop" || a.Application.Origin != OriginPartOf || s.AgentID != "ag-cl-b" {
		t.Errorf("application %+v from %s", a.Application, s.AgentID)
	}
	if !strings.Contains(s.Detail, "name-cl-a: 1 service in namespace shop (from namespace shop)") {
		t.Errorf("the weaker cluster's own label is named: %q", s.Detail)
	}
	for _, alt := range a.Alternatives {
		if strings.EqualFold(alt.Name, "shop") {
			t.Errorf("the winning name is not offered as its own alternative: %+v", a.Alternatives)
		}
	}
}

// A suggestion of one cluster, and every suggestion of another kind, passes through as it was.
func TestMergeSuggestionsLeavesTheRestAlone(t *testing.T) {
	topo := interpretAll("org", map[string]*facts.State{"cl-a": clusterWith("a", workload("shop", "web", nil))}, []string{"cl-a"})
	alone := topo.Suggestions[0]
	other := model.Suggestion{ID: "sg-unk-1", Kind: "infrastructure", Title: "Unknown cluster"}
	got := MergeSuggestions([]model.Suggestion{other, alone, other})
	if len(got) != 3 || got[0].ID != "sg-unk-1" || got[1].Title != alone.Title || got[1].Title != "Group 1 service in name-cl-a as “shop”" {
		t.Errorf("got %+v", got)
	}
}
