import clsx from 'clsx'
import { Check, ChevronDown, ChevronsUpDown, ChevronUp, LogOut, Plus, ShieldCheck, Ticket, Users } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, NavLink, useLocation } from 'react-router-dom'
import { Button, ErrorBanner, Field, ICON_SM, Input, Modal, Pill } from '@/components/ui/primitives'
import { usePresence } from '@/lib/motion'
import { ROLE_LABEL } from '@/lib/api'
import { useServer } from '@/store/server'
import { useWorkspace, type SyncStatus } from '@/store/workspace'

const SYNC_LABEL: Record<SyncStatus, { text: string; tone: string }> = {
  off: { text: '', tone: '' },
  loading: { text: 'Loading workspace…', tone: 'text-nb-500' },
  saved: { text: '', tone: '' }, // the normal state says nothing; only a change that is not safe yet is worth a line
  dirty: { text: 'Unsaved changes…', tone: 'text-warn' },
  saving: { text: 'Saving…', tone: 'text-nb-400' },
  conflict: { text: 'Changed elsewhere', tone: 'text-bad' },
  error: { text: 'Could not save. Retrying…', tone: 'text-bad' },
  readonly: { text: 'Read-only access', tone: 'text-nb-400' },
  choose: { text: 'Waiting for your choice', tone: 'text-warn' },
}

function NewOrgModal({ onClose }: { onClose: () => void }) {
  const createOrg = useServer((s) => s.createOrg)
  const error = useServer((s) => s.error)
  const [name, setName] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    const ok = await createOrg(name)
    setBusy(false)
    if (ok) onClose()
  }
  return (
    <Modal
      open
      onClose={onClose}
      title="New organisation"
      description="A separate, private topology with its own clusters, history and members. You will be its owner."
      width="max-w-md"
      footer={<><Button onClick={onClose}>Cancel</Button><Button variant="primary" onClick={submit} disabled={busy || name.trim().length < 2}>Create</Button></>}
    >
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); if (name.trim().length >= 2) void submit() }}>
        <Field label="Name"><Input value={name} onChange={(e) => setName(e.target.value)} autoFocus data-testid="new-org-name" /></Field>
        {error && <ErrorBanner>{error}</ErrorBanner>}
      </form>
    </Modal>
  )
}

function JoinModal({ onClose }: { onClose: () => void }) {
  const join = useServer((s) => s.joinWithInvite)
  const [code, setCode] = useState('')
  const [msg, setMsg] = useState('')
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    setBusy(true)
    const m = await join(code)
    setBusy(false)
    if (m) setMsg(m)
    else onClose()
  }
  return (
    <Modal
      open
      onClose={onClose}
      title="Join with an invitation"
      description="Paste the code an administrator of the organisation gave you."
      width="max-w-md"
      footer={<><Button onClick={onClose}>Cancel</Button><Button variant="primary" onClick={submit} disabled={busy || !code.trim()}>Join</Button></>}
    >
      <form className="space-y-4" onSubmit={(e) => { e.preventDefault(); if (code.trim()) void submit() }}>
        <Field label="Invitation code"><Input value={code} onChange={(e) => setCode(e.target.value)} placeholder="cni_…" spellCheck={false} autoFocus data-testid="join-code" /></Field>
        {msg && <ErrorBanner>{msg}</ErrorBanner>}
      </form>
    </Modal>
  )
}

/** Bottom of the sidebar: who is signed in and where, whether their work is saved, and where a person goes from their name: their organisation, the team and signing out. Settings is in the sidebar only, so it is not there twice. */
// twoFactorNudgeKey namespaces the "don't ask again" flag per account, in this browser only: dismissing it
// signed in as one person on one machine should not silence it for anyone else, and a shared machine with
// several accounts should not have one account's dismissal hide the nudge for the next person who signs in.
const twoFactorNudgeKey = (userId: string) => `ikhnos:2fa-nudge-dismissed:${userId}`

const ITEM = 'flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-sm text-nb-300 hover:bg-nb-940'
const ICON = 'text-nb-500'

export default function AccountMenu() {
  const user = useServer((s) => s.user)
  const status = useServer((s) => s.status)
  const orgs = useServer((s) => s.orgs)
  const orgId = useServer((s) => s.orgId)
  const role = useServer((s) => s.role)
  const registration = useServer((s) => s.registration)
  const signOut = useServer((s) => s.signOut)
  const selectOrg = useServer((s) => s.selectOrg)
  const sync = useWorkspace((s) => s.status)
  const [newOrg, setNewOrg] = useState(false)
  const [join, setJoin] = useState(false)
  const [open, setOpen] = useState(false)
  const [orgsOpen, setOrgsOpen] = useState(false)
  const { mounted, closing } = usePresence(open)
  // Nudge to set up a second sign-in step: shown from first login onward until either a method is turned on or
  // this account dismisses it on this browser - a light, ongoing reminder rather than a one-shot that is easy to
  // miss. Read directly during render (a plain, synchronous localStorage lookup, not a subscription to anything
  // external) rather than mirrored into state through an effect; `dismissedNow` layers today's own dismiss
  // click on top without waiting for a re-render to see it written back.
  const userId = user?.id
  const storedDismissed = useMemo(() => {
    if (!userId) return false
    try { return localStorage.getItem(twoFactorNudgeKey(userId)) === '1' } catch { return false }
  }, [userId])
  const [dismissedNow, setDismissedNow] = useState(false)
  const nudgeDismissed = storedDismissed || dismissedNow
  const { pathname } = useLocation()
  // close the menu when the page changes (adjusting state while rendering, not in an effect)
  const [seenPath, setSeenPath] = useState(pathname)
  if (seenPath !== pathname) { setSeenPath(pathname); setOpen(false) }
  const button = useRef<HTMLButtonElement>(null)
  const menu = useRef<HTMLDivElement>(null)
  const close = () => { setOpen(false); setOrgsOpen(false) }
  useEffect(() => {
    if (!open) return
    const items = () => [...(menu.current?.querySelectorAll<HTMLElement>('[role^=menuitem]') ?? [])]
    // A menu takes focus when it opens, moves with the arrow keys, and hands focus back to its button when it closes.
    items()[0]?.focus()
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        close()
        button.current?.focus()
      } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Home' || e.key === 'End') {
        const list = items()
        if (!list.length) return
        e.preventDefault()
        const at = list.indexOf(document.activeElement as HTMLElement)
        const next = e.key === 'Home' ? 0 : e.key === 'End' ? list.length - 1 : (at + (e.key === 'ArrowDown' ? 1 : -1) + list.length) % list.length
        list[next].focus()
      }
    }
    // Same pattern as Select's outside-click close (primitives.tsx): a document-level listener checked
    // against the trigger and menu refs, rather than a full-screen click-catcher element. The sidebar this
    // menu lives in is always transformed (translate-x-0/-full for the mobile slide-in), and any non-none
    // transform on an ancestor turns it into the containing block for `position: fixed` descendants - so a
    // `fixed inset-0` overlay here would only ever cover the sidebar's own ~240px, never the rest of the
    // page, and clicking anywhere outside the sidebar would never reach it at all.
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (!button.current?.contains(t) && !menu.current?.contains(t)) close()
    }
    window.addEventListener('keydown', onKey)
    document.addEventListener('mousedown', onDown)
    return () => {
      window.removeEventListener('keydown', onKey)
      document.removeEventListener('mousedown', onDown)
    }
  }, [open])
  if (status !== 'connected' || !user) return null
  const label = SYNC_LABEL[sync]
  const orgName = orgs.find((o) => o.id === orgId)?.name
  const twoFactorMethodsOn = [user.twoFactorEnabled, user.emailOtpEnabled, user.passkeys.length > 0].filter(Boolean).length
  const showTwoFactorNudge = twoFactorMethodsOn === 0 && !nudgeDismissed
  const dismissTwoFactorNudge = () => {
    setDismissedNow(true)
    try { localStorage.setItem(twoFactorNudgeKey(user.id), '1') } catch { /* a private window or blocked storage just means it asks again next time */ }
  }
  const pick = (fn: () => void) => () => {
    close()
    fn()
  }

  return (
    <div className="relative mb-2" data-testid="account">
      {mounted && (
        <div
          ref={menu}
          role="menu"
          aria-label="Account"
          className={clsx(closing ? 'menu-out' : 'menu-pop', 'absolute inset-x-0 bottom-full z-20 mb-2 rounded-lg border border-nb-850 bg-nb-920 p-1 shadow-xl')}
          style={{ transformOrigin: 'bottom center' }}
          data-testid="account-menu"
        >
          <div className="flex items-center gap-2.5 px-2.5 pb-2 pt-1.5" data-testid="account-identity">
            <Avatar name={user.username} />
            <span className="min-w-0">
              <span className="block truncate text-sm font-medium text-nb-200">{user.username}</span>
              <span className="block truncate text-[11px] text-nb-500">{user.email || (role ? ROLE_LABEL[role] : 'No organisation')}</span>
            </span>
          </div>
          <div className="my-1 border-t border-nb-850" />
          <div className="px-2.5 pb-1 pt-1 text-[11px] font-medium uppercase tracking-wide text-nb-600" aria-hidden>Organisation</div>
          <button onClick={() => setOrgsOpen((o) => !o)} className={ITEM} role="menuitem" aria-expanded={orgsOpen} data-testid="org-switch">
            <Users size={ICON_SM} className={ICON} />
            <span className="min-w-0 flex-1 truncate">{orgName ?? 'No organisation'}</span>
            {orgsOpen ? <ChevronUp size={ICON_SM} className={ICON} /> : <ChevronDown size={ICON_SM} className={ICON} />}
          </button>
          {orgsOpen && (
            <div className="detail-in pb-1 pl-2" data-testid="org-list">
              {orgs.map((o) => (
                <button
                  key={o.id}
                  onClick={pick(() => { if (o.id !== orgId) void selectOrg(o.id) })}
                  className={clsx(ITEM, 'text-[13px]')}
                  role="menuitemradio"
                  aria-checked={o.id === orgId}
                  data-testid="org-option"
                >
                  <span className="min-w-0 flex-1 truncate">{o.name}</span>
                  {o.id === orgId && <Check size={ICON_SM} className="text-accent" aria-hidden />}
                </button>
              ))}
              {registration === 'open' && (
                <button onClick={pick(() => setNewOrg(true))} className={clsx(ITEM, 'text-[13px]')} role="menuitem" data-testid="new-org-open"><Plus size={ICON_SM} className={ICON} /> New organisation</button>
              )}
              <button onClick={pick(() => setJoin(true))} className={clsx(ITEM, 'text-[13px]')} role="menuitem" data-testid="join-open"><Ticket size={ICON_SM} className={ICON} /> Join with a code</button>
            </div>
          )}
          <div className="my-1 border-t border-nb-850" />
          {showTwoFactorNudge && (
            // A reminder, not an error: the item says the second step is off (the word Settings uses) and leads there, and the reminder is
            // put away with words rather than a bare cross, which read as an error mark or as closing the menu.
            <div className="pb-1" data-testid="two-factor-nudge">
              <Link to="/settings#account" className={ITEM} role="menuitem" title="Set up a second sign-in step in Settings" data-testid="two-factor-nudge-setup">
                <ShieldCheck size={ICON_SM} className="shrink-0 text-warn" aria-hidden />
                <span className="min-w-0 flex-1 truncate">Second sign-in step</span>
                <Pill className="shrink-0 text-[11px] text-nb-400" data-testid="two-factor-state">Off</Pill>
              </Link>
              <button type="button" role="menuitem" className="w-full rounded-md py-1 pl-[2.125rem] pr-2.5 text-left text-[11px] text-nb-500 hover:bg-nb-940 hover:text-nb-300" onClick={dismissTwoFactorNudge} data-testid="two-factor-nudge-dismiss">
                Don&rsquo;t remind me
              </button>
            </div>
          )}
          {orgId && (
            <NavLink to="/team" className={ITEM} role="menuitem" data-testid="nav-team">
              <Users size={ICON_SM} className={ICON} /> Members &amp; access
            </NavLink>
          )}
          <div className="my-1 border-t border-nb-850" />
          <button onClick={pick(() => void signOut())} className={ITEM} role="menuitem" data-testid="sign-out"><LogOut size={ICON_SM} className={ICON} /> Sign out</button>
        </div>
      )}
      <div className="rounded-lg border border-nb-850 bg-nb-925 p-2">
        <button
          ref={button}
          onClick={() => (open ? close() : setOpen(true))}
          aria-haspopup="menu"
          aria-expanded={open}
          aria-label="Account menu"
          className="flex w-full items-center gap-2.5 rounded-md p-1 text-left hover:bg-nb-930"
          data-testid="account-button"
        >
          <Avatar name={user.username} dot={showTwoFactorNudge} />
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-medium text-nb-300">
              <span data-testid="account-name">{user.username}</span>
              {role && <span className="ml-1.5 text-[11px] font-normal text-nb-500" data-testid="account-role">{ROLE_LABEL[role]}</span>}
            </span>
            <span className="block truncate text-[11px] text-nb-500" title={orgName} data-testid="account-org">{role ? orgName : 'No organisation'}</span>
          </span>
          <ChevronsUpDown size={ICON_SM} className="shrink-0 text-nb-500" aria-hidden />
        </button>
        {label.text && <div className={`mt-2 px-1 text-[11px] ${label.tone}`} role="status" data-testid="sync-status">{label.text}</div>}
      </div>
      {newOrg && <NewOrgModal onClose={() => setNewOrg(false)} />}
      {join && <JoinModal onClose={() => setJoin(false)} />}
    </div>
  )
}

function Avatar({ name, dot }: { name: string; dot?: boolean }) {
  return (
    <span className="relative grid size-8 shrink-0 place-items-center rounded-full bg-accent-soft text-sm font-semibold uppercase text-accent" aria-hidden>
      {name.slice(0, 1)}
      {dot && <span className="absolute -right-0.5 -top-0.5 size-2.5 rounded-full border-2 border-nb-925 bg-warn" data-testid="two-factor-dot" />}
    </span>
  )
}
