package workspace

import (
	"encoding/json"
	"strings"
	"testing"

	"ikhnos/internal/interpret"
)

// The id the repair computes is the one discovery gives: otherwise a repaired application would not be the one the
// services' labels name.
func TestDiscoveredAppIDIsInterpretsApplicationID(t *testing.T) {
	for _, name := range []string{"shop", "Shop", "payments-api"} {
		if got, want := discoveredAppID("org-1", strings.ToLower(name)), interpret.ApplicationID("org-1", name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

// affected is what a person had after accepting "shop" in three clusters while namespace groupings were per cluster:
// three applications called shop, each with its cluster's service (assigned by an override, as the page does), plus a
// view narrowed to one of them, an application of another name and one of the same name that a person made by hand.
func affected() string {
	return `{"schemaVersion":4,
	 "applications":[
	  {"id":"app-ns-c2","orgId":"org-1","source":"discovered","key":"app/shop","name":"shop","origin":"namespace","confidence":"low","description":"Grouped from namespace shop in c2"},
	  {"id":"app-ns-c1","orgId":"org-1","source":"discovered","key":"app/shop","name":"shop","origin":"namespace","confidence":"low","description":"Grouped from namespace shop in c1"},
	  {"id":"app-ns-c3","orgId":"org-1","source":"discovered","name":"Shop ","origin":"namespace","confidence":"low","aliases":["app-older"]},
	  {"id":"app-pay","orgId":"org-1","source":"discovered","name":"payments","origin":"helm","confidence":"high"},
	  {"id":"app-hand","orgId":"org-1","source":"manual","name":"shop","origin":"explicit","confidence":"high"},
	  {"id":"app-gone","orgId":"org-1","source":"discovered","name":"shop","deletedAt":"2026-10-01T00:00:00Z"}
	 ],
	 "refs":{
	  "sv-c1":{"kind":"service","overrides":{"applicationId":"app-ns-c1"}},
	  "sv-c2":{"kind":"service","overrides":{"applicationId":"app-ns-c2","sensitivity":"internal"}},
	  "sv-c3":{"kind":"service","applicationId":"app-ns-c3"},
	  "sv-pay":{"kind":"service","overrides":{"applicationId":"app-pay"}}
	 },
	 "services":[{"id":"sv-typed","source":"manual","name":"typed","clusterId":"c9","namespace":"shop","applicationId":"app-ns-c3"}],
	 "devices":[{"id":"dev-1","source":"manual","name":"cam","applicationId":"app-ns-c2"}],
	 "savedViews":[{"id":"v1","name":"shop only","params":"apps=app-ns-c3,app-pay&view=application"}],
	 "suggestions":[{"id":"sg-app-app-ns-c1-c1","status":"accepted"}]
	}`
}

func TestRepairMakesTheCopiesOfAnApplicationOne(t *testing.T) {
	out, merges, changed := RepairApplications([]byte(affected()))
	if !changed || len(merges) != 1 {
		t.Fatalf("changed=%v merges=%+v", changed, merges)
	}
	m := merges[0]
	// None of the copies has the id discovery gives "shop" now, so the smallest id stays.
	if m.Name != "shop" || m.Into != "app-ns-c1" || strings.Join(m.Merged, ",") != "app-ns-c2,app-ns-c3" || m.Moved != 4 {
		t.Errorf("merge = %+v", m)
	}
	d := decode(t, out)
	if got := strings.Join(ids(t, d["applications"]), ","); got != "app-ns-c1,app-pay,app-hand,app-gone" {
		t.Errorf("applications left: %s (the one made by hand, the deleted one and another name are not touched)", got)
	}
	var apps []map[string]any
	_ = json.Unmarshal(d["applications"], &apps)
	aliases, _ := json.Marshal(apps[0]["aliases"])
	want := `["` + discoveredAppID("org-1", "shop") + `","app-ns-c2","app-ns-c3","app-older"]`
	if string(aliases) != want {
		t.Errorf("aliases %s, want %s", aliases, want)
	}
	if apps[0]["description"] != "Grouped from namespace shop in c1" {
		t.Errorf("the application that stays keeps its own fields: %+v", apps[0])
	}

	var refs map[string]Ref
	_ = json.Unmarshal(d["refs"], &refs)
	if refs["sv-c2"].Overrides["applicationId"] != "app-ns-c1" || refs["sv-c2"].Overrides["sensitivity"] != "internal" || refs["sv-c3"].ApplicationID != "app-ns-c1" || refs["sv-pay"].Overrides["applicationId"] != "app-pay" {
		t.Errorf("refs = %+v", refs)
	}
	if !strings.Contains(string(d["services"]), `"applicationId":"app-ns-c1"`) || !strings.Contains(string(d["devices"]), `"applicationId":"app-ns-c1"`) {
		t.Errorf("records a person typed follow: %s %s", d["services"], d["devices"])
	}
	if !strings.Contains(string(d["savedViews"]), `apps=app-ns-c1%2Capp-pay`) {
		t.Errorf("a view narrowed to a copy follows: %s", d["savedViews"])
	}

	// Every service that was in a copy is in the one application; nothing is lost.
	p, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, a := range Applications(p, map[string]string{"sv-late": discoveredAppID("org-1", "shop")}) {
		got[a.ID] = a.ServiceIDs
	}
	if strings.Join(got["app-ns-c1"], ",") != "sv-c1,sv-c2,sv-c3,sv-late,sv-typed" {
		t.Errorf("members of the one shop: %v (a service whose labels name shop's id now is in it too)", got["app-ns-c1"])
	}

	// Done once: a second pass changes nothing.
	again, more, changed := RepairApplications(out)
	if changed || len(more) != 0 || string(again) != string(out) {
		t.Errorf("a repaired document is repaired again: %+v", more)
	}
}

// When one of the copies has the id discovery gives the name now, it is the one that stays.
func TestRepairKeepsTheApplicationWithTheCurrentID(t *testing.T) {
	cur := discoveredAppID("org-1", "shop")
	doc := `{"schemaVersion":4,"applications":[
	  {"id":"app-a","orgId":"org-1","source":"discovered","key":"app/shop","name":"shop"},
	  {"id":"` + cur + `","orgId":"org-1","source":"discovered","key":"app/shop","name":"shop"}],
	 "refs":{"sv-1":{"kind":"service","overrides":{"applicationId":"app-a"}}}}`
	out, merges, changed := RepairApplications([]byte(doc))
	if !changed || len(merges) != 1 || merges[0].Into != cur || merges[0].Moved != 1 {
		t.Fatalf("merges = %+v", merges)
	}
	if !strings.Contains(string(out), `"overrides":{"applicationId":"`+cur+`"}`) {
		t.Errorf("%s", out)
	}
}

// A lone application accepted while namespace groupings were per cluster gets the current id of its name as an alias,
// so services whose labels name it now are still in it; nothing is merged, so nothing is said.
func TestRepairGivesALegacyApplicationItsCurrentID(t *testing.T) {
	doc := `{"schemaVersion":4,"applications":[{"id":"app-ns-c1","orgId":"org-1","source":"discovered","key":"app/shop","name":"shop"}]}`
	out, merges, changed := RepairApplications([]byte(doc))
	if !changed || len(merges) != 0 || !strings.Contains(string(out), `"aliases":["`+discoveredAppID("org-1", "shop")+`"]`) {
		t.Fatalf("changed=%v merges=%+v out=%s", changed, merges, out)
	}
	if _, _, again := RepairApplications(out); again {
		t.Error("the alias is added once")
	}
	// One a person renamed (regrouped onto another label) is no longer discovery's grouping of its new name: it is
	// given no id it did not have, so services labelled for that name do not join it unasked.
	renamed := `{"schemaVersion":4,"applications":[{"id":"app-ns-c1","orgId":"org-1","source":"discovered","key":"app/shop","name":"default"}]}`
	if _, _, changed := RepairApplications([]byte(renamed)); changed {
		t.Error("a renamed application was given the id of its new name")
	}
}

// Applications a person made are theirs: two of one name made by hand stay two, and a clean document is not touched.
func TestRepairLeavesWhatPeopleMadeAlone(t *testing.T) {
	doc := `{"schemaVersion":4,"applications":[{"id":"app-1","name":"shop","source":"manual"},{"id":"app-2","name":"Shop","source":"manual"}]}`
	if out, merges, changed := RepairApplications([]byte(doc)); changed || len(merges) != 0 || string(out) != doc {
		t.Errorf("changed=%v merges=%+v", changed, merges)
	}
}

// Declare repairs too (every save goes through it), and says what it merged.
func TestDeclareMergesCopiesAndSaysSo(t *testing.T) {
	out, rep, err := Declare([]byte(affected()))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Changed() || len(rep.Merged) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	note := rep.Note()
	if !strings.HasPrefix(note, "Accepting one application in several clusters had made a copy of it per cluster: the 3 applications named “shop” are now one (app-ns-c1), with the 4 assignments that were in the copies") {
		t.Errorf("note = %q", note)
	}
	if strings.Count(string(out), `"name":"shop"`) != 3 { // the one that stays, the hand-made one and the deleted one
		t.Errorf("%s", out)
	}
}

// What a person chose for a discovered service is an override on the page; it decides membership here as it does
// there, over what its labels suggest, and an alias of an application resolves to it.
func TestApplicationsReadOverriddenAssignmentsAndAliases(t *testing.T) {
	doc := `{"schemaVersion":4,
	 "applications":[{"id":"app-a","name":"A"},{"id":"app-b","name":"B","aliases":["app-b-old","app-a"]}],
	 "refs":{"sv-moved":{"kind":"service","overrides":{"applicationId":"app-b"}},"sv-old":{"kind":"service","applicationId":"app-b-old"}}}`
	got := map[string][]string{}
	for _, a := range applicationsOf(t, doc, map[string]string{"sv-moved": "app-a", "sv-labelled": "app-b-old", "sv-a": "app-a"}) {
		got[a.ID] = a.ServiceIDs
	}
	if strings.Join(got["app-a"], ",") != "sv-a" || strings.Join(got["app-b"], ",") != "sv-labelled,sv-moved,sv-old" {
		t.Errorf("%v (an alias that is itself an application stays that application)", got)
	}
}
