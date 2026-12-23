//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	sigsyaml "sigs.k8s.io/yaml"

	"ikhnos/internal/chart"
	"ikhnos/internal/operators"
	"ikhnos/internal/pki"
)

// The release and namespace the chart is rendered as. The Service names the gateway's exporters are written against
// (fusion-prometheus.observability.svc and the others) follow from them, and are what the stack maps to local ports.
const (
	release   = "fusion"
	namespace = "observability"
)

// rendered is what the test needs of the chart's output: each workload's container and the ConfigMaps it mounts.
type rendered struct {
	containers map[string]corev1.Container // by workload name (fusion-central, fusion-prometheus, ...)
	volumes    map[string][]corev1.Volume
	configs    map[string]map[string]string // ConfigMap name -> file -> content
}

// renderChart runs `helm template` over the chart exactly as the server packages it.
func renderChart(t *testing.T, sets ...string) rendered {
	t.Helper()
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed: the stores' configuration is rendered from the chart with it")
	}
	b, err := chart.Fusion.Package()
	if err != nil {
		t.Fatal(err)
	}
	tgz := filepath.Join(t.TempDir(), chart.Fusion.Filename())
	if err := os.WriteFile(tgz, b, 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"template", release, tgz, "--namespace", namespace}
	for _, s := range sets {
		args = append(args, "--set", s)
	}
	out, err := exec.Command(helm, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm template: %v\n%s", err, out)
	}
	r := rendered{containers: map[string]corev1.Container{}, volumes: map[string][]corev1.Volume{}, configs: map[string]map[string]string{}}
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		var meta struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		var spec corev1.PodSpec
		var name string
		switch meta.Kind {
		case "Deployment":
			var d appsv1.Deployment
			mustJSON(t, raw, &d)
			name, spec = d.Name, d.Spec.Template.Spec
		case "StatefulSet":
			var s appsv1.StatefulSet
			mustJSON(t, raw, &s)
			name, spec = s.Name, s.Spec.Template.Spec
			// A StatefulSet's durable volume is a claim template, not a pod volume: it is mounted as "data" like an emptyDir.
		case "ConfigMap":
			var c corev1.ConfigMap
			mustJSON(t, raw, &c)
			r.configs[c.Name] = c.Data
			continue
		default:
			continue
		}
		if len(spec.Containers) > 0 {
			r.containers[name] = spec.Containers[0]
			r.volumes[name] = spec.Volumes
		}
	}
	return r
}

func mustJSON(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

// freePorts asks the kernel for n ports nobody listens on, all different: each listener stays open until the last port is
// chosen, since a port closed straight away can be handed out again by the next ask (two stores were once given the same
// one, and the second could not bind). Another process could still take one before ours does, which on a test machine is
// rare enough; a store that cannot bind fails loudly at start.
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	ports := make([]int, 0, n)
	for range n {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	return ports
}

// workload is one of the chart's pods turned into a process: its config files written under dir, the paths it mounts moved
// there, its listening addresses moved to free local ports.
type workload struct {
	name      string // the chart's workload name
	dir       string
	container corev1.Container
	// mounts maps each of the container's mount paths to the local directory that stands in for it.
	mounts map[string]string
	// files are the config files, parsed, by mount path + file name (/etc/loki/loki.yaml), so a test can adjust them.
	files map[string]map[string]any
	// raw are the other files of its ConfigMaps, written as they are.
	raw     map[string]string
	log     string
	cmd     *exec.Cmd
	started time.Time
}

// newWorkload lays the workload's volumes out under a directory of its own: each ConfigMap volume's files are written there
// (parsed, so ports and paths can be changed before they are written) and every other volume is an empty directory, as
// an emptyDir or a fresh PersistentVolumeClaim would be.
func newWorkload(t *testing.T, r rendered, root, name string) *workload {
	t.Helper()
	c, ok := r.containers[name]
	if !ok {
		t.Fatalf("the chart rendered no workload %s", name)
	}
	w := &workload{name: name, dir: filepath.Join(root, name), container: c, mounts: map[string]string{},
		files: map[string]map[string]any{}, raw: map[string]string{}, log: filepath.Join(root, name+".log")}
	byVolume := map[string]corev1.Volume{}
	for _, v := range r.volumes[name] {
		byVolume[v.Name] = v
	}
	for _, m := range c.VolumeMounts {
		local := filepath.Join(w.dir, m.Name)
		if err := os.MkdirAll(local, 0o755); err != nil {
			t.Fatal(err)
		}
		w.mounts[m.MountPath] = local
		if v, ok := byVolume[m.Name]; ok && v.ConfigMap != nil {
			data, ok := r.configs[v.ConfigMap.Name]
			if !ok {
				t.Fatalf("%s mounts ConfigMap %s, which the chart did not render", name, v.ConfigMap.Name)
			}
			for file, content := range data {
				key := m.MountPath + "/" + file
				var parsed map[string]any
				if strings.HasSuffix(file, ".yaml") || strings.HasSuffix(file, ".yml") {
					if err := sigsyaml.Unmarshal([]byte(content), &parsed); err != nil {
						t.Fatalf("%s: %s does not parse: %v", name, key, err)
					}
				}
				if parsed != nil {
					w.files[key] = parsed
				} else {
					w.raw[key] = content
				}
			}
		}
	}
	return w
}

// local turns a path inside the container into the path that stands in for it here, or returns it unchanged when it is not
// under any of the container's mounts.
func (w *workload) local(p string) string {
	best := ""
	for mount := range w.mounts {
		if (p == mount || strings.HasPrefix(p, mount+"/")) && len(mount) > len(best) {
			best = mount
		}
	}
	if best == "" {
		return p
	}
	return w.mounts[best] + strings.TrimPrefix(p, best)
}

// rewrite applies fn to every string in v, recursively, and returns the result.
func rewrite(v any, fn func(string) string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = rewrite(e, fn)
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = rewrite(e, fn)
		}
		return x
	case string:
		return fn(x)
	}
	return v
}

// set changes the value at a dotted path of a config file, failing when the path's parent is not there: a key the chart no
// longer renders should fail here, not be added silently next to whatever replaced it.
func (w *workload) set(t *testing.T, file, path string, value any) {
	t.Helper()
	m, ok := w.files[file]
	if !ok {
		t.Fatalf("%s: no config file %s", w.name, file)
	}
	keys := strings.Split(path, ".")
	for _, k := range keys[:len(keys)-1] {
		next, ok := m[k].(map[string]any)
		if !ok {
			t.Fatalf("%s: %s has no %s (looking for %s)", w.name, file, k, path)
		}
		m = next
	}
	m[keys[len(keys)-1]] = value
}

// get reads the value at a dotted path of a config file.
func (w *workload) get(t *testing.T, file, path string) any {
	t.Helper()
	var v any = w.files[file]
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("%s: %s has no %s", w.name, file, path)
		}
		v = m[k]
	}
	return v
}

// start writes the config files, with every path under a mount moved to its local directory and every in-cluster
// address replaced as hosts says, and runs the binary with the container's own arguments, rewritten the same way.
func (w *workload) start(t *testing.T, binary string, hosts *strings.Replacer) {
	t.Helper()
	fix := func(s string) string { return hosts.Replace(w.local(s)) }
	for key, m := range w.files {
		b, err := sigsyaml.Marshal(rewrite(m, fix))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(w.local(key), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for key, content := range w.raw {
		if err := os.WriteFile(w.local(key), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var args []string
	for _, a := range w.container.Args {
		// A flag's value (--config.file=/etc/prometheus/prometheus.yml) is a path or an address like any other.
		if name, val, ok := strings.Cut(a, "="); ok {
			a = name + "=" + fix(val)
		} else {
			a = fix(a)
		}
		args = append(args, a)
	}
	logf, err := os.Create(w.log)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, args...)
	cmd.Dir = w.dir
	cmd.Stdout, cmd.Stderr = logf, logf
	// The container's literal environment (the gateway's IKHNOS_ORG_ID, the stores' GOMEMLIMIT); a value from a Secret or
	// a ConfigMap only exists in a cluster. The test's own environment is not passed on: a pod has none of it, and with the
	// proxy settings of a sandboxed machine Loki's querier sent its gRPC calls to its own compactor through the proxy.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + w.dir, "TMPDIR=" + w.dir}
	for _, e := range w.container.Env {
		if e.ValueFrom == nil {
			cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
		}
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: %v", w.name, err)
	}
	w.cmd, w.started = cmd, time.Now()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		logf.Close()
		if t.Failed() {
			w.dump(t)
		}
	})
}

// dump prints the end of the workload's log, which is where a store says why it refused a config or a write.
func (w *workload) dump(t *testing.T) {
	b, _ := os.ReadFile(w.log)
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > 100 {
		lines = lines[len(lines)-100:]
	}
	t.Logf("---- %s (last %d lines of %s) ----\n%s", w.name, len(lines), w.log, strings.Join(lines, "\n"))
}

// waitReady polls url until it answers 200, and says why not when the process exits or ctx ends first. Loki and Tempo
// count their ingesters' 15 seconds of settling from the first readiness check that finds them in the ring (dskit's
// min_ready_duration), so every workload is polled from the start, all at once, as the kubelet would.
func (w *workload) waitReady(ctx context.Context, url string) error {
	last := ""
	for {
		resp, err := http.Get(url)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Sprintf("%d %s", resp.StatusCode, strings.TrimSpace(string(body)))
		} else {
			last = err.Error()
		}
		if err := processGone(w.cmd); err != nil {
			return fmt.Errorf("%s exited before it was ready: %v", w.name, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s was not ready at %s in time: %s", w.name, url, last)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// processGone says whether the process has exited. Nothing reaps it before the cleanup does, so an exited process is a
// zombie, which /proc tells apart from a running one.
func processGone(cmd *exec.Cmd) error {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/stat")
	if err != nil {
		return err
	}
	// The state is the field after the command name in parentheses: Z is a process that has exited.
	if i := bytes.LastIndexByte(b, ')'); i >= 0 && i+2 < len(b) && b[i+2] == 'Z' {
		return fmt.Errorf("it exited")
	}
	return nil
}

// arg changes the value of one of the container's flags, failing when the chart no longer passes it.
func (w *workload) arg(t *testing.T, flag, value string) {
	t.Helper()
	for i, a := range w.container.Args {
		if name, _, ok := strings.Cut(a, "="); ok && name == flag {
			w.container.Args[i] = flag + "=" + value
			return
		}
	}
	t.Fatalf("%s: the chart passes no %s (its args: %q)", w.name, flag, w.container.Args)
}

// stack is FUSION running here: where each piece listens, and the TLS a sender needs.
type stack struct {
	gateway    string // OTLP/gRPC, mTLS
	prometheus string // base URLs, as fusionapi.Client takes them
	loki       string
	tempo      string
	client     *tls.Config // a sender's: the client certificate, and the CA the gateway's certificate chains to
	anonymous  *tls.Config // the same CA, no client certificate
}

// startStack renders the chart with the given --set values and starts the gateway and the three stores from it.
func startStack(t *testing.T, bins binaries, sets ...string) *stack {
	t.Helper()
	r := renderChart(t, sets...)
	root := t.TempDir()
	ports := map[string]int{}
	names := []string{"gw-grpc", "gw-http", "gw-health", "prom", "loki-http", "loki-grpc", "tempo-http", "tempo-grpc", "tempo-otlp-grpc", "tempo-otlp-http"}
	for i, p := range freePorts(t, len(names)) {
		ports[names[i]] = p
	}
	addr := func(p string) string { return "127.0.0.1:" + strconv.Itoa(ports[p]) }
	// The in-cluster names the gateway's exporters and its own telemetry are written against: each Service of the chart
	// (fusion.name in _helpers.tpl) at its port, where the process standing in for it listens here.
	svc := func(component string, port int) string {
		return fmt.Sprintf("%s-%s.%s.svc:%d", release, component, namespace, port)
	}
	hosts := strings.NewReplacer(
		svc("prometheus", 9090), addr("prom"),
		svc("loki", 3100), addr("loki-http"),
		svc("tempo", 4317), addr("tempo-otlp-grpc"),
	)

	prom := newWorkload(t, r, root, release+"-prometheus")
	prom.arg(t, "--web.listen-address", addr("prom"))

	loki := newWorkload(t, r, root, release+"-loki")
	const lokiFile = "/etc/loki/loki.yaml"
	loki.set(t, lokiFile, "server.http_listen_port", ports["loki-http"])
	loki.set(t, lokiFile, "server.grpc_listen_port", ports["loki-grpc"])

	tempo := newWorkload(t, r, root, release+"-tempo")
	const tempoFile = "/etc/tempo/tempo.yaml"
	tempo.set(t, tempoFile, "server.http_listen_port", ports["tempo-http"])
	// Tempo's own gRPC port is left at its default (9095) by the chart, which is fine alone in a pod and not on a shared host.
	tempo.set(t, tempoFile, "server.grpc_listen_port", ports["tempo-grpc"])
	tempo.set(t, tempoFile, "distributor.receivers.otlp.protocols.grpc.endpoint", addr("tempo-otlp-grpc"))
	tempo.set(t, tempoFile, "distributor.receivers.otlp.protocols.http.endpoint", addr("tempo-otlp-http"))

	gw := newWorkload(t, r, root, release+"-central")
	const gwFile = "/conf/otel-collector-config.yaml"
	gw.set(t, gwFile, "receivers.otlp.protocols.grpc.endpoint", addr("gw-grpc"))
	gw.set(t, gwFile, "receivers.otlp.protocols.http.endpoint", addr("gw-http"))
	gw.set(t, gwFile, "extensions.health_check.endpoint", addr("gw-health"))
	// The gateway pushes its own counters to Prometheus every 30 seconds; every 2 here, so that a test that lasts a minute
	// sees them move. Where they go and how (the reader's exporter) is the chart's.
	readers, _ := gw.get(t, gwFile, "service.telemetry.metrics.readers").([]any)
	if len(readers) != 1 {
		t.Fatalf("the gateway's telemetry has %d metric readers, want the one periodic push to Prometheus", len(readers))
	}
	periodic, _ := readers[0].(map[string]any)["periodic"].(map[string]any)
	if periodic == nil || periodic["interval"] == nil {
		t.Fatalf("the gateway's metric reader is not a periodic push: %v", readers[0])
	}
	periodic["interval"] = 2000
	client, anonymous := writeGatewayTLS(t, gw)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	s := &stack{gateway: addr("gw-grpc"), prometheus: "http://" + addr("prom"), loki: "http://" + addr("loki-http"),
		tempo: "http://" + addr("tempo-http"), client: client, anonymous: anonymous}
	prom.start(t, bins.prometheus, hosts)
	loki.start(t, bins.loki, hosts)
	tempo.start(t, bins.tempo, hosts)
	gw.start(t, bins.otelcol, hosts)
	ready := map[*workload]string{prom: s.prometheus + "/-/ready", loki: s.loki + "/ready", tempo: s.tempo + "/ready",
		gw: "http://" + addr("gw-health") + "/"}
	errs := make(chan error, len(ready))
	for w, url := range ready {
		go func() {
			err := w.waitReady(ctx, url)
			if err == nil {
				t.Logf("%s is ready after %s", w.name, time.Since(w.started).Round(100*time.Millisecond))
			}
			errs <- err
		}()
	}
	for range ready {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// writeGatewayTLS issues the gateway's certificates the way the server does for the central operator (internal/fusion,
// central.go): an operator CA of the organisation's CA, the gateway's receiver certificate from it, and a client
// certificate from it for one sender. It writes them where the gateway's Secret is mounted and returns a sender's TLS
// configuration, and one with no client certificate.
func writeGatewayTLS(t *testing.T, gw *workload) (client, anonymous *tls.Config) {
	t.Helper()
	dir, ok := gw.mounts["/receiver-tls"]
	if !ok {
		t.Fatalf("the gateway no longer mounts its TLS Secret at /receiver-tls: %v", gw.mounts)
	}
	org, err := pki.LoadOrCreateWith(t.TempDir(), pki.Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	opCA, caPEM, _, err := org.NewOperatorCA(operators.CentralOperatorID, orgID)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, err := opCA.IssueOperatorReceiverTLS(operators.CentralOperatorID, orgID, []string{"127.0.0.1", "localhost"})
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"tls.crt": certPEM, "tls.key": keyPEM, "ca.crt": caPEM} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cCert, cKey, err := opCA.IssueOperatorClientTLS(operators.CentralOperatorID, orgID, clusterID)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(cCert, cKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	return &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{pair}, ServerName: "127.0.0.1"},
		&tls.Config{RootCAs: pool, ServerName: "127.0.0.1"}
}
