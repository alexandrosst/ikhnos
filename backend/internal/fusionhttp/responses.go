package fusionhttp

import (
	"time"

	"ikhnos/internal/fusion"
	"ikhnos/internal/fusionapi"
)

// The answers of the data API that were maps at the handler. The fields are in the alphabetical order of their JSON names, which is the
// order a map was encoded in: the bytes on the wire are the ones they were before. From and To are the window the answer covers.

// logsDoc answers the log search: the lines found, and whether there were more than Limit.
type logsDoc struct {
	// Clusters are the clusters the lines come from, each by its id and with the name ikhnos knows it by, so a line need not
	// carry the name itself. Absent when the server does not know the names.
	Clusters  []fusionapi.ClusterName `json:"clusters,omitempty"`
	Entries   []fusionapi.LogEntry    `json:"entries"`
	From      time.Time               `json:"from"`
	Limit     int                     `json:"limit"`
	To        time.Time               `json:"to"`
	Truncated bool                    `json:"truncated"`
	// Warnings say what the reader of the answer must know about how it was read (see Guard.Scope).
	Warnings []string `json:"warnings,omitempty"`
}

// metricNamesDoc answers the list of metric names, with the category each belongs to.
type metricNamesDoc struct {
	Categories map[string]string `json:"categories"`
	From       time.Time         `json:"from"`
	Limit      int               `json:"limit"`
	Names      []string          `json:"names"`
	To         time.Time         `json:"to"`
	Truncated  bool              `json:"truncated"`
	Warnings   []string          `json:"warnings,omitempty"`
}

// metricCatalogueDoc answers the metric catalogue: the families, each with its metrics, those arriving in the range marked.
type metricCatalogueDoc struct {
	Families  []fusionapi.CatalogueFamily `json:"families"`
	From      time.Time                   `json:"from"`
	Limit     int                         `json:"limit"`
	To        time.Time                   `json:"to"`
	Truncated bool                        `json:"truncated"`
	Warnings  []string                    `json:"warnings,omitempty"`
}

// metricSeriesDoc answers the list of series (each the labels that tell it apart).
type metricSeriesDoc struct {
	From      time.Time           `json:"from"`
	Limit     int                 `json:"limit"`
	Series    []map[string]string `json:"series"`
	To        time.Time           `json:"to"`
	Truncated bool                `json:"truncated"`
	Warnings  []string            `json:"warnings,omitempty"`
}

// metricRangeDoc answers a metric read over time, at a step of StepSeconds.
type metricRangeDoc struct {
	From        time.Time                `json:"from"`
	Limit       int                      `json:"limit"`
	Series      []fusionapi.MetricSeries `json:"series"`
	StepSeconds float64                  `json:"stepSeconds"`
	To          time.Time                `json:"to"`
	Truncated   bool                     `json:"truncated"`
	Warnings    []string                 `json:"warnings,omitempty"`
}

// callerAccessDoc says what the caller is and may read, as the status answer tells it back.
type callerAccessDoc struct {
	// Applications are the ikhnos applications a token is limited to, each by id with its name now, or marked gone when it
	// no longer exists (it then gives the token nothing). Absent for a caller that is not limited to applications.
	Applications []fusion.TokenApplication `json:"applications,omitempty"`
	Clusters     []string                  `json:"clusters"`
	ExpiresAt    string                    `json:"expiresAt,omitempty"`
	Kind         string                    `json:"kind"`
	Name         string                    `json:"name"`
	Namespaces   []string                  `json:"namespaces"`
	// Notes say in words what limits the caller beyond its lists: for a token limited to applications, which of them give it
	// nothing and why, why it sees nothing when none does, and why it may send no query of its own. Absent when there is
	// nothing to say.
	Notes []string `json:"notes,omitempty"`
	// PromQL says the caller may send PromQL of its own (it reads metrics): read as written when it is not limited, with its
	// limits on every selector when it is limited to namespaces or clusters. Never for a token limited to applications.
	PromQL     bool               `json:"promql"`
	RawQueries bool               `json:"rawQueries"`
	Signals    []fusionapi.Signal `json:"signals"`
}

// statusDoc answers the data API's status: how FUSION is, and what the caller may read of it.
type statusDoc struct {
	Access callerAccessDoc     `json:"access"`
	Fusion fusion.FusionStatus `json:"fusion"`
	// Organisation is the organisation FUSION belongs to: the id its telemetry carries (ikhnos_org_id) and its name in ikhnos.
	Organisation *fusionapi.OrgName `json:"organisation,omitempty"`
}

// applicationsDoc answers the list of applications, with which stores could be read (Sources) and what went wrong in part (Warnings).
type applicationsDoc struct {
	Applications []fusionapi.AppView `json:"applications"`
	From         time.Time           `json:"from"`
	Sources      map[string]string   `json:"sources"`
	To           time.Time           `json:"to"`
	Warnings     []string            `json:"warnings"`
}

// serviceDoc is one service that has telemetry, with the ikhnos applications it is in.
type serviceDoc struct {
	fusionapi.Application
	Applications []string `json:"applications"`
	// RunsIn is where ikhnos knows services of this name running now (by their name, or an app label telemetry uses as
	// service.name): each namespace and cluster, with the workload's kind. A place where no pod of it runs is left out.
	// Empty for a name ikhnos knows no service by (an exporter, a service outside the clusters), or when the topology
	// cannot be read now.
	RunsIn []servicePlaceDoc `json:"runsIn"`
}

// servicePlaceDoc is one place a service runs, as ikhnos' topology has it.
type servicePlaceDoc struct {
	Cluster   string `json:"cluster,omitempty"`
	ID        string `json:"id"`
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// servicesDoc answers the list of services that have telemetry.
type servicesDoc struct {
	From     time.Time         `json:"from"`
	Services []serviceDoc      `json:"services"`
	Sources  map[string]string `json:"sources"`
	To       time.Time         `json:"to"`
	Warnings []string          `json:"warnings"`
}

// tracesDoc answers a trace search. A fused search (fused=true) adds Results and Summary, read in full for each hit; asked to stream, the
// same document, as Type "traces" without them, is the first line, and the results follow a line each. Results is absent unless the search
// was fused (an empty list is a fused search that found nothing).
type tracesDoc struct {
	From      time.Time                `json:"from"`
	Limit     int                      `json:"limit"`
	Results   []fusionapi.BulkItem     `json:"results,omitzero"`
	Summary   *fusionapi.BulkSummary   `json:"summary,omitempty"`
	To        time.Time                `json:"to"`
	Traces    []fusionapi.TraceSummary `json:"traces"`
	Truncated bool                     `json:"truncated"`
	Type      string                   `json:"type,omitempty"`
	// Warnings say what the reader of the search must know about how it was read (see Guard.Scope).
	Warnings []string `json:"warnings,omitempty"`
}

// traceBatchDoc answers a batch read of traces: what each id gave, and the count of those that worked.
type traceBatchDoc struct {
	Results []fusionapi.BulkItem  `json:"results"`
	Summary fusionapi.BulkSummary `json:"summary"`
}
