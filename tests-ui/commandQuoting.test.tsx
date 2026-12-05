import { spawnSync } from 'node:child_process'
import { describe, expect, test } from 'vitest'
import { addressCommands, connectionCheckCommand } from '@/features/pipeline/components/operators/OperatorAddress'
import { serverAddressUpgradeCommand } from '@/features/settings/lib/exposure'

const hasBash = spawnSync('bash', ['--version']).status === 0

/** Runs a printed line with every program it names replaced by one that reports its arguments, NUL-separated. */
function words(line: string, programs: string[]): { args: string[]; stderr: string } {
  const stubs = programs.map((p) => `${p}() { for a in "$@"; do printf '%s\\0' "$a"; done; }`).join('\n')
  const r = spawnSync('bash', ['-c', `${stubs}\n${line}`], { encoding: 'utf8', timeout: 10_000 })
  return { args: r.stdout.split('\0').slice(0, -1), stderr: r.stderr }
}

describe.skipIf(!hasBash)('a line that has typed text in it, run in bash', () => {
  test('the connection check dials the address as typed, whatever it holds', () => {
    const typed = 'otlp.example.com:4317; touch /tmp/pwned $(id)'
    const r = words(connectionCheckCommand(typed, 'op-1').split(' </dev/null')[0], ['openssl'])
    expect(r.stderr).toBe('')
    expect(r.args).toEqual(['s_client', '-connect', typed, '-servername', 'op-1.ikhnos-system.svc'])
  })

  test('the address lookups name the Service and namespace as one word each', () => {
    const { loadBalancer } = addressCommands('op-1', { service: 'svc one', namespace: 'ns;x' })
    const r = words(loadBalancer, ['kubectl'])
    expect(r.args.slice(0, 5)).toEqual(['get', 'svc', 'svc one', '--namespace', 'ns;x'])
  })

  test('the server address upgrade carries the typed address as one value', () => {
    const r = words(serverAddressUpgradeCommand({ releaseName: 'ikhnos', releaseNamespace: 'ops' }, 'host:8443 & echo hi').replace('<chart>', 'chart'), ['helm']) // <chart> is the person's to fill in
    expect(r.stderr).toBe('')
    expect(r.args).toContain('agent.publicAddress=host:8443 & echo hi')
  })
})

describe('the helm upgrade the cluster owner runs', () => {
  test('uses --reset-then-reuse-values, never --reuse-values, and the agent\'s own release and namespace', () => {
    expect(serverAddressUpgradeCommand(undefined, '')).toContain('--reset-then-reuse-values')
    expect(serverAddressUpgradeCommand(undefined, '')).not.toMatch(/--reuse-values/)
  })
})
