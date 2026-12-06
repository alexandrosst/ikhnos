import assert from 'node:assert/strict'
import { test } from 'node:test'
import { isRunning, notRunningCount, notRunningText, shownServices, withoutNotRunning } from '../src/lib/running'
import type { Dependency, ExternalEndpoint, Service } from '../src/lib/types'
import shared from './running_cases.json'

// The server reads the same cases (backend/internal/model/running_test.go), so the page and the server agree on them.
test('isRunning agrees with the shared cases', () => {
  assert.ok(shared.cases.length >= 5)
  for (const c of shared.cases) assert.equal(isRunning(c.service as unknown as Service), c.running, c.name)
})

const svc = (id: string, over: Partial<Service> = {}) =>
  ({ id, name: id, clusterId: 'c1', namespace: 'ns', kind: 'Deployment', replicas: 1, readyReplicas: 1, nodeIds: ['n1'], ...over }) as Service
const dep = (id: string, from: string, to: string, toKind: Dependency['toKind'] = 'service') => ({ id, from, fromKind: 'service', to, toKind }) as Dependency
const ext = (id: string) => ({ id, host: id }) as ExternalEndpoint

test('withoutNotRunning drops the service, every line to or from it, and an endpoint only it reached', () => {
  const m = {
    services: [svc('web'), svc('off', { replicas: 0, readyReplicas: 0, nodeIds: [] }), svc('api')],
    dependencies: [dep('d1', 'web', 'api'), dep('d2', 'web', 'off'), dep('d3', 'off', 'x-only', 'external'), dep('d4', 'off', 'x-shared', 'external'), dep('d5', 'api', 'x-shared', 'external')],
    externalEndpoints: [ext('x-only'), ext('x-shared'), ext('x-alone')],
  }
  const out = withoutNotRunning(m)
  assert.deepEqual(out.services.map((s) => s.id), ['web', 'api'])
  assert.deepEqual(out.dependencies.map((d) => d.id), ['d1', 'd5'])
  // x-alone had no line at all before: hiding a service does not decide its fate.
  assert.deepEqual(out.externalEndpoints.map((e) => e.id), ['x-shared', 'x-alone'])
})

test('withoutNotRunning gives back the same model when everything runs', () => {
  const m = { services: [svc('web')], dependencies: [], externalEndpoints: [] }
  assert.equal(withoutNotRunning(m), m)
})

test('shownServices, the count and the sentence', () => {
  const list = [svc('web'), svc('gpu', { readyReplicas: 0, nodeIds: [], pods: [] })]
  assert.deepEqual(shownServices(list).map((s) => s.id), ['web'])
  // Once its pod exists it is shown, with nothing to switch on.
  const scheduled = [list[0], { ...list[1], pods: [{ name: 'gpu-x', nodeId: '', phase: 'Pending', ready: false }] }] as Service[]
  assert.deepEqual(shownServices(scheduled).map((s) => s.id), ['web', 'gpu'])
  assert.equal(notRunningCount(list), 1)
  assert.equal(notRunningText(list[1]), 'No pod of it runs in this cluster (0/1 ready).')
  assert.match(notRunningText(svc('z', { replicas: 0, readyReplicas: 0 })), /scaled to zero/)
})
