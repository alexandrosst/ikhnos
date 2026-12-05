package chart

import (
	"slices"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// Resource detection describes the collector's own environment. With override: true the system detector replaced an
// application's own host.name and os.* with the collector pod's; and as neither collector runs on the host network, its
// host.name is the collector POD's name, true of no record. So: it only adds what a record lacks, host.name is not
// detected, the cluster collector runs it only on what it observes itself (never on what applications push or expose), the
// host collector names the node as the host, and the regional operator, which only relays other clusters' data, never runs
// it.
func TestResourceDetectionNeverReplacesWhatARecordSaysAboutItself(t *testing.T) {
	on := withTel("--set", "telemetry.processors.resourceDetection.enabled=true", "--set", "telemetry.resourceUsage.metrics.enabled=true",
		"--set", "telemetry.kubernetesState.metrics.enabled=true", "--set", "telemetry.kubernetesEvents.logs.enabled=true",
		"--set", "telemetry.applicationMetrics.metrics.enabled=true", "--set", "telemetry.applicationLogs.logs.enabled=true",
		"--set", "telemetry.traces.traces.enabled=true",
		"--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].jobName=web", "--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].namespace=shop",
		"--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].podLabelSelector=app=web", "--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].port=8080")
	r := render(t, on...)
	pl, procs := pipelinesOf(t, r, "ikhnos-telemetry-cluster-config")
	for name, list := range pl {
		app := slices.Contains([]string{"metrics/app", "metrics/scrape", "logs/app", "traces"}, name)
		if has := slices.Contains(list, "resourcedetection"); has == app {
			t.Errorf("cluster %s: resourcedetection present=%v, want it only in the infrastructure pipelines: %v", name, has, list)
		}
	}
	rd := procs["resourcedetection"].(map[string]any)
	if rd["override"] != false {
		t.Errorf("resourcedetection override = %v, want false", rd["override"])
	}
	if en := sub(t, rd, "system", "resource_attributes", "host.name")["enabled"]; en != false {
		t.Errorf("the system detector's host.name (the collector pod's name) is not turned off: %v", rd)
	}
	hpl, hprocs := pipelinesOf(t, r, "ikhnos-telemetry-host-config")
	if !slices.Contains(hpl["metrics"], "resourcedetection") {
		t.Errorf("host metrics lost resourcedetection: %v", hpl["metrics"])
	}
	var hostName map[string]any
	for _, a := range sub(t, hprocs, "resource/node")["attributes"].([]any) {
		if m := a.(map[string]any); m["key"] == "host.name" {
			hostName = m
		}
	}
	if hostName["value"] != "${env:NODE_NAME}" || hostName["action"] != "insert" {
		t.Errorf("the host collector does not name the node as the host: %v", hostName)
	}
	// Off (the default), the host collector adds no host.name.
	_, hprocs = pipelinesOf(t, render(t, withTel("--set", "telemetry.resourceUsage.metrics.enabled=true")...), "ikhnos-telemetry-host-config")
	for _, a := range sub(t, hprocs, "resource/node")["attributes"].([]any) {
		if a.(map[string]any)["key"] == "host.name" {
			t.Errorf("host.name added with resource detection off: %v", a)
		}
	}

	// The rendered processor, in the real collector: an application's own host.name and os.type survive; a record that
	// names no host gains none (it would be the collector pod's), but does gain what is true of the collector's machine.
	raw := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	var cfg map[string]any
	if err := sigsyaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["processors"] = map[string]any{"resourcedetection": rd}
	cfg["service"].(map[string]any)["pipelines"] = map[string]any{"logs/app": map[string]any{"receivers": []any{"otlp"}, "processors": []any{"resourcedetection"}}}
	b, _ := sigsyaml.Marshal(cfg)
	own := `{"resourceLogs":[{"resource":{"attributes":[{"key":"host.name","value":{"stringValue":"app-host"}},{"key":"os.type","value":{"stringValue":"windows"}}]},"scopeLogs":[{"logRecords":[{"body":{"stringValue":"a"}}]}]}]}`
	res := otlpThroughCollector(t, string(b), []string{"logs/app"}, map[string]string{"logs": own})
	if res[0]["host.name"] != "app-host" || res[0]["os.type"] != "windows" {
		t.Errorf("an application's own host.name/os.type were replaced: %v", res[0])
	}
	none := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"x"}}]},"scopeLogs":[{"logRecords":[{"body":{"stringValue":"a"}}]}]}]}`
	res = otlpThroughCollector(t, string(b), []string{"logs/app"}, map[string]string{"logs": none})
	if _, has := res[0]["host.name"]; has || res[0]["os.type"] != "linux" {
		t.Errorf("a record with no host: %v, want no host.name and the collector's os.type", res[0])
	}

	// The regional operator never runs it, whatever its values say.
	op := operatorRender(t, "--set", "processors.resourceDetection.enabled=true")
	ocfg := otelConfig(t, op.configmaps["op-regional-operator-config"].Data)
	if _, ok := ocfg["processors"].(map[string]any)["resourcedetection"]; ok {
		t.Error("the regional operator defines resourcedetection")
	}
	for name, p := range ocfg["service"].(map[string]any)["pipelines"].(map[string]any) {
		if slices.Contains(p.(map[string]any)["processors"].([]any), any("resourcedetection")) {
			t.Errorf("operator %s runs resourcedetection", name)
		}
	}
}
