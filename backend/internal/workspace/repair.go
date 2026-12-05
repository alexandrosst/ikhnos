package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Repairing applications that were accepted once per cluster.
//
// Discovery used to give a namespace grouping one id per cluster, and to ask once per cluster for every application
// it found. A person who accepted "shop" in three clusters got three applications called "shop", each holding the
// services of one cluster. Discovery now gives an application one id per name (interpret.ApplicationID) and asks
// once, but documents saved before still hold the copies. RepairApplications makes them one again.
//
// It is conservative: only applications discovery proposed (source "discovered") are touched, and only when another
// application discovery proposed has the same name (case and surrounding spaces aside). An application a person made
// by hand is never merged or removed, even when it shares a name. Nothing a person said is lost: every service,
// namespace and device that was in a copy is put in the one that stays, and the copies' ids become aliases of it, so
// a service whose labels still name a copy's id is in it too.

// discoveredAppID is interpret.ApplicationID, computed here so this package needs nothing else of the server. A test
// in the interpret package holds the two together.
func discoveredAppID(org, name string) string {
	h := sha256.Sum256([]byte(strings.Join([]string{org, "name", strings.ToLower(name)}, "\x00")))
	return "app-" + hex.EncodeToString(h[:6])
}

// AppMerge says what RepairApplications did with the applications of one name.
type AppMerge struct {
	Name string `json:"name"`
	// Into is the application that stays, Merged the ids of the copies that were folded into it.
	Into   string   `json:"into"`
	Merged []string `json:"merged"`
	// Moved counts the services, namespaces and devices that were in a copy and are now in Into.
	Moved int `json:"moved"`
}

func (m AppMerge) sentence() string {
	n := len(m.Merged) + 1
	return fmt.Sprintf("the %d applications named “%s” are now one (%s), with the %d %s that were in the copies",
		n, m.Name, m.Into, m.Moved, plural("assignment", m.Moved))
}

// RepairApplications merges the applications of one name that discovery proposed, in a stored document of the current
// version (Declare does the same for every document it is given). It returns the document unchanged, and false, when
// there was nothing to repair. The merges say exactly what was done, for the note shown to the person.
func RepairApplications(data []byte) ([]byte, []AppMerge, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil || doc == nil {
		return data, nil, false
	}
	refs := map[string]Ref{}
	if raw, ok := doc["refs"]; ok {
		if err := json.Unmarshal(raw, &refs); err != nil || refs == nil {
			return data, nil, false
		}
	}
	merges, changed := repairApplications(doc, refs)
	if !changed {
		return data, nil, false
	}
	doc["refs"] = mustJSON(refs)
	out, err := marshalSorted(doc)
	if err != nil {
		return data, nil, false
	}
	return out, merges, true
}

// liveRecord is false for a record a person (or discovery) removed.
func liveRecord(r rec) bool {
	raw, ok := r["deletedAt"]
	return !ok || string(raw) == "null" || str(raw) == ""
}

func aliasesOf(r rec) []string {
	var out []string
	_ = json.Unmarshal(r["aliases"], &out)
	return out
}

// repairApplications does the work on a decoded document: it rewrites doc's records and refs in place, and reports
// whether anything changed (an alias added counts, though only merges are reported to the person).
func repairApplications(doc map[string]json.RawMessage, refs map[string]Ref) ([]AppMerge, bool) {
	apps := records(doc["applications"])
	if len(apps) == 0 {
		return nil, false
	}
	type member struct {
		i  int
		id string
	}
	groups := map[string][]member{}
	var names []string
	for i, r := range apps {
		id, name := str(r["id"]), strings.ToLower(strings.TrimSpace(str(r["name"])))
		if id == "" || name == "" || str(r["source"]) != "discovered" || !liveRecord(r) {
			continue
		}
		if _, ok := groups[name]; !ok {
			names = append(names, name)
		}
		groups[name] = append(groups[name], member{i, id})
	}
	sort.Strings(names)

	changed := false
	remap := map[string]string{} // a copy's id -> the id of the application that stays
	drop := map[int]bool{}
	var merges []AppMerge
	for _, name := range names {
		g := groups[name]
		// The id discovery gives this name now, known for an application that is still discovery's grouping of
		// exactly this name (its key says so); one a person renamed is theirs, and gets no id it did not have.
		canonical := ""
		for _, m := range g {
			if org := str(apps[m.i]["orgId"]); org != "" && str(apps[m.i]["key"]) == "app/"+name {
				canonical = discoveredAppID(org, name)
				break
			}
		}
		// The application that stays is the one with the id discovery gives this name now, so a service's labels
		// name it directly; failing that, the smallest id, so every server and browser picks the same one.
		sort.Slice(g, func(a, b int) bool {
			if (g[a].id == canonical) != (g[b].id == canonical) {
				return g[a].id == canonical
			}
			return g[a].id < g[b].id
		})
		keep := apps[g[0].i]
		aliases := aliasesOf(keep)
		add := func(ids ...string) {
			for _, id := range ids {
				if id != "" && id != g[0].id && !contains(aliases, id) {
					aliases = append(aliases, id)
				}
			}
		}
		// An application accepted before ids were by name (a namespace grouping) answers to the id its services'
		// labels name now, as well as its own.
		add(canonical)
		var merged []string
		for _, m := range g[1:] {
			add(m.id)
			add(aliasesOf(apps[m.i])...)
			remap[m.id] = g[0].id
			drop[m.i] = true
			merged = append(merged, m.id)
		}
		sort.Strings(aliases)
		if !equalJSON(keep["aliases"], aliases) && len(aliases) > 0 {
			keep["aliases"] = mustJSON(aliases)
			changed = true
		}
		if len(merged) > 0 {
			merges = append(merges, AppMerge{Name: strings.TrimSpace(str(keep["name"])), Into: g[0].id, Merged: merged})
		}
	}
	if len(remap) == 0 {
		if changed {
			doc["applications"] = mustJSON(apps)
		}
		return nil, changed
	}

	kept := make([]rec, 0, len(apps)-len(drop))
	for i, r := range apps {
		if !drop[i] {
			kept = append(kept, r)
		}
	}
	doc["applications"] = mustJSON(kept)

	// Whatever pointed at a copy now points at the application that stays: refs on discovered records (an
	// assignment, or an overridden applicationId), and the records a person typed (inline, or overridden).
	moved := map[string]int{}
	for id, ref := range refs {
		touched := false
		if to, ok := remap[ref.ApplicationID]; ok {
			moved[to]++
			ref.ApplicationID, touched = to, true
		}
		if v, ok := ref.Overrides["applicationId"].(string); ok {
			if to, ok := remap[v]; ok {
				if !touched {
					moved[to]++
				}
				ov := make(map[string]any, len(ref.Overrides))
				for k, x := range ref.Overrides {
					ov[k] = x
				}
				ov["applicationId"] = to
				ref.Overrides, touched = ov, true
			}
		}
		if touched {
			refs[id] = ref
		}
	}
	for _, key := range []string{"services", "namespaces", "devices"} {
		list := records(doc[key])
		if list == nil {
			continue
		}
		for _, r := range list {
			touched := false
			if to, ok := remap[str(r["applicationId"])]; ok {
				r["applicationId"] = mustJSON(to)
				moved[to]++
				touched = true
			}
			var ov map[string]any
			if raw, ok := r["overrides"]; ok && json.Unmarshal(raw, &ov) == nil {
				if v, _ := ov["applicationId"].(string); remap[v] != "" {
					ov["applicationId"] = remap[v]
					r["overrides"] = mustJSON(ov)
					if !touched {
						moved[remap[v]]++
					}
				}
			}
		}
		doc[key] = mustJSON(list)
	}
	// A saved view narrowed to a copy is narrowed to the application that stays.
	if list := records(doc["savedViews"]); list != nil {
		for _, r := range list {
			if p := remapViewApps(str(r["params"]), remap); p != str(r["params"]) {
				r["params"] = mustJSON(p)
			}
		}
		doc["savedViews"] = mustJSON(list)
	}
	for i := range merges {
		merges[i].Moved = moved[merges[i].Into]
	}
	return merges, true
}

// remapViewApps rewrites the "apps" option of a saved view's query string through remap, leaving it alone otherwise.
func remapViewApps(params string, remap map[string]string) string {
	q, err := url.ParseQuery(params)
	if err != nil || q.Get("apps") == "" {
		return params
	}
	var out []string
	for _, id := range strings.Split(q.Get("apps"), ",") {
		if to, ok := remap[id]; ok {
			id = to
		}
		if !contains(out, id) {
			out = append(out, id)
		}
	}
	joined := strings.Join(out, ",")
	if joined == q.Get("apps") {
		return params
	}
	q.Set("apps", joined)
	return q.Encode()
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func equalJSON(raw json.RawMessage, v any) bool {
	b, err := json.Marshal(v)
	return err == nil && string(b) == string(raw)
}
