package server

import (
	"encoding/json"
	"strings"
	"testing"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
	"ikhnos/internal/accounts"
	"ikhnos/internal/interpret"
	"ikhnos/internal/model"
	"ikhnos/internal/testkit"
)

// The report: an application found in every cluster was suggested once per cluster, and accepting every suggestion made
// a copy of the application per cluster. End to end: two clusters whose namespace "shop" runs the same workloads give
// one suggestion; a workspace that already holds the copies is shown as one application, with a note, and the
// applications FUSION reads have each service once, in its own cluster.
func TestAnApplicationInTwoClustersIsSuggestedAndKeptOnce(t *testing.T) {
	a := newAdminRig(t)
	_, cookie := a.user(t, "ed", accounts.RoleEditor)
	tn, _ := a.a.P.Tenant(a.ctx, "org-1")
	const fpB = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	ag1 := twinAgent(t, a.env, tn.Hub, testkit.FP)
	ag2 := twinAgent(t, a.env, tn.Hub, fpB)
	same := func(c string) *ikhnosv1.Sync {
		return testkit.TwinFull(c, []*ikhnosv1.NodeFacts{testkit.TwinNode("node-1", "")}, testkit.TwinWorkload("shop", "cart"), testkit.TwinWorkload("shop", "pay"))
	}
	tn.Hub.ApplySync(ag1, same(testkit.FP), false)
	tn.Hub.ApplySync(ag2, same(fpB), false)

	doc, err := tn.Hub.State(a.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var groupings []model.Suggestion
	for _, s := range doc.Topology.Suggestions {
		if _, ok := s.Apply.(model.CreateApplication); ok {
			groupings = append(groupings, s)
		}
	}
	if len(groupings) != 1 {
		t.Fatalf("want one suggestion for the application both clusters run, got %d: %+v", len(groupings), groupings)
	}
	ca := groupings[0].Apply.(model.CreateApplication)
	if len(ca.ServiceIDs) != 4 || len(ca.Where) != 2 || !strings.Contains(groupings[0].Title, "in 2 clusters") {
		t.Fatalf("suggestion = %+v", groupings[0])
	}
	if ca.Application.ID != interpret.ApplicationID(tn.C.OrgID, "shop") {
		t.Errorf("application id %s", ca.Application.ID)
	}

	// What a person had after accepting the per-cluster suggestions before: one copy of "shop" per cluster, each
	// holding its cluster's services by an override.
	byCluster := map[string][]string{}
	for _, s := range doc.Topology.Services {
		byCluster[s.ClusterID] = append(byCluster[s.ClusterID], s.ID)
	}
	if len(byCluster) != 2 {
		t.Fatalf("clusters: %v", byCluster)
	}
	refs := map[string]any{}
	var apps []map[string]any
	n := 0
	for cl, svcs := range byCluster {
		n++
		id := "app-legacy-" + string(rune('0'+n))
		apps = append(apps, map[string]any{"id": id, "orgId": tn.C.OrgID, "source": "discovered", "key": "app/shop", "name": "shop", "origin": "namespace", "confidence": "low", "description": "Grouped from namespace shop in " + cl})
		for _, s := range svcs {
			refs[s] = map[string]any{"kind": "service", "overrides": map[string]any{"applicationId": id}}
		}
	}
	body, _ := json.Marshal(map[string]any{"schemaVersion": 4, "applications": apps, "refs": refs})
	// Stored as it was, the way a document saved by an earlier version sits in the database.
	if _, err := a.st.PutWorkspace(a.ctx, tn.C.OrgID, 0, body, "ed", *a.now); err != nil {
		t.Fatal(err)
	}

	got := a.do("GET", "/api/v1/workspace", nil, withCookie(cookie)).json(t)
	if note, _ := got["note"].(string); !strings.Contains(note, "the 2 applications named “shop” are now one (app-legacy-1)") {
		t.Errorf("note = %q", note)
	}
	data, _ := json.Marshal(got["data"])
	if strings.Contains(string(data), "app-legacy-2\",\"orgId") || strings.Count(string(data), `"name":"shop"`) != 1 {
		t.Errorf("the copies are shown as one: %s", data)
	}

	groups, err := appGroups(body, doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || len(groups[0].Members) != 4 {
		t.Fatalf("applications FUSION reads: %+v", groups)
	}
	seen := map[string]bool{}
	for _, m := range groups[0].Members {
		key := m.Cluster + "/" + m.Namespace + "/" + m.Name
		if seen[key] || m.Cluster == "" {
			t.Errorf("member %+v is listed twice or nowhere", m)
		}
		seen[key] = true
	}
}
