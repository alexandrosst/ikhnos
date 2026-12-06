package fusionapi

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/prometheus/otlptranslator"
	"sigs.k8s.io/yaml"
)

// The catalogue's descriptions of what the agent's collectors send come from the collectors themselves: each receiver of the
// OpenTelemetry Collector Contrib release the agent chart pins declares its metrics (name, unit, type, description, whether it is
// on by default) in a metadata.yaml, and Prometheus names them by its OTLP translation (UnderscoreEscapingWithSuffixes, as the
// FUSION chart sets it). `go test ./internal/fusionapi -run TestCollectorCatalogue -update-catalogue` reads those files at the
// pinned release (it downloads the receivers' modules) and writes catalogue/collectors.json; without the flag the test checks the
// file was written for the release the chart pins, so a bump of the collector cannot leave the descriptions of the old one.
var updateCatalogue = flag.Bool("update-catalogue", false, "regenerate catalogue/collectors.json from the pinned collector's receivers")

// collectorSources are the receivers (and, for hostmetrics, the scrapers) the agent chart configures, each with what turns it on.
var collectorSources = []struct{ module, file, source string }{
	{"receiver/hostmetricsreceiver", "internal/scraper/cpuscraper/metadata.yaml", "hostmetrics/cpu"},
	{"receiver/hostmetricsreceiver", "internal/scraper/memoryscraper/metadata.yaml", "hostmetrics/memory"},
	{"receiver/hostmetricsreceiver", "internal/scraper/filesystemscraper/metadata.yaml", "hostmetrics/filesystem"},
	{"receiver/kubeletstatsreceiver", "metadata.yaml", "kubelet_stats"},
	{"receiver/k8sclusterreceiver", "metadata.yaml", "k8s_cluster"},
}

func pinnedCollector(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../chart/ikhnos-agent/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)repository: otel/opentelemetry-collector-contrib\n\s+tag: "([0-9.]+)"`).FindSubmatch(b)
	if m == nil {
		t.Fatal("the agent chart's collector tag was not found")
	}
	return string(m[1])
}

func TestCollectorCatalogue(t *testing.T) {
	version := pinnedCollector(t)
	if !*updateCatalogue {
		var f collectorCatalogue
		if err := json.Unmarshal(collectorCatalogueJSON, &f); err != nil {
			t.Fatal(err)
		}
		if f.Collector != version {
			t.Fatalf("catalogue/collectors.json describes collector %s, the agent chart pins %s: run go test ./internal/fusionapi -run TestCollectorCatalogue -update-catalogue", f.Collector, version)
		}
		return
	}
	out := collectorCatalogue{Collector: version}
	dirs := map[string]string{}
	for _, s := range collectorSources {
		dir, ok := dirs[s.module]
		if !ok {
			b, err := exec.Command("go", "mod", "download", "-json", "github.com/open-telemetry/opentelemetry-collector-contrib/"+s.module+"@v"+version).Output()
			if err != nil {
				t.Fatalf("download %s: %v", s.module, err)
			}
			var d struct{ Dir string }
			if err := json.Unmarshal(b, &d); err != nil || d.Dir == "" {
				t.Fatalf("download %s: %s", s.module, b)
			}
			dir, dirs[s.module] = d.Dir, d.Dir
		}
		b, err := os.ReadFile(filepath.Join(dir, s.file))
		if err != nil {
			t.Fatal(err)
		}
		var md struct {
			Metrics map[string]struct {
				Enabled     bool   `json:"enabled"`
				Description string `json:"description"`
				Unit        string `json:"unit"`
				Gauge       any    `json:"gauge"`
				Histogram   any    `json:"histogram"`
				Sum         *struct {
					Monotonic bool `json:"monotonic"`
				} `json:"sum"`
			} `json:"metrics"`
		}
		if err := yaml.Unmarshal(b, &md); err != nil {
			t.Fatal(err)
		}
		namer := otlptranslator.MetricNamer{WithMetricSuffixes: true}
		for name, m := range md.Metrics {
			// The chart turns none of the optional ones on; OpenShift's quotas exist only there (and are outside the category rule's
			// Kubernetes names).
			if !m.Enabled || strings.HasPrefix(name, "openshift.") {
				continue
			}
			typ, mt := "gauge", otlptranslator.MetricType(otlptranslator.MetricTypeGauge)
			switch {
			case m.Sum != nil && m.Sum.Monotonic:
				typ, mt = "counter", otlptranslator.MetricTypeMonotonicCounter
			case m.Sum != nil:
				mt = otlptranslator.MetricTypeNonMonotonicCounter
			case m.Histogram != nil:
				typ, mt = "histogram", otlptranslator.MetricTypeHistogram
			}
			prom, err := namer.Build(otlptranslator.Metric{Name: name, Unit: m.Unit, Type: mt})
			if err != nil {
				t.Fatal(err)
			}
			out.Metrics = append(out.Metrics, CatalogueMetric{Name: prom, OTel: name, Type: typ, Unit: m.Unit, Description: strings.TrimSpace(m.Description), Source: s.source})
		}
	}
	sort.Slice(out.Metrics, func(i, j int) bool { return out.Metrics[i].Name < out.Metrics[j].Name })
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("catalogue/collectors.json", append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("wrote %d metrics of collector %s\n", len(out.Metrics), version)
}
