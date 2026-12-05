package fusionhttp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"ikhnos/internal/fusionapi"
	"ikhnos/internal/kernel"
)

// schemaDoc is docs/schemas.json, read as the OpenAPI description serves it.
type schemaDoc map[string]map[string]any

func loadSchemas(t *testing.T) schemaDoc {
	t.Helper()
	raw, err := docsFS.ReadFile("docs/schemas.json")
	if err != nil {
		t.Fatal(err)
	}
	var s schemaDoc
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// resolve follows a $ref to the schema it names.
func (s schemaDoc) resolve(n map[string]any) map[string]any {
	for n != nil {
		ref, ok := n["$ref"].(string)
		if !ok {
			return n
		}
		n = s[strings.TrimPrefix(ref, "#/components/schemas/")]
	}
	return n
}

// nullArrays lists the places in v (a decoded JSON answer) that are null where the schema node declares an array. A field
// the schema declares an array may be absent, but a client generated from the description reads null as no list at all,
// and a strict validator refuses it.
func (s schemaDoc) nullArrays(path string, node map[string]any, v any) []string {
	node = s.resolve(node)
	if node == nil {
		return nil
	}
	var out []string
	for _, k := range []string{"allOf", "oneOf", "anyOf"} {
		subs, _ := node[k].([]any)
		for _, sub := range subs {
			if k != "allOf" && v == nil {
				continue // (null may be one of several forms; none of the schemas here does that, but it is not this check's to say)
			}
			out = append(out, s.nullArrays(path, sub.(map[string]any), v)...)
		}
	}
	if node["type"] == "array" {
		if v == nil {
			return append(out, path)
		}
		items, _ := node["items"].(map[string]any)
		list, _ := v.([]any)
		for i, e := range list {
			out = append(out, s.nullArrays(fmt.Sprintf("%s[%d]", path, i), items, e)...)
		}
		return out
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return out
	}
	props, _ := node["properties"].(map[string]any)
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if p, ok := props[k].(map[string]any); ok {
			out = append(out, s.nullArrays(path+"."+k, p, obj[k])...)
		} else if ap, ok := node["additionalProperties"].(map[string]any); ok {
			out = append(out, s.nullArrays(path+"."+k, ap, obj[k])...)
		}
	}
	return out
}

func TestTheNullArrayCheckFindsANullWhereTheSchemaHasAnArray(t *testing.T) {
	s := loadSchemas(t)
	var v any
	_ = json.Unmarshal([]byte(`{"name":"x","signals":null,"traces":[{"traceId":"a","services":null}],"metrics":[]}`), &v)
	got := s.nullArrays("Overview", map[string]any{"$ref": "#/components/schemas/Overview"}, v)
	if strings.Join(got, " ") != "Overview.signals Overview.traces[0].services" {
		t.Fatalf("%v", got)
	}
}

// emptyStores are the three stores answering every read with nothing in it, but for what each case sets: a store that fails
// (its status), or Tempo's search and trace answers.
type emptyStores struct {
	failProm, failLoki, failTempo int
	search                        []any // Tempo's search hits
}

func (e *emptyStores) client(t *testing.T) *fusionapi.Client {
	serve := func(fail *int, answer func(r *http.Request) any) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if *fail != 0 {
				http.Error(w, `{"error":"down"}`, *fail)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(answer(r))
		}))
		t.Cleanup(srv.Close)
		return srv.URL
	}
	ok := func(data any) any { return map[string]any{"status": "success", "data": data} }
	prom := serve(&e.failProm, func(r *http.Request) any {
		switch {
		case strings.Contains(r.URL.Path, "/label/"), strings.HasSuffix(r.URL.Path, "/series"):
			return ok([]any{})
		case strings.HasSuffix(r.URL.Path, "/query"):
			return ok(map[string]any{"resultType": "vector", "result": []any{}})
		}
		return ok(map[string]any{"resultType": "matrix", "result": []any{}})
	})
	loki := serve(&e.failLoki, func(r *http.Request) any {
		if strings.Contains(r.URL.Path, "/label") || strings.HasSuffix(r.URL.Path, "/series") {
			return ok([]any{})
		}
		return ok(map[string]any{"resultType": "streams", "result": []any{}})
	})
	tempo := serve(&e.failTempo, func(r *http.Request) any {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v2/traces/"):
			return oneSpanTrace()
		case strings.HasPrefix(r.URL.Path, "/api/v2/search/tag/"):
			return map[string]any{"tagValues": []any{}}
		}
		hits := e.search
		if hits == nil {
			hits = []any{}
		}
		return map[string]any{"traces": hits}
	})
	return &fusionapi.Client{Prometheus: prom, Loki: loki, Tempo: tempo,
		Now: func() time.Time { return time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC) }}
}

// oneSpanTrace is a trace of one span of web, written by a sender that left out nearly everything.
func oneSpanTrace() map[string]any {
	return map[string]any{"trace": map[string]any{"resourceSpans": []any{map[string]any{
		"resource": map[string]any{"attributes": []any{map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "web"}}}},
		"scopeSpans": []any{map[string]any{"spans": []any{map[string]any{"traceId": schemaTraceID, "spanId": "00f067aa0ba902b7",
			"name": "op", "startTimeUnixNano": "1791197400000000000", "endTimeUnixNano": "1791197400100000000"}}}},
	}}}}
}

const schemaTraceID = "0af7651916cd43dd8448eb211c80319c"

// aHit is a search hit that names nothing but its id, its start and its length.
var aHit = map[string]any{"traceID": schemaTraceID, "startTimeUnixNano": "1791197400000000000", "durationMs": 100}

// Every answer that can come out of the routes with stores that hold nothing (or are down in part) is held to the schema it
// is described by: no list the schema declares an array is null. A read that finds nothing gives [], so that a client does
// not have to tell "no list" from "an empty list", and a client generated from the description does not break on it.
func TestNoAnswerHasNullWhereItsSchemaHasAnArray(t *testing.T) {
	s := loadSchemas(t)
	shop := fusionapi.AppGroup{ID: "app-shop", Name: "Shop", Members: []fusionapi.AppMember{{Name: "web", Namespace: "shop", Cluster: "cl-1"}}}
	g := newGuard(fakeAccounts{}, fakeTokens{})
	g.Now = func() time.Time { return time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC) }
	g.Reads = kernel.NewLimiter(100000, 10000) // (the charges are not what this is about)
	g.Extras = func() fusionapi.Extras {
		return extrasWith{groups: []fusionapi.AppGroup{shop}, topo: &fusionapi.TopologyView{}}
	}
	admin := Caller{Kind: "user", ID: "u1", Name: "ada", Scope: fusionapi.AllSignals()}
	for _, c := range []struct {
		name, method, target, body, schema string
		h                                  Handler
		stores                             emptyStores
		path                               map[string]string
	}{
		{name: "status", method: "GET", target: "/status", schema: "Status", h: g.Status},
		{name: "applications", method: "GET", target: "/applications", schema: "ApplicationList", h: g.Applications},
		{name: "application", method: "GET", target: "/applications/Shop", schema: "Overview", h: g.Application,
			path: map[string]string{"name": "Shop"}, stores: emptyStores{search: []any{aHit}}},
		{name: "application, traces down", method: "GET", target: "/applications/Shop", schema: "Overview", h: g.Application,
			path: map[string]string{"name": "Shop"}, stores: emptyStores{failTempo: 500}},
		{name: "application topology", method: "GET", target: "/applications/Shop/topology", schema: "ApplicationTopology", h: g.AppTopology,
			path: map[string]string{"name": "Shop"}},
		{name: "services", method: "GET", target: "/services", schema: "ServiceList", h: g.Services},
		{name: "service", method: "GET", target: "/services/web", schema: "Overview", h: g.Service,
			path: map[string]string{"name": "web"}, stores: emptyStores{search: []any{aHit}}},
		{name: "service, traces down", method: "GET", target: "/services/web", schema: "Overview", h: g.Service,
			path: map[string]string{"name": "web"}, stores: emptyStores{failTempo: 500}},
		{name: "metric names", method: "GET", target: "/metrics/names", schema: "NameList", h: g.MetricNames},
		{name: "metric series", method: "GET", target: "/metrics/series", schema: "SeriesList", h: g.MetricSeries},
		{name: "metric range", method: "GET", target: "/metrics/range?name=up", schema: "MetricRange", h: g.MetricRange},
		{name: "logs", method: "GET", target: "/logs", schema: "LogResult", h: g.Logs},
		{name: "traces", method: "GET", target: "/traces", schema: "TraceList", h: g.Traces, stores: emptyStores{search: []any{aHit}}},
		{name: "traces, none", method: "GET", target: "/traces", schema: "TraceList", h: g.Traces},
		{name: "traces, fused", method: "GET", target: "/traces?fused=true&include=all", schema: "TraceList", h: g.Traces,
			stores: emptyStores{search: []any{aHit}}},
		{name: "traces, fused, none", method: "GET", target: "/traces?fused=true", schema: "TraceList", h: g.Traces},
		{name: "trace", method: "GET", target: "/traces/x", schema: "Trace", h: g.Trace, path: map[string]string{"id": schemaTraceID}},
		{name: "trace, fused", method: "GET", target: "/traces/x?include=all&promql=" + "up%3Dup", schema: "FusedTrace", h: g.Trace,
			path: map[string]string{"id": schemaTraceID}},
		{name: "trace, fused, application", method: "GET", target: "/traces/x?include=all&application=Shop&span_status=error", schema: "FusedTrace",
			h: g.Trace, path: map[string]string{"id": schemaTraceID}},
		{name: "trace, fused, stores down", method: "GET", target: "/traces/x?include=all", schema: "FusedTrace", h: g.Trace,
			path: map[string]string{"id": schemaTraceID}, stores: emptyStores{failProm: 500, failLoki: 500}},
		{name: "traces, fused, streamed", method: "GET", target: "/traces?fused=true&include=all&stream=true", schema: "TraceList", h: g.Traces,
			stores: emptyStores{search: []any{aHit}}},
		{name: "traces, fused, streamed, stores down", method: "GET", target: "/traces?fused=true&include=all&stream=true", schema: "TraceList",
			h: g.Traces, stores: emptyStores{search: []any{aHit}, failProm: 500, failLoki: 500}},
		{name: "batch, streamed", method: "POST", target: "/traces/batch?stream=true", body: `{"ids":["` + schemaTraceID + `","00"],"include":["all"],"promql":{"up":"up"}}`,
			schema: "BulkResult", h: g.TraceBatch},
		{name: "batch", method: "POST", target: "/traces/batch", body: `{"ids":["` + schemaTraceID + `","00"],"include":["all"]}`,
			schema: "BulkResult", h: g.TraceBatch},
	} {
		t.Run(c.name, func(t *testing.T) {
			stores := c.stores
			r := httptest.NewRequest(c.method, c.target, bytes.NewBufferString(c.body))
			for k, v := range c.path {
				r.SetPathValue(k, v)
			}
			w := httptest.NewRecorder()
			c.h(w, r, stores.client(t), admin)
			if w.Code != http.StatusOK {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if strings.Contains(w.Header().Get("Content-Type"), "ndjson") {
				// A streamed answer is written line by line as each part is ready, not through the encoder the other
				// answers go through; each line is held to the schema of what it is.
				lineSchema := map[string]string{"traces": "TraceList", "result": "BulkItem", "summary": "BulkSummary"}
				for i, line := range strings.Split(strings.TrimSpace(w.Body.String()), "\n") {
					var v map[string]any
					if err := json.Unmarshal([]byte(line), &v); err != nil {
						t.Fatal(err)
					}
					sn, _ := lineSchema[fmt.Sprint(v["type"])]
					if sn == "" {
						t.Fatalf("line %d is of no known type: %s", i, line)
					}
					if nulls := s.nullArrays(sn, map[string]any{"$ref": "#/components/schemas/" + sn}, v); len(nulls) > 0 {
						t.Errorf("line %d: null where the schema has an array: %v\n%s", i, nulls, line)
					}
				}
				return
			}
			var v any
			if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
				t.Fatal(err)
			}
			if nulls := s.nullArrays(c.schema, map[string]any{"$ref": "#/components/schemas/" + c.schema}, v); len(nulls) > 0 {
				t.Errorf("null where the schema has an array: %v\n%s", nulls, w.Body.String())
			}
		})
	}
}
