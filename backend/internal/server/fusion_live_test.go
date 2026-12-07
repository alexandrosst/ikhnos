package server

// FUSION against the real stores.
//
// Every other FUSION test reads stores that answer the way the code expects Prometheus, Loki and Tempo to answer. The bugs that
// reached a real install were the ones where they answer otherwise: Loki leaving out an empty list, Tempo misreading a query longer
// than 1024 bytes, Tempo ignoring how the newest traces were asked for, Tempo returning only the attributes a query names. This test
// runs the stores and the central gateway from the images the FUSION chart pins, with the configuration the chart renders, sends
// them telemetry through the gateway (over mTLS, as a regional operator does), and reads it back through the data API as an
// administrator and as limited tokens. It also runs every query of the shipped Grafana dashboards against the stores.
//
// It needs Docker and Helm, pulls the images on its first run, and takes a minute or two, so it runs only when asked:
//
//	IKHNOS_FUSION_LIVE=1 go test ./internal/server -run TestFusionAgainstTheRealStores -v
//
// Run it before changing an image the FUSION chart pins (a store, the collector) or its configuration of them.
// IKHNOS_FUSION_LIVE_KEEP=1 leaves the containers running afterwards, to look at them.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	sigsyaml "sigs.k8s.io/yaml"

	"ikhnos/internal/accounts"
	"ikhnos/internal/chart"
	"ikhnos/internal/fusion"
	"ikhnos/internal/fusionapi"
)

func TestFusionAgainstTheRealStores(t *testing.T) {
	if os.Getenv("IKHNOS_FUSION_LIVE") == "" {
		t.Skip("runs against real stores in Docker: IKHNOS_FUSION_LIVE=1 to run it")
	}
	for _, tool := range []string{"docker", "helm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is needed", tool)
		}
	}
	st := startLiveFusion(t)
	now := time.Now()
	sendLiveTelemetry(t, st, now)

	a := newAdminRig(t)
	*a.now = time.Now()
	k := newFakeKube(fusionNames...)
	for n := range k.replicas {
		k.replicas[n] = 1
	}
	k.allReady()
	a.a.Fusion = &fusion.FusionControl{Name: "ikhnos-fusion", Namespace: "ikhnos", Kube: k, Org: "org-1", StatusTTL: -1,
		Data: &fusionapi.Client{Prometheus: st.prometheus, Loki: st.loki, Tempo: st.tempo}}
	_, cookie := a.user(t, "root", accounts.RoleAdmin)
	d := &dataRig{adminRig: a, admin: cookie}
	admin := withCookie(cookie)
	shop, _ := d.mint(t, map[string]any{"name": "shop", "namespaces": []string{"shop"}})
	cl2, _ := d.mint(t, map[string]any{"name": "cl-2", "clusters": []string{"cl-2"}})
	nowhere, _ := d.mint(t, map[string]any{"name": "nowhere", "namespaces": []string{"nothing-runs-here"}})
	var many []string
	for i := range 49 { // at most 50 namespaces a token; together far over the 1024 bytes Tempo parses
		many = append(many, fmt.Sprintf("a-rather-long-namespace-name-%03d", i))
	}
	long, _ := d.mint(t, map[string]any{"name": "long", "namespaces": append(many, "shop")})

	read := func(path string, as opt) (int, map[string]any) {
		t.Helper()
		*a.now = time.Now()
		r := d.get(path, as)
		var out map[string]any
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		return r.Code, out
	}
	// The stores take a while to show what they were sent (Tempo above all), so the first check waits for everything to be there.
	services := func(as opt) map[string][]string {
		_, j := read("/api/v1/fusion/services?from=now-1h", as)
		out := map[string][]string{}
		for _, s := range asList(j["services"]) {
			m := s.(map[string]any)
			for _, sig := range asList(m["signals"]) {
				out[m["name"].(string)] = append(out[m["name"].(string)], sig.(string))
			}
		}
		return out
	}
	all := []string{"metrics", "logs", "traces"}
	eventually(t, 3*time.Minute, "every service with its three signals, for an administrator", func() (bool, string) {
		s := services(admin)
		ok := slices.Equal(s["frontend"], all) && slices.Equal(s["checkout"], all) && slices.Equal(s["billing"], all)
		return ok, fmt.Sprint(s)
	})

	t.Run("a token limited to a namespace sees that namespace's services, with their traces, and nothing else", func(t *testing.T) {
		s := services(bearer(shop))
		if !slices.Equal(s["frontend"], all) || !slices.Equal(s["checkout"], all) || s["billing"] != nil {
			t.Errorf("services: %v", s)
		}
		_, logs := read("/api/v1/fusion/logs?from=now-1h&limit=100", bearer(shop))
		_, traces := read("/api/v1/fusion/traces?from=now-1h&limit=50", bearer(shop))
		_, metrics := read("/api/v1/fusion/metrics/query?query="+url.QueryEscape(`count by (k8s_namespace_name) ({__name__=~".+"})`), bearer(shop))
		for what, j := range map[string]map[string]any{"logs": logs, "traces": traces, "metrics": metrics} {
			if b, _ := json.Marshal(j); strings.Contains(string(b), "billing") || strings.Contains(string(b), `"pay"`) || !strings.Contains(string(b), "shop") && what != "traces" {
				t.Errorf("%s: %s", what, clipLive(string(b)))
			}
		}
		if len(asList(traces["traces"])) == 0 {
			t.Errorf("no traces: %v", traces)
		}
	})

	t.Run("a token limited to a cluster sees that cluster's services only", func(t *testing.T) {
		if s := services(bearer(cl2)); len(s) != 1 || !slices.Equal(s["billing"], all) {
			t.Errorf("services: %v", s)
		}
	})

	t.Run("a search finds nothing as an empty answer, not an error", func(t *testing.T) {
		if code, j := read("/api/v1/fusion/services?from=now-1h", bearer(nowhere)); code != 200 || len(asList(j["services"])) != 0 || len(asList(j["warnings"])) != 0 {
			t.Errorf("%d %v", code, j)
		}
		if code, j := read("/api/v1/fusion/logs?from=now-1h&service=no-such-service", admin); code != 200 || len(asList(j["entries"])) != 0 {
			t.Errorf("%d %v", code, j)
		}
	})

	t.Run("a search longer than Tempo can parse in one query still answers", func(t *testing.T) {
		if code, j := read("/api/v1/fusion/traces?from=now-1h&limit=20", bearer(long)); code != 200 || len(asList(j["traces"])) == 0 {
			t.Errorf("%d %v", code, clipLive(fmt.Sprint(j)))
		}
		if s := services(bearer(long)); !slices.Equal(s["checkout"], all) {
			t.Errorf("services: %v", s)
		}
	})

	// What this cannot show is Tempo answering with old traces when it is not asked for the newest: that happens once the range spans
	// several blocks (one is cut every 5 minutes), longer than this test runs. The unit tests hold the request to asking for them.
	t.Run("the newest traces come first", func(t *testing.T) {
		_, j := read("/api/v1/fusion/traces?from=now-1h&service=frontend&limit=1", admin)
		if tr := asList(j["traces"]); len(tr) != 1 || tr[0].(map[string]any)["traceId"] != liveTraceNew {
			t.Errorf("the newest frontend trace is %s: %v", liveTraceNew, clipLive(fmt.Sprint(j)))
		}
	})

	t.Run("a fused trace puts the log on its span, and the metrics of its pods with it", func(t *testing.T) {
		code, j := read("/api/v1/fusion/traces/"+liveTraceNew+"?fused=true", admin)
		if code != 200 {
			t.Fatalf("%d %v", code, j)
		}
		if svc := fmt.Sprint(j["services"]); svc != "[checkout frontend]" {
			t.Errorf("services %s", svc)
		}
		var logged, measured bool
		for _, s := range asList(j["spans"]) {
			sp := s.(map[string]any)
			for _, l := range asList(sp["logs"]) {
				logged = logged || (sp["spanId"] == liveSpanCheckout && l.(map[string]any)["line"] == "charging the card")
			}
			measured = measured || len(asList(sp["metrics"])) > 0
		}
		if !logged || !measured {
			t.Errorf("log on the checkout span %v, metrics on a span %v: %s", logged, measured, clipLive(fmt.Sprint(j)))
		}
	})

	t.Run("delta metrics arrive added up", func(t *testing.T) {
		eventually(t, time.Minute, "jobs_done_total = 12", func() (bool, string) {
			_, j := read("/api/v1/fusion/metrics/query?query=jobs_done_total", admin)
			b, _ := json.Marshal(j)
			return strings.Contains(string(b), `"12"`), string(b)
		})
	})

	t.Run("the catalogue and the status read the stores", func(t *testing.T) {
		code, j := read("/api/v1/fusion/metrics/catalogue?from=now-1h", admin)
		if b, _ := json.Marshal(j); code != 200 || !strings.Contains(string(b), "http_server_request_count_total") {
			t.Errorf("catalogue: %d %s", code, clipLive(string(b)))
		}
		code, j = read("/api/v1/fusion/status", admin)
		f, _ := j["fusion"].(map[string]any)
		last, _ := f["lastData"].(map[string]any)
		if code != 200 || f["state"] != "running" || last["metrics"] == nil || last["logs"] == nil || last["traces"] == nil {
			t.Errorf("status: %d %v", code, clipLive(fmt.Sprint(j)))
		}
	})

	t.Run("every query of the shipped dashboards is one the stores accept", func(t *testing.T) {
		checkLiveDashboards(t, st)
	})
}

// liveFusion is the running stores and gateway: base URLs on this machine, and what a sender needs to reach the gateway.
type liveFusion struct {
	prometheus, loki, tempo string
	gateway                 string // https://127.0.0.1:<port>, OTLP/HTTP
	client                  *http.Client
	dashboards              map[string]string
}

const (
	liveTraceNew     = "5a1e0000000000000000000000000001"
	liveTraceOld     = "5a1e0000000000000000000000000002"
	liveTraceBilling = "5a1e0000000000000000000000000003"
	liveSpanFrontend = "f0000000000000a1"
	liveSpanCheckout = "c0000000000000a2"
)

func startLiveFusion(t *testing.T) *liveFusion {
	t.Helper()
	dir := t.TempDir()
	tgz, err := chart.Fusion.Package()
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(dir, chart.Fusion.Filename())
	liveOK(t, os.WriteFile(pkg, tgz, 0o644))
	out, err := exec.Command("helm", "template", "ikhnos", pkg, "--namespace", "ikhnos", "--set", "switch.managed=true").CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	type container struct {
		Image, Name string
		Args        []string
		Env         []struct {
			Name      string `json:"name"`
			Value     string `json:"value"`
			ValueFrom *struct {
				ConfigMapKeyRef *struct{ Name, Key string } `json:"configMapKeyRef"`
			} `json:"valueFrom"`
		}
		Ports        []struct{ ContainerPort int } `json:"ports"`
		VolumeMounts []struct{ Name, MountPath string }
	}
	type workload struct {
		Kind     string
		Metadata struct{ Name string }
		Data     map[string]string
		Spec     struct {
			Template struct {
				Spec struct {
					SecurityContext struct{ RunAsUser *int } `json:"securityContext"`
					Containers      []container
					Volumes         []struct {
						Name      string
						ConfigMap *struct{ Name string } `json:"configMap"`
						Secret    *struct{ SecretName string }
					}
				}
			}
		}
	}
	configs := map[string]map[string]string{}
	var pods []workload
	for _, doc := range strings.Split(string(out), "\n---") {
		var w workload
		if err := sigsyaml.Unmarshal([]byte(doc), &w); err != nil {
			continue
		}
		switch w.Kind {
		case "ConfigMap":
			configs[w.Metadata.Name] = w.Data
		case "StatefulSet", "Deployment":
			if !strings.HasSuffix(w.Metadata.Name, "-grafana") {
				pods = append(pods, w)
			}
		}
	}
	tlsDir := filepath.Join(dir, "receiver-tls")
	client := liveCertificates(t, tlsDir)
	for name, data := range configs {
		for key, v := range data {
			liveOK(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
			liveOK(t, os.WriteFile(filepath.Join(dir, name, key), []byte(v), 0o644))
		}
	}

	tag := fmt.Sprintf("ikhnos-live-%d", time.Now().UnixNano()%1e6)
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	docker("network", "create", tag)
	var names []string
	t.Cleanup(func() {
		if os.Getenv("IKHNOS_FUSION_LIVE_KEEP") != "" {
			t.Logf("left running: %v on network %s", names, tag)
			return
		}
		for _, n := range names {
			_ = exec.Command("docker", "rm", "-f", n).Run()
		}
		_ = exec.Command("docker", "network", "rm", tag).Run()
	})
	ports := map[string]map[int]string{}
	for _, p := range pods {
		spec := p.Spec.Template.Spec
		c := spec.Containers[0]
		env := map[string]string{}
		for _, e := range c.Env {
			switch {
			case e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil:
				env[e.Name] = configs[e.ValueFrom.ConfigMapKeyRef.Name][e.ValueFrom.ConfigMapKeyRef.Key]
			case e.ValueFrom == nil:
				env[e.Name] = e.Value
			}
		}
		if _, ok := env["IKHNOS_ORG_ID"]; ok {
			env["IKHNOS_ORG_ID"] = "org-1" // what the server writes when FUSION is turned on
		}
		name := tag + "-" + strings.TrimPrefix(p.Metadata.Name, "ikhnos-fusion-")
		run := []string{"run", "-d", "--name", name, "--network", tag, "--network-alias", p.Metadata.Name + ".ikhnos.svc"}
		if u := spec.SecurityContext.RunAsUser; u != nil {
			run = append(run, "--user", strconv.Itoa(*u))
		}
		for k, v := range env {
			run = append(run, "-e", k+"="+v)
		}
		for _, m := range c.VolumeMounts {
			for _, v := range spec.Volumes {
				switch {
				case v.Name != m.Name:
				case v.ConfigMap != nil:
					run = append(run, "-v", filepath.Join(dir, v.ConfigMap.Name)+":"+m.MountPath+":ro")
				case v.Secret != nil && strings.HasSuffix(v.Secret.SecretName, "-receiver-tls"):
					run = append(run, "-v", tlsDir+":"+m.MountPath+":ro")
				}
			}
		}
		for _, cp := range c.Ports {
			run = append(run, "-p", "127.0.0.1::"+strconv.Itoa(cp.ContainerPort))
		}
		args := make([]string, len(c.Args))
		for i, s := range c.Args { // what the kubelet expands, and docker does not
			args[i] = regexp.MustCompile(`\$\((\w+)\)`).ReplaceAllStringFunc(s, func(m string) string { return env[m[2:len(m)-1]] })
		}
		docker(append(append(run, c.Image), args...)...)
		names = append(names, name)
		ports[p.Metadata.Name] = map[int]string{}
		for _, cp := range c.Ports {
			hp := docker("port", name, strconv.Itoa(cp.ContainerPort))
			ports[p.Metadata.Name][cp.ContainerPort] = "127.0.0.1:" + hp[strings.LastIndex(hp, ":")+1:]
		}
	}
	st := &liveFusion{
		prometheus: "http://" + ports["ikhnos-fusion-prometheus"][9090],
		loki:       "http://" + ports["ikhnos-fusion-loki"][3100],
		tempo:      "http://" + ports["ikhnos-fusion-tempo"][3200],
		gateway:    "https://" + ports["ikhnos-fusion-central"][4318],
		client:     client,
		dashboards: configs["ikhnos-fusion-grafana-dashboards"],
	}
	for _, ready := range []string{st.prometheus + "/-/ready", st.loki + "/ready", st.tempo + "/ready"} {
		eventually(t, 2*time.Minute, ready, func() (bool, string) {
			r, err := http.Get(ready)
			if err != nil {
				return false, err.Error()
			}
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			return r.StatusCode == 200, string(b)
		})
	}
	return st
}

// liveCertificates writes the gateway's receiver certificate, key and CA into dir, and gives a client that holds a certificate
// from that CA: what the server writes into the receiver Secret, and what it issues a regional operator.
func liveCertificates(t *testing.T, dir string) *http.Client {
	t.Helper()
	liveOK(t, os.MkdirAll(dir, 0o755))
	key := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		liveOK(t, err)
		return k
	}
	caKey := key()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "live CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	liveOK(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	liveOK(t, err)
	issue := func(cn string, usage x509.ExtKeyUsage, serial int64) ([]byte, *ecdsa.PrivateKey) {
		k := key()
		c := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour),
			NotAfter: time.Now().Add(24 * time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature,
			DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
		der, err := x509.CreateCertificate(rand.Reader, c, caCert, &k.PublicKey, caKey)
		liveOK(t, err)
		return der, k
	}
	pemOf := func(typ string, b []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: b}) }
	keyPEM := func(k *ecdsa.PrivateKey) []byte {
		b, err := x509.MarshalECPrivateKey(k)
		liveOK(t, err)
		return pemOf("EC PRIVATE KEY", b)
	}
	srv, srvKey := issue("gateway", x509.ExtKeyUsageServerAuth, 2)
	liveOK(t, os.WriteFile(filepath.Join(dir, "tls.crt"), pemOf("CERTIFICATE", srv), 0o644))
	liveOK(t, os.WriteFile(filepath.Join(dir, "tls.key"), keyPEM(srvKey), 0o644))
	liveOK(t, os.WriteFile(filepath.Join(dir, "ca.crt"), pemOf("CERTIFICATE", caDER), 0o644))
	cli, cliKey := issue("regional-operator", x509.ExtKeyUsageClientAuth, 3)
	pair, err := tls.X509KeyPair(pemOf("CERTIFICATE", cli), keyPEM(cliKey))
	liveOK(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{pair}}}}
}

// sendLiveTelemetry sends, through the gateway: a shop (cluster cl-1) where frontend calls checkout, with an older frontend trace and
// a log of checkout's carrying the newest trace's id; a pay namespace (cluster cl-2) whose billing fails; counters for each service;
// and a delta counter whose two points add up to 12.
func sendLiveTelemetry(t *testing.T, st *liveFusion, now time.Time) {
	t.Helper()
	ns := func(tm time.Time) string { return strconv.FormatInt(tm.UnixNano(), 10) }
	attrs := func(kv ...string) []any {
		var out []any
		for i := 0; i < len(kv); i += 2 {
			out = append(out, map[string]any{"key": kv[i], "value": map[string]any{"stringValue": kv[i+1]}})
		}
		return out
	}
	resource := func(svc, namespace, cluster string) map[string]any {
		return map[string]any{"attributes": attrs("service.name", svc, "k8s.namespace.name", namespace, "k8s.pod.name", svc+"-7d9f-abc",
			"k8s.deployment.name", svc, "ikhnos.cluster.id", cluster)}
	}
	span := func(trace, id, parent, name string, start time.Time, errored bool) map[string]any {
		s := map[string]any{"traceId": trace, "spanId": id, "parentSpanId": parent, "name": name, "kind": 2,
			"startTimeUnixNano": ns(start), "endTimeUnixNano": ns(start.Add(40 * time.Millisecond))}
		if errored {
			s["status"] = map[string]any{"code": 2}
		}
		return s
	}
	spans := func(res map[string]any, s ...any) map[string]any {
		return map[string]any{"resource": res, "scopeSpans": []any{map[string]any{"spans": s}}}
	}
	post := func(signal string, body map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		eventually(t, time.Minute, "the gateway takes "+signal, func() (bool, string) {
			r, err := st.client.Post(st.gateway+"/v1/"+signal, "application/json", bytes.NewReader(b))
			if err != nil {
				return false, err.Error()
			}
			msg, _ := io.ReadAll(r.Body)
			r.Body.Close()
			return r.StatusCode == 200, r.Status + " " + string(msg)
		})
	}
	start := now.Add(-time.Minute)
	frontend := []any{span(liveTraceNew, liveSpanFrontend, "", "GET /cart", start, false),
		span(liveTraceOld, "f0000000000000b1", "", "GET /", now.Add(-20*time.Minute), false)}
	post("traces", map[string]any{"resourceSpans": []any{
		spans(resource("frontend", "shop", "cl-1"), frontend...),
		spans(resource("checkout", "shop", "cl-1"), span(liveTraceNew, liveSpanCheckout, liveSpanFrontend, "charge", start.Add(5*time.Millisecond), false)),
		spans(resource("billing", "pay", "cl-2"), span(liveTraceBilling, "b0000000000000c1", "", "settle", start, true)),
	}})
	logRec := func(tm time.Time, sev string, n int, body, trace, spanID string) map[string]any {
		r := map[string]any{"timeUnixNano": ns(tm), "severityText": sev, "severityNumber": n, "body": map[string]any{"stringValue": body}}
		if trace != "" {
			r["traceId"], r["spanId"] = trace, spanID
		}
		return r
	}
	logs := func(res map[string]any, recs ...any) map[string]any {
		return map[string]any{"resource": res, "scopeLogs": []any{map[string]any{"logRecords": recs}}}
	}
	post("logs", map[string]any{"resourceLogs": []any{
		logs(resource("checkout", "shop", "cl-1"), logRec(start.Add(10*time.Millisecond), "Info", 9, "charging the card", liveTraceNew, liveSpanCheckout)),
		logs(resource("frontend", "shop", "cl-1"), logRec(start, "Info", 9, "GET /cart 200", "", "")),
		logs(resource("billing", "pay", "cl-2"), logRec(start, "Error", 17, "payment failed: card declined", "", "")),
	}})
	counter := func(name string, points ...map[string]any) map[string]any {
		return map[string]any{"name": name, "sum": map[string]any{"aggregationTemporality": 2, "isMonotonic": true, "dataPoints": points}}
	}
	point := func(from, at time.Time, v int) map[string]any {
		return map[string]any{"startTimeUnixNano": ns(from), "timeUnixNano": ns(at), "asInt": strconv.Itoa(v)}
	}
	metrics := func(res map[string]any, m ...any) map[string]any {
		return map[string]any{"resource": res, "scopeMetrics": []any{map[string]any{"metrics": m}}}
	}
	from := now.Add(-10 * time.Minute)
	var rm []any
	for _, s := range [][3]string{{"frontend", "shop", "cl-1"}, {"checkout", "shop", "cl-1"}, {"billing", "pay", "cl-2"}} {
		rm = append(rm, metrics(resource(s[0], s[1], s[2]), counter("http.server.request.count", point(from, start, 10), point(from, now, 30))))
	}
	delta := counter("jobs.done", point(now.Add(-2*time.Minute), now.Add(-time.Minute), 5), point(now.Add(-time.Minute), now, 7))
	delta["sum"].(map[string]any)["aggregationTemporality"] = 1
	rm = append(rm, metrics(resource("worker", "shop", "cl-1"), delta))
	post("metrics", map[string]any{"resourceMetrics": rm})
}

// checkLiveDashboards runs every query of the shipped dashboards against the store it names, with the dashboard's variables at
// "everything", and fails on any the store refuses. An empty answer is fine: this data has no Kubernetes or link metrics.
func checkLiveDashboards(t *testing.T, st *liveFusion) {
	if len(st.dashboards) == 0 {
		t.Fatal("no dashboards rendered")
	}
	type panel struct {
		Title      string
		Datasource struct{ UID string } `json:"datasource"`
		Targets    []struct {
			Expr, Query string
			Datasource  struct{ UID string } `json:"datasource"`
		}
		Panels []panel
	}
	var walk func([]panel, func(panel))
	walk = func(ps []panel, f func(panel)) {
		for _, p := range ps {
			f(p)
			walk(p.Panels, f)
		}
	}
	builtins := regexp.MustCompile(`\$__rate_interval|\$__interval|\$__range|\$\{__range\}|\$\{__rate_interval\}|\$\{__interval\}|\$__auto`)
	quoted := regexp.MustCompile(`\$\{\w+:doublequote\}`)
	variables := regexp.MustCompile(`\$\{\w+(:\w+)?\}|\$\w+`)
	traceqlMetrics := regexp.MustCompile(`\|\s*(rate|count_over_time|quantile_over_time|histogram_over_time|avg_over_time|sum_over_time|max_over_time|min_over_time)\(`)
	now := time.Now().Unix()
	queries := 0
	for name, raw := range st.dashboards {
		var dash struct{ Panels []panel }
		liveOK(t, json.Unmarshal([]byte(raw), &dash))
		walk(dash.Panels, func(p panel) {
			for _, tg := range p.Targets {
				q := cmpOr(tg.Expr, tg.Query)
				if q == "" {
					continue
				}
				queries++
				q = builtins.ReplaceAllString(q, "5m")
				q = quoted.ReplaceAllString(q, `".+"`)
				q = variables.ReplaceAllString(q, ".+")
				ds := cmpOr(tg.Datasource.UID, p.Datasource.UID)
				var u string
				switch {
				case strings.HasSuffix(ds, "metrics"):
					u = st.prometheus + "/api/v1/query?" + url.Values{"query": {q}}.Encode()
				case strings.HasSuffix(ds, "logs"):
					u = st.loki + "/loki/api/v1/query_range?" + url.Values{"query": {q}, "limit": {"1"}, "start": {strconv.FormatInt(now-3600, 10)}, "end": {strconv.FormatInt(now, 10)}}.Encode()
				case strings.HasSuffix(ds, "traces") && traceqlMetrics.MatchString(q):
					u = st.tempo + "/api/metrics/query_range?" + url.Values{"q": {q}, "start": {strconv.FormatInt(now-3600, 10)}, "end": {strconv.FormatInt(now, 10)}, "step": {"60s"}}.Encode()
				case strings.HasSuffix(ds, "traces"):
					u = st.tempo + "/api/search?" + url.Values{"q": {q}, "limit": {"1"}}.Encode()
				default:
					t.Errorf("%s: panel %q uses data source %q", name, p.Title, ds)
					continue
				}
				r, err := http.Get(u)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(r.Body)
				r.Body.Close()
				if r.StatusCode != 200 {
					t.Errorf("%s: panel %q: %s refused %s\n  %s", name, p.Title, ds, clipLive(q), clipLive(string(b)))
				}
			}
		})
	}
	t.Logf("%d dashboard queries checked", queries)
}

func eventually(t *testing.T, within time.Duration, what string, ok func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		good, last := ok()
		if good {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("waited %s for %s; last: %s", within, what, clipLive(last))
		}
		time.Sleep(2 * time.Second)
	}
}

func clipLive(s string) string {
	if len(s) > 1500 {
		return s[:1500] + "…"
	}
	return s
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func liveOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
