package graph

import (
	"context"
	"fmt"
	"sort"
	"time"

	"ikhnos/internal/store"
)

// AddEvents stores change events for one tenant and returns them with their ids.
func (d *DB) AddEvents(ctx context.Context, org string, evs []store.Event) error {
	return d.addEvents(ctx, org, evs, `CREATE (e:Event {org:$org, id: base + row.i, at: datetime(row.at), kind: row.kind, targetKind: row.targetKind, targetId: row.targetId, name: row.name,
  clusterId: row.clusterId, clusterName: row.clusterName, detail: row.detail, cause: row.cause, severity: row.severity})`)
}

// AddBufferedEvents moves events the inner store kept aside while the graph was away (their ID is the buffer's own row id) into
// the graph, and can be repeated: each is merged on its buffer id and time, so a move whose removal from the buffer failed (a
// shutdown, a busy database) does not put a second copy in the graph when it runs again. The time is part of the key so that a
// control database replaced by a new one, whose ids start again from 1, cannot have a new event taken for an old one.
func (d *DB) AddBufferedEvents(ctx context.Context, org string, evs []store.Event) error {
	return d.addEvents(ctx, org, evs, `MERGE (e:Event {org:$org, bufferId: row.bid, at: datetime(row.at)})
ON CREATE SET e.id = base + row.i, e.kind = row.kind, e.targetKind = row.targetKind, e.targetId = row.targetId, e.name = row.name,
  e.clusterId = row.clusterId, e.clusterName = row.clusterName, e.detail = row.detail, e.cause = row.cause, e.severity = row.severity`)
}

// addEvents writes evs with write, the Cypher that makes one Event of a row: ids are drawn from the tenant's event counter in
// the order of the events' times.
func (d *DB) addEvents(ctx context.Context, org string, evs []store.Event, write string) error {
	if len(evs) == 0 {
		return nil
	}
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].At.Before(evs[j].At) })
	rows := make([]map[string]any, len(evs))
	for i, e := range evs {
		rows[i] = map[string]any{
			"i": i + 1, "bid": e.ID, "at": ts(e.At), "kind": e.Kind, "targetKind": e.TargetKind, "targetId": e.TargetID, "name": e.Name,
			"clusterId": e.ClusterID, "clusterName": e.ClusterName, "detail": e.Detail, "cause": e.Cause, "severity": e.Severity,
		}
	}
	sc := d.C.For(org)
	_, err := d.C.Run(ctx,
		sc.S(`MERGE (t:Tenant {id:$org}) RETURN 1`, nil),
		sc.S(`MERGE (c:Counter {org:$org, name:'event'}) SET c.n = coalesce(c.n, 0) + $k
WITH c.n - $k AS base
UNWIND $rows AS row
`+write, map[string]any{"k": len(rows), "rows": rows}))
	return err
}

// Events lists change events, newest first.
func (d *DB) Events(ctx context.Context, org string, q store.EventQuery) ([]store.Event, error) {
	limit := store.ClampLimit(q.Limit, 200, 2000)
	p := map[string]any{"limit": limit}
	where := ""
	and := func(c string) {
		if where == "" {
			where = " WHERE " + c
		} else {
			where += " AND " + c
		}
	}
	if !q.Since.IsZero() {
		and("e.at >= datetime($since)")
		p["since"] = ts(q.Since)
	}
	if !q.Until.IsZero() {
		and("e.at <= datetime($until)")
		p["until"] = ts(q.Until)
	}
	if q.Kind != "" {
		and("e.kind = $kind")
		p["kind"] = q.Kind
	}
	if q.ClusterID != "" {
		and("e.clusterId = $cluster")
		p["cluster"] = q.ClusterID
	}
	if len(q.ClusterIDs) > 0 {
		and("e.clusterId IN $clusters")
		p["clusters"] = q.ClusterIDs
	}
	if q.TargetID != "" {
		and("e.targetId = $target")
		p["target"] = q.TargetID
	}
	if len(q.TargetIDs) > 0 {
		and("e.targetId IN $ids")
		p["ids"] = q.TargetIDs
	}
	res, err := d.C.Run(ctx, d.C.For(org).S(`MATCH (e:Event {org:$org})`+where+`
RETURN e.id, toString(e.at), e.kind, e.targetKind, e.targetId, e.name, e.clusterId, e.clusterName, e.detail, e.cause, e.severity
ORDER BY e.at DESC, e.id DESC LIMIT $limit`, p))
	if err != nil {
		return nil, err
	}
	out := make([]store.Event, 0, len(res[0].Rows))
	for _, r := range res[0].Rows {
		out = append(out, store.Event{ID: i64(r[0]), At: tm(r[1]), Kind: str(r[2]), TargetKind: store.EventTarget(str(r[3])), TargetID: str(r[4]), Name: str(r[5]),
			ClusterID: str(r[6]), ClusterName: str(r[7]), Detail: str(r[8]), Cause: str(r[9]), Severity: store.EventSeverity(str(r[10]))})
	}
	return out, nil
}

// PruneEvents drops events older than `before` and, when keepNewest is positive, all but the newest keepNewest.
// keepNewest <= 0 means no count-based cap: only age matters. Two statements, each on one indexed property
// (event_at, event_key): one that tests both with an OR cannot use either index and scans every event.
func (d *DB) PruneEvents(ctx context.Context, org string, before time.Time, keepNewest int) error {
	sc := d.C.For(org)
	drop := func(match string, p map[string]any) error {
		for {
			r, err := d.C.Run(ctx, sc.S(match+` WITH e LIMIT 2000 DETACH DELETE e RETURN count(*)`, p))
			if err != nil {
				return err
			}
			if len(r[0].Rows) == 0 || i64(r[0].Rows[0][0]) < 2000 {
				return nil
			}
		}
	}
	if err := drop(`MATCH (e:Event {org:$org}) WHERE e.at < datetime($before)`, map[string]any{"before": ts(before)}); err != nil || keepNewest <= 0 {
		return err
	}
	c, err := d.C.Run(ctx, sc.S(`MATCH (c:Counter {org:$org, name:'event'}) RETURN c.n`, nil))
	if err != nil || len(c[0].Rows) == 0 {
		return err
	}
	return drop(`MATCH (e:Event {org:$org}) WHERE e.id <= $cut`, map[string]any{"cut": i64(c[0].Rows[0][0]) - int64(keepNewest)})
}

// ---- who did what ----

// AuditRow is one recorded action.
type AuditRow struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	TargetKind string    `json:"targetKind,omitempty"`
	TargetID   string    `json:"targetId,omitempty"`
	Detail     string    `json:"detail,omitempty"`
}

// AuditQuery narrows a search of the audit trail. Zero values mean no filter.
type AuditQuery struct {
	Actor, Action, TargetID string
	Since, Until            time.Time
	Limit                   int
}

// serverOrg holds the server's own audit (actions taken outside any organisation). No tenant can read it.
const serverOrg = "_server"

// AddAudit projects audit rows into the graph (idempotent by id).
func (d *DB) AddAudit(ctx context.Context, rows []store.AuditEvent) error {
	byOrg := map[string][]map[string]any{}
	for _, a := range rows {
		org := a.OrgID
		if org == "" {
			org = serverOrg
		}
		actor := a.Actor
		if actor == "" {
			actor = "system"
		}
		byOrg[org] = append(byOrg[org], map[string]any{"id": a.ID, "at": ts(a.At), "actor": actor, "action": a.Action, "targetKind": a.TargetKind, "targetId": a.TargetID, "detail": a.Detail})
	}
	var stmts []Stmt
	for org, rs := range byOrg {
		sc := d.C.For(org)
		stmts = append(stmts, sc.S(`UNWIND $rows AS row
MERGE (a:Actor {org:$org, name:row.actor})
MERGE (e:Audit {org:$org, id:row.id})
SET e.at = datetime(row.at), e.action = row.action, e.targetKind = row.targetKind, e.targetId = row.targetId, e.detail = row.detail
MERGE (e)-[:BY]->(a)`, map[string]any{"rows": rs}))
	}
	_, err := d.C.Run(ctx, stmts...)
	return err
}

// Audit searches one tenant's trail, newest first.
func (d *DB) Audit(ctx context.Context, org string, q AuditQuery) ([]AuditRow, error) {
	limit := store.ClampLimit(q.Limit, 200, 1000)
	p := map[string]any{"limit": limit}
	where := ""
	and := func(c string) {
		if where == "" {
			where = " WHERE " + c
		} else {
			where += " AND " + c
		}
	}
	if q.Actor != "" {
		and("a.name = $actor")
		p["actor"] = q.Actor
	}
	if q.Action != "" {
		and("e.action STARTS WITH $action")
		p["action"] = q.Action
	}
	if q.TargetID != "" {
		and("e.targetId = $target")
		p["target"] = q.TargetID
	}
	if !q.Since.IsZero() {
		and("e.at >= datetime($since)")
		p["since"] = ts(q.Since)
	}
	if !q.Until.IsZero() {
		and("e.at <= datetime($until)")
		p["until"] = ts(q.Until)
	}
	res, err := d.C.Run(ctx, d.C.For(org).S(`MATCH (e:Audit {org:$org})-[:BY]->(a:Actor {org:$org})`+where+`
RETURN e.id, toString(e.at), a.name, e.action, e.targetKind, e.targetId, e.detail ORDER BY e.at DESC, e.id DESC LIMIT $limit`, p))
	if err != nil {
		return nil, err
	}
	out := make([]AuditRow, 0, len(res[0].Rows))
	for _, r := range res[0].Rows {
		out = append(out, AuditRow{ID: i64(r[0]), At: tm(r[1]), Actor: str(r[2]), Action: str(r[3]), TargetKind: str(r[4]), TargetID: str(r[5]), Detail: str(r[6])})
	}
	return out, nil
}

var _ = fmt.Sprint
