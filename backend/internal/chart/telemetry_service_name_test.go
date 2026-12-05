package chart

import (
	"fmt"
	"slices"
	"strings"
	"testing"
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
			k := slices.Index(list, "k8sattributes")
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
