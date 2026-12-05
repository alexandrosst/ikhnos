package interpret

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
	"ikhnos/internal/model"
)

// Grouping origins, strongest first.
const (
	OriginExplicit  = "explicit"  // ikhnos.io/application
	OriginArgo      = "argo"      // Argo CD tracking id / instance
	OriginHelm      = "helm"      // Helm release
	OriginPartOf    = "part-of"   // app.kubernetes.io/part-of
	OriginNamespace = "namespace" // fallback
)

type appRef struct {
	name, origin, confidence, signal string
}

// applicationFor decides which application a workload belongs to: the strongest match from
// applicationCandidates. Everything here works from labels and annotations alone; nothing needs a
// service mesh or any other tool to be installed.
func applicationFor(w *ikhnosv1.WorkloadFacts) appRef {
	return applicationCandidates(w)[0]
}

// applicationCandidates tries every grouping rule against the workload, strongest first, instead of
// stopping at the first match: applicationFor uses only the first result, and the rest are offered as
// alternatives a person can regroup onto instead of the winning one, without typing a name by hand.
// Always returns at least one candidate (the namespace fallback never fails to match).
func applicationCandidates(w *ikhnosv1.WorkloadFacts) []appRef {
	l, a := w.Labels, w.Annotations
	var out []appRef
	if v := l["ikhnos.io/application"]; v != "" {
		out = append(out, appRef{v, OriginExplicit, "high", "label ikhnos.io/application=" + v})
	}
	// Argo CD's tracking id looks like "<app>:<group>/<kind>:<namespace>/<name>". A malformed one (no
	// colon) is not usable, so the instance label is tried next, same as applicationFor used to fall through.
	switch v := a["argocd.argoproj.io/tracking-id"]; {
	case v != "" && strings.Index(v, ":") > 0:
		out = append(out, appRef{v[:strings.Index(v, ":")], OriginArgo, "high", "annotation argocd.argoproj.io/tracking-id"})
	case l["argocd.argoproj.io/instance"] != "":
		out = append(out, appRef{l["argocd.argoproj.io/instance"], OriginArgo, "high", "label argocd.argoproj.io/instance=" + l["argocd.argoproj.io/instance"]})
	}
	switch {
	case a["meta.helm.sh/release-name"] != "":
		out = append(out, appRef{a["meta.helm.sh/release-name"], OriginHelm, "high", "annotation meta.helm.sh/release-name=" + a["meta.helm.sh/release-name"]})
	case strings.EqualFold(l["app.kubernetes.io/managed-by"], "Helm") && l["app.kubernetes.io/instance"] != "":
		out = append(out, appRef{l["app.kubernetes.io/instance"], OriginHelm, "medium", "labels managed-by=Helm, instance=" + l["app.kubernetes.io/instance"]})
	}
	if v := l["app.kubernetes.io/part-of"]; v != "" {
		out = append(out, appRef{v, OriginPartOf, "medium", "label app.kubernetes.io/part-of=" + v})
	}
	out = append(out, appRef{w.Namespace, OriginNamespace, "low", "namespace " + w.Namespace})
	return out
}

func managedBy(w *ikhnosv1.WorkloadFacts) model.ManagedBy {
	l, a := w.Labels, w.Annotations
	switch {
	case a["argocd.argoproj.io/tracking-id"] != "" || l["argocd.argoproj.io/instance"] != "":
		return "argo"
	case l["helm.toolkit.fluxcd.io/name"] != "" || l["kustomize.toolkit.fluxcd.io/name"] != "":
		return "flux"
	case a["meta.helm.sh/release-name"] != "" || strings.EqualFold(l["app.kubernetes.io/managed-by"], "Helm"):
		return "helm"
	case strings.EqualFold(l["app.kubernetes.io/managed-by"], "kustomize"):
		return "kustomize"
	case strings.Contains(strings.ToLower(l["app.kubernetes.io/managed-by"]), "operator"):
		return "operator"
	}
	return "unknown"
}

func hash(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:6])
}

// applicationID is stable and depends on the application's name alone (case folded), whatever rule produced
// the name and whichever cluster it was found in: one name is one application in an organisation. A workload
// labelled for "shop" in a cloud cluster and one in an edge cluster, or a namespace called "shop" in three
// clusters, are all proposed as the one application "shop", and a person accepting it in any cluster adds to
// it rather than making a copy per cluster. (Namespace groupings used to be per cluster, as
// "app-"+hash(org, "ns", cluster, name), which is what made accepting the same name in several clusters create
// several applications of that name; workspace.RepairApplications mends documents that still hold them.)
func applicationID(org string, r appRef) string {
	return ApplicationID(org, r.name)
}

// ApplicationID is the id discovery gives the application of this name in this organisation. The workspace
// package computes the same value (workspace.discoveredAppID) to repair documents that hold more than one
// application of a name; a test holds the two together.
func ApplicationID(org, name string) string {
	return "app-" + hash(org, "name", strings.ToLower(name))
}

// originRank orders grouping origins strongest first, for choosing which cluster's reading names a merged
// application. An origin this build does not know ranks last.
func originRank(origin string) int {
	for i, o := range []string{OriginExplicit, OriginArgo, OriginHelm, OriginPartOf, OriginNamespace} {
		if o == origin {
			return i
		}
	}
	return 99
}

// MergeSuggestions makes one application-grouping suggestion of the per-cluster ones that share an id - the
// same application name found in several clusters (applicationID has no cluster in it). Without this a person
// was asked once per cluster for what is one application. The merged suggestion proposes every cluster's
// services, lists each cluster's part in Where, and is named by the strongest reading (an explicit label beats
// a Helm release beats a namespace, see originRank; the first cluster wins a tie, in the order given). Every
// other suggestion passes through untouched, and the order of first appearance is kept.
func MergeSuggestions(in []model.Suggestion) []model.Suggestion {
	at := map[string]int{}
	out := make([]model.Suggestion, 0, len(in))
	for _, s := range in {
		a, ok := s.Apply.(model.CreateApplication)
		if !ok {
			out = append(out, s)
			continue
		}
		i, seen := at[s.ID]
		if !seen {
			at[s.ID] = len(out)
			out = append(out, s)
			continue
		}
		prev := out[i]
		pa := prev.Apply.(model.CreateApplication)
		if originRank(a.Application.Origin) < originRank(pa.Application.Origin) {
			// The stronger reading names the application; what the weaker one proposed is kept below.
			pa.Application, prev.AgentID = a.Application, s.AgentID
		}
		if s.CreatedAt != "" && (prev.CreatedAt == "" || s.CreatedAt < prev.CreatedAt) {
			prev.CreatedAt = s.CreatedAt
		}
		pa.ServiceIDs = appendNew(pa.ServiceIDs, a.ServiceIDs...)
		pa.Where = append(pa.Where, a.Where...)
		pa.Alternatives = append(pa.Alternatives, a.Alternatives...)
		prev.Apply = pa
		out[i] = prev
	}
	for i, s := range out {
		if a, ok := s.Apply.(model.CreateApplication); ok && len(a.Where) > 1 {
			// The alternatives are offered once each and never the winning name itself.
			seen := map[string]bool{strings.ToLower(a.Application.Name): true}
			var alts []model.GroupingAlternative
			for _, alt := range a.Alternatives {
				if k := strings.ToLower(alt.Name); !seen[k] {
					seen[k] = true
					alts = append(alts, alt)
				}
			}
			a.Alternatives = alts
			sort.SliceStable(a.Where, func(x, y int) bool { return a.Where[x].Cluster < a.Where[y].Cluster })
			s.Apply = a
			out[i] = describeGrouping(s)
		}
	}
	return out
}

func appendNew(list []string, more ...string) []string {
	have := make(map[string]bool, len(list))
	for _, v := range list {
		have[v] = true
	}
	out := append([]string(nil), list...)
	for _, v := range more {
		if !have[v] {
			have[v] = true
			out = append(out, v)
		}
	}
	return out
}

// describeGrouping writes the sentences of an application-grouping suggestion from what it proposes: its title,
// its detail (each cluster's services, in which namespaces, and from which label when that differs from the one
// that named the application) and the application's description.
func describeGrouping(s model.Suggestion) model.Suggestion {
	a := s.Apply.(model.CreateApplication)
	app := a.Application
	signal, conf := "", string(app.Confidence)
	if e, ok := app.Evidence["grouping"]; ok {
		signal = e.Signal
	}
	n := len(a.ServiceIDs)
	var clusters, places []string
	for _, w := range a.Where {
		clusters = append(clusters, w.Cluster)
		p := fmt.Sprintf("%s: %d %s in %s %s", w.Cluster, len(w.ServiceIDs), plural(len(w.ServiceIDs), "service", "services"), plural(len(w.Namespaces), "namespace", "namespaces"), strings.Join(w.Namespaces, ", "))
		if w.Signal != "" && w.Signal != signal {
			p += " (from " + w.Signal + ")"
		}
		places = append(places, p)
	}
	where := strings.Join(clusters, ", ")
	if len(clusters) > 1 {
		where = fmt.Sprintf("%d clusters", len(clusters))
	}
	s.Title = fmt.Sprintf("Group %d %s in %s as “%s”", n, plural(n, "service", "services"), where, app.Name)
	s.Detail = fmt.Sprintf("Detected from %s (%s confidence). %s. Accepting creates the application, or adds these services to the application of that name if there is one already; each service stays in its own cluster and namespace.", signal, conf, strings.Join(places, "; "))
	app.Description = fmt.Sprintf("Grouped from %s in %s", signal, strings.Join(clusters, ", "))
	a.Application = app
	s.Apply = a
	return s
}
