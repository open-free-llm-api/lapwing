import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { X } from 'lucide-react'
import { api } from '../api'

// First-run coach marks: while the setup guide is incomplete, walk the user
// to the exact control each step needs, on the page where it lives. Step 1
// is a field-by-field walk through the add-provider form (the guide points
// and explains; the user fills everything in themselves). One tip sequence
// per step, shown once, dismissible forever. The stage derivation mirrors
// OverviewSetup so the tour and the guide card never disagree.
interface TourStop {
  target: string
  bodyKey: string
}

interface TourTip {
  stage: number
  id: string
  stops: TourStop[]
}

const TIPS: TourTip[] = [
  {
    stage: 0,
    id: 'add-provider',
    stops: [
      { target: 'form-presets', bodyKey: 'tour.form_presets' },
      { target: 'form-name', bodyKey: 'tour.form_name' },
      { target: 'form-type', bodyKey: 'tour.form_type' },
      { target: 'form-base-url', bodyKey: 'tour.form_base_url' },
      { target: 'form-auth', bodyKey: 'tour.form_api_key' },
      { target: 'form-fetch-models', bodyKey: 'tour.form_fetch' },
      { target: 'form-models', bodyKey: 'tour.form_models' },
      { target: 'add-provider-confirm', bodyKey: 'tour.form_confirm' },
    ],
  },
  { stage: 1, id: 'provider-test', stops: [{ target: 'provider-test', bodyKey: 'tour.tip_test' }] },
  { stage: 2, id: 'playground-test', stops: [{ target: 'playground-hint', bodyKey: 'tour.tip_request' }] },
  { stage: 3, id: 'agent-connect', stops: [{ target: 'agent-connect', bodyKey: 'tour.tip_agent' }] },
]

// One-click catalog imports arrive fully configured except for the API
// key: when such a provider is still keyless and blocks verification,
// the only lesson that matters is the key field, wherever it shows up.
const KEY_TIP: TourTip = {
  stage: 1,
  id: 'catalog-key',
  stops: [{ target: 'form-auth', bodyKey: 'tour.catalog_key' }],
}

const DISMISSED_KEY = 'lapwing.tour.dismissed'
const SEEN_KEY = 'lapwing.tour.seen'

function readSeen(): Set<string> {
  try {
    const raw = localStorage.getItem(SEEN_KEY)
    return new Set(raw ? (JSON.parse(raw) as string[]) : [])
  } catch {
    return new Set()
  }
}

interface Rect {
  top: number
  left: number
  width: number
  height: number
}

interface SetupTourProps {
  currentTab: string
  onBackToOverview: () => void
}

export function SetupTour({ currentTab, onBackToOverview }: SetupTourProps) {
  const { t } = useTranslation()
  const [prompt, setPrompt] = useState<
    { kind: 'step'; n: number } | { kind: 'done'; titleKey?: string } | null
  >(null)
  const [promptHost, setPromptHost] = useState<HTMLElement | null>(null)
  const prevStageRef = useRef<number | null>(null)
  const currentTabRef = useRef(currentTab)
  currentTabRef.current = currentTab
  const [stage, setStage] = useState<number | null>(null)
  const [stageLoaded, setStageLoaded] = useState(false)
  const [dashboardChosen, setDashboardChosen] = useState(() => {
    try {
      return localStorage.getItem('overview.dashboard') === 'skipped'
    } catch {
      return false
    }
  })
  const [catalogKeyMissing, setCatalogKeyMissing] = useState(false)
  const [rect, setRect] = useState<Rect | null>(null)
  const [host, setHost] = useState<HTMLElement | null>(null)
  const [stopIdx, setStopIdx] = useState(0)
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(DISMISSED_KEY) === '1'
    } catch {
      return false
    }
  })
  const [seen, setSeen] = useState<Set<string>>(readSeen)
  const scrolledForRef = useRef<string>('')

  const pollStage = useCallback(async () => {
    const [s, c, ag] = await Promise.all([
      api.getStats().catch(() => null),
      api.getConfig().catch(() => null),
      api.getAgents().catch(() => null),
    ])
    if (!s?.setup_activity || !c?.config || !ag?.agents) return
    // "View the daily dashboard" on the guide card means "not now": the
    // coach marks stand down too, until the user reopens the guide.
    try {
      setDashboardChosen(localStorage.getItem('overview.dashboard') === 'skipped')
    } catch {
      // ignore
    }
    const config = c.config
    const providers = config.providers || []
    const active = providers.filter(
      (p) => config.active_providers == null || config.active_providers.includes(p.name),
    )
    const verified = active.some((p) => p.models?.some((m) => p.model_status?.[m]?.available))
    const keylessCurated = providers.some((p) => p.source === 'freellm_curated' && !p.api_key?.trim())
    const hasTestable = active.some((p) => !(p.source === 'freellm_curated' && !p.api_key?.trim()))
    const needsKey = !verified && !s.setup_activity.playground_succeeded && keylessCurated && !hasTestable
    setCatalogKeyMissing(needsKey)
    const proxyAgents = ag.agents.filter(
      (a) => a.supports_proxy !== false && a.integration_mode !== 'config_only',
    )
    const connected = proxyAgents.some(
      (a) => a.active_mode === 'gateway' || (!a.active_mode && a.status === 'configured'),
    )
    // Order: add -> verify -> Playground. A Playground reply (or a real
    // agent request) means the gateway is live and the main line is done;
    // connecting an agent is a follow-up nudge (stage 3), shown only when a
    // local agent is detected, unconnected, and the nudge was not declined.
    const doneRequest = s.setup_activity.client_succeeded || s.setup_activity.playground_succeeded
    let nudgeDismissed = false
    try {
      nudgeDismissed = localStorage.getItem('lapwing.agent-nudge-dismissed') === '1'
    } catch {
      // ignore
    }
    const installed = proxyAgents.some((a) => a.cli_installed)
    let next: number | null = 0
    if (config.setup_completed) {
      next = null
    } else if (doneRequest) {
      next = installed && !connected && !nudgeDismissed ? 3 : null
    } else if (active.length > 0 || needsKey) {
      next = 1
      if (verified || s.setup_activity.playground_succeeded) next = 2
    }
    // A step completed while the user is away from the Overview: tell them
    // it is done and offer the way back, or they will not know what is next.
    const prev = prevStageRef.current
    if (prev !== null && currentTabRef.current !== 'overview') {
      if (next === null) setPrompt({ kind: 'done', titleKey: prev === 3 ? 'tour.fully_done' : 'tour.all_done' })
      else if (next > prev) setPrompt({ kind: 'step', n: prev + 1 })
    }
    prevStageRef.current = next
    setStage(next)
    setStageLoaded(true)
  }, [])

  // Listen for setup guide skip/reopen changes from OverviewPage so we can
  // stand down without background polling and wake immediately if reopened.
  useEffect(() => {
    const syncPref = () => {
      try {
        const skipped = localStorage.getItem('overview.dashboard') === 'skipped'
        setDashboardChosen(skipped)
        if (!skipped && !dismissed) {
          void pollStage()
        }
      } catch {
        // ignore
      }
    }
    window.addEventListener('lapwing:setup-pref-changed', syncPref)
    return () => window.removeEventListener('lapwing:setup-pref-changed', syncPref)
  }, [dismissed, pollStage])

  // Initial check (once when not dismissed and not skipped).
  useEffect(() => {
    if (dismissed || dashboardChosen || stageLoaded) return
    void pollStage()
  }, [dismissed, dashboardChosen, stageLoaded, pollStage])

  // Poll ONLY while first-run setup is genuinely active.
  // Once setup completes (stage === null) or the user chose the dashboard,
  // stop polling so existing users incur zero periodic API/disk overhead.
  // For the optional post-setup agent nudge (stage === 3), only poll while
  // the user is actively on the Agents tab instead of polling on every page.
  const shouldPoll =
    !dismissed &&
    !dashboardChosen &&
    stageLoaded &&
    stage !== null &&
    (stage !== 3 || currentTab === 'agents')
  useEffect(() => {
    if (!shouldPoll) return
    const id = window.setInterval(() => void pollStage(), 2500)
    return () => window.clearInterval(id)
  }, [shouldPoll, pollStage])

  // The completion prompt lives where the user is: inside an open dialog
  // when there is one (same top-layer rule as the tips), else in the body.
  // It clears itself when the user reaches the Overview.
  useEffect(() => {
    if (currentTab === 'overview') setPrompt(null)
  }, [currentTab])
  useEffect(() => {
    if (!prompt) {
      setPromptHost(null)
      return
    }
    const update = () => {
      const dlg = document.querySelector('dialog[open]')
      setPromptHost(dlg instanceof HTMLElement ? dlg : document.body)
    }
    update()
    const id = window.setInterval(update, 500)
    return () => window.clearInterval(id)
  }, [prompt])

  const tip =
    stage === 1 && catalogKeyMissing && !seen.has(KEY_TIP.id)
      ? KEY_TIP
      : (TIPS.find((tp) => tp.stage === stage) ?? null)
  const tipActive = Boolean(tip && !dismissed && !dashboardChosen && !seen.has(tip.id))
  const stop = tip ? tip.stops[Math.min(stopIdx, tip.stops.length - 1)] : null
  const isLastStop = tip ? stopIdx >= tip.stops.length - 1 : true

  // A new tip sequence restarts from its first stop.
  useEffect(() => {
    setStopIdx(0)
    scrolledForRef.current = ''
  }, [tip?.id])

  // Track the current stop's target element: it may appear after navigation
  // or a drawer animation, and it moves on scroll/resize.
  useEffect(() => {
    if (!tipActive || !stop) {
      setRect(null)
      return
    }
    const update = () => {
      // Several elements may carry the same anchor (e.g. the API-key input
      // and the credentials textarea); use the first one actually rendered.
      const el = [...document.querySelectorAll<HTMLElement>(`[data-tour="${stop.target}"]`)].find(
        (candidate) => {
          const r = candidate.getBoundingClientRect()
          return r.width > 0 && r.height > 0
        },
      )
      if (!el) {
        setRect(null)
        return
      }
      const scrollKey = `${tip?.id}:${stop.target}`
      if (scrolledForRef.current !== scrollKey) {
        scrolledForRef.current = scrollKey
        el.scrollIntoView({ block: 'center', behavior: 'smooth' })
      }
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) {
        setRect(null)
        return
      }
      setRect({ top: r.top, left: r.left, width: r.width, height: r.height })
      // Modal <dialog> targets live in the browser top layer, above any
      // z-index: render the tour inside the same dialog so it stays visible
      // and clickable there.
      const dlg = el.closest('dialog')
      setHost((prev) => {
        const next = dlg ?? document.body
        return prev === next ? prev : next
      })
    }
    update()
    const id = window.setInterval(update, 300)
    window.addEventListener('resize', update)
    window.addEventListener('scroll', update, true)
    return () => {
      window.clearInterval(id)
      window.removeEventListener('resize', update)
      window.removeEventListener('scroll', update, true)
    }
  }, [tipActive, stop, tip?.id])

  const promptCard = prompt ? (
    <div className="fixed bottom-5 right-5 z-[101] w-72 rounded-2xl border border-emerald-200 bg-panel p-4 shadow-xl">
      <div className="flex items-start justify-between gap-2">
        <p className="text-sm font-semibold text-label-emerald-700">
          ✓ {prompt.kind === 'done' ? t(prompt.titleKey ?? 'tour.all_done') : t('tour.step_done', { n: prompt.n })}
        </p>
        <button
          type="button"
          aria-label={t('common.close')}
          onClick={() => setPrompt(null)}
          className="cursor-pointer text-label-slate-400 hover:text-label-slate-600"
        >
          <X className="h-4 w-4" />
        </button>
      </div>
      {prompt.kind === 'step' && (
        <p className="mt-1 text-xs leading-relaxed text-label-slate-500">{t('tour.next_step_prefix')}</p>
      )}
      <button
        type="button"
        onClick={() => {
          setPrompt(null)
          onBackToOverview()
        }}
        className="mt-3 w-full cursor-pointer rounded-lg bg-violet-600 px-3 py-1.5 text-xs font-medium text-white hover:bg-violet-700"
      >
        {t('tour.back_overview')}
      </button>
    </div>
  ) : null
  const promptNode = promptCard
    ? promptHost
      ? createPortal(promptCard, promptHost)
      : promptCard
    : null

  if (!tipActive || !tip || !stop || !rect) return promptNode

  const markSeen = () => {
    setSeen((prev) => {
      const next = new Set(prev)
      next.add(tip.id)
      try {
        localStorage.setItem(SEEN_KEY, JSON.stringify([...next]))
      } catch {
        // storage unavailable; the tip simply reappears next session
      }
      return next
    })
  }

  const skipAll = () => {
    try {
      localStorage.setItem(DISMISSED_KEY, '1')
    } catch {
      // ignore
    }
    setDismissed(true)
  }

  const pad = 6
  const popBelow = rect.top + rect.height + 190 < window.innerHeight
  const popTop = popBelow ? rect.top + rect.height + pad + 8 : undefined
  const popBottom = popBelow ? undefined : window.innerHeight - rect.top + pad + 8
  const popLeft = Math.max(12, Math.min(rect.left, window.innerWidth - 332))

  const overlay = (
    <div className="pointer-events-none fixed inset-0 z-[100]" aria-live="polite">
      <div
        className="absolute rounded-xl border-2 border-violet-500 transition-all duration-300"
        style={{
          top: rect.top - pad,
          left: rect.left - pad,
          width: rect.width + pad * 2,
          height: rect.height + pad * 2,
          boxShadow: '0 0 0 9999px rgba(15, 23, 42, 0.45)',
        }}
      />
      <div
        className="pointer-events-auto absolute w-80 max-w-[calc(100vw-24px)] rounded-xl bg-panel p-4 shadow-xl border border-slate-200"
        style={{ top: popTop, bottom: popBottom, left: popLeft }}
      >
        <p className="text-[11px] font-semibold tracking-wide text-label-violet-600 mb-1">
          {t('tour.step_of', { current: tip.stage + 1, total: TIPS.length })}
          {tip.stops.length > 1 && (
            <span className="text-label-slate-400">
              {' · '}
              {stopIdx + 1}/{tip.stops.length}
            </span>
          )}
        </p>
        <p className="text-sm leading-6 text-label-slate-700">{t(stop.bodyKey)}</p>
        <div className="mt-3 flex items-center justify-between">
          <button
            type="button"
            onClick={skipAll}
            className="cursor-pointer text-xs font-medium text-label-slate-500 hover:text-label-slate-700"
          >
            {t('tour.skip')}
          </button>
          <button
            type="button"
            onClick={() => (isLastStop ? markSeen() : setStopIdx((i) => i + 1))}
            className="cursor-pointer rounded-lg bg-violet-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-violet-700"
          >
            {isLastStop ? t('tour.got_it') : t('tour.next')}
          </button>
        </div>
      </div>
    </div>
  )
  return (
    <>
      {promptNode}
      {host ? createPortal(overlay, host) : overlay}
    </>
  )
}
