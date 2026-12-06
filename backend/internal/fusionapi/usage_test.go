package fusionapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPromStorageIsReadFromTheMetricsPage(t *testing.T) {
	page := `# HELP prometheus_tsdb_storage_blocks_bytes x
prometheus_tsdb_storage_blocks_bytes 1.048576e+06
prometheus_tsdb_wal_storage_size_bytes 2048
prometheus_tsdb_head_chunks_storage_size_bytes 1024
prometheus_tsdb_lowest_timestamp 1.7e+12
prometheus_tsdb_something_else 99
`
	got := parsePromStorage([]byte(page))
	if got.Bytes != 1048576+2048+1024 {
		t.Fatalf("bytes = %d", got.Bytes)
	}
	if !got.Oldest.Equal(time.UnixMilli(1700000000000).UTC()) {
		t.Fatalf("oldest = %v", got.Oldest)
	}
	// an empty database reports the largest int64 as its lowest timestamp: that is no time
	if empty := parsePromStorage([]byte("prometheus_tsdb_lowest_timestamp 9.223372036854776e+18\n")); !empty.Oldest.IsZero() {
		t.Fatalf("an empty database has no oldest sample, got %v", empty.Oldest)
	}
}

func TestVolumeUsageReadsTheKubeletsNumbersByClaim(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := formOf(r).Get("query")
		asked = append(asked, q)
		if strings.Contains(q, "available") { // what is used
			w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
		 {"metric":{"k8s_persistentvolumeclaim_name":"data-fusion-loki-0","k8s_namespace_name":"obs"},"value":[1,"5000"]},
		 {"metric":{"k8s_persistentvolumeclaim_name":"data-fusion-loki-0","k8s_namespace_name":"obs"},"value":[1,"7000"]}]}}`))
			return
		}
		// the size of what was counted: for a directory on the node, the node's disk, far more than the claim asked for
		w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
		 {"metric":{"k8s_persistentvolumeclaim_name":"data-fusion-loki-0","k8s_namespace_name":"obs"},"value":[1,"100000"]}]}}`))
	}))
	defer srv.Close()
	c := &Client{Prometheus: srv.URL}
	got, err := c.VolumeUsage(context.Background(), AllSignals(), []string{"data-fusion-loki-0", "bad name;{"})
	if err != nil {
		t.Fatal(err)
	}
	if u := got["data-fusion-loki-0"]; u.Used != 7000 || u.Capacity != 100000 || u.Namespace != "obs" {
		t.Fatalf("got %+v", got)
	}
	if len(asked) != 2 || strings.Contains(strings.Join(asked, " "), "bad name") {
		t.Fatalf("a name that is not a claim name must not reach the queries: %q", asked)
	}
	// a restricted scope may not run it
	if _, err := c.VolumeUsage(context.Background(), Scope{Signals: Signals, Namespaces: []string{"a"}}, []string{"x"}); err == nil {
		t.Fatal("a limited scope must not run a raw query")
	}
}

// A volume whose numbers are not known (NaN, an infinity) has no use to report, rather than whatever the platform makes of
// such a number as bytes.
func TestVolumeUsageLeavesOutAVolumeWhoseNumbersAreNotKnown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
		 {"metric":{"k8s_persistentvolumeclaim_name":"a","k8s_namespace_name":"obs"},"value":[1,"NaN"]},
		 {"metric":{"k8s_persistentvolumeclaim_name":"b","k8s_namespace_name":"obs"},"value":[1,"+Inf"]},
		 {"metric":{"k8s_persistentvolumeclaim_name":"c","k8s_namespace_name":"obs"},"value":[1,"42"]}]}}`))
	}))
	defer srv.Close()
	got, err := (&Client{Prometheus: srv.URL}).VolumeUsage(context.Background(), AllSignals(), []string{"a", "b", "c"})
	if err != nil || len(got) != 1 || got["c"].Used != 42 {
		t.Fatalf("%+v %v", got, err)
	}
}
