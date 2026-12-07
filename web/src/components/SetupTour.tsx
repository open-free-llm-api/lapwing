import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'
import { api } from '../api'

// First-run coach marks: while the setup guide is incomplete, walk the user
// to the exact control each step needs, on the page where it lives. One tip
// per step, shown once, dismissible forever. The stage derivation mirrors
// OverviewSetup so the tour and the guide card never disagree.
const TIPS = [
  { stage: 0, target: 'add-provider-confirm', bodyKey: 'tour.tip_add' },
  { stage: 1, target: 'provider-test', bodyKey: 'tour.tip_test' },
  { stage: 2, target: 'agent-connect', bodyKey: 'tour.tip_agent' },
  { stage: 3, target: 'logs-hint', bodyKey: 'tour.tip_request' },
] as const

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

export function SetupTour() {
  const { t } = useTranslation()
  const [stage, setStage] = useState<number | null>(null)
  const [rect, setRect] = useState<Rect | null>(null)
  const [host, setHost] = useState<HTMLElement | null>(null)
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(DISMISSED_KEY) === '1'
    } catch {
      return false
    }
  })
  const [seen, setSeen] = useState<Set<string>>(readSeen)
  const stageRef = useRef<number | null>(null)
  stageRef.current = stage

  const pollStage = useCallback(async () => {
    const [s, c, ag] = await Promise.all([
      api.getStats().catch(() => null),
      api.getConfig().catch(() => null),
      api.getAgents().catch(() => null),
    ])
    if (!s?.setup_activity || !c?.config || !ag?.agents) return
    if (s.setup_activity.client_succeeded) {
      setStage(null)
      return
    }
    const config = c.config
    const providers = config.providers || []
    const active = providers.filter(
      (p) => config.active_providers == null || config.active_providers.includes(p.name),
    )
    const verified = active.some((p) => p.models?.some((m) => p.model_status?.[m]?.available))
    const proxyAgents = ag.agents.filter(
      (a) => a.supports_proxy !== false && a.integration_mode !== 'config_only',
    )
    const connected = proxyAgents.some(
      (a) => a.active_mode === 'gateway' || (!a.active_mode && a.status === 'configured'),
    )
    let next = 0
    if (active.length > 0) {
      next = 1
      if (verified || s.setup_activity.playground_succeeded) next = connected ? 3 : 2
    }
    setStage(next)
  }, [])

  useEffect(() => {
    if (dismissed) return
    void pollStage()
    const id = window.setInterval(() => void pollStage(), 2500)
    return () => window.clearInterval(id)
  }, [dismissed, pollStage])

  const tip = TIPS.find((tp) => tp.stage === stage) ?? null
  const tipActive = Boolean(tip && !dismissed && !seen.has(tip.target))

  // Track the target element while a tip is active: it may appear after
  // navigation or a drawer animation, and it moves on scroll/resize.
  useEffect(() => {
    if (!tipActive || !tip) {
      setRect(null)
      return
    }
    const update = () => {
      const el = document.querySelector<HTMLElement>(`[data-tour="${tip.target}"]`)
      if (!el) {
        setRect(null)
        return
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
  }, [tipActive, tip])

  if (!tipActive || !tip || !rect) return null

  const markSeen = () => {
    setSeen((prev) => {
      const next = new Set(prev)
      next.add(tip.target)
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
  const popBelow = rect.top + rect.height + 180 < window.innerHeight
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
        </p>
        <p className="text-sm leading-6 text-label-slate-700">{t(tip.bodyKey)}</p>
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
            onClick={markSeen}
            className="cursor-pointer rounded-lg bg-violet-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-violet-700"
          >
            {t('tour.got_it')}
          </button>
        </div>
      </div>
    </div>
  )
  return host ? createPortal(overlay, host) : overlay
}
