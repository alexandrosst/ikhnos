package chart

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	sigsyaml "sigs.k8s.io/yaml"
)

// pipelinesOf maps each pipeline of a collector config to its processors.
func pipelinesOf(t *testing.T, r rendered, cm string) (map[string][]string, map[string]any) {
	t.Helper()
	c, ok := r.configmaps[cm]
	if !ok {
		t.Fatalf("no %s", cm)
	}
	cfg := otelConfig(t, c.Data)
	svc, _ := cfg["service"].(map[string]any)
	pl, _ := svc["pipelines"].(map[string]any)
	out := map[string][]string{}
	for name, p := range pl {
		procs, _ := p.(map[string]any)["processors"].([]any)
		for _, x := range procs {
			out[name] = append(out[name], x.(string))
		}
	}
	procs, _ := cfg["processors"].(map[string]any)
	return out, procs
}

// Every pipeline that finds the pod (k8sattributes) also names its service from the pod's workload, after the scope
// filters and before anything else touches the record; turned off, it is nowhere.
func TestEveryPipelineThatFindsThePodNamesItsServiceFromTheWorkload(t *testing.T) {
	every := append(append([]string{}, agentTel...), allSignals...)
	every = append(every, "--set", "telemetry.energy.metrics.enabled=true", "--set", "telemetry.applicationMetrics.metrics.enabled=true",
		"--set", "telemetry.applicationLogs.logs.enabled=true", "--set", "telemetry.scope.namespaces[0]=shop")
	r := render(t, every...)
	for _, cm := range []string{"ikhnos-telemetry-host-config", "ikhnos-telemetry-cluster-config"} {
		pl, procs := pipelinesOf(t, r, cm)
		seen := 0
		for name, list := range pl {
			k := slices.Index(list, "k8s_attributes")
			if k < 0 {
				continue
			}
			seen++
			s := slices.Index(list, "transform/service_name")
			if s < k {
				t.Errorf("%s %s: transform/service_name must follow k8sattributes: %v", cm, name, list)
			}
			for i, p := range list {
				if strings.HasPrefix(p, "filter/scope") && i > s {
					t.Errorf("%s %s: the scope filter %s runs after transform/service_name: %v", cm, name, p, list)
				}
				if (p == "redaction" || p == "resourcedetection" || strings.HasPrefix(p, "transform/ikhnos_source")) && i < s {
					t.Errorf("%s %s: %s runs before transform/service_name: %v", cm, name, p, list)
				}
			}
		}
		if seen == 0 {
			t.Fatalf("%s: no pipeline with k8sattributes", cm)
		}
		def, _ := procs["transform/service_name"].(map[string]any)
		for _, k := range []string{"metric_statements", "log_statements", "trace_statements"} {
			if def[k] == nil {
				t.Errorf("%s: transform/service_name has no %s: %v", cm, k, def)
			}
		}
	}

	r = render(t, append(every, "--set", "telemetry.processors.serviceNameFromWorkload.enabled=false")...)
	for _, cm := range []string{"ikhnos-telemetry-host-config", "ikhnos-telemetry-cluster-config"} {
		pl, procs := pipelinesOf(t, r, cm)
		for name, list := range pl {
			if slices.Contains(list, "transform/service_name") {
				t.Errorf("turned off, %s %s still runs it: %v", cm, name, list)
			}
		}
		if _, ok := procs["transform/service_name"]; ok {
			t.Errorf("turned off, %s still defines it", cm)
		}
	}
}

// A scraped series is told from a pushed one by the pipeline it went through, which is the receiver's: before, it was the
// instrumentation scope's name, which an OTLP sender writes itself and so could make a pushed series claim to be a scrape.
func TestAScrapedSeriesIsLabelledByItsPipelineNotByWhatTheSenderWrote(t *testing.T) {
	r := render(t, withTel("--set", "telemetry.applicationMetrics.metrics.enabled=true",
		"--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].jobName=web", "--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].namespace=shop",
		"--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].podLabelSelector=app=web", "--set", "telemetry.applicationMetrics.metrics.scrapeTargets[0].port=8080")...)
	raw := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	if strings.Contains(raw, "scope.name") {
		t.Fatalf("ikhnos.source still reads the instrumentation scope:\n%s", raw)
	}
	pl, procs := pipelinesOf(t, r, "ikhnos-telemetry-cluster-config")
	for pipe, want := range map[string]string{"metrics/app": "otlp", "metrics/scrape": "prometheus-scrape"} {
		var src string
		for _, p := range pl[pipe] {
			if strings.HasPrefix(p, "transform/ikhnos_source") {
				src = p
			}
		}
		stmts := fmt.Sprint(procs[src])
		if src == "" || !strings.Contains(stmts, `set(resource.attributes["ikhnos.source"], "`+want+`")`) || strings.Contains(stmts, " where ") {
			t.Errorf("%s: %s does not set ikhnos.source to %s unconditionally: %s", pipe, src, want, stmts)
		}
	}
}

// Kepler's resource is the exporter's own pod, and its workload names would put every node's energy in the exporter's
// DaemonSet: they are dropped, as dcgm-exporter's are.
func TestKeplersResourceDoesNotKeepTheExportersWorkload(t *testing.T) {
	r := render(t, withTel("--set", "telemetry.energy.metrics.enabled=true")...)
	cfg := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	for _, a := range []string{"k8s.daemonset.name", "k8s.deployment.name", "k8s.statefulset.name"} {
		if !strings.Contains(cfg, `delete_key(attributes, "`+a+`") where attributes["service.name"] == "kepler"`) {
			t.Errorf("kepler keeps %s", a)
		}
	}
}

// An Event names what it is about only in its body; the resource gets it, under the attribute the rest of the telemetry uses, so
// a pod's events are found with the pod and a workload's with its service.
func TestAnEventNamesTheObjectItIsAboutOnItsResource(t *testing.T) {
	r := render(t, withTel("--set", "telemetry.kubernetesEvents.logs.enabled=true")...)
	cfg := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	for kind, attr := range map[string]string{"Pod": "k8s.pod.name", "Node": "k8s.node.name", "Deployment": "k8s.deployment.name", "StatefulSet": "k8s.statefulset.name", "DaemonSet": "k8s.daemonset.name"} {
		want := `set(resource.attributes["` + attr + `"], log.body["object"]["involvedObject"]["name"]) where log.body["object"]["involvedObject"]["kind"] == "` + kind + `"`
		if !strings.Contains(cfg, want) {
			t.Errorf("no %s for an event about a %s", attr, kind)
		}
	}
	pl, _ := pipelinesOf(t, r, "ikhnos-telemetry-cluster-config")
	if !slices.Contains(pl["logs/infra"], "transform/k8s_events") || !slices.Contains(pl["logs/infra"], "transform/service_name") {
		t.Fatalf("logs/infra = %v", pl["logs/infra"])
	}
}

// transform/service_name follows the workload order of the OpenTelemetry semantic conventions: Deployment, StatefulSet,
// DaemonSet, CronJob (over the Job it generated for one run), Job, then the pod's own name. Before, a CronJob's, a Job's
// and a bare pod's records got no service name at all. Only a record with no service.name, or the SDK's
// unknown_service placeholder, is named; a node's records name no pod and stay without one. Proven in the real collector.
func TestServiceNameFollowsTheWorkloadOrderIncludingJobsAndBarePods(t *testing.T) {
	r := render(t, withTel("--set", "telemetry.applicationLogs.logs.enabled=true")...)
	raw := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	var cfg map[string]any
	if err := sigsyaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["processors"] = map[string]any{"transform/service_name": cfg["processors"].(map[string]any)["transform/service_name"]}
	cfg["service"].(map[string]any)["pipelines"] = map[string]any{"logs/app": map[string]any{"receivers": []any{"otlp"}, "processors": []any{"transform/service_name"}}}
	b, _ := sigsyaml.Marshal(cfg)
	cases := map[string]struct {
		attrs map[string]string
		want  string // "" for none
	}{
		"cronjob":     {map[string]string{"k8s.cronjob.name": "backup", "k8s.job.name": "backup-29000000", "k8s.pod.name": "backup-29000000-x1"}, "backup"},
		"job":         {map[string]string{"k8s.job.name": "migrate", "k8s.pod.name": "migrate-x1"}, "migrate"},
		"bare pod":    {map[string]string{"k8s.pod.name": "debug"}, "debug"},
		"daemonset":   {map[string]string{"k8s.daemonset.name": "agent", "k8s.pod.name": "agent-x1"}, "agent"},
		"sdk default": {map[string]string{"k8s.deployment.name": "web", "k8s.pod.name": "web-5d-x1", "service.name": "unknown_service:java"}, "web"},
		"named":       {map[string]string{"k8s.deployment.name": "web", "k8s.pod.name": "web-5d-x1", "service.name": "storefront"}, "storefront"},
		"node":        {map[string]string{"k8s.node.name": "node-1"}, ""},
	}
	var rl []string
	for name, c := range cases {
		attrs := []string{`{"key":"case","value":{"stringValue":"` + name + `"}}`}
		for k, v := range c.attrs {
			attrs = append(attrs, `{"key":"`+k+`","value":{"stringValue":"`+v+`"}}`)
		}
		rl = append(rl, `{"resource":{"attributes":[`+strings.Join(attrs, ",")+`]},"scopeLogs":[{"logRecords":[{"body":{"stringValue":"x"}}]}]}`)
	}
	res := otlpThroughCollector(t, string(b), []string{"logs/app"}, map[string]string{"logs": `{"resourceLogs":[` + strings.Join(rl, ",") + `]}`})
	if len(res) != len(cases) {
		t.Fatalf("got %d resources, want %d: %v", len(res), len(cases), res)
	}
	for _, m := range res {
		name, _ := m["case"].(string)
		got, _ := m["service.name"].(string)
		if got != cases[name].want {
			t.Errorf("%s: service.name = %q, want %q", name, got, cases[name].want)
		}
	}
}
