package chart

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"ikhnos/internal/fusionapi"
)

// The central gateway must not lose data silently when a store is down, and must not let a sender write the
// provenance of its data anywhere but where the stores read it from.

func TestFusionCentralQueuePushesBackAndCutsRequestsToTheStoreLimit(t *testing.T) {
	cfg := centralConfig(t)
	ex := cfg["exporters"].(map[string]any)
	for _, name := range []string{"otlp_http/metrics", "otlp_http/logs", "otlp_grpc/traces"} {
		q, _ := ex[name].(map[string]any)["sending_queue"].(map[string]any)
		if q["block_on_overflow"] != true {
			t.Errorf("%s: a full queue must block (otherwise the batch is dropped after the sender was told 200): %v", name, q)
		}
		b, _ := q["batch"].(map[string]any)
		if b["sizer"] != "bytes" || b["max_size"] != float64(3145728) {
			t.Errorf("%s: requests are not cut to 3 MiB (Loki and Tempo take 4): %v", name, q)
		}
	}
	cfg = centralConfig(t, "--set", "central.queue.maxRequestBytes=0")
	q := cfg["exporters"].(map[string]any)["otlp_http/logs"].(map[string]any)["sending_queue"].(map[string]any)
	if _, has := q["batch"]; has {
		t.Errorf("maxRequestBytes=0 should turn the cut off: %v", q)
	}
}

func TestFusionCentralDropsProvenanceWrittenBelowTheResource(t *testing.T) {
	cfg := centralConfig(t)
	tr, _ := cfg["processors"].(map[string]any)["transform/provenance"].(map[string]any)
	if tr == nil {
		t.Fatal("no transform/provenance processor")
	}
	for key, ctx := range map[string]string{"metric_statements": "datapoint", "log_statements": "log", "trace_statements": "span"} {
		st, _ := tr[key].([]any)
		if len(st) != 1 || st[0].(map[string]any)["context"] != ctx {
			t.Errorf("%s = %v, want one %s statement", key, st, ctx)
			continue
		}
		if s := st[0].(map[string]any)["statements"].([]any); len(s) != 1 || !strings.Contains(s[0].(string), `delete_matching_keys(attributes, "^ikhnos\\..*")`) {
			t.Errorf("%s statements = %v", key, s)
		}
	}
	pipes := cfg["service"].(map[string]any)["pipelines"].(map[string]any)
	for sig, p := range pipes {
		procs := p.(map[string]any)["processors"].([]any)
		pos := map[string]int{}
		for i, x := range procs {
			pos[x.(string)] = i
		}
		l, okL := pos["memory_limiter"]
		s, okS := pos["transform/provenance"]
		b, okB := pos["batch"]
		if !okL || !okS || !okB || !(l < s && s < b) {
			t.Errorf("%s processors = %v: want memory_limiter, transform/provenance, ..., batch", sig, procs)
		}
	}
}

func TestFusionStoresGetTheirMemoryCeilingAndTheLimitsOfAWholeFleet(t *testing.T) {
	r := fusionRender(t, "f")
	for _, n := range []string{"f-fusion-loki", "f-fusion-tempo", "f-fusion-prometheus"} {
		var found bool
		for _, e := range r.sets[n].Spec.Template.Spec.Containers[0].Env {
			if e.Name == "GOMEMLIMIT" && e.Value != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s has no GOMEMLIMIT", n)
		}
	}
	// With the server managing the stores the retention env must still be there next to it.
	r = fusionRender(t, "f", "--set", "switch.managed=true")
	var haveRetention bool
	for _, e := range r.sets["f-fusion-loki"].Spec.Template.Spec.Containers[0].Env {
		if e.Name == "LOKI_RETENTION" {
			haveRetention = true
		}
	}
	if !haveRetention {
		t.Error("switch.managed lost the LOKI_RETENTION env")
	}
	loki := r.configs["f-fusion-loki"].Data["loki.yaml"]
	for _, want := range []string{"ingestion_rate_mb: 32", "ingestion_burst_size_mb: 64", "max_global_streams_per_user: 100000"} {
		if !strings.Contains(loki, want) {
			t.Errorf("loki.yaml lacks %q", want)
		}
	}
	if tempo := r.configs["f-fusion-tempo"].Data["tempo.yaml"]; !strings.Contains(tempo, "max_duration: 24h") {
		t.Errorf("tempo.yaml does not let TraceQL metrics queries span a day:\n%s", tempo)
	}
}

func TestFusionSchemaRefusesToDropAnAttributeTheDashboardsJoinOn(t *testing.T) {
	_, err := fusionTemplate(t, "f", "--set", "prometheus.promoteResourceAttributes={service.name,k8s.pod.name}")
	if err == nil {
		t.Fatal("promoting no namespace and no cluster id was accepted")
	}
}

// Every signal is stamped with its category at the gateway, by the rule of the API's category filter (fusionapi/category.go):
// the same words, so a plot, a LogQL selector and an API call never disagree about what is system. The metric rule is checked
// by running the gateway's own patterns against names written the OpenTelemetry way (dots), which Prometheus turns into the
// underscore names the API's rule reads.
func TestFusionCentralStampsEachSignalWithItsCategoryByTheAPIsRule(t *testing.T) {
	cfg := centralConfig(t)
	tr, _ := sub(t, cfg, "processors")["transform/category"].(map[string]any)
	if tr == nil {
		t.Fatal("no transform/category processor")
	}
	stmts := func(key string) []string {
		var out []string
		for _, c := range tr[key].([]any) {
			for _, s := range c.(map[string]any)["statements"].([]any) {
				out = append(out, s.(string))
			}
		}
		return out
	}
	isMatch := regexp.MustCompile(`^set\(attributes\["ikhnos\.category"\], "(\w+)"\)(?: where IsMatch\(metric\.name, "(.*)"\))?$`)
	// The extractors that say what their data is about (fusionapi.SourceCategories) decide first; they are read from the
	// statements that come last, and the rest are the name rule.
	bySource := regexp.MustCompile(`^set\(attributes\["ikhnos\.category"\], "(\w+)"\) where IsMatch\((?:resource\.)?attributes\["ikhnos\.source"\], "\^\(([a-z0-9|-]+)\)\$"\)$`)
	sources := func(key string) map[string]string {
		out := map[string]string{}
		for _, s := range stmts(key) {
			if m := bySource.FindStringSubmatch(s); m != nil {
				for _, src := range strings.Split(m[2], "|") {
					out[src] = m[1]
				}
			}
		}
		return out
	}
	for _, key := range []string{"metric_statements", "log_statements"} {
		if got := sources(key); !reflect.DeepEqual(got, fusionapi.SourceCategories) {
			t.Errorf("%s: by source %v, want fusionapi.SourceCategories %v", key, got, fusionapi.SourceCategories)
		}
		all := stmts(key)
		if last := all[len(all)-1]; !bySource.MatchString(last) || !bySource.MatchString(all[len(all)-2]) {
			t.Errorf("%s: the source statements must come last, so the extractor's word overrides the name or namespace rule", key)
		}
	}
	cats := map[string]*regexp.Regexp{}
	for _, s := range stmts("metric_statements") {
		if bySource.MatchString(s) {
			continue
		}
		m := isMatch.FindStringSubmatch(s)
		if m == nil {
			t.Fatalf("unexpected metric statement %q", s)
		}
		if m[2] != "" {
			cats[m[1]] = regexp.MustCompile(m[2])
		} else if m[1] != fusionapi.CategoryApplication {
			t.Errorf("the default is %q, want application", m[1])
		}
	}
	if cats[fusionapi.CategorySystem] == nil || cats[fusionapi.CategoryKubernetes] == nil {
		t.Fatalf("metric patterns: %v", cats)
	}
	// Statements apply in order, the later overriding the earlier: application, then kubernetes, then system.
	got := func(name string) string {
		c := fusionapi.CategoryApplication
		if cats[fusionapi.CategoryKubernetes].MatchString(name) {
			c = fusionapi.CategoryKubernetes
		}
		if cats[fusionapi.CategorySystem].MatchString(name) {
			c = fusionapi.CategorySystem
		}
		return c
	}
	for _, name := range []string{"system.cpu.time", "system.memory.usage", "process.runtime.jvm.memory.usage", "process.cpu.time", "node_cpu_seconds_total",
		"kepler_node_platform_joules_total", "kepler.container.joules", "dcgm_gpu_utilization", "DCGM_FI_DEV_GPU_UTIL", "DCGM_FI_PROF_GR_ENGINE_ACTIVE", "otelcol_exporter_sent_spans", "otelcol.receiver.accepted",
		"scrape_duration_seconds", "up", "target_info", "ikhnos.link.probe.loss_ratio", "ikhnos_link_path_mtu_bytes", "ikhnos_links_total", "ikhnos_syncs_applied_total", "k8s.pod.cpu.usage", "k8s.node.condition_ready", "container.cpu.usage", "kube_pod_info",
		"http.server.request.duration", "http_server_request_count_total", "jvm.memory.used", "systemd_units", "uploads_total", "uptime", "node", "process",
		"system", "k8sx.thing", "containerd_thing", "fusion_demo_requests", "ikhnos_application_info", "queue.depth",
		// what the server writes itself: the self series and the info series
		fusionapi.SelfRSSBytes, fusionapi.SelfConnectedAgents, fusionapi.AgentSelfRSSBytes, fusionapi.AgentSelfProbeInterval, "ikhnos.agent.self.cpu_percent",
		fusionapi.AppInfoMetric, fusionapi.ClusterInfoMetric, fusionapi.OrgInfoMetric} {
		if want := fusionapi.MetricCategory(strings.ReplaceAll(name, ".", "_")); got(name) != want {
			t.Errorf("%q is %s at the gateway and %s by the API's rule", name, got(name), want)
		}
	}
	// Logs and spans: the namespace of the pod. A log with none is the host's; a span with none belongs to no k8s object.
	for key, wantSystem := range map[string]bool{"log_statements": true, "trace_statements": false} {
		all := strings.Join(stmts(key), "\n")
		for _, ns := range fusionapi.SystemNamespaces {
			if !strings.Contains(all, `== "`+ns+`"`) {
				t.Errorf("%s does not treat %s as the cluster's own namespace", key, ns)
			}
		}
		if has := strings.Contains(all, `"system")`); has != wantSystem {
			t.Errorf("%s: system category present = %v, want %v", key, has, wantSystem)
		}
	}
	if !strings.Contains(strings.Join(stmts("log_statements"), "\n"), `attributes["k8s.namespace.name"] == nil`) {
		t.Error("a log line with no namespace must be a system one")
	}
	// It runs on every signal, after provenance is cleaned and before the batch, and replaces what a sender wrote.
	for sig, p := range cfg["service"].(map[string]any)["pipelines"].(map[string]any) {
		procs := p.(map[string]any)["processors"].([]any)
		pos := map[string]int{}
		for i, x := range procs {
			pos[x.(string)] = i
		}
		if !(pos["transform/provenance"] < pos["transform/category"] && pos["transform/category"] < pos["batch"]) {
			t.Errorf("%s processors = %v: want transform/category after transform/provenance and before batch", sig, procs)
		}
	}
	for _, key := range []string{"metric_statements", "log_statements", "trace_statements"} {
		if first := stmts(key)[0]; !strings.Contains(first, `"application")`) || strings.Contains(first, "where") {
			t.Errorf("%s starts with %q: the unconditional default must come first so a sender's own value is replaced", key, first)
		}
	}
}

// The API takes ranges of up to fusionapi.MaxWindow, so the stores must too (Loki stops at 721h and a Tempo search at 168h
// unless told otherwise). Where the data came from must also be a Loki stream label: left as structured metadata, two
// clusters whose pods share a name (a StatefulSet's web-0) are one stream and a per-cluster query reads all of them.
func TestFusionStoresAcceptTheLongestRangeAndIndexTheCluster(t *testing.T) {
	long := func(v any, what string) {
		t.Helper()
		d, err := time.ParseDuration(strings.TrimSpace(v.(string)))
		if err != nil || d < fusionapi.MaxWindow {
			t.Errorf("%s = %v, want at least the API's %v", what, v, fusionapi.MaxWindow)
		}
	}
	for _, set := range [][]string{nil, {"--set", "tempo.traceqlMetrics=false"}} {
		r := fusionRender(t, "f", set...)
		tempo := yamlInto(t, r.configs["f-fusion-tempo"].Data["tempo.yaml"])
		long(tempo["query_frontend"].(map[string]any)["search"].(map[string]any)["max_duration"], "tempo query_frontend.search.max_duration")
	}
	loki := yamlInto(t, fusionRender(t, "f").configs["f-fusion-loki"].Data["loki.yaml"])
	limits := loki["limits_config"].(map[string]any)
	long(limits["max_query_length"], "loki limits_config.max_query_length")
	attrs := limits["otlp_config"].(map[string]any)["resource_attributes"].(map[string]any)["attributes_config"].([]any)
	indexed := map[string]bool{}
	for _, a := range attrs {
		if a.(map[string]any)["action"] == "index_label" {
			for _, n := range a.(map[string]any)["attributes"].([]any) {
				indexed[n.(string)] = true
			}
		}
	}
	for _, n := range []string{"ikhnos.cluster.id", "ikhnos.org.id"} {
		if !indexed[n] {
			t.Errorf("loki does not index %s as a stream label: %v", n, indexed)
		}
	}
	if loki["pattern_ingester"].(map[string]any)["enabled"] != true {
		t.Error("Drilldown > Logs needs Loki's pattern ingester")
	}
}

// Nothing scrapes the gateway, so a store that is down or a queue that is full was invisible until data was already gone.
// It pushes its own counters to Prometheus over OTLP, and the delivery dashboard shows them without narrowing by cluster
// (the gateway serves all of them and its series carry no cluster id).
func TestFusionGatewayReportsItsOwnHealth(t *testing.T) {
	readers := func(extra ...string) []any {
		tel, _ := sub(t, centralConfig(t, extra...), "service")["telemetry"].(map[string]any)
		m, _ := tel["metrics"].(map[string]any)
		r, _ := m["readers"].([]any)
		return r
	}
	r := readers()
	if len(r) != 1 {
		t.Fatalf("the gateway has %d metric readers, want one pushing to Prometheus", len(r))
	}
	otlp := r[0].(map[string]any)["periodic"].(map[string]any)["exporter"].(map[string]any)["otlp"].(map[string]any)
	if ep, _ := otlp["endpoint"].(string); !strings.HasPrefix(ep, "http://f-fusion-prometheus.") || !strings.HasSuffix(ep, ".svc:9090/api/v1/otlp/v1/metrics") {
		t.Errorf("the gateway pushes its metrics to %v, not Prometheus' OTLP path", ep)
	}
	if got := readers("--set", "prometheus.enabled=false"); got != nil {
		t.Errorf("without Prometheus the gateway still has readers: %v", got)
	}
	var d struct {
		Panels []struct {
			Title   string `json:"title"`
			Targets []struct {
				Expr string `json:"expr"`
			} `json:"targets"`
		} `json:"panels"`
	}
	if err := json.Unmarshal([]byte(fusionRender(t, "f").configs["f-fusion-grafana-dashboards"].Data["delivery.json"]), &d); err != nil {
		t.Fatal(err)
	}
	var found int
	for _, p := range d.Panels {
		for _, q := range p.Targets {
			if !strings.Contains(q.Expr, "otelcol_") {
				continue
			}
			found++
			if strings.Contains(q.Expr, "ikhnos_cluster_id") {
				t.Errorf("%q narrows the gateway's own metrics by cluster, which they do not carry: %s", p.Title, q.Expr)
			}
			// rate() or increase() of a selector on several metric names collides on identical label sets.
			if regexp.MustCompile(`(rate|increase)\(\{__name__=~`).MatchString(q.Expr) {
				t.Errorf("%q takes rate() of several metric names, which Prometheus refuses: %s", p.Title, q.Expr)
			}
		}
	}
	if found < 3 {
		t.Errorf("the delivery dashboard has %d gateway queries, want its health row", found)
	}
}

// The cluster a piece of telemetry belongs to is whatever its sender wrote: the gateway checks a sender's certificate against
// the operators' CA, never against the cluster its data claims. The API's page must say so plainly, and not that the labels a
// token's scope relies on were stamped by someone it can trust, and the fix must stay on the deferred list until it is built.
func TestFusionDocsSayASenderCanLabelDataAsAnotherCluster(t *testing.T) {
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "docs-site", "docs", p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	api := read("architecture/fusion-api.md")
	if strings.Contains(api, "which the agent stamped") {
		t.Error("fusion-api.md says the stream labels were stamped by the agent, as if a sender could not choose them")
	}
	for _, want := range []string{"can label its data as another cluster's", "protects readers from each other", "custom collector build"} {
		if !strings.Contains(api, want) {
			t.Errorf("fusion-api.md does not say %q", want)
		}
	}
	if !strings.Contains(read("contributing/deferred-work.md"), "A sender can label its data as another cluster's") {
		t.Error("deferred-work.md does not keep the cluster-label fix on the list")
	}
}

// Every ikhnos.source the agent's collectors write is either one whose extractor says what its data is about (and so decides
// the category at the gateway: fusionapi.SourceCategories) or one that only says who sent it, for which the name or namespace
// rule decides. A source added to the agent chart must be put on one side or the other.
func TestFusionEveryAgentSourceHasACategoryRule(t *testing.T) {
	sayOnlyWhoSent := []string{"otlp", "prometheus-scrape", "container-logs"}
	set := regexp.MustCompile(`set\(resource\.attributes\["ikhnos\.source"\], "([^"]+)"\)`)
	seen := map[string]bool{}
	for _, f := range []string{"telemetry-cluster-config.yaml", "telemetry-host-config.yaml"} {
		b, err := os.ReadFile(filepath.Join("ikhnos-agent", "templates", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range set.FindAllStringSubmatch(string(b), -1) {
			seen[m[1]] = true
		}
	}
	if len(seen) < 10 {
		t.Fatalf("found only %v in the agent chart; has the way it writes ikhnos.source changed?", mapKeys(seen))
	}
	for src := range seen {
		_, decides := fusionapi.SourceCategories[src]
		if decides == slices.Contains(sayOnlyWhoSent, src) {
			t.Errorf("ikhnos.source %q: decides=%v; put it in fusionapi.SourceCategories or in the list of sources that only say who sent the data", src, decides)
		}
	}
	for src := range fusionapi.SourceCategories {
		if !seen[src] {
			t.Errorf("fusionapi.SourceCategories names %q, which the agent chart never writes", src)
		}
	}
}

// Loki's limits that the data and the API depend on are written down. A stream carries up to Loki 3.5's 18 default OTLP index
// labels plus the ones the chart adds, and a stream past max_label_names_per_series (15 by default) is refused whole. The API asks
// one read for up to fusionapi's lokiMaxEntries lines, and Loki refuses a read that asks for more than its
// max_entries_limit_per_query.
func TestFusionLokiLimitsFitTheLabelsAndTheAPIsReads(t *testing.T) {
	cfg := yamlInto(t, fusionRender(t, "f").configs["f-fusion-loki"].Data["loki.yaml"])
	limits := sub(t, cfg, "limits_config")
	added := 0
	for _, a := range sub(t, limits, "otlp_config", "resource_attributes")["attributes_config"].([]any) {
		if m := a.(map[string]any); m["action"] == "index_label" {
			added += len(m["attributes"].([]any))
		}
	}
	const lokiDefaultOTLPIndexLabels = 18 // pkg/loghttp/push/otlp_config.go, DefaultOTLPResourceAttributesAsIndexLabels, v3.5.0
	if n, _ := limits["max_label_names_per_series"].(float64); int(n) < lokiDefaultOTLPIndexLabels+added {
		t.Errorf("max_label_names_per_series = %v, below the %d labels a stream can carry", limits["max_label_names_per_series"], lokiDefaultOTLPIndexLabels+added)
	}
	src, err := os.ReadFile(filepath.Join("..", "fusionapi", "fuse_logs.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const lokiMaxEntries = (\d+)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("fusionapi no longer declares lokiMaxEntries; find what the API's log reads ask for")
	}
	if got, _ := limits["max_entries_limit_per_query"].(float64); fmt.Sprint(int(got)) != string(m[1]) {
		t.Errorf("max_entries_limit_per_query = %v, want %s (what the API's log reads ask for)", limits["max_entries_limit_per_query"], m[1])
	}
	if n, _ := limits["max_query_series"].(float64); n < 500 {
		t.Errorf("max_query_series = %v: the per-pod panels need more than Loki's 500", limits["max_query_series"])
	}
}

// A full store volume makes the store refuse the gateway's writes with nothing said to the senders. The docs send a reader to the
// gateway's failure panels by title, so those titles must stay those of panels the Delivery dashboard has.
func TestFusionDocsNameTheGatewayFailurePanelsThatExist(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "docs-site", "docs", "architecture", "regional-operators-lifecycle.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	titles := map[string]bool{}
	for _, p := range loadAny(t, fusionRender(t, "f"), "delivery").Panels {
		titles[p.Title] = true
	}
	named := 0
	for _, m := range regexp.MustCompile(`\*\*(Gateway: [^*]+)\*\*`).FindAllStringSubmatch(doc, -1) {
		named++
		if !titles[m[1]] {
			t.Errorf("the docs name the panel %q, which the Delivery dashboard does not have", m[1])
		}
	}
	if named == 0 || !strings.Contains(doc, "When a volume does fill") {
		t.Error("the docs no longer say where a full store volume shows")
	}
}
