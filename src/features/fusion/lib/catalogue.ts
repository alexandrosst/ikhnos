import type { FusionCatalogueFamily, FusionCatalogueMetric } from '@/lib/api'

/** A sender's unit (UCUM, as OpenTelemetry writes it) in words: By is bytes, s seconds, 1 a ratio, {cpu} cpus. Empty when there is none. */
export function unitWords(unit: string | undefined): string {
  if (!unit) return ''
  const named: Record<string, string> = { By: 'bytes', s: 'seconds', ms: 'milliseconds', us: 'microseconds', ns: 'nanoseconds', Hz: 'hertz', '1': 'ratio', '%': 'percent', J: 'joules', W: 'watts', bit: 'bits', 'By/s': 'bytes a second', 'bit/s': 'bits a second', Cel: '°C' }
  if (named[unit]) return named[unit]
  const braces = /^\{(.+)\}$/.exec(unit)
  if (braces) return braces[1].endsWith('s') ? braces[1] : `${braces[1]}s`
  return unit
}

/** Whether a metric matches what was typed: every word of it in the name, the sender's name or the description, case ignored. */
export function metricMatches(m: FusionCatalogueMetric, query: string): boolean {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean)
  if (words.length === 0) return true
  const text = `${m.name} ${m.otel ?? ''} ${m.description ?? ''}`.toLowerCase()
  return words.every((w) => text.includes(w))
}

/**
 * The families to show and, in each, the metrics: those that match the search (a family whose own label or description matches keeps all
 * its metrics), and only those arriving when asked. A family with nothing left is left out, unless nothing was asked for and it says how
 * to turn it on.
 */
export function shownFamilies(families: FusionCatalogueFamily[], query: string, onlyArriving: boolean): FusionCatalogueFamily[] {
  const q = query.trim()
  const out: FusionCatalogueFamily[] = []
  for (const f of families) {
    const familyMatches = q !== '' && `${f.label} ${f.description}`.toLowerCase().includes(q.toLowerCase())
    const metrics = f.metrics.filter((m) => (!onlyArriving || m.arriving) && (familyMatches || metricMatches(m, q)))
    if (metrics.length > 0 || (q === '' && !onlyArriving && f.enable)) out.push({ ...f, metrics })
  }
  return out
}
