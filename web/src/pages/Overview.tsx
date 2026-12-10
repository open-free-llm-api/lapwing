import React, { useEffect, useState, useMemo, useRef, useCallback } from 'react'
import { api, StatsData, LogItem, GatewayConfig, ChartPoint, UpdateCheckResult } from '../api'
import { UpdateBanner } from '../components/UpdateBanner'
import {
  RotateCcw,
  Power,
  Play,
  Layers,
  MessageSquare,
  Database,
  Sparkles,
  Zap,
  ShieldCheck,
  BarChart2,
  Cloud,
  ListOrdered,
  MoreVertical,
  Check,
  ChevronRight,
  Radio,
  Copy,
  AlertCircle,
  Info,
  Plus,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import {
  CodexIcon,
  ClaudeCodeIcon,
  OpenCodeIcon,
  OpenClawIcon,
  HermesIcon,
  PiIcon,
  AntigravityIcon,
  getProviderIcon,
} from '../components/ProviderIcons'
import { OverviewSetup, SetupAgentNudge } from '../components/OverviewSetup'
import { ConfirmModal } from '../components/ConfirmModal'
import { copyToClipboard } from '../utils/clipboard'
import { formatProviderLabel } from '../utils/providerDisplay'

interface OverviewPageProps {
  onNavigateTab?: (tab: string, extra?: any) => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  cloudRefreshNonce?: number
  onStatusChange?: (paused: boolean) => void
  updateInfo?: UpdateCheckResult | null
  onOpenAbout?: () => void
}

const formatTimeOnly = (raw?: string) => {
  if (!raw) return '-'
  try {
    const d = new Date(raw)
    if (isNaN(d.getTime())) {
      const parts = raw.split(' ')
      return parts.length > 1 ? parts[1] : raw
    }
    const h = String(d.getHours()).padStart(2, '0')
    const m = String(d.getMinutes()).padStart(2, '0')
    const s = String(d.getSeconds()).padStart(2, '0')
    return `${h}:${m}:${s}`
  } catch {
    return raw
  }
}

export const OverviewPage: React.FC<OverviewPageProps> = ({
  onNavigateTab,
  onOpenCloudImport,
  cloudRefreshNonce,
  onStatusChange,
  updateInfo,
  onOpenAbout,
}) => {
  const { t, i18n } = useTranslation()
  const [stats, setStats] = useState<StatsData | null>(null)
  const [config, setConfig] = useState<GatewayConfig | null>(null)
  const [logsUnavailable, setLogsUnavailable] = useState(false)
  const [failedSections, setFailedSections] = useState<string[]>([])
  const [lastFullRefresh, setLastFullRefresh] = useState<string>('')
  const [statusUnknown, setStatusUnknown] = useState(false)
  const [expandedProviderError, setExpandedProviderError] = useState<string | null>(null)
  const [expandedLogError, setExpandedLogError] = useState<string | number | null>(null)
  const [recentLogs, setRecentLogs] = useState<LogItem[]>([])
  const [chartPoints, setChartPoints] = useState<ChartPoint[]>([])
  const [chartRange, setChartRange] = useState<'24h' | '7d' | '30d'>('24h')
  const [trendTab, setTrendTab] = useState<'requests' | 'tokens' | 'cache' | 'latency'>('requests')
  const [hoverIndex, setHoverIndex] = useState<number | null>(null)
  const [agentList, setAgentList] = useState<any[]>([])
  const [setupPreference, setSetupPreference] = useState(() => localStorage.getItem('overview.dashboard') || '')
  const [agentNudgeDismissed, setAgentNudgeDismissed] = useState(
    () => localStorage.getItem('lapwing.agent-nudge-dismissed') === '1',
  )
  const [loadState, setLoadState] = useState<'loading' | 'ready' | 'error'>('loading')
  const hasLoadedRef = useRef(false)
  const latestLoad = useRef(0)
  const chooseDashboard = (value: string) => {
    try {
      localStorage.setItem('overview.dashboard', value)
    } catch {
      // ignore
    }
    setSetupPreference(value)
    window.dispatchEvent(new Event('lapwing:setup-pref-changed'))
  }
  const [agentsLoaded, setAgentsLoaded] = useState(false)
  const [togglingAgents, setTogglingAgents] = useState<Record<string, boolean>>({})
  const [directConfirmTarget, setDirectConfirmTarget] = useState<{ id: string; name: string; provider?: string } | null>(null)
  const [isPaused, setIsPaused] = useState(false)
  const [isReloading, setIsReloading] = useState(false)
  const [copiedEndpoint, setCopiedEndpoint] = useState(false)
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'error' | 'info' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)
  const onStatusChangeRef = useRef(onStatusChange)
  onStatusChangeRef.current = onStatusChange

  const showToast = useCallback((text: string, type: 'success' | 'error' | 'info' = 'success') => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToastMsg(null)
      toastTimerRef.current = null
    }, 3500)
  }, [])

  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current)
      }
    }
  }, [])

  const loadData = async () => {
    const id = ++latestLoad.current
    try {
      const [s, c, l, ch, agRes] = await Promise.all([
        api.getStats().catch(() => null),
        api.getConfig().catch(() => null),
        api.getLogs({ page: 1, page_size: 6 }).catch(() => null),
        api.getChart(chartRange, 'gateway').catch(() => null),
        api.getAgents().catch(() => null),
      ])
      if (id !== latestLoad.current) return
      const coreReady = Boolean(s?.setup_activity && c?.config && agRes?.agents)
      if (coreReady) {
        hasLoadedRef.current = true
        setLoadState('ready')
      } else if (!hasLoadedRef.current) {
        setLoadState('error')
      }
      const nextFailed: string[] = []
      if (!s) nextFailed.push('stats')
      if (!c) nextFailed.push('config')
      if (!l) nextFailed.push('logs')
      if (!ch) nextFailed.push('chart')
      if (!agRes) nextFailed.push('agents')
      setFailedSections(nextFailed)
      setStatusUnknown(!s)
      if (nextFailed.length === 0) {
        setLastFullRefresh(formatTimeOnly(new Date().toISOString()))
      }
      if (s?.setup_activity?.client_succeeded || s?.setup_activity?.playground_succeeded)
        chooseDashboard('completed')
      if (s) {
        setStats(s)
        if (typeof s.paused === 'boolean') {
          setIsPaused(s.paused)
          onStatusChangeRef.current?.(s.paused)
        }
      }
      if (c) setConfig(c.config)
      setLogsUnavailable(!l)
      if (l) setRecentLogs(l.items ?? [])
      else if (!hasLoadedRef.current) setRecentLogs([])
      if (ch && ch.points) setChartPoints(ch.points)
      if (agRes && agRes.agents) {
        setAgentList(agRes.agents)
        setAgentsLoaded(true)
      } else {
        setAgentsLoaded(true)
      }
    } catch (e) {
      console.error(e)
      setAgentsLoaded(true)
    }
  }

  const performToggleAgent = async (id: string, nextActive: boolean) => {
    setTogglingAgents((prev) => ({ ...prev, [id]: true }))
    try {
      if (nextActive) {
        await api.applyAgent(id)
        showToast(t('overview.toast_agent_connected', { id }), 'success')
      } else {
        await api.restoreAgent(id)
        showToast(t('overview.toast_agent_restored', { id }), 'info')
      }
      await loadData()
    } catch (err: any) {
      showToast(t('overview.toast_agent_toggle_err', { err: err.message }), 'error')
    } finally {
      setTogglingAgents((prev) => ({ ...prev, [id]: false }))
    }
  }

  const handleToggleAgent = async (id: string, name: string, nextActive: boolean, liveAg?: any) => {
    if (togglingAgents[id]) return
    if (nextActive && liveAg?.active_mode === 'direct_provider') {
      setDirectConfirmTarget({ id, name, provider: liveAg.active_provider })
      return
    }
    await performToggleAgent(id, nextActive)
  }

  const handleRestart = async () => {
    if (isReloading) return
    setIsReloading(true)
    try {
      const res = await api.reloadGateway()
      const useFallback = !i18n.language.startsWith('zh') && /[\u4e00-\u9fff]/.test(res.message || '')
      showToast((!useFallback && res.message) || t('overview.reload_success'), 'success')
      await loadData()
    } catch (e: any) {
      showToast(e.message || t('overview.toast_reload_err'), 'error')
    } finally {
      setIsReloading(false)
    }
  }

  const handleTogglePause = async () => {
    try {
      const res = await api.toggleGateway()
      setIsPaused(res.paused)
      onStatusChangeRef.current?.(res.paused)
      if (res.paused) {
        showToast(t('overview.toast_paused'), 'info')
      } else {
        showToast(t('overview.toast_resumed'), 'success')
      }
      await loadData()
    } catch (e: any) {
      showToast(e.message || t('overview.toast_toggle_err'), 'error')
    }
  }

  // Fallback to 00:00..current hour so the chart never renders future points.
  const effectivePoints = useMemo(() => {
    if (chartPoints && chartPoints.length > 0) {
      return chartPoints
    }
    const curH = new Date().getHours()
    const fallback: ChartPoint[] = []
    for (let h = 0; h <= curH; h++) {
      fallback.push({
        label: `${String(h).padStart(2, '0')}:00`,
        total_calls: 0,
        total_tokens: 0,
        avg_latency_ms: 0,
      })
    }
    return fallback
  }, [chartPoints])

  const trendConfig = useMemo(() => {
    const rawCalls = effectivePoints.map((p) => p.total_calls || (p as any).requests || 0)
    const rawTokens = effectivePoints.map((p) => p.total_tokens || (p as any).tokens || 0)
    const rawCacheRates = effectivePoints.map((p) => {
      const total = p.prompt_tokens ?? 0
      const cached = p.cached_tokens || 0
      if (total <= 0 || cached <= 0) return 0
      return Math.min(100, Number(((cached / total) * 100).toFixed(1)))
    })
    const rawLatencies = effectivePoints.map((p) => {
      if (p.timed_calls && p.timed_calls > 0 && p.duration_sum_ms !== undefined) {
        return Number((p.duration_sum_ms / p.timed_calls / 1000).toFixed(2))
      }
      return p.avg_latency_ms ? Number((p.avg_latency_ms / 1000).toFixed(2)) : 0
    })

    if (trendTab === 'requests') {
      const peak = Math.max(...rawCalls, 10)
      const maxVal = Math.ceil(peak * 1.25)
      const yLabels = [
        maxVal,
        Math.round(maxVal * 0.75),
        Math.round(maxVal * 0.5),
        Math.round(maxVal * 0.25),
        0,
      ].map((v) => v.toLocaleString())
      return {
        tab: 'requests',
        color: '#7c3aed',
        gradientStart: '#8b5cf6',
        values: rawCalls,
        maxVal,
        yLabels,
        formatTooltip: (val: number) => t('overview.trend_tooltip', { count: Math.round(val).toLocaleString() }),
      }
    } else if (trendTab === 'tokens') {
      const peak = Math.max(...rawTokens, 1000)
      const maxVal = Math.ceil(peak * 1.25)
      const yLabels = [
        maxVal,
        Math.round(maxVal * 0.75),
        Math.round(maxVal * 0.5),
        Math.round(maxVal * 0.25),
        0,
      ].map((v) => (v >= 1000 ? (v / 1000).toFixed(1) + 'k' : String(v)))
      return {
        tab: 'tokens',
        color: '#6366f1',
        gradientStart: '#818cf8',
        values: rawTokens,
        maxVal,
        yLabels,
        formatTooltip: (val: number) =>
          t('overview.trend_tooltip_token', {
            count: val >= 1000 ? (val / 1000).toFixed(1) + 'k' : Math.round(val).toString(),
          }),
      }
    } else if (trendTab === 'cache') {
      return {
        tab: 'cache',
        color: '#0284c7',
        gradientStart: '#38bdf8',
        values: rawCacheRates,
        maxVal: 100,
        yLabels: ['100%', '75%', '50%', '25%', '0%'],
        formatTooltip: (val: number) => t('overview.trend_tooltip_cache', { rate: `${val.toFixed(1)}%` }),
      }
    } else {
      const peak = Math.max(...rawLatencies, 1.0)
      const maxVal = Number((peak * 1.3).toFixed(1))
      const yLabels = [
        maxVal.toFixed(1) + 's',
        (maxVal * 0.75).toFixed(1) + 's',
        (maxVal * 0.5).toFixed(1) + 's',
        (maxVal * 0.25).toFixed(1) + 's',
        '0.0s',
      ]
      return {
        tab: 'latency',
        color: '#f59e0b',
        gradientStart: '#fbbf24',
        values: rawLatencies,
        maxVal,
        yLabels,
        formatTooltip: (val: number) => t('overview.trend_tooltip_latency', { count: val.toFixed(2) + 's' }),
      }
    }
  }, [trendTab, effectivePoints, t])

  // Map series values into SVG coordinates (width 600, y in [15, 120]).
  const chartCoords = useMemo(() => {
    const { values, maxVal } = trendConfig
    const count = effectivePoints.length
    return values.map((val, i) => {
      const x = count > 1 ? (i / (count - 1)) * 600 : 300
      const ratio = Math.min(Math.max(val / maxVal, 0), 1)
      const y = 120 - ratio * 105
      return { x, y, val, hour: effectivePoints[i]?.label || `${String(i).padStart(2, '0')}:00` }
    })
  }, [trendConfig, effectivePoints])

  const xAxisLabels = useMemo(() => {
    if (chartCoords.length <= 8) {
      return chartCoords.map((c) => c.hour)
    }
    const total = chartCoords.length
    const labelCount = 7
    const step = (total - 1) / (labelCount - 1)
    const res: string[] = []
    for (let i = 0; i < labelCount; i++) {
      const idx = Math.min(total - 1, Math.round(i * step))
      res.push(chartCoords[idx].hour)
    }
    return res
  }, [chartCoords])

  const { pathLine, pathArea } = useMemo(() => {
    if (chartCoords.length === 0) return { pathLine: '', pathArea: '' }
    let line = `M ${chartCoords[0].x.toFixed(1)} ${chartCoords[0].y.toFixed(1)}`
    for (let i = 0; i < chartCoords.length - 1; i++) {
      const p0 = chartCoords[i === 0 ? 0 : i - 1]
      const p1 = chartCoords[i]
      const p2 = chartCoords[i + 1]
      const p3 = chartCoords[i + 2] || p2

      const cp1x = p1.x + (p2.x - p0.x) / 6
      const cp1y = p1.y + (p2.y - p0.y) / 6
      const cp2x = p2.x - (p3.x - p1.x) / 6
      const cp2y = p2.y - (p3.y - p1.y) / 6

      line += ` C ${cp1x.toFixed(1)} ${cp1y.toFixed(1)}, ${cp2x.toFixed(1)} ${cp2y.toFixed(1)}, ${p2.x.toFixed(1)} ${p2.y.toFixed(1)}`
    }
    const area = `${line} L 600 120 L 0 120 Z`
    return { pathLine: line, pathArea: area }
  }, [chartCoords])

  // Default highlight targets the highest peak, or the latest point if all values are zero.
  const peakIndex = useMemo(() => {
    const vals = trendConfig.values
    if (vals.length === 0) return 0
    let maxIdx = vals.length - 1
    let maxV = 0
    for (let i = 0; i < vals.length; i++) {
      if (vals[i] > maxV) {
        maxV = vals[i]
        maxIdx = i
      }
    }
    return maxIdx
  }, [trendConfig.values])

  const activeIndex = hoverIndex !== null ? hoverIndex : peakIndex
  const activeCoord =
    chartCoords[activeIndex] ||
    chartCoords[chartCoords.length - 1] || { x: 300, y: 145, val: 0, hour: '00:00' }

  const handleSvgMouseMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const rect = e.currentTarget.getBoundingClientRect()
    const mouseX = e.clientX - rect.left
    const percent = Math.max(0, Math.min(1, mouseX / rect.width))
    const index = Math.round(percent * (chartCoords.length - 1))
    setHoverIndex(index)
  }

  useEffect(() => {
    loadData()
    const timer = setInterval(loadData, 10000)
    return () => { clearInterval(timer); latestLoad.current++ }
  }, [chartRange])

  useEffect(() => {
    if (!cloudRefreshNonce) return
    void loadData()
  }, [cloudRefreshNonce])

  const chartSummary = useMemo(() => {
    let totalCalls = 0
    let peakCalls = 0
    for (const p of chartPoints) {
      const calls = p.total_calls || (p as any).requests || 0
      totalCalls += calls
      if (calls > peakCalls) peakCalls = calls
    }
    return { totalCalls, peakCalls }
  }, [chartPoints])

  const totalProvidersCount = config?.providers ? config.providers.length : (stats?.upstream_count ?? 0)
  const activeProvidersCount = useMemo(() => {
    if (!config?.providers) return stats?.upstream_count ?? 0
    const activeList = config.active_providers
    if (activeList === null || activeList === undefined) return config.providers.length
    const activeSet = new Set(activeList.map((n) => n.toLowerCase()))
    return config.providers.filter((p) => activeSet.has(p.name.toLowerCase())).length
  }, [config, stats?.upstream_count])

  if (loadState !== 'ready' || !stats?.setup_activity || !config) {
    return <section className="space-y-3">
      <h2 className="text-xl font-bold text-label-slate-900">{t('overview.title')}</h2>
      <div role="status" className="rounded-xl border border-slate-200 bg-panel p-5 text-sm text-label-slate-600">
        {loadState === 'loading' ? t('common.loading') : t('setup.unknown')}
        {loadState === 'error' && <button type="button" className="ml-3 cursor-pointer font-semibold text-label-violet-700 hover:underline" onClick={() => void loadData()}>{t('setup.retry')}</button>}
      </div>
    </section>
  }
  const agentConnectedForSetup = agentList.some(
    (a) =>
      a.supports_proxy !== false &&
      a.integration_mode !== 'config_only' &&
      (a.active_mode === 'gateway' || a.active_mode === 'direct_provider' || (!a.active_mode && a.status === 'configured')),
  )
  // The gateway is live once the Playground answers (or a real agent
  // request succeeds); connecting an agent is a follow-up, not a gate.
  const setupDone = stats.setup_activity.client_succeeded || stats.setup_activity.playground_succeeded
  const showSetup = !setupPreference && !setupDone
  const dismissAgentNudge = () => {
    try {
      localStorage.setItem('lapwing.agent-nudge-dismissed', '1')
    } catch {
      // ignore
    }
    setAgentNudgeDismissed(true)
    window.dispatchEvent(new Event('lapwing:setup-pref-changed'))
  }
  const partialSectionsText = failedSections
    .map((sec) => t(`overview.section_${sec}`))
    .join(t('common.list_separator'))
  return (
    <div className="space-y-3.5">
      {toastMsg && (
        <div
          role={toastMsg.type === 'error' ? 'alert' : 'status'}
          className={`fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-lg border text-xs font-medium backdrop-blur-md transition-all transform animate-in fade-in slide-in-from-top-2 duration-200 ${
            toastMsg.type === 'error'
              ? 'bg-rose-50/95 text-label-rose-700 border-rose-200'
              : toastMsg.type === 'info'
              ? 'bg-amber-50/95 text-label-amber-800 border-amber-200'
              : 'bg-emerald-50/95 text-label-emerald-800 border-emerald-200'
          }`}
        >
          {toastMsg.type === 'error' ? (
            <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
          ) : toastMsg.type === 'info' ? (
            <Info className="w-4 h-4 text-label-amber-600 shrink-0" />
          ) : (
            <Check className="w-4 h-4 text-label-emerald-600 shrink-0" />
          )}
          <span>{toastMsg.text}</span>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold text-label-slate-900 tracking-tight">{t('overview.title')}</h2>
          <p className="text-xs text-label-slate-500 mt-0.5">{t('overview.subtitle')}</p>
        </div>

        <div role="group" aria-label={t('overview.gateway_actions')} className="flex items-center gap-2.5 flex-wrap">
          {(() => {
            const gwEndpoint = config?.port
              ? `${config.host && config.host !== '0.0.0.0' ? config.host : '127.0.0.1'}:${config.port}`
              : (typeof window !== 'undefined' && window.location.host) || '127.0.0.1:8399'
            const gwURL = `http://${gwEndpoint}`
            return (
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(gwURL)
                  if (ok) {
                    setCopiedEndpoint(true)
                    showToast(t('overview.toast_endpoint_copied', { url: gwURL }), 'success')
                    setTimeout(() => setCopiedEndpoint(false), 2000)
                  } else {
                    showToast(t('common.copy_failed'), 'error')
                  }
                }}
                title={t('overview.tip_copy_endpoint', { url: gwURL })}
                className={`group flex items-center gap-2 px-3 py-1.5 rounded-xl border text-xs font-medium transition-all shadow-xs cursor-pointer active:scale-95 ${
                  statusUnknown
                    ? 'bg-slate-100/90 text-label-slate-600 border-slate-200/80 hover:bg-slate-200/60'
                    : isPaused
                    ? 'bg-amber-50/90 text-label-amber-700 border-amber-200/80 hover:bg-amber-100/70'
                    : 'bg-emerald-50/80 text-label-emerald-700 border-emerald-200/70 hover:bg-emerald-100/70'
                }`}
              >
                <span className="flex items-center gap-1.5 shrink-0">
                  <span
                    className={`w-2 h-2 rounded-full ${
                      statusUnknown ? 'bg-slate-400' : isPaused ? 'bg-amber-500' : 'bg-emerald-500 animate-pulse'
                    }`}
                  />
                  <span>
                    {statusUnknown
                      ? t('overview.unknown_status')
                      : isPaused
                      ? t('overview.paused_status')
                      : t('overview.running_status')}
                  </span>
                </span>
                <span className={`w-px h-3.5 ${statusUnknown ? 'bg-slate-300' : isPaused ? 'bg-amber-200' : 'bg-emerald-200'}`} />
                <span className="flex items-center gap-1.5 font-mono text-[11px] text-label-slate-600">
                  <Radio className={`w-3.5 h-3.5 ${statusUnknown ? 'text-label-slate-400' : isPaused ? 'text-label-amber-500' : 'text-label-emerald-500'}`} />
                  <span>{gwEndpoint}</span>
                  {copiedEndpoint ? (
                    <Check className="w-3 h-3 text-label-emerald-600" />
                  ) : (
                    <Copy className="w-3 h-3 text-label-slate-400 group-hover:text-label-slate-600 transition-colors" />
                  )}
                </span>
              </button>
            )
          })()}

          <button
            onClick={handleRestart}
            disabled={isReloading}
            title={t('overview.tip_restart')}
            className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-panel border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 active:scale-95 transition-all shadow-xs disabled:opacity-50 cursor-pointer"
          >
            <RotateCcw className={`w-3.5 h-3.5 text-label-slate-500 ${isReloading ? 'animate-spin text-label-violet-600' : ''}`} />
            <span>{isReloading ? t('common.loading') : t('overview.restart')}</span>
          </button>

          <button
            onClick={handleTogglePause}
            title={isPaused ? t('overview.tip_resume') : t('overview.tip_pause')}
            className={`flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl text-white text-xs font-medium active:scale-95 transition-all shadow-sm cursor-pointer ${
              isPaused
                ? 'bg-emerald-600 hover:bg-emerald-700 shadow-emerald-500/20'
                : 'bg-violet-600 hover:bg-violet-700 shadow-violet-500/20'
            }`}
          >
            {isPaused ? (
              <>
                <Play className="w-3.5 h-3.5 fill-current" />
                <span>{t('overview.resume')}</span>
              </>
            ) : (
              <>
                <Power className="w-3.5 h-3.5" />
                <span>{t('overview.stop')}</span>
              </>
            )}
          </button>
        </div>
      </div>

      {failedSections.length > 0 && (
        <div
          role="status"
          className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2 rounded-xl border border-amber-200/80 bg-amber-50/80 text-xs text-label-amber-800"
        >
          <div className="flex items-center gap-2 min-w-0">
            <AlertCircle className="w-3.5 h-3.5 text-label-amber-600 shrink-0" />
            <span>{t('overview.partial_error', { sections: partialSectionsText })}</span>
            {lastFullRefresh && (
              <span className="text-[11px] text-label-amber-700/90 font-mono">
                · {t('overview.last_refresh', { time: lastFullRefresh })}
              </span>
            )}
          </div>
          <button
            type="button"
            onClick={() => void loadData()}
            className="font-semibold text-label-amber-900 hover:underline cursor-pointer shrink-0"
          >
            {t('setup.retry')}
          </button>
        </div>
      )}

      {!showSetup && updateInfo && onOpenAbout && <UpdateBanner info={updateInfo} onView={onOpenAbout} />}

      {showSetup ? (
        <OverviewSetup config={config} activity={stats.setup_activity} agents={agentList} paused={isPaused}
          onNavigate={(tab, extra) => onNavigateTab?.(tab, extra)} onOpenCloudImport={onOpenCloudImport}
          onResume={handleTogglePause} onSkip={() => chooseDashboard('skipped')} />
      ) : <>
      {setupDone && !agentConnectedForSetup && !agentNudgeDismissed && (
        <SetupAgentNudge agents={agentList} onNavigate={(tab, extra) => onNavigateTab?.(tab, extra)} onDismiss={dismissAgentNudge} />
      )}
      {setupPreference === 'skipped' && <button type="button" onClick={() => chooseDashboard('')} className="cursor-pointer text-xs font-medium text-label-violet-700 hover:underline">{t('setup.reopen')}</button>}
      <div className="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-6 gap-3">
        {(() => {
          const availableModelsCount =
            stats?.available_models !== undefined
              ? stats.available_models
              : config?.providers
              ? (() => {
                  const activeList = config.active_providers
                  const activeLower = activeList ? new Set(activeList.map((n) => n.toLowerCase())) : null
                  const unique = new Set<string>()
                  config.providers.forEach((p) => {
                    if (activeLower && !activeLower.has(p.name.toLowerCase())) return
                    ;(p.models || []).forEach((m) => {
                      const st = p.model_status?.[m]
                      if (st === undefined || st.available !== false) unique.add(m)
                    })
                  })
                  return unique.size
                })()
              : 0
          return (
            <div className="bg-panel p-3.5 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between">
              <div className="flex items-center gap-2 text-label-slate-500">
                <Layers className="w-4 h-4 text-label-sky-500" />
                <span className="text-xs font-medium text-label-slate-500">{t('overview.upstreams_and_models')}</span>
              </div>
              <div className="mt-2 flex items-baseline justify-between gap-2">
                <span
                  className="text-xl font-bold text-label-slate-900"
                  title={t('overview.route_capacity', { active: activeProvidersCount, total: totalProvidersCount })}
                >
                  {activeProvidersCount}
                  <span className="text-xs font-medium text-label-slate-400">/{totalProvidersCount}</span>
                </span>
                <span
                  className="text-[10px] font-medium text-label-emerald-700 bg-emerald-50 px-1.5 py-0.5 rounded-md whitespace-nowrap"
                  title={t('overview.model_capacity', { countLabel: availableModelsCount.toLocaleString() })}
                >
                  {t('overview.badge_models', { count: availableModelsCount })}
                </span>
              </div>
            </div>
          )
        })()}

        <div className="bg-panel p-3.5 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between">
          <div className="flex items-center gap-2 text-label-slate-500">
            <MessageSquare className="w-4 h-4 text-label-sky-500" />
            <span className="text-xs font-medium text-label-slate-500">{t('overview.today_requests')}</span>
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-xl font-bold text-label-slate-900">
              {(stats?.requests_today ?? stats?.total_requests ?? 0).toLocaleString()}
            </span>
            {(() => {
              const recordedTotal = (stats?.gateway_requests ?? stats?.total_requests ?? 0).toLocaleString()
              const label = t('overview.recorded_calls', { total: recordedTotal })
              return (
                <span
                  className="text-[10px] font-medium text-label-slate-500 bg-slate-100 px-1.5 py-0.5 rounded-md whitespace-nowrap"
                  title={label}
                >
                  {label}
                </span>
              )
            })()}
          </div>
        </div>

        <div className="bg-panel p-3.5 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between">
          <div className="flex items-center gap-2 text-label-slate-500">
            <Database className="w-4 h-4 text-label-violet-500" />
            <span className="text-xs font-medium text-label-slate-500">{t('overview.today_tokens')}</span>
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-xl font-bold text-label-slate-900">
              {(() => {
                const tok = stats?.tokens_today ?? stats?.total_tokens ?? 0
                if (tok >= 1_000_000) return `${(tok / 1_000_000).toFixed(1)}M`
                if (tok >= 1_000) return `${(tok / 1_000).toFixed(1)}K`
                return tok.toLocaleString()
              })()}
            </span>
            <span className="text-[10px] font-medium text-label-slate-400 bg-slate-100 px-1.5 py-0.5 rounded-md whitespace-nowrap">
              Tokens
            </span>
          </div>
        </div>

        <div className="bg-panel p-3.5 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between">
          <div className="flex items-center gap-2 text-label-slate-500">
            <Sparkles className="w-4 h-4 text-label-sky-500" />
            <span className="text-xs font-medium text-label-slate-500">{t('overview.cache_hit_rate')}</span>
          </div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            {(() => {
              // Older desktop servers already expose today's input count in daily_stats.
              const today = new Date().toLocaleDateString('sv-SE')
              const input = stats?.prompt_tokens_today ?? stats?.daily_stats?.find(day => day.date === today)?.input_tokens
              const cachedToday = stats?.cached_tokens_today ?? 0
              const hitRate = input ? `${Math.min(100, (cachedToday * 100) / input).toFixed(1)}%` : '—'
              const formattedCached =
                cachedToday >= 1_000_000_000
                  ? `${(cachedToday / 1_000_000_000).toFixed(1)}B`
                  : cachedToday >= 1_000_000
                  ? `${(cachedToday / 1_000_000).toFixed(1)}M`
                  : cachedToday >= 1_000
                  ? `${(cachedToday / 1_000).toFixed(1)}K`
                  : cachedToday > 0
                  ? cachedToday.toLocaleString()
                  : ''
              return (
                <>
                  <span title={t('overview.cache_definition')} className="text-xl font-bold text-label-slate-900">
                    {hitRate}
                  </span>
                  <span
                    className={`text-[10px] font-medium px-1.5 py-0.5 rounded-md whitespace-nowrap ${
                      cachedToday > 0 ? 'text-label-sky-700 bg-sky-50' : 'text-label-slate-400 bg-slate-100'
                    }`}
                    title={cachedToday > 0 ? t('overview.cached_volume', { volume: formattedCached }) : undefined}
                  >
                    {formattedCached || t('overview.badge_no_cache')}
                  </span>
                </>
              )
            })()}
          </div>
        </div>

        <div className="bg-panel p-3.5 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between">
          <div className="flex items-center gap-2 text-label-slate-500">
            <Zap className="w-4 h-4 text-label-amber-500" />
            <span className="text-xs font-medium text-label-slate-500">{t('overview.avg_latency')}</span>
          </div>
          <div className="mt-2 flex items-baseline justify-between">
            <span className="text-xl font-bold text-label-slate-900">
              {(() => {
                const lat = stats?.avg_duration_ms ?? stats?.avg_latency_ms ?? 0
                if (lat <= 0) return '—'
                if (lat < 1000) return `${lat} ms`
                return `${(lat / 1000).toFixed(1)} s`
              })()}
            </span>
            <span className="text-[10px] font-medium text-label-amber-700 bg-amber-50 px-1.5 py-0.5 rounded-md">
              {t('overview.badge_avg')}
            </span>
          </div>
        </div>

        <div className="bg-panel p-3.5 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between">
          <div className="flex items-center gap-2 text-label-slate-500">
            <ShieldCheck className="w-4 h-4 text-label-violet-500" />
            <span className="text-xs font-medium text-label-slate-500">{t('overview.success_rate')}</span>
          </div>
          {(() => {
            const upstreamCount = config?.providers ? config.providers.length : (stats?.upstream_count ?? 0)
            const hasNoProviders = config !== null && upstreamCount === 0
            if (hasNoProviders) {
              return (
                <div className="mt-2 flex items-center justify-between gap-2">
                  <span className="text-xl font-bold text-label-slate-400">-</span>
                  <button
                    type="button"
                    onClick={() => onNavigateTab?.('providers', { action: 'add' })}
                    className="inline-flex items-center gap-1 text-[10px] font-semibold px-2 py-0.5 rounded-md bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 transition-colors cursor-pointer"
                    title={t('overview.cta_add_provider_tip')}
                  >
                    <Plus className="w-2.5 h-2.5" />
                    <span>{t('overview.status_unconfigured')}</span>
                  </button>
                </div>
              )
            }
            if (!stats.total_requests || stats.success_rate === undefined) {
              return <div className="mt-2 text-sm text-label-slate-500">{t('overview.no_requests')}</div>
            }
            const rate = Number(stats.success_rate.toFixed(1))
            return (
              <div className="mt-2 flex items-baseline justify-between">
                <span className="text-xl font-bold text-label-slate-900">{`${rate}%`}</span>
                <span
                  className={`text-[10px] font-medium px-1.5 py-0.5 rounded-md ${
                    rate >= 90 ? 'text-label-emerald-700 bg-emerald-50' : 'text-label-rose-700 bg-rose-50'
                  }`}
                >
                  {rate >= 90 ? t('overview.status_healthy') : t('overview.status_warning')}
                </span>
              </div>
            )
          })()}
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3.5">
        <div className="lg:col-span-7 xl:col-span-8 bg-panel p-4 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col">
          <div className="flex flex-wrap items-center justify-between gap-2 mb-2">
            <div className="flex flex-wrap items-center gap-2.5">
              <div className="flex items-center gap-1.5">
                <BarChart2 className="w-4 h-4 text-label-violet-600" />
                <h3 className="text-sm font-bold text-label-slate-900">{t('overview.gateway_traffic')}</h3>
                <span className="text-[11px] text-label-slate-400">
                  · {chartRange === '24h' ? t('overview.hourly_calls') : t('overview.daily_calls')}
                </span>
              </div>

              <div className="flex items-center bg-slate-100/90 p-0.5 rounded-xl border border-slate-200/60 text-xs">
                {[
                  { id: '24h', label: t('overview.range_24h') },
                  { id: '7d', label: t('overview.range_7d') },
                  { id: '30d', label: t('overview.range_30d') },
                ].map((r) => (
                  <button
                    key={r.id}
                    type="button"
                    onClick={() => setChartRange(r.id as any)}
                    className={`px-2 py-0.5 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                      chartRange === r.id
                        ? 'bg-panel text-label-violet-700 shadow-2xs font-semibold'
                        : 'text-label-slate-500 hover:text-label-slate-700'
                    }`}
                  >
                    {r.label}
                  </button>
                ))}
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {chartSummary.totalCalls > 0 && (
                <div className="flex items-center gap-1.5 text-[11px]">
                  <span className="px-2 py-0.5 rounded-md bg-slate-100 text-label-slate-600 font-medium">
                    {t('overview.peak_calls', { count: chartSummary.peakCalls.toLocaleString() })}
                  </span>
                </div>
              )}

              <div className="flex items-center p-0.5 rounded-xl bg-slate-100 border border-slate-200/60 text-xs">
                <button
                  onClick={() => setTrendTab('requests')}
                  className={`px-2.5 py-0.5 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                    trendTab === 'requests'
                      ? 'bg-violet-600 text-white shadow-xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-800'
                  }`}
                >
                  {t('overview.tab_requests')}
                </button>
                <button
                  onClick={() => setTrendTab('tokens')}
                  className={`px-2.5 py-0.5 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                    trendTab === 'tokens'
                      ? 'bg-indigo-600 text-white shadow-xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-800'
                  }`}
                >
                  {t('overview.tab_tokens')}
                </button>
                <button
                  onClick={() => setTrendTab('cache')}
                  className={`px-2.5 py-0.5 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                    trendTab === 'cache'
                      ? 'bg-sky-600 text-white shadow-xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-800'
                  }`}
                >
                  {t('overview.tab_cache')}
                </button>
                <button
                  onClick={() => setTrendTab('latency')}
                  className={`px-2.5 py-0.5 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                    trendTab === 'latency'
                      ? 'bg-amber-500 text-white shadow-xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-800'
                  }`}
                >
                  {t('overview.tab_latency')}
                </button>
              </div>
            </div>
          </div>

          {chartSummary.totalCalls === 0
            ? <p className="py-10 text-center text-sm text-label-slate-500">{t('overview.no_gateway_calls')}</p>
            : trendTab === 'cache' && !chartPoints.some(point => (point.prompt_tokens ?? 0) > 0)
            ? <p className="py-10 text-center text-sm text-label-slate-500">{t('overview.cache_input_unavailable')}</p>
            : <div className="relative pt-3 pb-1 flex-1 flex flex-col">
            <div className="flex flex-1 min-h-[160px]">
              <div className="flex flex-col justify-between text-[11px] font-mono text-label-slate-400 pr-2.5 pb-6 text-right select-none w-12 shrink-0 transition-all">
                {trendConfig.yLabels.map((label, idx) => (
                  <span key={idx}>{label}</span>
                ))}
              </div>

              <div className="flex-1 relative flex flex-col">
                {(() => {
                  const pct = Math.max(0, Math.min(100, (activeCoord.x / 600) * 100))
                  return (
                    <div
                      className="absolute bg-panel px-2.5 py-1 rounded-xl border border-slate-200 shadow-md text-xs pointer-events-none z-10 flex flex-col items-center whitespace-nowrap transition-all duration-150"
                      style={{
                        left: `${pct}%`,
                        top: `${Math.max(12, activeCoord.y - 10)}px`,
                        transform: `translate(-${pct}%, -100%)`,
                      }}
                    >
                      <span className="text-[10px] text-label-slate-400 font-mono">{activeCoord.hour}</span>
                      <span className="font-bold text-label-slate-900 text-xs">{trendConfig.formatTooltip(activeCoord.val)}</span>
                      <div
                        className="w-1.5 h-1.5 bg-panel border-r border-b border-slate-200 rotate-45 absolute -bottom-1"
                        style={{ left: `calc(${pct}% - 3px)` }}
                      ></div>
                    </div>
                  )
                })()}

                <svg
                  className="w-full flex-1 min-h-[160px] overflow-visible cursor-crosshair"
                  viewBox="0 0 600 135"
                  preserveAspectRatio="none"
                  onMouseMove={handleSvgMouseMove}
                  onMouseLeave={() => setHoverIndex(null)}
                >
                  <defs>
                    <linearGradient id="trendGradient" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor={trendConfig.gradientStart} stopOpacity="0.28" />
                      <stop offset="100%" stopColor={trendConfig.gradientStart} stopOpacity="0.0" />
                    </linearGradient>
                  </defs>

                  <line x1="0" y1="12" x2="600" y2="12" stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                  <line x1="0" y1="39" x2="600" y2="39" stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                  <line x1="0" y1="66" x2="600" y2="66" stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                  <line x1="0" y1="93" x2="600" y2="93" stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                  <line x1="0" y1="120" x2="600" y2="120" stroke="var(--color-slate-200)" strokeWidth="1" />

                  <path
                    d={pathArea}
                    fill="url(#trendGradient)"
                    className="transition-all duration-300"
                  />

                  <path
                    d={pathLine}
                    fill="none"
                    stroke={trendConfig.color}
                    strokeWidth="2.5"
                    strokeLinecap="round"
                    className="transition-all duration-300"
                  />

                  {hoverIndex !== null && (
                    <line
                      x1={activeCoord.x}
                      y1="12"
                      x2={activeCoord.x}
                      y2="120"
                      stroke={trendConfig.color}
                      strokeWidth="1.5"
                      strokeDasharray="3 3"
                      opacity="0.6"
                    />
                  )}

                  <circle
                    cx={activeCoord.x}
                    cy={activeCoord.y}
                    r="4"
                    fill={trendConfig.color}
                    stroke="var(--color-panel)"
                    strokeWidth="2"
                    className="transition-all duration-150 shadow-sm"
                  />
                </svg>

                <div className="flex justify-between text-[11px] font-mono text-label-slate-400 pt-1.5 border-t border-slate-100">
                  {xAxisLabels.map((lbl, idx) => (
                    <span key={idx}>{lbl}</span>
                  ))}
                </div>
              </div>
            </div>
          </div>}
        </div>

        {(() => {
          const proxyAgents = [
            { id: 'codex', name: 'Codex', icon: <CodexIcon className="w-7 h-7 shrink-0" /> },
            { id: 'claude', name: 'Claude Code', icon: <ClaudeCodeIcon className="w-7 h-7 shrink-0" /> },
            { id: 'opencode', name: 'OpenCode', icon: <OpenCodeIcon className="w-7 h-7 shrink-0" /> },
            { id: 'openclaw', name: 'OpenClaw', icon: <OpenClawIcon className="w-7 h-7 shrink-0" /> },
            { id: 'hermes', name: 'Hermes Agent', icon: <HermesIcon className="w-7 h-7 shrink-0" /> },
            { id: 'pi', name: 'Pi', icon: <PiIcon className="w-7 h-7 shrink-0" /> },
            { id: 'agy', name: 'Antigravity CLI', icon: <AntigravityIcon className="w-7 h-7 shrink-0" /> },
          ].map((item) => {
            const liveAg = agentList.find((a) => a.id === item.id)
            const isGateway = liveAg?.active_mode === 'gateway' || (!liveAg?.active_mode && liveAg?.status === 'configured')
            const isDirect = !isGateway && liveAg?.active_mode === 'direct_provider'
            return {
              ...item,
              liveAg,
              isGateway,
              isDirect,
              active: isGateway || isDirect,
              installed: liveAg ? liveAg.cli_installed !== false : true,
            }
          }).sort((a, b) => {
            const score = (x: { active: boolean; installed: boolean }) => (x.active ? 2 : x.installed ? 1 : 0)
            return score(b) - score(a)
          })
          const installedCount = proxyAgents.filter((a) => a.installed).length
          const connectedCount = proxyAgents.filter((a) => a.installed && a.active).length
          const MAX_HOME_AGENTS = 5
          const visibleAgents = proxyAgents.slice(0, MAX_HOME_AGENTS)
          const hiddenCount = Math.max(0, proxyAgents.length - visibleAgents.length)
          return (
            <div className="lg:col-span-5 xl:col-span-4 bg-panel p-4 rounded-2xl border border-slate-200/80 shadow-xs flex flex-col justify-between min-w-0">
              <div>
                <div className="flex items-center justify-between mb-2 gap-2">
                  <div className="flex items-center gap-2 min-w-0">
                    <Layers className="w-4 h-4 text-label-violet-600 shrink-0" />
                    <h3 className="text-sm font-bold text-label-slate-900 truncate">
                      {t('overview.connected_agents')} ({connectedCount}/{installedCount > 0 ? installedCount : proxyAgents.length})
                    </h3>
                  </div>
                  <button
                    onClick={() => onNavigateTab && onNavigateTab('agents')}
                    className="text-xs text-label-violet-600 hover:text-label-violet-700 font-medium cursor-pointer shrink-0"
                  >
                    {t('overview.manage')} &gt;
                  </button>
                </div>

                <div className="space-y-1.5">
                  {!agentsLoaded ? (
                    <div className="py-6 text-center text-xs text-label-slate-400">{t('common.loading')}</div>
                  ) : proxyAgents.every((a) => !a.installed) ? (
                    <button
                      type="button"
                      onClick={() => onNavigateTab && onNavigateTab('agents')}
                      className="w-full py-6 px-3 rounded-xl border border-dashed border-slate-200 bg-slate-50/70 hover:bg-slate-100/70 text-xs font-medium text-label-slate-600 hover:text-label-violet-700 transition-colors cursor-pointer text-center"
                    >
                      {t('overview.detect_agents')}
                    </button>
                  ) : (
                    <>
                      {visibleAgents.map((item) => {
                        const isBusy = Boolean(togglingAgents[item.id])
                        const statusText = item.isDirect
                          ? t('overview.agent_direct')
                          : item.isGateway
                          ? t('overview.agent_connected')
                          : t('overview.status_unconnected')
                        const statusTitle = item.isDirect && item.liveAg?.active_provider
                          ? t('overview.agent_direct_title', { provider: item.liveAg.active_provider })
                          : undefined
                        return (
                          <div
                            key={item.id}
                            className={`flex items-center justify-between gap-2 px-2 py-1.5 rounded-xl border transition-all min-w-0 ${
                              item.installed
                                ? 'border-slate-100 hover:border-slate-200'
                                : 'border-dashed border-slate-200 bg-slate-50/75'
                            }`}
                          >
                            <div className="flex items-center gap-2 min-w-0">
                              <div className={item.installed ? 'shrink-0' : 'grayscale opacity-45 shrink-0'}>{item.icon}</div>
                              <h4 className={`text-xs font-bold leading-tight truncate ${item.installed ? 'text-label-slate-900' : 'text-label-slate-400'}`}>
                                {item.name}
                              </h4>
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {!item.installed ? (
                                <button
                                  type="button"
                                  onClick={() => onNavigateTab && onNavigateTab('agents')}
                                  className="px-2 py-0.5 rounded-lg bg-slate-200/80 hover:bg-slate-300/80 text-label-slate-600 text-[11px] font-medium transition-colors cursor-pointer whitespace-nowrap"
                                  title={t('agents.install_prompt', { name: item.name })}
                                >
                                  {t('agents.btn_go_install')}
                                </button>
                              ) : (
                                <>
                                  <span
                                    title={statusTitle}
                                    className={`flex items-center gap-1 text-[11px] font-medium whitespace-nowrap ${
                                      item.isDirect
                                        ? 'text-label-sky-600'
                                        : item.isGateway
                                        ? 'text-label-emerald-600'
                                        : 'text-label-slate-400'
                                    }`}
                                  >
                                    <span
                                      className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                                        item.isDirect
                                          ? 'bg-sky-500'
                                          : item.isGateway
                                          ? 'bg-emerald-500'
                                          : 'bg-slate-300'
                                      }`}
                                    ></span>
                                    {statusText}
                                  </span>
                                  <label
                                    className={`relative inline-flex items-center ${
                                      isBusy ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer'
                                    }`}
                                  >
                                    <input
                                      type="checkbox"
                                      aria-label={t('overview.toggle_agent', { name: item.name })}
                                      checked={item.active}
                                      disabled={isBusy}
                                      onChange={(e) => handleToggleAgent(item.id, item.name, e.target.checked, item.liveAg)}
                                      className="sr-only peer"
                                    />
                                    <div
                                      className={`w-8 h-4.5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-3.5 after:w-3.5 after:transition-all ${
                                        item.isDirect ? 'peer-checked:bg-sky-500' : 'peer-checked:bg-emerald-500'
                                      }`}
                                    ></div>
                                  </label>
                                </>
                              )}
                            </div>
                          </div>
                        )
                      })}
                      {hiddenCount > 0 && (
                        <button
                          type="button"
                          onClick={() => onNavigateTab && onNavigateTab('agents')}
                          className="w-full flex items-center justify-center gap-1 px-2.5 py-2 rounded-xl border border-dashed border-slate-200 bg-slate-50/60 hover:bg-violet-50/60 hover:border-violet-200 text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer"
                        >
                          <span>{t('overview.more_agents', { total: proxyAgents.length, hidden: hiddenCount })}</span>
                          <ChevronRight className="w-3.5 h-3.5 shrink-0" />
                        </button>
                      )}
                    </>
                  )}
                </div>
              </div>
            </div>
          )
        })()}
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-3.5">
        <div className="bg-panel p-4 rounded-2xl border border-slate-200/80 shadow-xs">
          <div className="flex flex-wrap items-center justify-between gap-2 mb-2.5">
            <div className="flex items-center gap-2">
              <Cloud className="w-4 h-4 text-label-sky-500" />
              <h3 className="text-sm font-bold text-label-slate-900">
                {t('overview.routing_status')}
              </h3>
              <span className="text-[11px] font-medium text-label-slate-500 bg-slate-100 px-1.5 py-0.5 rounded-md">
                {t('overview.enabled_count', { count: activeProvidersCount, total: totalProvidersCount })}
              </span>
            </div>
            <div className="flex items-center gap-2">
              {config?.providers && config.providers.length > 0 && (
                <button
                  type="button"
                  onClick={() => onNavigateTab && onNavigateTab('providers')}
                  className="text-xs font-medium text-label-violet-600 hover:text-label-violet-700 flex items-center gap-0.5 cursor-pointer"
                >
                  <span>{t('overview.manage_routes')}</span>
                  <ChevronRight className="w-3.5 h-3.5" />
                </button>
              )}
              <button
                type="button"
                onClick={() => onNavigateTab && onNavigateTab('providers', { action: 'add' })}
                className="text-xs font-medium text-label-violet-600 hover:text-label-violet-700 bg-violet-50 hover:bg-violet-100 px-2.5 py-1 rounded-lg transition-colors cursor-pointer"
              >
                + {t('overview.add_upstream')}
              </button>
            </div>
          </div>

          {config?.providers && config.providers.length > 0 && activeProvidersCount === 0 && (
            <p className="mb-2 rounded-lg bg-amber-50/80 border border-amber-200/70 px-3 py-1.5 text-xs text-label-amber-800">
              {t('overview.no_active_routes')}
            </p>
          )}

          <div className="divide-y divide-slate-100">
            {config?.providers && config.providers.length > 0 ? (
              config.providers.slice(0, 5).map((p, idx) => {
                const activeList = config.active_providers
                const lowerName = p.name.toLowerCase()
                const activeIdx =
                  activeList === null || activeList === undefined
                    ? idx
                    : activeList.findIndex((n) => n.toLowerCase() === lowerName)
                const isActive =
                  activeList === null || activeList === undefined ? true : activeIdx !== -1
                const priorityLabel = isActive && activeIdx >= 0 ? `P${activeIdx + 1}` : 'OFF'
                const pStat = stats?.providers?.find((sp) => sp.name === p.name)
                const isDegraded =
                  pStat?.status === 'degraded' || pStat?.status === 'offline' || pStat?.status === 'error'
                const errorOpen = expandedProviderError === p.name
                const baseDisplayName =
                  p.name === 'gcp'
                    ? 'Google Vertex AI (gcp)'
                    : p.name === 'aistudio'
                    ? 'Google AI Studio (aistudio)'
                    : p.name === 'openrouter'
                    ? 'OpenRouter (openrouter)'
                    : p.name === 'nvidia'
                    ? 'NVIDIA NIM (nvidia)'
                    : p.name === 'deepseek'
                    ? 'DeepSeek (deepseek)'
                    : `${p.name} (${p.type})`
                return (
                  <div key={p.name} className="py-2">
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-2.5 min-w-0">
                        {getProviderIcon(p.name, 'w-5 h-5 shrink-0')}
                        <span className="text-xs font-semibold text-label-slate-800 truncate">
                          {p.label ? formatProviderLabel(p) : baseDisplayName}
                        </span>
                      </div>
                      <div className="flex items-center gap-2.5 shrink-0">
                        {!isActive ? (
                          <span className="flex items-center gap-1 text-[11px] text-label-slate-400 font-medium">
                            <span className="w-1.5 h-1.5 rounded-full bg-slate-300"></span>
                            {t('common.offline')}
                          </span>
                        ) : isDegraded ? (
                          <span className="flex items-center gap-1.5 text-[11px] text-label-rose-600 font-medium">
                            <span className="w-1.5 h-1.5 rounded-full bg-rose-500"></span>
                            <span title={pStat?.last_error}>{t('overview.status_warning')}</span>
                            {pStat?.last_error && (
                              <button
                                type="button"
                                aria-expanded={errorOpen}
                                onClick={() => setExpandedProviderError(errorOpen ? null : p.name)}
                                className="text-[10px] underline hover:text-label-rose-800 cursor-pointer"
                              >
                                {t('overview.failure_reason')}
                              </button>
                            )}
                          </span>
                        ) : pStat?.status !== 'healthy' ? (
                          <span className="text-xs text-label-slate-500">{t('providers.status_untested')}</span>
                        ) : (
                          <span
                            className="flex items-center gap-1 text-[11px] text-label-emerald-600 font-medium"
                            title={pStat?.last_check || undefined}
                          >
                            <span className="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>
                            {t('overview.status_normal')}
                          </span>
                        )}
                        <span
                          className={`text-[10px] font-mono font-semibold px-2 py-0.5 rounded border ${
                            priorityLabel === 'OFF'
                              ? 'bg-slate-100 text-label-slate-400 border-slate-200/60'
                              : priorityLabel === 'P1'
                              ? 'bg-amber-50 text-label-amber-700 border-amber-200/60'
                              : 'bg-violet-50 text-label-violet-700 border-violet-200/60'
                          }`}
                        >
                          {priorityLabel}
                        </span>
                        <button
                          type="button"
                          onClick={() => onNavigateTab?.('providers', { selectedId: p.name })}
                          title={t('overview.tip_view_provider')}
                          aria-label={t('overview.tip_view_provider')}
                          className="text-label-slate-400 hover:text-label-violet-600 hover:bg-slate-50 p-1.5 rounded-lg transition-all cursor-pointer"
                        >
                          <MoreVertical className="w-4 h-4" />
                        </button>
                      </div>
                    </div>
                    {isActive && isDegraded && errorOpen && pStat?.last_error && (
                      <p role="alert" className="mt-1.5 rounded-lg bg-rose-50/90 border border-rose-200/70 px-2.5 py-1.5 text-[11px] font-mono text-label-rose-700 break-all">
                        {pStat.last_error}
                      </p>
                    )}
                  </div>
                )
              })
            ) : (
              <div className="py-6 text-center text-xs text-label-slate-400">
                {t('providers.empty_providers')}
              </div>
            )}
          </div>
        </div>

        <div className="bg-panel p-4 rounded-2xl border border-slate-200/80 shadow-xs">
          <div className="flex items-center justify-between mb-2.5">
            <div className="flex items-center gap-2">
              <ListOrdered className="w-4 h-4 text-label-violet-600" />
              <h3 className="text-sm font-bold text-label-slate-900">{t('overview.recent_requests')}</h3>
            </div>
            <button
              onClick={() => onNavigateTab && onNavigateTab('logs')}
              className="text-xs font-medium text-label-violet-600 hover:text-label-violet-700 flex items-center gap-0.5"
            >
              <span>{t('overview.view_all')}</span>
              <ChevronRight className="w-3.5 h-3.5" />
            </button>
          </div>

          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead>
                <tr className="text-label-slate-400 border-b border-slate-100 text-[11px] whitespace-nowrap">
                  <th className="pb-1.5 pr-2 font-medium">{t('overview.th_time')}</th>
                  <th className="pb-1.5 px-2 font-medium">{t('overview.th_model')}</th>
                  <th className="pb-1.5 px-2 font-medium">{t('overview.th_upstream')}</th>
                  <th className="pb-1.5 px-2 font-medium text-center">{t('overview.th_status')}</th>
                  <th className="pb-1.5 pl-2 font-medium text-right">{t('overview.th_duration')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100 font-mono text-[11px]">
                {recentLogs.length > 0 ? (
                  recentLogs.slice(0, 6).map((log) => {
                    const isSuccess = log.success !== false
                    const statusCode = log.status_code || (isSuccess ? 200 : 500)
                    const logErrText = log.error_msg || log.error_message
                    const logErrOpen = expandedLogError === log.id
                    return (
                      <React.Fragment key={log.id}>
                        <tr className="hover:bg-slate-50/70">
                          <td className="py-2 pr-2 text-label-slate-500 whitespace-nowrap">
                            {formatTimeOnly(log.timestamp || log.created_at)}
                          </td>
                          <td className="py-2 px-2 font-semibold text-label-slate-800 truncate max-w-[140px]" title={log.requested_model || log.model}>
                            {log.requested_model || log.model}
                          </td>
                          <td className="py-2 px-2 text-label-slate-500 whitespace-nowrap">
                            {log.provider || (log.source === 'session_log' ? t('logs.badge_direct') : '-')}
                          </td>
                          <td className="py-2 px-2 text-center whitespace-nowrap">
                            {log.source === 'session_log' ? (
                              <span className="text-label-slate-500">{t('logs.badge_session_log')}</span>
                            ) : !isSuccess && logErrText ? (
                              <button
                                type="button"
                                aria-expanded={logErrOpen}
                                title={logErrText}
                                onClick={() => setExpandedLogError(logErrOpen ? null : log.id)}
                                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full font-mono text-[10px] font-semibold bg-rose-50 text-label-rose-700 hover:bg-rose-100/80 cursor-pointer"
                              >
                                <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
                                {statusCode}
                              </button>
                            ) : (
                              <span
                                title={logErrText}
                                className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full font-mono text-[10px] font-semibold ${
                                  isSuccess
                                    ? 'bg-emerald-50 text-label-emerald-700'
                                    : 'bg-rose-50 text-label-rose-700'
                                }`}
                              >
                                <span className={`w-1.5 h-1.5 rounded-full ${isSuccess ? 'bg-emerald-500' : 'bg-rose-500'}`} />
                                {statusCode}
                              </span>
                            )}
                          </td>
                          <td className="py-2 pl-2 text-right text-label-slate-600 whitespace-nowrap">
                            {typeof log.duration_ms === 'number' && log.duration_ms > 0
                              ? log.duration_ms >= 1000
                                ? `${(log.duration_ms / 1000).toFixed(1)} s`
                                : `${log.duration_ms} ms`
                              : '-'}
                          </td>
                        </tr>
                        {!isSuccess && logErrOpen && logErrText && (
                          <tr>
                            <td colSpan={5} className="pb-2 pt-0.5">
                              <p role="alert" className="rounded-lg bg-rose-50/90 border border-rose-200/70 px-2.5 py-1.5 text-[11px] font-mono text-label-rose-700 break-all">
                                {logErrText}
                              </p>
                            </td>
                          </tr>
                        )}
                      </React.Fragment>
                    )
                  })
                ) : (
                  <tr>
                    <td colSpan={5} className="py-4 text-center text-label-slate-400 font-sans">
                      {t(logsUnavailable ? 'overview.logs_failed' : 'overview.no_requests')}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      </>}

      <ConfirmModal
        isOpen={Boolean(directConfirmTarget)}
        onClose={() => setDirectConfirmTarget(null)}
        onConfirm={async () => {
          const target = directConfirmTarget
          setDirectConfirmTarget(null)
          if (target) {
            await performToggleAgent(target.id, true)
          }
        }}
        variant="warning"
        title={t('overview.confirm_overwrite_direct_title')}
        description={t('overview.confirm_overwrite_direct_desc', {
          name: directConfirmTarget?.name || '',
          provider: directConfirmTarget?.provider || '-',
        })}
        confirmText={t('overview.confirm_overwrite_direct_btn')}
      />
    </div>
  )
}
