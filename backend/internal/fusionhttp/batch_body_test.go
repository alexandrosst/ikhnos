package fusionhttp

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ikhnos/internal/fusionapi"
)

// A batch body's field that is null, or empty where it is not a list, would read as not given and widen the read it was
// meant to narrow (an empty application joins every resource); the query string refuses an empty parameter, and the body
// refuses both, before anything is read.
func TestABatchFieldThatIsNullOrEmptyIsRefused(t *testing.T) {
	g := newGuard(fakeAccounts{}, fakeTokens{})
	g.Extras = func() fusionapi.Extras { return extrasWith{groups: shopAndHR} }
	ids := `"ids": ["0af7651916cd43dd8448eb211c80319c"]`
	for body, want := range map[string]string{
		`{` + ids + `, "application": ""}`:     "application is empty",
		`{` + ids + `, "application": null}`:   "application is null",
		`{` + ids + `, "span_service": "  "}`:  "span_service is empty",
		`{` + ids + `, "log_severity": ""}`:    "log_severity is empty",
		`{` + ids + `, "span_status": null}`:   "span_status is null",
		`{` + ids + `, "pad": ""}`:             "pad is empty",
		`{` + ids + `, "promql": null}`:        "promql is null",
		`{` + ids + `, "include": null}`:       "include is null",
		`{` + ids + `, "promql_spans": ""}`:    "promql_spans is empty",
		`{` + ids + `, "application": "Nope"}`: "", // (found wanting for what it is, not for being empty)
	} {
		w := httptest.NewRecorder()
		tempo := tempoWithOneTrace(t)
		g.TraceBatch(w, httptest.NewRequest("POST", "/traces/batch", bytes.NewBufferString(body)), tempo, Caller{Kind: "user", ID: "u1", Scope: fusionapi.AllSignals()})
		if want == "" {
			if w.Code != http.StatusNotFound {
				t.Errorf("%s: %d %s", body, w.Code, w.Body.String())
			}
			continue
		}
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s, want 400 %q", body, w.Code, w.Body.String(), want)
		}
	}
	// A list may be empty: it reads as one left out.
	w := httptest.NewRecorder()
	g.TraceBatch(w, httptest.NewRequest("POST", "/traces/batch", bytes.NewBufferString(`{`+ids+`, "include": [], "omit": []}`)),
		tempoWithOneTrace(t), Caller{Kind: "user", ID: "u1", Scope: fusionapi.AllSignals()})
	if w.Code != http.StatusOK {
		t.Errorf("empty lists: %d %s", w.Code, w.Body.String())
	}
}

// The options of a batch in its query string are defaults its body overrides, as the description says: application among
// them, which the body takes too.
func TestABatchTakesApplicationInItsQueryStringAsADefault(t *testing.T) {
	batch := opNamed(t, "POST", "/traces/batch")
	for q, ok := range map[string]bool{
		"application=Shop":             true,
		"application=Shop&span_pad=5s": true,
		"include=logs&stream=true":     true,
		"application=":                 false, // empty, as anywhere
		"service=web":                  false, // not an option of a fused read
	} {
		v, _ := url.ParseQuery(q)
		if err := batch.CheckQuery(v); (err == nil) != ok {
			t.Errorf("%s: %v", q, err)
		}
	}
	g := newGuard(fakeAccounts{}, fakeTokens{})
	g.Extras = func() fusionapi.Extras { return extrasWith{groups: shopAndHR} }
	body := `{"ids": ["0af7651916cd43dd8448eb211c80319c"], "include": ["none"]}`
	read := func(target, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		g.checked(Op{Method: batch.Method, Path: batch.Path, Params: batch.Params, Body: batch.Body, Handler: g.TraceBatch})(w,
			httptest.NewRequest("POST", target, bytes.NewBufferString(body)), tempoWithOneTrace(t), Caller{Kind: "user", ID: "u1", Scope: fusionapi.AllSignals()})
		return w
	}
	if w := read("/traces/batch?application=Shop", body); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"application":{"id":"app-1"`) {
		t.Fatalf("the query string's application: %d %s", w.Code, w.Body.String())
	}
	if w := read("/traces/batch?application=Nope", strings.Replace(body, `{`, `{"application": "HR", `, 1)); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `"application":{"id":"app-2"`) {
		t.Fatalf("the body overrides the query string: %d %s", w.Code, w.Body.String())
	}
}
