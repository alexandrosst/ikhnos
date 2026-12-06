import assert from 'node:assert/strict'
import { test } from 'node:test'
import { metricMatches, shownFamilies, unitWords } from '../src/features/fusion/lib/catalogue'

const m = (name: string, over: object = {}) => ({ name, known: true, arriving: false, ...over })
const fam = (id: string, metrics: ReturnType<typeof m>[], over: object = {}) => ({ id, label: id, category: 'system', description: '', arriving: metrics.filter((x) => x.arriving).length, metrics, ...over })

test('a unit in words', () => {
  assert.equal(unitWords('By'), 'bytes')
  assert.equal(unitWords('s'), 'seconds')
  assert.equal(unitWords('1'), 'ratio')
  assert.equal(unitWords('{cpu}'), 'cpus')
  assert.equal(unitWords('{packets}'), 'packets')
  assert.equal(unitWords(''), '')
  assert.equal(unitWords('mystery'), 'mystery')
})

test('a search matches every word, in the name, the sender’s name or the description', () => {
  const x = m('k8s_pod_memory_working_set_bytes', { otel: 'k8s.pod.memory.working_set', description: 'Pod memory working set' })
  assert.ok(metricMatches(x, 'pod memory'))
  assert.ok(metricMatches(x, 'k8s.pod'))
  assert.ok(!metricMatches(x, 'pod network'))
})

test('the families shown: matching metrics, arriving ones when asked, and how to turn a family on when nothing was asked', () => {
  const fams = [
    fam('host-memory', [m('system_memory_usage_bytes', { arriving: true, description: 'Bytes of memory in use' })], { label: 'Host memory', enable: 'Resource usage' }),
    fam('energy', [], { label: 'Energy', enable: 'Energy' }),
    fam('application', [m('app_requests_total', { arriving: true, known: false })]),
  ]
  assert.deepEqual(shownFamilies(fams, '', false).map((f) => f.id), ['host-memory', 'energy', 'application'])
  assert.deepEqual(shownFamilies(fams, '', true).map((f) => f.id), ['host-memory', 'application'])
  assert.deepEqual(shownFamilies(fams, 'memory', false).map((f) => [f.id, f.metrics.length]), [['host-memory', 1]])
  // a family whose own words match keeps all its metrics
  assert.deepEqual(shownFamilies(fams, 'host', false).map((f) => [f.id, f.metrics.length]), [['host-memory', 1]])
})
