package chart

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	sigsyaml "sigs.k8s.io/yaml"
)

// freePort is a TCP port nothing listens on right now.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// otlpThroughCollector runs the real collector on a rendered config, reduced to what can run without a cluster: the OTLP
// receiver on a local port, the named pipelines only, k8sattributes left out (there is no API server), every exporter
// replaced by a file. It posts each body to its OTLP/HTTP path (v1/metrics, v1/logs, v1/traces) and returns the resource
// attributes of every resource the file exporter wrote.
func otlpThroughCollector(t *testing.T, raw string, pipelines []string, bodies map[string]string) []map[string]any {
	t.Helper()
	res, _ := otlpRun(t, raw, pipelines, bodies)
	return res
}

// otlpRun is otlpThroughCollector, also returning the path of the file exporter's output (for a test that reads data points).
func otlpRun(t *testing.T, raw string, pipelines []string, bodies map[string]string) ([]map[string]any, string) {
	t.Helper()
	bin := collectorBinary(t)
	var cfg map[string]any
	if err := sigsyaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out.json")
	port := freePort(t)
	cfg["receivers"] = map[string]any{"otlp": map[string]any{"protocols": map[string]any{"http": map[string]any{"endpoint": "127.0.0.1:" + port}}}}
	cfg["exporters"] = map[string]any{"file": map[string]any{"path": out}}
	cfg["extensions"] = map[string]any{}
	delete(cfg["processors"].(map[string]any), "k8s_attributes")
	svc := cfg["service"].(map[string]any)
	svc["extensions"] = []any{}
	svc["telemetry"] = map[string]any{"metrics": map[string]any{"level": "none"}}
	all := svc["pipelines"].(map[string]any)
	keep := map[string]any{}
	for _, name := range pipelines {
		p, ok := all[name].(map[string]any)
		if !ok {
			t.Fatalf("no pipeline %s", name)
		}
		var procs []any
		for _, x := range p["processors"].([]any) {
			if x != "k8s_attributes" {
				procs = append(procs, x)
			}
		}
		keep[name] = map[string]any{"receivers": []any{"otlp"}, "processors": procs, "exporters": []any{"file"}}
	}
	svc["pipelines"] = keep
	b, _ := sigsyaml.Marshal(cfg)
	cf := filepath.Join(dir, "cfg.yaml")
	if err := os.WriteFile(cf, b, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--config="+cf)
	cmd.Env = append(os.Environ(), "POD_IP=127.0.0.1", "NODE_NAME=n")
	logf, _ := os.Create(filepath.Join(dir, "log"))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
	}()
	fail := func(format string, a ...any) {
		logs, _ := os.ReadFile(filepath.Join(dir, "log"))
		t.Fatalf(format+"; collector log:\n%.3000s", append(a, logs)...)
	}
	for path, body := range bodies {
		deadline := time.Now().Add(20 * time.Second)
		for {
			resp, err := http.Post("http://127.0.0.1:"+port+"/v1/"+path, "application/json", strings.NewReader(body))
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
				fail("POST v1/%s: %s", path, resp.Status)
			}
			if time.Now().After(deadline) {
				fail("the collector never accepted v1/%s: %v", path, err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		res := fileResources(out)
		if len(res) >= len(bodies) {
			return res, out
		}
		if time.Now().After(deadline) {
			fail("wrote %d resources, want %d", len(res), len(bodies))
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// fileResources reads the resource attributes of every resource in a file exporter's output, whatever the signal.
func fileResources(path string) []map[string]any {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var res []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		var doc map[string][]struct {
			Resource struct {
				Attributes []struct {
					Key   string         `json:"key"`
					Value map[string]any `json:"value"`
				} `json:"attributes"`
			} `json:"resource"`
		}
		if json.Unmarshal(sc.Bytes(), &doc) != nil {
			continue
		}
		for _, k := range []string{"resourceMetrics", "resourceLogs", "resourceSpans"} {
			for _, r := range doc[k] {
				m := map[string]any{}
				for _, a := range r.Resource.Attributes {
					for _, v := range a.Value {
						m[a.Key] = v
					}
				}
				res = append(res, m)
			}
		}
	}
	return res
}

// otlpBodies is one metric, one log record and one span whose resource claims a namespace, a pod, a workload and
// ikhnos provenance of its own choosing.
func otlpBodies() map[string]string {
	attrs := `[` + strings.Join([]string{
		`{"key":"service.name","value":{"stringValue":"web"}}`,
		`{"key":"k8s.namespace.name","value":{"stringValue":"shop"}}`,
		`{"key":"k8s.pod.name","value":{"stringValue":"shop-0"}}`,
		`{"key":"k8s.pod.uid","value":{"stringValue":"11111111-2222-3333-4444-555555555555"}}`,
		`{"key":"k8s.pod.ip","value":{"stringValue":"10.0.0.9"}}`,
		`{"key":"k8s.node.name","value":{"stringValue":"node-9"}}`,
		`{"key":"k8s.deployment.name","value":{"stringValue":"shop"}}`,
		`{"key":"k8s.container.name","value":{"stringValue":"app"}}`,
		`{"key":"ikhnos.cluster.id","value":{"stringValue":"forged"}}`,
		`{"key":"ikhnos.scope","value":{"stringValue":"forged"}}`,
		`{"key":"ikhnos.intent.id","value":{"stringValue":"forged"}}`,
		`{"key":"ikhnos.operator.id","value":{"stringValue":"forged"}}`,
		`{"key":"ikhnos.source","value":{"stringValue":"forged"}}`,
	}, ",") + `]`
	now := fmt.Sprint(time.Now().UnixNano())
	return map[string]string{
		"metrics": `{"resourceMetrics":[{"resource":{"attributes":` + attrs + `},"scopeMetrics":[{"scope":{"name":"prometheusreceiver"},"metrics":[{"name":"m","gauge":{"dataPoints":[{"asInt":"1","timeUnixNano":"` + now + `"}]}}]}]}]}`,
		"logs":    `{"resourceLogs":[{"resource":{"attributes":` + attrs + `},"scopeLogs":[{"logRecords":[{"timeUnixNano":"` + now + `","body":{"stringValue":"hi"}}]}]}]}`,
		"traces":  `{"resourceSpans":[{"resource":{"attributes":` + attrs + `},"scopeSpans":[{"spans":[{"traceId":"5b8efff798038103d269b633813fc60c","spanId":"eee19b7ec3c1b174","name":"s","kind":1,"startTimeUnixNano":"` + now + `","endTimeUnixNano":"` + now + `"}]}]}]}`,
	}
}

// An application cannot choose its own namespace, pod or workload, nor any ikhnos provenance: in every pipeline the OTLP
// receiver feeds, what the sender wrote is deleted before k8sattributes (which never overwrites an attribute already set,
// and would otherwise keep a forged k8s.namespace.name=shop past the scope filter and into a FUSION token limited to shop).
// The cluster is the release's own and the source is the pipeline's. k8s.container.name, which no right reads, is kept.
// Proven in the real collector, for metrics, logs and traces.
func TestAnOTLPSenderCannotChooseItsNamespaceOrProvenance(t *testing.T) {
	args := withTel("--set", "telemetry.applicationMetrics.metrics.enabled=true", "--set", "telemetry.applicationLogs.logs.enabled=true",
		"--set", "telemetry.traces.traces.enabled=true", "--set", "telemetry.resource.clusterId=c1", "--set", "telemetry.resource.orgId=o1")
	r := render(t, args...)
	pl, _ := pipelinesOf(t, r, "ikhnos-telemetry-cluster-config")
	for _, name := range []string{"metrics/app", "logs/app", "traces"} {
		if i, k := slices.Index(pl[name], "transform/otlp_identity"), slices.Index(pl[name], "k8s_attributes"); i != 1 || k != 2 {
			t.Errorf("%s: transform/otlp_identity must come right after memory_limiter and before k8sattributes: %v", name, pl[name])
		}
	}
	for name, list := range pl {
		if !slices.Contains([]string{"metrics/app", "logs/app", "traces"}, name) && slices.Contains(list, "transform/otlp_identity") {
			t.Errorf("%s: a pipeline the OTLP receiver does not feed strips identity: %v", name, list)
		}
	}
	raw := r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	for _, res := range otlpThroughCollector(t, raw, []string{"metrics/app", "logs/app", "traces"}, otlpBodies()) {
		for _, a := range []string{"k8s.namespace.name", "k8s.pod.name", "k8s.pod.uid", "k8s.pod.ip", "k8s.node.name", "k8s.deployment.name", "ikhnos.scope", "ikhnos.intent.id", "ikhnos.operator.id"} {
			if v, ok := res[a]; ok {
				t.Errorf("the sender's %s=%v survived: %v", a, v, res)
			}
		}
		if res["ikhnos.cluster.id"] != "c1" || res["ikhnos.org.id"] != "o1" || res["ikhnos.source"] != "otlp" {
			t.Errorf("provenance is not the release's own: %v", res)
		}
		if res["k8s.container.name"] != "app" || res["service.name"] != "web" {
			t.Errorf("what the sender may say about itself was lost: %v", res)
		}
	}

	// A trusted forwarder keeps the pod identity it writes; ikhnos provenance is still only ours.
	r = render(t, append(args, "--set", "telemetry.receiver.trustSenderIdentity=true")...)
	raw = r.configmaps["ikhnos-telemetry-cluster-config"].Data["otel-collector-config.yaml"]
	for _, res := range otlpThroughCollector(t, raw, []string{"metrics/app", "logs/app", "traces"}, otlpBodies()) {
		if res["k8s.namespace.name"] != "shop" || res["k8s.pod.uid"] != "11111111-2222-3333-4444-555555555555" {
			t.Errorf("trustSenderIdentity: the forwarder's pod identity was not kept: %v", res)
		}
		if res["ikhnos.scope"] != nil || res["ikhnos.operator.id"] != nil || res["ikhnos.cluster.id"] != "c1" || res["ikhnos.source"] != "otlp" {
			t.Errorf("trustSenderIdentity: ikhnos provenance came from the sender: %v", res)
		}
	}
}
