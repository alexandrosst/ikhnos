import clsx from 'clsx'
import { Check, CheckCircle2, ChevronRight, Globe, Network } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { CopyCommand } from '@/components/ui/CopyCommand'
import { Button, ErrorBanner, ICON_MD, ICON_SM, InfoTip, Input, Modal, Radio, SectionLabel, Select, Waiting, WizardSteps } from '@/components/ui/primitives'
import { api, ApiError, type FusionStatus } from '@/lib/api'
import type { AddressCandidates, RegionalOperator } from '@/lib/types'
import { candidateSub, useAddressCandidates, visibleHints } from '@/features/pipeline/lib/useAddressCandidates'
import { useAddressTests } from '@/features/pipeline/lib/useAddressTests'
import { initialAddress, testersOf } from '@/features/pipeline/lib/reachFusion'
import { TestResult } from '@/features/pipeline/components/telemetry/SenderAddress'
import { useServer } from '@/store/server'
import { useTopology } from '@/store/topology'
import { connectionCheckCommand, withDefaultPort } from './OperatorAddress'
import ServerClusterCard from './ServerClusterCard'

/** How the gateway's Service is opened to other clusters: what the server sets it to (PUT .../fusion/exposure). */
export type GatewayType = 'NodePort' | 'LoadBalancer'

const OPEN = (t: string | undefined): t is GatewayType => t === 'NodePort' || t === 'LoadBalancer'

const STEPS = ['Open the port', 'Pick the address', 'Ready']

/** A small label saying what an option asks for; `warn` for the one that needs something the cluster may not have. The connect
 *  wizard's own, in the same place. */
function Tag({ children, warn }: { children: ReactNode; warn?: boolean }) {
  return <span className={`rounded border px-1.5 py-px text-[11px] font-normal ${warn ? 'border-warn/40 text-warn' : 'border-nb-800 text-nb-500'}`}>{children}</span>
}

/** Folded away until asked for: the by-hand route and the check, which most people never need. */
function Fold({ title, open, onToggle, children, testId }: { title: string; open?: boolean; onToggle?: (open: boolean) => void; children: ReactNode; testId: string }) {
  return (
    <details className="group/fold" open={open} onToggle={(e) => onToggle?.((e.currentTarget as HTMLDetailsElement).open)} data-testid={testId}>
      <summary className="flex cursor-pointer select-none items-center gap-1 text-xs text-nb-500 marker:content-none hover:text-nb-300">
        <ChevronRight size={ICON_SM} className="shrink-0 transition-transform group-open/fold:rotate-90" aria-hidden />
        {title}
      </summary>
      <div className="mt-2 space-y-2 rounded-md border border-nb-850 bg-nb-950/60 px-3 py-2.5 text-xs leading-relaxed text-nb-500">{children}</div>
    </details>
  )
}

const CHOICES: { type: GatewayType; icon: ReactNode; title: string; tags: ReactNode; caption: string; why: string }[] = [
  {
    type: 'NodePort',
    icon: <Network size={22} />,
    title: 'Node port',
    tags: <Tag>Recommended</Tag>,
    caption: 'Works on any cluster. Other clusters dial any node of this one on a single port, over its LAN, mesh or public address.',
    why: 'Kubernetes opens one port (30000-32767) on every node of this cluster and forwards it to the gateway. Each node then has an address other clusters may reach: the next step lists them, mesh ones included, so you pick the one the other clusters can dial.',
  },
  {
    type: 'LoadBalancer',
    icon: <Globe size={22} />,
    title: 'Load balancer',
    tags: <Tag warn>needs a provider</Tag>,
    caption: 'Gets one address of its own that stays put when a node goes away. Needs a load balancer provider in this cluster.',
    why: 'A cloud, MetalLB or kube-vip gives the Service an address of its own on port 4317. Without one of them the Service waits for an address that never comes: pick Node port then.',
  },
]

/** The two ways to open it, as the connect wizard's cards: side by side, the chosen one ringed with a check. */
function GatewayChoice({ value, current, onChange }: { value: GatewayType; current?: string; onChange: (t: GatewayType) => void }) {
  return (
    <div className="grid gap-3 sm:grid-cols-2" role="radiogroup" aria-label="How other clusters reach FUSION" data-testid="reach-fusion-type">
      {CHOICES.map((c) => {
        const on = value === c.type
        return (
          <button
            key={c.type}
            type="button"
            role="radio"
            aria-checked={on}
            onClick={() => onChange(c.type)}
            className={clsx(
              'relative flex flex-col items-start gap-2.5 rounded-xl border p-4 text-left transition-all hover:-translate-y-0.5 hover:shadow-lg hover:shadow-black/20',
              on ? 'border-accent bg-accent-soft ring-1 ring-accent/40' : 'border-nb-850 bg-nb-925 hover:border-nb-800 hover:bg-nb-930',
            )}
            data-testid={`reach-fusion-type-${c.type}`}
          >
            {on && (
              <span className="absolute right-3 top-3 flex size-5 items-center justify-center rounded-full bg-accent text-nb-950" aria-hidden>
                <Check size={ICON_MD} strokeWidth={3} />
              </span>
            )}
            <span className={on ? 'text-accent' : 'text-nb-500'} aria-hidden>{c.icon}</span>
            <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm font-medium text-nb-300">
              {c.title} {c.tags}
              {current === c.type && <span className="rounded-full bg-ok/10 px-2 py-px text-[11px] font-medium text-ok">Open now</span>}
            </span>
            <span className="text-sm leading-snug text-nb-400">
              {c.caption}
              <InfoTip>{c.why}</InfoTip>
            </span>
          </button>
        )
      })}
    </div>
  )
}

/** What the Service is doing right now, in one line above the addresses. */
function GatewayLine({ type, found }: { type?: string; found: AddressCandidates | null }) {
  const nodePort = found?.candidates.find((x) => x.kind === 'node-port')?.address.split(':').pop()
  const lb = found?.candidates.find((x) => x.kind === 'load-balancer')
  if (type === 'LoadBalancer' && !lb) {
    return (
      <Waiting testId="reach-fusion-lb-waiting">
        Waiting for the cluster&apos;s load balancer to give the gateway an address. Usually a minute or two; with no load balancer provider in this cluster it never comes, so go back and pick Node port.
      </Waiting>
    )
  }
  if (type === 'NodePort') {
    return <p className="text-sm text-nb-400" data-testid="reach-fusion-open">Open on {nodePort ? <>node port <span className="font-mono text-nb-300">{nodePort}</span></> : 'a node port'} on every node{found?.hostClusterName ? ` of ${found.hostClusterName}` : ''}. Pick the address the other clusters can reach.</p>
  }
  if (type === 'LoadBalancer') {
    return <p className="text-sm text-nb-400" data-testid="reach-fusion-open">The load balancer gave it <span className="font-mono text-nb-300">{lb?.address}</span>. Use it, or a DNS name you put in front of it.</p>
  }
  return <p className="text-sm text-nb-400" data-testid="reach-fusion-open">Pick the address the other clusters can reach.</p>
}

/** Where other clusters dial: one of the addresses found, or one of the person's own. Picking only fills in the choice; nothing is saved
 *  until "Use this address". What is chosen before the person picks is the wizard's to say (see initialAddress); with several addresses
 *  and nothing to tell them apart, nothing is. `result` is what a test from another cluster found for an address, if one was made. */
function AddressPick({ operatorId, found, value, onChange, onRefresh, result, before }: { operatorId: string; found: AddressCandidates | null; value: string; onChange: (a: string) => void; onRefresh: () => void; result: (address: string) => ReactNode; /** Shown above the list: the test from another cluster. */ before?: ReactNode }) {
  const [mode, setMode] = useState<'auto' | 'list' | 'other'>('auto')
  const discovered = (found?.candidates ?? []).filter((x) => x.kind !== 'recorded')
  const onList = discovered.some((x) => x.address === withDefaultPort(value))
  const otherOn = mode === 'other' || (mode === 'auto' && (discovered.length === 0 || (!onList && value !== '')))
  const sc = found?.serverCluster
  const needsCluster = !!sc && sc.state !== 'known'
  const row = (key: string, checked: boolean, pick: () => void, main: ReactNode, sub: ReactNode, testId: string, tested?: ReactNode) => (
    <li key={key} className="rounded-lg border border-nb-850 bg-nb-925 px-3 py-2.5 text-sm has-[:checked]:border-accent/60 has-[:checked]:bg-accent-soft" data-testid={testId}>
      <label className="flex cursor-pointer items-start gap-2.5">
        <Radio name="reach-fusion-address" className="mt-0.5" checked={checked} onChange={pick} />
        <span className="min-w-0 flex-1">
          <span className="block truncate">{main}</span>
          <span className="block text-xs text-nb-500">{sub}</span>
          {tested && <span className="mt-0.5 block text-xs">{tested}</span>}
        </span>
      </label>
    </li>
  )
  return (
    <section className="space-y-2" data-testid="reach-fusion-addresses">
      <SectionLabel className="flex items-center gap-2">
        Addresses found{found?.hostClusterName ? ` in ${found.hostClusterName}` : ''}
        {sc?.state === 'known' && <span className="rounded-full bg-ok/10 px-2 py-px text-[11px] font-medium normal-case tracking-normal text-ok" data-testid="reach-fusion-server-cluster-pill">Where the server runs</span>}
      </SectionLabel>
      {needsCluster && found && <ServerClusterCard found={found} operatorId={operatorId} onChanged={onRefresh} testId="reach-fusion-server-cluster" />}
      {before}
      {discovered.length > 1 && !otherOn && !onList && (
        <p className="text-xs leading-relaxed text-nb-400" data-testid="reach-fusion-pick-note">
          Pick the one every sending cluster can reach: a mesh address if they are all on that mesh, a public one otherwise. A private address works only from the same network.
        </p>
      )}
      <ul className="space-y-1.5">
        {discovered.map((x) =>
          row(x.id, !otherOn && x.address === withDefaultPort(value), () => { setMode('list'); onChange(x.address) }, <span className="font-mono text-nb-100">{x.address}</span>, `${candidateSub(x)}${x.recorded ? ' · In use' : ''}`, 'reach-fusion-candidate', result(x.address)),
        )}
        {row('other', otherOn, () => { setMode('other'); if (onList) onChange('') }, <span className="text-nb-300">Another address</span>, 'A DNS name, your own load balancer or a mesh name, as host:port (4317 when the port is left out).', 'reach-fusion-other')}
      </ul>
      {otherOn && (
        <Input value={value} onChange={(e) => { setMode('other'); onChange(e.target.value) }} placeholder="otlp.example.com:4317" spellCheck={false} className="font-mono" aria-label="Another address" data-testid="reach-fusion-other-input" />
      )}
      {otherOn && value && <p className="text-xs" data-testid="reach-fusion-other-result">{result(withDefaultPort(value))}</p>}
      {sc?.state === 'known' && found && <ServerClusterCard found={found} operatorId={operatorId} onChanged={onRefresh} testId="reach-fusion-server-cluster" />}
      {visibleHints(found).map((h) => <p key={h} className="text-xs leading-relaxed text-nb-500" data-testid="reach-fusion-hint">{h}</p>)}
    </section>
  )
}

/** At most this many addresses are tried at once (the server's own bound, connectivity.MaxAddressTests). */
const MAX_TESTED = 6

/**
 * Letting other clusters send to FUSION, as the connect wizard does it: open the gateway (the server changes its Service and keeps the
 * choice across upgrades), pick where the other clusters dial from the addresses it finds, done. Opened from the hint on FUSION's page and
 * from "Reachable at…" on the central operator. Where this server cannot change the Service (an older Role), the first step is the kubectl
 * command instead, and the rest is the same.
 */
export default function ReachFusionWizard({ operator, central, onClose, onDone }: { operator: RegionalOperator; central?: FusionStatus['central']; onClose: () => void; /** Something was saved: read the operators and FUSION again. */ onDone: () => void }) {
  const conn = useServer((s) => s.conn)
  const [refresh, setRefresh] = useState(0)
  const found = useAddressCandidates(operator.id, refresh)
  // What the Service is now: the server's answer to the last change, else what FUSION's status said when this opened.
  const [type, setType] = useState<string | undefined>(central?.serviceType)
  const [step, setStep] = useState(() => (OPEN(central?.serviceType) || central?.exposed ? 1 : 0))
  const [choice, setChoice] = useState<GatewayType>(central?.serviceType === 'LoadBalancer' ? 'LoadBalancer' : 'NodePort')
  const canExpose = central?.canExpose !== false
  const [byHand, setByHand] = useState(!canExpose)
  // null until the person picks or types: initialAddress is chosen meanwhile.
  const [address, setAddress] = useState<string | null>(null)
  const [saved, setSaved] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  // The other clusters, to try the addresses from: where the gateway answers from matters, not where this server sits.
  const rawAgents = useServer((s) => s.state?.agents)
  const { agents, clusters } = useTopology()
  const serverCluster = found?.serverCluster?.clusterId || found?.hostClusterId
  const testers = testersOf(agents, rawAgents, (id) => clusters.find((c) => c.id === id)?.name, serverCluster)
  const [testFrom, setTestFrom] = useState('')
  // The cluster chosen stays chosen: what is known of its agent is read again with every poll, and a reading that briefly lacks it must
  // not switch the tests to another cluster (which clears what was found).
  const from = (testFrom ? testers.find((x) => x.agentId === testFrom) : undefined) ?? testers.find((x) => x.canTest)
  const [asked, setAsked] = useState(0)
  const tests = useAddressTests(step === 1 ? from?.agentId : undefined)
  const discovered = (found?.candidates ?? []).filter((x) => x.kind !== 'recorded')
  const reached = (a: string) => tests.tests[withDefaultPort(a)]?.state === 'reachable'
  const shown = address ?? initialAddress(operator.address, discovered, reached)
  const chosen = withDefaultPort(shown)
  const result = (a: string) => {
    const t = a && from ? tests.tests[withDefaultPort(a)] : undefined
    return t ? <TestResult test={t} from={from!.cluster} testId="reach-fusion-result" /> : null
  }
  // Every address found, and the one chosen when it is not among them (typed, or recorded earlier and not found now).
  const toTest = [...discovered.map((x) => x.address), ...(chosen && !discovered.some((x) => x.address === chosen) ? [chosen] : [])].slice(0, MAX_TESTED)
  const results = toTest.map((a) => tests.tests[withDefaultPort(a)]).filter((t) => t !== undefined)
  const waiting = results.some((t) => t.state === 'pending' && !t.timedOut)
  const status = !from
    ? ''
    : toTest.length === 0
      ? 'There is no address to test yet: none was found, and none is typed below.'
      : tests.busy
        ? `Asking ${from.cluster}…`
        : waiting
          ? `${from.cluster} is trying ${results.length === 1 ? 'the address' : `the ${results.length} addresses`}. Its agent starts within a few seconds; each result appears under its address.`
          : results.length > 0
            ? `${from.cluster} reached ${results.filter((t) => t.state === 'reachable').length} of ${results.length}.`
            : asked > 0 && !tests.error
              ? `${from.cluster} has not answered yet.`
              : ''
  const runTests = () => {
    if (from) setTestFrom(from.agentId)
    setAsked((n) => n + 1)
    void tests.start(toTest)
  }
  const off = testers.filter((x) => !x.canTest).map((x) => x.cluster)
  const testBar = testers.length > 0 && (
    <div className="space-y-1.5 rounded-lg border border-nb-850 bg-nb-925 px-3 py-2.5" data-testid="reach-fusion-test">
      {from ? (
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm text-nb-400">Test from</span>
          <div className="min-w-40">
            <Select value={from.agentId} onChange={(e) => setTestFrom(e.target.value)} aria-label="Test from" data-testid="reach-fusion-test-from">
              {testers.filter((x) => x.canTest).map((x) => <option key={x.agentId} value={x.agentId}>{x.cluster}</option>)}
            </Select>
          </div>
          <Button size="sm" onClick={runTests} disabled={tests.busy || toTest.length === 0} data-testid="reach-fusion-test-start">
            {tests.busy ? 'Starting…' : 'Test the addresses'}
          </Button>
        </div>
      ) : null}
      <p className="text-xs leading-relaxed text-nb-500">
        {from
          ? `The agent in ${from.cluster} opens a connection to each address and closes it: an address that answers from there is one that cluster can reach.`
          : 'An agent in another cluster can try each address before you choose, with its connection timing.'}
        {off.length > 0 && <> Connection timing is off in {off.join(', ')}: turn on <span className="text-nb-400">Round-trip times</span> in that cluster&apos;s install to test from there.</>}
      </p>
      {status && <p className="text-xs text-nb-300" role="status" data-testid="reach-fusion-test-status">{status}</p>}
      {tests.error && <p className="text-xs text-bad" role="alert" data-testid="reach-fusion-test-error">{tests.error}</p>}
    </div>
  )

  const openGateway = async () => {
    const c = conn()
    if (!c || busy) return
    if (choice === type || !canExpose) {
      if (!canExpose) setType(choice) // what the person says they ran: the Service is read again with the addresses
      setStep(1)
      setRefresh((n) => n + 1)
      return
    }
    setBusy(true)
    setError('')
    try {
      const doc = await api.setFusionExposure(c, choice)
      setType(doc.central?.serviceType ?? choice)
      setStep(1)
      setRefresh((n) => n + 1)
      onDone()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Could not open the gateway.')
      setByHand(true) // the command still works where the server could not do it
    } finally {
      setBusy(false)
    }
  }

  const saveAddress = async () => {
    const c = conn()
    if (!c || busy || !chosen) return
    setBusy(true)
    setError('')
    try {
      await api.setOperatorAddress(c, operator.id, chosen)
      setSaved(chosen)
      setStep(2)
      onDone()
    } catch (e) {
      setError(e instanceof ApiError ? e.message : 'Could not save the address.')
    } finally {
      setBusy(false)
    }
  }

  const commands = found?.expose?.commands
  const footer =
    step === 0 ? (
      <>
        <Button onClick={onClose}>Cancel</Button>
        <Button variant="primary" onClick={() => void openGateway()} disabled={busy} data-testid="reach-fusion-open-port">
          {busy ? 'Opening…' : !canExpose ? 'I ran it' : choice === type ? 'Next' : 'Open the port'}
        </Button>
      </>
    ) : step === 1 ? (
      <>
        <Button onClick={() => { setError(''); setStep(0) }}>Back</Button>
        <Button variant="primary" onClick={() => void saveAddress()} disabled={busy || !chosen} data-testid="reach-fusion-save">{busy ? 'Saving…' : 'Use this address'}</Button>
      </>
    ) : (
      <Button variant="primary" onClick={onClose} data-testid="reach-fusion-done">Done</Button>
    )

  return (
    <Modal
      open
      onClose={onClose}
      width="max-w-2xl"
      title="Let other clusters send to FUSION"
      description="Clusters elsewhere send to FUSION through its central operator, which listens only inside this cluster until it is opened. Senders still need a certificate from this server: their install commands carry one."
      footer={footer}
    >
      <div className="mb-1">
        <WizardSteps steps={STEPS} currentIndex={step} testId="reach-fusion-steps" />
      </div>

      {step === 0 && (
        <div className="space-y-4" data-testid="reach-fusion-step-open">
          <section className="space-y-2">
            <SectionLabel>How other clusters reach it</SectionLabel>
            <GatewayChoice value={choice} current={OPEN(type) ? type : undefined} onChange={setChoice} />
            <p className="text-xs text-nb-500">
              {canExpose
                ? 'Nothing restarts, and the gateway keeps its address inside this cluster. The choice is kept when the server is upgraded.'
                : 'This server cannot change the gateway itself yet (its Role predates it): run the command below against the server’s cluster, then go on.'}
            </p>
          </section>
          {commands && (
            <Fold title={canExpose ? 'Do it yourself with kubectl' : 'The kubectl command'} open={byHand} onToggle={setByHand} testId="reach-fusion-by-hand">
              <p>Run against the server&apos;s cluster. It changes the Service in place.</p>
              <CopyCommand text={choice === 'NodePort' ? commands.nodePort : commands.loadBalancer} testId="reach-fusion-by-hand-command" label="Copy the kubectl command" />
              <p>
                Then set <span className="font-mono text-nb-400">{found?.expose?.value ?? 'fusion.central.service.type'}={choice}</span> in the server chart&apos;s values, or its next upgrade closes the gateway again.
              </p>
            </Fold>
          )}
        </div>
      )}

      {step === 1 && (
        <div className="space-y-4" data-testid="reach-fusion-step-address">
          <GatewayLine type={type} found={found} />
          <AddressPick operatorId={operator.id} found={found} value={shown} onChange={setAddress} onRefresh={() => setRefresh((n) => n + 1)} result={result} before={testBar} />
          {chosen && (
            <p className="text-xs leading-relaxed text-nb-500" data-testid="reach-fusion-effect">
              Install commands for other clusters will use <span className="font-mono text-nb-400">{chosen}</span>. Clusters already sending keep their address until you run their command again. Nothing on the gateway changes and nothing restarts.
            </p>
          )}
          {chosen && <CheckFromElsewhere address={chosen} id={operator.id} />}
        </div>
      )}

      {step === 2 && (
        <div className="space-y-3" data-testid="reach-fusion-step-done">
          <p className="flex items-center gap-2 text-sm text-ok">
            <CheckCircle2 size={ICON_SM} aria-hidden /> Other clusters can send to FUSION at <span className="font-mono">{saved}</span>.
          </p>
          <p className="text-sm text-nb-400">Setting up telemetry on another cluster now points it here. A cluster that already sends to FUSION keeps the address it was given until you run its command again.</p>
          <CheckFromElsewhere address={saved} id={operator.id} />
        </div>
      )}

      {error && <ErrorBanner className="mt-3">{error}</ErrorBanner>}
    </Modal>
  )
}

/** The openssl line that proves an address reaches the gateway, run from a machine in a cluster that will send. */
function CheckFromElsewhere({ address, id }: { address: string; id: string }) {
  return (
    <Fold title="Check it from another cluster" testId="reach-fusion-check">
      <p>
        Run from a machine in a cluster that will send. It should list <span className="font-mono text-nb-400">DNS:{id}.ikhnos-system.svc</span>; no output means that machine cannot reach the address. TCP/TLS passthrough only: the gateway checks each client certificate itself, so nothing in front of it may end TLS.
      </p>
      <CopyCommand text={connectionCheckCommand(address, id)} testId="reach-fusion-check-command" label="Copy the check" />
    </Fold>
  )
}
