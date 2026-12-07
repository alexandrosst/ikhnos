package chart

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A series of a whole-node exporter (Kepler's energy, a GPU exporter's) is the node's: the pod a GPU is allocated to, or
// whose energy a series measures, is on the data point, and a namespace on the one resource per node is the scraped
// exporter pod's. transform/node_series takes every namespace, pod and workload attribute off those records, whichever
// way the exporter is reached, right after k8sattributes and ahead of the scope filters (it replaces the two per-exporter
// transforms that ran there and a third that repeated the work last), so FUSION never shows a node's series to a token
// limited to a namespace they do not belong to. The node stays.
func TestWholeNodeExporterSeriesCarryNoNamespaceOrPod(t *testing.T) {
	gone := []string{"k8s.namespace.name", "k8s.pod.name", "k8s.pod.uid", "k8s.container.name", "k8s.daemonset.name",
		"k8s.deployment.name", "k8s.replicaset.name", "k8s.statefulset.name", "k8s.job.name", "k8s.cronjob.name"}
	otlp := []string{"--set", "telemetry.export.otlp.endpoint=x:4317"}
	energyExisting := append(slices.Clone(otlp), "--set", "telemetry.energy.metrics.enabled=true",
		"--set", "telemetry.energy.metrics.source=existing",
		"--set", "telemetry.energy.metrics.existing.prometheusEndpoint=k:9102")
	accelAddress := append(slices.Clone(otlp), "--set", "telemetry.accelerators.metrics.enabled=true",
		"--set", "telemetry.accelerators.metrics.source=existing",
		"--set", "telemetry.accelerators.metrics.existing.prometheusEndpoint=gpu:9400")
	for name, c := range map[string]struct {
		args []string
		jobs []string
	}{
		"bundled Kepler":            {energyOn, []string{"kepler"}},
		"an existing energy source": {energyExisting, []string{"energy-existing"}},
		"bundled dcgm-exporter":     {accelOn, []string{"dcgm-exporter"}},
		"existing exporter pods":    {accelOperator, []string{"dcgm-exporter"}},
		"one exporter address":      {accelAddress, []string{"accelerators-existing"}},
		"energy and accelerators":   {both(), []string{"kepler", "dcgm-exporter"}},
	} {
		r := render(t, c.args...)
		cfg := otelConfig(t, r.configmaps["ikhnos-telemetry-cluster-config"].Data)
		tr, ok := cfg["processors"].(map[string]any)["transform/node_series"]
		if !ok {
			t.Errorf("%s: no transform/node_series", name)
			continue
		}
		b, _ := json.Marshal(tr)
		var gate []string
		for _, j := range c.jobs {
			gate = append(gate, fmt.Sprintf(`attributes[\"service.name\"] == \"%s\"`, j))
		}
		for _, a := range gone {
			want := `delete_key(attributes, \"` + a + `\") where ` + strings.Join(gate, " or ")
			if !strings.Contains(string(b), want) {
				t.Errorf("%s: transform/node_series does not have %s: %s", name, want, b)
			}
		}
		if strings.Contains(string(b), `delete_key(attributes, \"k8s.node.name\")`) {
			t.Errorf("%s: the node is taken off as well: %s", name, b)
		}
		pipes, _ := cfg["service"].(map[string]any)["pipelines"].(map[string]any)
		pipe, _ := pipes["metrics/infra"].(map[string]any)["processors"].([]any)
		if slices.Index(pipe, any("transform/node_series")) != 2 || pipe[1] != "k8s_attributes" {
			t.Errorf("%s: transform/node_series does not directly follow k8sattributes: %v", name, pipe)
		}
	}
	// With no whole-node exporter there is nothing to take off.
	r := render(t, append(slices.Clone(otlp), "--set", "telemetry.kubernetesState.metrics.enabled=true")...)
	cfg := otelConfig(t, r.configmaps["ikhnos-telemetry-cluster-config"].Data)
	if _, has := cfg["processors"].(map[string]any)["transform/node_series"]; has {
		t.Error("transform/node_series rendered with neither energy nor accelerators")
	}
}

// Kepler's and dcgm-exporter's per-pod labels take the telemetry's own names on each data point (k8s.namespace.name,
// k8s.pod.name, k8s.container.name), so in Prometheus a pod's energy and GPU series carry the same k8s_namespace_name label
// as its own series: a FUSION token limited to a namespace sees that namespace's energy and GPU use (before, the label was
// container_namespace, pod_namespace or namespace, which no rights check reads, so it saw none) and nothing of another's,
// while a node's own series, which name no namespace, stay invisible to it. Proven for Kepler in the real collector, with
// the energy scope on (the DCGM path has its own real-collector test).
func TestKeplerSeriesNameTheirPodUnderTheTelemetrysOwnLabels(t *testing.T) {
	r := render(t, append(slices.Clone(energyOn), "--set", "telemetry.energy.metrics.applyScope=true", "--set", "telemetry.scope.namespaces={shop}")...)
	raw := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	dp := func(attrs map[string]string) string {
		var a []string
		for k, v := range attrs {
			a = append(a, `{"key":"`+k+`","value":{"stringValue":"`+v+`"}}`)
		}
		return `{"asDouble":1,"timeUnixNano":"1700000000000000000","attributes":[` + strings.Join(a, ",") + `]}`
	}
	body := `{"resourceMetrics":[{"resource":{"attributes":[` +
		`{"key":"service.name","value":{"stringValue":"kepler"}},{"key":"k8s.namespace.name","value":{"stringValue":"ikhnos"}},` +
		`{"key":"k8s.pod.name","value":{"stringValue":"ikhnos-telemetry-kepler-x1"}},{"key":"k8s.daemonset.name","value":{"stringValue":"ikhnos-telemetry-kepler"}}]},` +
		`"scopeMetrics":[{"metrics":[{"name":"kepler_container_joules_total","gauge":{"dataPoints":[` +
		dp(map[string]string{"container_namespace": "shop", "pod_name": "web-0", "container_name": "app", "node": "node-1"}) + `,` +
		dp(map[string]string{"container_namespace": "other", "pod_name": "x-0", "container_name": "app", "node": "node-1"}) + `]}},` +
		`{"name":"kepler_node_core_joules_total","gauge":{"dataPoints":[` + dp(map[string]string{"node": "node-1"}) + `]}}]}]}]}`
	_, out := otlpRun(t, raw, []string{"metrics/infra"}, map[string]string{"metrics": body})
	recs := readGpuRecords(t, out)
	var pod, node int
	for _, rec := range recs {
		for _, a := range []string{"k8s.namespace.name", "k8s.pod.name", "k8s.daemonset.name"} {
			if _, has := rec.res[a]; has {
				t.Errorf("%s: the resource keeps the exporter's %s: %v", rec.metric, a, rec.res)
			}
		}
		if rec.res["k8s.node.name"] != "node-1" {
			t.Errorf("%s: the resource is not the node's: %v", rec.metric, rec.res)
		}
		for _, old := range []string{"container_namespace", "pod_name", "container_name"} {
			if _, has := rec.dp[old]; has {
				t.Errorf("%s: Kepler's own label %s survived: %v", rec.metric, old, rec.dp)
			}
		}
		switch rec.metric {
		case "kepler_container_joules_total":
			pod++
			if rec.dp["k8s.namespace.name"] != "shop" || rec.dp["k8s.pod.name"] != "web-0" || rec.dp["k8s.container.name"] != "app" {
				t.Errorf("a pod's energy is not shop's web-0 under the telemetry's labels: %v", rec.dp)
			}
		case "kepler_node_core_joules_total":
			node++
			if _, has := rec.dp["k8s.namespace.name"]; has {
				t.Errorf("a node total gained a namespace: %v", rec.dp)
			}
		}
	}
	if pod != 1 || node != 1 {
		t.Errorf("kept %d pod and %d node series, want shop's one pod series (another namespace's is out of scope) and the node's", pod, node)
	}
}
