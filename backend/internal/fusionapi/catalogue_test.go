package fusionapi

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func familyNamed(t *testing.T, fams []CatalogueFamily, id string) CatalogueFamily {
	t.Helper()
	for _, f := range fams {
		if f.ID == id {
			return f
		}
	}
	t.Fatalf("no family %s", id)
	return CatalogueFamily{}
}

func metricNamed(f CatalogueFamily, name string) *CatalogueMetric {
	for i := range f.Metrics {
		if f.Metrics[i].Name == name {
			return &f.Metrics[i]
		}
	}
	return nil
}

func TestTheCatalogueDescribesWhatIsSentAndMarksWhatArrives(t *testing.T) {
	fams, err := Catalogue([]string{"system_cpu_time_seconds_total", "ikhnos_link_probe_loss_ratio", "kepler_node_platform_joules_total", "http_server_duration_seconds_count", "node_load1", "kube_pod_info"})
	if err != nil {
		t.Fatal(err)
	}
	cpu := familyNamed(t, fams, "host-cpu")
	if m := metricNamed(cpu, "system_cpu_time_seconds_total"); m == nil || !m.Known || !m.Arriving || m.OTel != "system.cpu.time" || m.Type != "counter" || m.Unit != "s" || m.Description == "" {
		t.Fatalf("system_cpu_time_seconds_total = %+v", m)
	}
	if m := metricNamed(cpu, "system_cpu_logical_count"); m == nil || m.Arriving || cpu.Arriving != 1 || cpu.Category != CategorySystem || cpu.Enable == "" {
		t.Fatalf("host-cpu = %+v", cpu)
	}
	if m := metricNamed(familyNamed(t, fams, "cluster-links"), "ikhnos_link_probe_loss_ratio"); m == nil || !m.Arriving || !strings.Contains(m.Description, "lost") {
		t.Fatalf("link metric = %+v", m)
	}
	// A family ikhnos does not describe metric by metric lists what arrives by name.
	if m := metricNamed(familyNamed(t, fams, "energy"), "kepler_node_platform_joules_total"); m == nil || m.Known || !m.Arriving {
		t.Fatalf("energy = %+v", m)
	}
	// Names nobody describes go to their category's catch-all.
	for id, name := range map[string]string{"application": "http_server_duration_seconds_count", "host-other": "node_load1", "k8s-other": "kube_pod_info"} {
		if m := metricNamed(familyNamed(t, fams, id), name); m == nil || !m.Arriving {
			t.Errorf("%s: %s missing", id, name)
		}
	}
	// Families come by category, system first; each metric is in one family.
	var cats []string
	seen := map[string]string{}
	for _, f := range fams {
		if len(cats) == 0 || cats[len(cats)-1] != f.Category {
			cats = append(cats, f.Category)
		}
		for _, m := range f.Metrics {
			if other, ok := seen[m.Name]; ok {
				t.Errorf("%s is in %s and %s", m.Name, other, f.ID)
			}
			seen[m.Name] = f.ID
			if MetricCategory(m.Name) != f.Category {
				t.Errorf("%s is %s, in the %s family %s", m.Name, MetricCategory(m.Name), f.Category, f.ID)
			}
		}
	}
	if !slices.Equal(cats, Categories) {
		t.Errorf("categories in order %v", cats)
	}
}

// Every metric the FUSION dashboards query from the agent's collectors is one the catalogue describes, under that name: the
// dashboards were checked against real data, so this checks the catalogue's names (and so Prometheus' translation of them).
func TestTheCatalogueKnowsEveryCollectorMetricTheDashboardsUse(t *testing.T) {
	files, err := filepath.Glob("../chart/ikhnos-fusion/files/dashboards/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no dashboards: %v", err)
	}
	known, err := knownMetrics()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, m := range known {
		names[m.Name] = true
	}
	re := regexp.MustCompile(`\b(?:system|k8s|container)_[a-z0-9_]+`)
	used := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range re.FindAllString(string(b), -1) {
			if strings.HasSuffix(n, "_name") || strings.HasSuffix(n, "_uid") || strings.HasSuffix(n, "_reason") { // labels
				continue
			}
			used++
			if !names[n] {
				t.Errorf("%s queries %s, which the catalogue does not describe", filepath.Base(f), n)
			}
		}
	}
	if used < 10 {
		t.Fatalf("only %d metric names found in the dashboards: the pattern no longer finds them", used)
	}
}

func TestTheCatalogueReadsWhatArrivesInsideTheScope(t *testing.T) {
	f := newFake(t)
	f.prom = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "success", "data": []string{"k8s_pod_cpu_usage", "my_app_requests_total"}})
	}
	fams, truncated, err := f.client().MetricCatalogue(context.Background(), Scope{Signals: Signals, Namespaces: []string{"shop"}}, rangeAll, 500)
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	if !strings.Contains(strings.Join(f.last("/api/v1/label/__name__/values")["match[]"], " "), `k8s_namespace_name=~"shop"`) {
		t.Errorf("the names were not read inside the scope: %v", f.last("/api/v1/label/__name__/values"))
	}
	if m := metricNamed(familyNamed(t, fams, "k8s-pods"), "k8s_pod_cpu_usage"); m == nil || !m.Arriving || !m.Known {
		t.Errorf("k8s_pod_cpu_usage = %+v", m)
	}
	if m := metricNamed(familyNamed(t, fams, "application"), "my_app_requests_total"); m == nil || !m.Arriving {
		t.Errorf("an application metric = %+v", m)
	}
}
