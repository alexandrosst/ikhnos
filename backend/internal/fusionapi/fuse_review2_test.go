package fusionapi

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
)

// namesOf is the metric names a resource carries, in order.
func namesOf(res *Resource) []string {
	var out []string
	for _, m := range res.Metrics {
		out = append(out, m.Name)
	}
	return out
}

// Without metric=, one histogram's bucket series sort first by name and would fill max_series; they are left out, and its
// _count stays. A metric= that asks for buckets gets them.
func TestTheDefaultMetricViewLeavesTheBucketsOut(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, tempoTraceOf(testRes{"web", "shop", "web-0", "n1", "cl-1"}))
	}
	st := &promStore{}
	own := lbl("service_name", "web", "k8s_namespace_name", "shop", "k8s_pod_name", "web-0", "ikhnos_cluster_id", "cl-1")
	for i := 0; i < 20; i++ {
		m := lbl("__name__", "a_seconds_bucket", "le", fmt.Sprint(i))
		for k, v := range own {
			m[k] = v
		}
		st.series = append(st.series, m)
	}
	count := lbl("__name__", "a_seconds_count")
	for k, v := range own {
		count[k] = v
	}
	st.series = append(st.series, count)
	f.prom = st.handler(t)
	opts := FuseOptions{Metrics: true, MetricViews: MetricViews{App: true}}
	got, err := f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if names := namesOf(got.Resources[0]); !slices.Equal(names, []string{"a_seconds_count"}) {
		t.Fatalf("the default view carries %v", names)
	}
	opts.MetricRegex = ".+_bucket"
	got, err = f.client().FuseTrace(context.Background(), AllSignals(), traceHex, opts)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got.Resources[0].Metrics); n != defaultMaxSeries || got.Resources[0].Metrics[0].Name != "a_seconds_bucket" {
		t.Fatalf("metric= naming the buckets carries %v", namesOf(got.Resources[0]))
	}
}

// The app view of a resource is held to its pod: another replica's series of the same service are not about the pod the
// spans ran in. A series of the service that names no pod is kept. Read at once with another resource and one by one alike.
func TestTheAppViewIsHeldToTheResourcesPod(t *testing.T) {
	f := newFake(t)
	f.tempo = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, tempoTraceOf(testRes{"web", "shop", "web-0", "n1", "cl-1"}, testRes{"db", "shop", "db-0", "n1", "cl-1"}))
	}
	st := &promStore{}
	base := func(name, pod string) map[string]string {
		m := lbl("__name__", name, "service_name", "web", "k8s_namespace_name", "shop", "ikhnos_cluster_id", "cl-1")
		if pod != "" {
			m["k8s_pod_name"] = pod
		}
		return m
	}
	st.series = append(st.series, base("mine", "web-0"), base("other_replica", "web-1"), base("no_pod", ""),
		lbl("__name__", "db_up", "service_name", "db", "k8s_namespace_name", "shop", "k8s_pod_name", "db-0", "ikhnos_cluster_id", "cl-1"))
	f.prom = st.handler(t)
	c := f.client()
	for _, views := range []MetricViews{{App: true}, {App: true, Pod: true}} {
		opts := FuseOptions{Metrics: true, MetricViews: views}
		got, err := c.FuseTrace(context.Background(), AllSignals(), traceHex, opts)
		if err != nil {
			t.Fatal(err)
		}
		var web *Resource
		for _, res := range got.Resources {
			if res.Service == "web" {
				web = res
			}
		}
		names := namesOf(web)
		slices.Sort(names)
		if !slices.Equal(names, []string{"mine", "no_pod"}) {
			t.Fatalf("%+v: web-0 carries %v", views, names)
		}
		one := metricsOneByOne(t, c, AllSignals(), opts)
		if !reflect.DeepEqual(one[web.Key][0], web.Metrics) {
			t.Fatalf("%+v: read at once %v, one by one %v", views, web.Metrics, one[web.Key][0])
		}
	}
}
