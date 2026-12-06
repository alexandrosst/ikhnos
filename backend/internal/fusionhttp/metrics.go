package fusionhttp

import (
	"encoding/json"
	"net/http"
	"net/url"

	"ikhnos/internal/fusionapi"
	"ikhnos/internal/httpkit"
)

func metricFilter(q url.Values) fusionapi.MetricFilter {
	cats, _ := fusionapi.ParseCategories(q.Get("category")) // already checked by the route (Op.CheckQuery)
	return fusionapi.MetricFilter{Name: q.Get("name"), NameRegex: q.Get("metric"), Service: q.Get("service"), Namespace: q.Get("namespace"),
		Pod: q.Get("pod"), Node: q.Get("node"), Cluster: q.Get("cluster"), Categories: cats}
}

func (g *Guard) MetricNames(w http.ResponseWriter, r *http.Request, c *fusionapi.Client, who Caller) {
	tr, err := Range(r, g.Now())
	if err != nil {
		g.Err(w, err)
		return
	}
	limit, err := fusionapi.Limit(r.URL.Query().Get("limit"), 500, 5000)
	if err != nil {
		g.Err(w, err)
		return
	}
	scope, notes, err := g.Scope(r, who)
	if err != nil {
		g.Err(w, err)
		return
	}
	names, truncated, err := c.MetricNames(r.Context(), scope, metricFilter(r.URL.Query()), tr, limit)
	if err != nil {
		g.Err(w, err)
		return
	}
	cat := make(map[string]string, len(names))
	for _, n := range names {
		cat[n] = fusionapi.MetricCategory(n)
	}
	httpkit.WriteJSON(w, 200, metricNamesDoc{Names: fusionapi.OrEmpty(names), Categories: cat, Truncated: truncated, Limit: limit, From: tr.From, To: tr.To,
		Warnings: notes})
}

// MetricCatalogue is GET /metrics/catalogue: every metric family ikhnos knows its telemetry to send, what each metric is and what turns
// it on, with the names that arrive in the range (inside the caller's scope) marked and the others that arrive listed.
func (g *Guard) MetricCatalogue(w http.ResponseWriter, r *http.Request, c *fusionapi.Client, who Caller) {
	tr, err := Range(r, g.Now())
	if err != nil {
		g.Err(w, err)
		return
	}
	limit, err := fusionapi.Limit(r.URL.Query().Get("limit"), 2000, 5000)
	if err != nil {
		g.Err(w, err)
		return
	}
	scope, notes, err := g.Scope(r, who)
	if err != nil {
		g.Err(w, err)
		return
	}
	fams, truncated, err := c.MetricCatalogue(r.Context(), scope, tr, limit)
	if err != nil {
		g.Err(w, err)
		return
	}
	httpkit.WriteJSON(w, 200, metricCatalogueDoc{Families: fams, Truncated: truncated, Limit: limit, From: tr.From, To: tr.To, Warnings: notes})
}

func (g *Guard) MetricSeries(w http.ResponseWriter, r *http.Request, c *fusionapi.Client, who Caller) {
	tr, err := Range(r, g.Now())
	if err != nil {
		g.Err(w, err)
		return
	}
	limit, err := fusionapi.Limit(r.URL.Query().Get("limit"), 200, 2000)
	if err != nil {
		g.Err(w, err)
		return
	}
	scope, notes, err := g.Scope(r, who)
	if err != nil {
		g.Err(w, err)
		return
	}
	series, truncated, err := c.Series(r.Context(), scope, metricFilter(r.URL.Query()), tr, limit)
	if err != nil {
		g.Err(w, err)
		return
	}
	if series == nil {
		series = []map[string]string{}
	}
	httpkit.WriteJSON(w, 200, metricSeriesDoc{Series: series, Truncated: truncated, Limit: limit, From: tr.From, To: tr.To,
		Warnings: notes})
}

func (g *Guard) MetricRange(w http.ResponseWriter, r *http.Request, c *fusionapi.Client, who Caller) {
	q := r.URL.Query()
	tr, err := Range(r, g.Now())
	if err != nil {
		g.Err(w, err)
		return
	}
	limit, err := fusionapi.Limit(q.Get("limit"), 20, 100)
	if err != nil {
		g.Err(w, err)
		return
	}
	req, err := fusionapi.DurationParam(q.Get("step"))
	if err != nil {
		g.Err(w, err)
		return
	}
	step, err := fusionapi.ChooseStep(tr, req, 120)
	if err != nil {
		g.Err(w, err)
		return
	}
	scope, notes, err := g.Scope(r, who)
	if err != nil {
		g.Err(w, err)
		return
	}
	f := metricFilter(q)
	if err := f.NeedSelective(scope); err != nil {
		g.Err(w, err)
		return
	}
	series, truncated, err := c.MetricRange(r.Context(), scope, f, tr, step, limit)
	if err != nil {
		g.Err(w, err)
		return
	}
	if series == nil {
		series = []fusionapi.MetricSeries{}
	}
	httpkit.WriteJSON(w, 200, metricRangeDoc{Series: series, Truncated: truncated, Limit: limit, StepSeconds: step.Seconds(),
		From: tr.From, To: tr.To, Warnings: notes})
}

// MetricRaw is PromQL as written, answered the way Prometheus itself answers.
func (g *Guard) MetricRaw(endpoint string) Handler {
	return func(w http.ResponseWriter, r *http.Request, c *fusionapi.Client, who Caller) {
		a, err := c.RawMetricAnswer(r.Context(), who.Scope, endpoint, r.URL.Query())
		if err != nil {
			g.Err(w, err)
			return
		}
		// Prometheus' own envelope, with what it said about the answer (a limit it hit, a rate taken over a gauge).
		httpkit.WriteJSON(w, 200, struct {
			Status   string          `json:"status"`
			Data     json.RawMessage `json:"data"`
			Warnings []string        `json:"warnings,omitempty"`
			Infos    []string        `json:"infos,omitempty"`
		}{"success", a.Data, a.Warnings, a.Infos})
	}
}
