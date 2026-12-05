import { applyEdit, effective } from './effective'
import type { Application, GroupingAlternative, Model, OverrideMeta, Suggestion } from './types'

const upsert = <T extends { id: string }>(list: T[], item: T): T[] =>
  list.some((x) => x.id === item.id) ? list.map((x) => (x.id === item.id ? item : x)) : [...list, item]

/**
 * A changed copy of a record, the way a person's edit is stored: applyEdit is given the record as it is shown
 * (its overrides on top) with the change, so the overrides it already had stay. Giving it the raw record instead
 * would read every overridden field as "set back to what was detected" and drop those overrides.
 */
const assign = <T extends { source: string; overrides?: Record<string, unknown>; overrideMeta?: Record<string, OverrideMeta> }>(raw: T, change: Partial<T>): T =>
  applyEdit(raw, { ...effective(raw), ...change })

/** The name an application is known by when telling whether two are the same: case and surrounding spaces aside. */
export const appNameKey = (name: string) => name.trim().toLowerCase()

/**
 * Every id a live application answers to - its own, and its aliases - mapped to that application's id. An id that
 * is an application of its own is never taken by another's alias; when two claim the same alias, the smaller id
 * has it, so every browser and the server (workspace.Applications) agree.
 */
export function applicationIndex(apps: Application[]): Map<string, string> {
  const live = apps.filter((a) => !a.deletedAt).sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0))
  const out = new Map<string, string>(live.map((a) => [a.id, a.id]))
  for (const a of live) for (const al of a.aliases ?? []) if (!out.has(al)) out.set(al, a.id)
  return out
}

/**
 * The live application a grouping of this id and name belongs to: the one with that id or alias, or else one
 * already called by that name (the smallest id, if there are several). Undefined when there is none yet.
 *
 * The name matters because one application must never be made twice: accepting "shop" when an application called
 * "shop" exists (made by hand, or accepted from a cluster before discovery asked once per name) adds to it.
 */
export function targetApplication(apps: Application[], app: { id: string; name: string }): Application | undefined {
  const byIndex = applicationIndex(apps).get(app.id)
  const live = apps.filter((a) => !a.deletedAt)
  if (byIndex) return live.find((a) => a.id === byIndex)
  const key = appNameKey(app.name)
  return live.filter((a) => appNameKey(a.name) === key).sort((a, b) => (a.id < b.id ? -1 : 1))[0]
}

/**
 * What accepting a suggestion changes in the model. Pure, so it can be tested and
 * (later) run on the server. Edits to discovered records go through applyEdit, so
 * they land as human overrides and survive rediscovery. A suggestion without an
 * `apply` action is informational: accepting it only records the decision.
 * Accepting the same suggestion twice, or two that overlap, changes nothing the second time.
 */
export function applySuggestion(m: Model, s: Suggestion): Partial<Model> {
  const a = s.apply
  if (!a) return {}
  switch (a.type) {
    case 'add-device':
      return { devices: upsert(m.devices, a.device) }
    case 'add-external':
      return {
        externalEndpoints: upsert(m.externalEndpoints, a.endpoint),
        dependencies: upsert(m.dependencies, a.dependency),
      }
    case 'set-cluster-site':
      return {
        clusters: m.clusters.map((c) => (c.id === a.clusterId ? assign(c, { siteId: a.siteId }) : c)),
      }
    case 'place-cluster': {
      const existing = m.sites.find((x) => x.id === a.site.id)
      return {
        sites: existing ? m.sites : upsert(m.sites, a.site),
        clusters: m.clusters.map((c) => (c.id === a.clusterId ? assign(c, { siteId: a.site.id }) : c)),
      }
    }
    case 'create-application': {
      // The application keeps its discovered provenance; the people who accepted it decide membership,
      // so the services get it as an override that survives rediscovery. Each service is the discovered record
      // of its own cluster and namespace, referenced by its id: nothing is copied, so nothing can be drawn
      // anywhere but where it runs.
      //
      // An application that already answers to this id, or is already called by this name, is the one the
      // services go into - never a second application of the same name. When it has another id (made by hand,
      // or accepted from one cluster while discovery still asked once per cluster), it takes this id as an
      // alias, so services whose labels name the grouping later join it too.
      const target = targetApplication(m.applications, a.application)
      let applications = m.applications
      let appId = a.application.id
      if (target) {
        appId = target.id
        if (target.id !== a.application.id && !(target.aliases ?? []).includes(a.application.id)) {
          applications = m.applications.map((x) => (x.id === target.id ? { ...x, aliases: [...(x.aliases ?? []), a.application.id].sort() } : x))
        }
      } else {
        applications = upsert(m.applications, { ...a.application, deletedAt: undefined })
      }
      return { applications, services: assignApplication(m.services, a.serviceIds, appId) }
    }
    case 'connect-cluster':
      return {} // accepting only records the decision; the Discovery page opens the Connect wizard
    case 'set-service-application':
      return { services: assignApplication(m.services, a.serviceIds, a.applicationId) }
  }
}

/** Put the listed services in the application; one already shown in it is left as it is (same object, same list). */
function assignApplication(services: Model['services'], serviceIds: string[], applicationId: string): Model['services'] {
  const ids = new Set(serviceIds)
  let changed = false
  const out = services.map((w) => {
    if (!ids.has(w.id) || effective(w).applicationId === applicationId) return w
    changed = true
    return assign(w, { applicationId })
  })
  return changed ? out : services
}

/**
 * Other labels this application could have been grouped by instead, gathered from the create-application
 * suggestion(s) that produced it - discovery asks once per application name now, but a workspace can still hold
 * the ones it made per cluster before, and one accepted into this application under another id. Each suggestion's
 * alternatives are frozen at the moment discovery made it, same as the winning label was; a person can
 * regroup onto one of these any time afterwards, not only while the original suggestion is still open, but
 * a label that only appeared on services added since is not offered - accepting the suggestion again (or a
 * fresh one, if membership changes enough to trigger one) would pick that up. Empty for an application
 * nobody ever suggested: made by hand, or grouped by hand from the Services page.
 */
export function groupingAlternativesFor(app: { id: string; name: string; aliases?: string[] }, suggestions: Suggestion[]): GroupingAlternative[] {
  const seen = new Set([app.name.toLowerCase()])
  const ids = new Set([app.id, ...(app.aliases ?? [])])
  const out: GroupingAlternative[] = []
  for (const s of suggestions) {
    // A suggestion whose application was accepted into this one under another id (see applySuggestion) counts too.
    if (s.apply?.type !== 'create-application' || !ids.has(s.apply.application.id)) continue
    for (const alt of s.apply.alternatives ?? []) {
      const key = alt.name.toLowerCase()
      if (seen.has(key)) continue
      seen.add(key)
      out.push(alt)
    }
  }
  return out
}
