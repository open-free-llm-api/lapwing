import { ModalSurface } from '../components/ModalSurface'
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  api,
  ClientUsageStat,
  LogItem,
  LogsAnalyticsResponse,
  ModelUsageStat,
  ProviderUsageStat,
} from '../api'
import {
  Search,
  Check,
  RefreshCw,
  X,
  ChevronLeft,
  ChevronRight,
  ChevronDown,
  ChevronUp,
  HelpCircle,
  Trash2,
  ArrowUpDown,
  ArrowUp,
  ArrowDown,
  Filter,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getClientIcon, getProviderIcon } from '../components/ProviderIcons'
import { CustomSelect } from '../components/CustomSelect'
import { ConfirmModal } from '../components/ConfirmModal'
import { copyToClipboard } from '../utils/clipboard'

interface LogsPageProps {
  initialProvider?: string | null
}

type MetricKey = 'requests' | 'tokens' | 'cache_hit_rate' | 'success_rate'
type ActiveTab = 'logs' | 'clients' | 'providers' | 'models'
type SortField = 'name' | 'requests' | 'total_tokens' | 'cache_hit_rate' | 'success_rate' | 'avg_tps' | 'avg_ttft_ms'
type SortDir = 'asc' | 'desc'

const AGENT_CLIENTS = ['Claude Code', 'Codex', 'Antigravity', 'OpenCode', 'OpenClaw', 'Hermes Agent', 'Pi'] as const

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

const formatFullDateTime = (raw?: string) => {
  if (!raw) return '-'
  try {
    const d = new Date(raw)
    if (isNaN(d.getTime())) return raw
    const year = d.getFullYear()
    const month = String(d.getMonth() + 1).padStart(2, '0')
    const day = String(d.getDate()).padStart(2, '0')
    const h = String(d.getHours()).padStart(2, '0')
    const m = String(d.getMinutes()).padStart(2, '0')
    const s = String(d.getSeconds()).padStart(2, '0')
    return `${year}-${month}-${day} ${h}:${m}:${s}`
  } catch {
    return raw
  }
}

const formatCompactCount = (value?: number | null): string => {
  const n = typeof value === 'number' && Number.isFinite(value) ? value : 0
  if (n <= 0) return '0'
  if (n < 10_000) return Math.round(n).toLocaleString()
  if (n < 1_000_000) {
    const k = n / 1_000
    return `${k >= 100 ? Math.round(k) : Number(k.toFixed(1))}K`
  }
  if (n < 1_000_000_000) {
    const m = n / 1_000_000
    return `${m >= 100 ? Math.round(m) : Number(m.toFixed(1))}M`
  }
  const b = n / 1_000_000_000
  return `${b >= 100 ? Math.round(b) : Number(b.toFixed(1))}B`
}

const formatDurationShort = (ms?: number | null): string => {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '—'
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.round(ms)}ms`
}

const formatDurationSpace = (ms?: number | null): string => {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '-'
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)} s`
  return `${Math.round(ms)} ms`
}

const formatSpeed = (tps?: number | null): string => {
  if (typeof tps !== 'number' || !Number.isFinite(tps) || tps <= 0) return '—'
  return `≈${Math.round(tps)} tok/s`
}

const getUncachedInputTokens = (log: LogItem): number => {
  if (typeof log.uncached_input_tokens === 'number' && Number.isFinite(log.uncached_input_tokens)) {
    return Math.max(0, log.uncached_input_tokens)
  }
  const prompt = log.prompt_tokens ?? log.input_tokens ?? 0
  const cached = log.cached_tokens ?? 0
  return Math.max(0, prompt - cached)
}

const getCompletionTokens = (log: LogItem): number => {
  return Math.max(0, log.completion_tokens ?? log.output_tokens ?? 0)
}

const formatAxisNumber = (val: number, metric: MetricKey, isZh: boolean): string => {
  if (metric === 'cache_hit_rate' || metric === 'success_rate') {
    return `${Math.round(val)}%`
  }
  if (val <= 0) return '0'
  if (isZh) {
    if (val >= 10_000) {
      return new Intl.NumberFormat('zh-CN', {
        notation: 'compact',
        maximumFractionDigits: 1,
      }).format(val)
    }
    if (val >= 1_000) return `${Number((val / 1_000).toFixed(1))}K`
    return `${Math.round(val)}`
  }
  return formatCompactCount(val)
}

export const LogsPage: React.FC<LogsPageProps> = ({ initialProvider }) => {
  const { t, i18n } = useTranslation()
  const isZh = i18n.language.startsWith('zh')

  const [timeRange, setTimeRange] = useState<string>('today')
  const [selectedClient, setSelectedClient] = useState<string>('all')
  const [selectedProvider, setSelectedProvider] = useState<string>(initialProvider || 'all')
  const [selectedModel, setSelectedModel] = useState<string>('all')
  const [selectedStatusCode, setSelectedStatusCode] = useState<string>('all')
  const [search, setSearch] = useState<string>('')
  const [debouncedSearch, setDebouncedSearch] = useState<string>('')

  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(50)
  const [total, setTotal] = useState(0)
  const [logs, setLogs] = useState<LogItem[]>([])
  const [logsUnavailable, setLogsUnavailable] = useState(false)
  const [analyticsUnavailable, setAnalyticsUnavailable] = useState(false)
  const [analytics, setAnalytics] = useState<LogsAnalyticsResponse | null>(null)
  const [selectedLog, setSelectedLog] = useState<LogItem | null>(null)

  const [activeMetric, setActiveMetric] = useState<MetricKey>('tokens')
  const [chartCollapsed, setChartCollapsed] = useState(false)
  const [activeTab, setActiveTab] = useState<ActiveTab>('logs')
  const [hoveredBarIdx, setHoveredBarIdx] = useState<number | null>(null)
  const [clientSort, setClientSort] = useState<{ field: SortField; dir: SortDir }>({
    field: 'requests',
    dir: 'desc',
  })
  const [providerSort, setProviderSort] = useState<{ field: SortField; dir: SortDir }>({
    field: 'requests',
    dir: 'desc',
  })
  const [modelSort, setModelSort] = useState<{ field: SortField; dir: SortDir }>({
    field: 'requests',
    dir: 'desc',
  })

  const [configuredProviders, setConfiguredProviders] = useState<string[]>([])
  const [loading, setLoading] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [lastSyncAt, setLastSyncAt] = useState<number>(0)
  const [nowSec, setNowSec] = useState<number>(() => Math.floor(Date.now() / 1000))
  const [syncBanner, setSyncBanner] = useState<{ text: string; isError?: boolean } | null>(null)
  const [clearModalOpen, setClearModalOpen] = useState(false)
  const [clearing, setClearing] = useState(false)
  const [copiedDetail, setCopiedDetail] = useState(false)

  const reqSeqRef = useRef(0)
  const initialSyncDoneRef = useRef(false)
  const syncBannerTimerRef = useRef<number | null>(null)

  useEffect(() => {
    const timer = window.setInterval(() => {
      setNowSec(Math.floor(Date.now() / 1000))
    }, 30_000)
    return () => window.clearInterval(timer)
  }, [])

  useEffect(() => {
    return () => {
      if (syncBannerTimerRef.current !== null) {
        window.clearTimeout(syncBannerTimerRef.current)
      }
    }
  }, [])

  const showSyncFeedback = useCallback((text: string, isError = false) => {
    if (syncBannerTimerRef.current !== null) {
      window.clearTimeout(syncBannerTimerRef.current)
    }
    setSyncBanner({ text, isError })
    syncBannerTimerRef.current = window.setTimeout(() => {
      setSyncBanner(null)
      syncBannerTimerRef.current = null
    }, 3500)
  }, [])

  useEffect(() => {
    if (initialProvider) {
      setSelectedProvider(initialProvider)
      setPage(1)
    }
  }, [initialProvider])

  // 300ms debounced search
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedSearch(search)
      setPage(1)
    }, 300)
    return () => window.clearTimeout(timer)
  }, [search])

  useEffect(() => {
    api
      .getConfig()
      .then((res) => {
        if (res?.config?.providers) {
          setConfiguredProviders(res.config.providers.map((p) => p.name).filter(Boolean))
        }
      })
      .catch(() => {})
  }, [])

  const buildFilterParams = useCallback(
    (includePaging: boolean): Record<string, string | number> => {
      const params: Record<string, string | number> = {}
      if (includePaging) {
        params.page = page
        params.page_size = pageSize
      }
      if (timeRange) params.time_range = timeRange
      if (selectedClient && selectedClient !== 'all') params.client = selectedClient
      if (selectedProvider && selectedProvider !== 'all') params.provider = selectedProvider
      if (selectedModel && selectedModel !== 'all') params.model = selectedModel
      if (selectedStatusCode === '2xx') {
        params.status_code = '2xx'
      } else if (selectedStatusCode === 'error') {
        params.status = 'error'
      } else if (selectedStatusCode && selectedStatusCode !== 'all') {
        params.status_code = selectedStatusCode
      }
      if (debouncedSearch.trim()) params.keyword = debouncedSearch.trim()
      return params
    },
    [page, pageSize, timeRange, selectedClient, selectedProvider, selectedModel, selectedStatusCode, debouncedSearch]
  )

  const filterParamsRef = useRef(buildFilterParams)
  filterParamsRef.current = buildFilterParams

  const loadData = useCallback(async () => {
    const seq = ++reqSeqRef.current
    setLoading(true)
    try {
      const [logsRes, analyticsRes] = await Promise.all([
        api.getLogs(filterParamsRef.current(true)).catch(() => null),
        api.getLogsAnalytics(filterParamsRef.current(false)).catch(() => null),
      ])
      if (seq !== reqSeqRef.current) return

      setLogsUnavailable(!logsRes)
      setAnalyticsUnavailable(!analyticsRes)
      setAnalytics(analyticsRes)
      if (analyticsRes) {
        if (analyticsRes.last_sync_at && analyticsRes.last_sync_at > 0) {
          setLastSyncAt(analyticsRes.last_sync_at)
        }
      }

      setTotal(logsRes?.total ?? 0)
      if (logsRes?.page_size && logsRes.page_size > 0) {
        setPageSize(logsRes.page_size)
      }
      if (logsRes && logsRes.items && logsRes.items.length > 0) {
        setLogs(logsRes.items)
        setSelectedLog((prev) => {
          if (!prev) return null
          return logsRes.items.find((item) => item.id === prev.id) || null
        })
      } else {
        setLogs([])
        setSelectedLog(null)
      }
    } catch {
      if (seq !== reqSeqRef.current) return
      setLogsUnavailable(true)
      setAnalyticsUnavailable(true)
      setAnalytics(null)
      setLogs([])
      setTotal(0)
      setSelectedLog(null)
    } finally {
      if (seq === reqSeqRef.current) {
        setLoading(false)
      }
    }
  }, [])

  useEffect(() => {
    loadData()
    return () => { reqSeqRef.current++ }
  }, [loadData, buildFilterParams])

  // Silent background sync on mount + periodic auto-refresh (15s & on window focus)
  useEffect(() => {
    const silentSyncAndRefresh = async () => {
      if (document.visibilityState !== 'visible') return
      try {
        const res = await api.syncLogs()
        if (res?.last_sync_at && res.last_sync_at > 0) {
          setLastSyncAt(res.last_sync_at)
        }
      } catch {
        // ignore background sync failures
      }
      await loadData()
    }

    if (!initialSyncDoneRef.current) {
      initialSyncDoneRef.current = true
      api
        .syncLogs()
        .then((res) => {
          if (res?.last_sync_at && res.last_sync_at > 0) {
            setLastSyncAt(res.last_sync_at)
          }
          if ((res?.imported ?? 0) > 0) {
            loadData()
          }
        })
        .catch(() => {})
    }

    const timer = window.setInterval(() => {
      void silentSyncAndRefresh()
    }, 15000)
    const onFocus = () => {
      void silentSyncAndRefresh()
    }
    window.addEventListener('focus', onFocus)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', onFocus)
    }
  }, [loadData])

  const handleManualSync = async () => {
    if (syncing) return
    setSyncing(true)
    try {
      const res = await api.syncLogs()
      if (res?.last_sync_at && res.last_sync_at > 0) {
        setLastSyncAt(res.last_sync_at)
      } else {
        setLastSyncAt(Math.floor(Date.now() / 1000))
      }
      await loadData()
      if ((res?.imported ?? 0) > 0) {
        showSyncFeedback(t('logs.sync_imported', { count: res.imported }))
      } else {
        showSyncFeedback(t('logs.sync_up_to_date'))
      }
    } catch (err: any) {
      showSyncFeedback(err?.message || t('logs.sync_failed'), true)
    } finally {
      setSyncing(false)
    }
  }

  const handleConfirmClearLogs = async () => {
    setClearing(true)
    try {
      await api.clearLogs()
      setClearModalOpen(false)
      setSelectedLog(null)
      setPage(1)
      await loadData()
      showSyncFeedback(t('settings.clear_logs_success'))
    } catch (err: any) {
      showSyncFeedback(err?.message || t('settings.clear_logs_failed'), true)
    } finally {
      setClearing(false)
    }
  }

  const syncTimeLabel = useMemo(() => {
    if (syncing) return t('logs.syncing')
    if (!lastSyncAt) return t('logs.btn_sync')
    const diff = Math.max(0, nowSec - lastSyncAt)
    if (diff < 60) return t('logs.synced_just_now')
    if (diff < 3600) return t('logs.synced_minutes_ago', { n: Math.floor(diff / 60) })
    return t('logs.synced_hours_ago', { n: Math.floor(diff / 3600) })
  }, [syncing, lastSyncAt, nowSec, t])

  const providerSelectOptions = useMemo(() => {
    const set = new Set<string>([...configuredProviders, ...(analytics?.filters?.providers || [])])
    if (selectedProvider && selectedProvider !== 'all') set.add(selectedProvider)
    return [
      { value: 'all', label: t('logs.all_providers') },
      ...Array.from(set)
        .filter(Boolean)
        .sort((a, b) => a.localeCompare(b))
        .map((p) => ({
          value: p,
          label: p,
          icon: getProviderIcon(p, 'w-3.5 h-3.5 shrink-0'),
        })),
    ]
  }, [configuredProviders, analytics, selectedProvider, t])

  const modelSelectOptions = useMemo(() => {
    const set = new Set<string>(analytics?.filters?.models || [])
    if (selectedModel && selectedModel !== 'all') set.add(selectedModel)
    return [
      { value: 'all', label: t('logs.all_models') },
      ...Array.from(set)
        .filter(Boolean)
        .sort((a, b) => a.localeCompare(b))
        .map((m) => ({
          value: m,
          label: m,
        })),
    ]
  }, [analytics, selectedModel, t])

  const statusSelectOptions = useMemo(() => {
    const base = [
      { value: 'all', label: t('logs.status_filter_all') },
      { value: '2xx', label: t('logs.status_filter_2xx') },
      { value: 'error', label: t('logs.status_filter_error') },
    ]
    const codes = analytics?.filters?.status_codes || []
    const extra = codes
      .filter((c) => c > 0)
      .sort((a, b) => a - b)
      .map((c) => ({
        value: String(c),
        label: `HTTP ${c}`,
      }))
    return [...base, ...extra]
  }, [analytics, t])

  const timeRangeOptions = useMemo(
    () => [
      { value: 'today', label: t('logs.range_today') },
      { value: '24h', label: t('logs.range_24h') },
      { value: '7d', label: t('logs.range_7d') },
      { value: '30d', label: t('logs.range_30d') },
      { value: 'all', label: t('logs.range_all') },
    ],
    [t]
  )

  const summary = analytics?.summary || {
    total_requests: total,
    success_requests: 0,
    success_rate: 0,
    total_tokens: 0,
    prompt_tokens: 0,
    uncached_input_tokens: 0,
    completion_tokens: 0,
    cached_tokens: 0,
    reasoning_tokens: 0,
    cache_hit_rate: 0,
    avg_tps: 0,
    avg_ttft_ms: 0,
  }

  const series = analytics?.series || []
  const isHourlySeries = timeRange === 'today' || timeRange === '24h' || timeRange === '1h'

  const getSeriesMetricValue = (pt: (typeof series)[number], metric: MetricKey): number => {
    switch (metric) {
      case 'requests':
        return pt.requests || 0
      case 'tokens':
        return pt.tokens || 0
      case 'cache_hit_rate':
        return pt.cache_hit_rate || 0
      case 'success_rate':
        return pt.success_rate || 0
    }
  }

  const chartMaxVal = useMemo(() => {
    if (activeMetric === 'cache_hit_rate' || activeMetric === 'success_rate') {
      return 100
    }
    const maxRaw = series.reduce((acc, pt) => Math.max(acc, getSeriesMetricValue(pt, activeMetric)), 0)
    if (maxRaw <= 0) return 10
    const magnitude = Math.pow(10, Math.floor(Math.log10(maxRaw)))
    const norm = maxRaw / magnitude
    let nice = 10
    if (norm <= 1.2) nice = 1.2
    else if (norm <= 1.5) nice = 1.5
    else if (norm <= 2) nice = 2
    else if (norm <= 3) nice = 3
    else if (norm <= 4) nice = 4
    else if (norm <= 5) nice = 5
    else if (norm <= 6) nice = 6
    else if (norm <= 8) nice = 8
    return nice * magnitude
  }, [series, activeMetric])

  const activeMetricLabel = useMemo(() => {
    switch (activeMetric) {
      case 'requests':
        return t('logs.kpi_requests')
      case 'tokens':
        return t('logs.kpi_tokens')
      case 'cache_hit_rate':
        return t('logs.kpi_cache_hit_rate')
      case 'success_rate':
        return t('logs.kpi_success_rate')
    }
  }, [activeMetric, t])

  const sortStatsList = <T extends ClientUsageStat | ProviderUsageStat | ModelUsageStat>(
    list: T[],
    sort: { field: SortField; dir: SortDir },
    nameGetter: (item: T) => string
  ): T[] => {
    const copy = [...list]
    copy.sort((a, b) => {
      let va: number | string = 0
      let vb: number | string = 0
      if (sort.field === 'name') {
        va = nameGetter(a).toLowerCase()
        vb = nameGetter(b).toLowerCase()
        const cmp = String(va).localeCompare(String(vb))
        return sort.dir === 'asc' ? cmp : -cmp
      }
      va = a[sort.field] ?? 0
      vb = b[sort.field] ?? 0
      return sort.dir === 'asc' ? va - vb : vb - va
    })
    return copy
  }

  const sortedClients = useMemo(
    () => sortStatsList(analytics?.clients || [], clientSort, (c) => c.client),
    [analytics?.clients, clientSort]
  )

  const sortedProviders = useMemo(
    () => sortStatsList(analytics?.providers || [], providerSort, (p) => p.provider),
    [analytics?.providers, providerSort]
  )

  const sortedModels = useMemo(
    () => sortStatsList(analytics?.models || [], modelSort, (m) => m.model),
    [analytics?.models, modelSort]
  )

  const toggleSort = (
    setter: React.Dispatch<React.SetStateAction<{ field: SortField; dir: SortDir }>>,
    field: SortField
  ) => {
    setter((prev) =>
      prev.field === field
        ? { field, dir: prev.dir === 'desc' ? 'asc' : 'desc' }
        : { field, dir: field === 'name' ? 'asc' : 'desc' }
    )
  }

  const renderSortIcon = (sort: { field: SortField; dir: SortDir }, field: SortField) => {
    if (sort.field !== field) {
      return <ArrowUpDown className="w-3 h-3 text-zinc-400 inline ml-1" />
    }
    return sort.dir === 'desc' ? (
      <ArrowDown className="w-3 h-3 text-label-slate-700 inline ml-1" />
    ) : (
      <ArrowUp className="w-3 h-3 text-label-slate-700 inline ml-1" />
    )
  }

  const hasActiveFilters =
    selectedClient !== 'all' ||
    selectedProvider !== 'all' ||
    selectedModel !== 'all' ||
    selectedStatusCode !== 'all' ||
    debouncedSearch.trim() !== ''

  const resetFilters = () => {
    setSelectedClient('all')
    setSelectedProvider('all')
    setSelectedModel('all')
    setSelectedStatusCode('all')
    setSearch('')
    setDebouncedSearch('')
    setPage(1)
  }

  const currentSelected = selectedLog
  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const startItem = total === 0 ? 0 : (page - 1) * pageSize + 1
  const endItem = Math.min(total, page * pageSize)

  return (
    <div className="space-y-4 pb-8">
      <div data-tour="logs-hint" className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <div>
            <div className="flex items-center gap-1.5">
              <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">
                {t('logs.analytics_title')}
              </h2>
              <div className="relative group inline-flex items-center">
                <button
                  type="button"
                  aria-label={t('logs.dual_source_tooltip_title')}
                  className="p-1 rounded-full text-label-slate-400 hover:text-label-slate-600 hover:bg-slate-100 transition-colors cursor-help"
                >
                  <HelpCircle className="w-4 h-4" />
                </button>
                <div className="pointer-events-none opacity-0 group-hover:opacity-100 group-focus-within:opacity-100 transition-opacity duration-150 absolute left-0 top-full mt-1.5 z-40 w-80 p-3 rounded-xl bg-slate-900 text-white text-[11px] leading-relaxed shadow-xl">
                  <div className="font-semibold text-zinc-100 mb-1">
                    {t('logs.dual_source_tooltip_title')}
                  </div>
                  <p className="text-zinc-400">{t('logs.dual_source_tooltip_desc')}</p>
                </div>
              </div>
            </div>
            <p className="text-xs text-label-slate-500 mt-0.5">{t('logs.analytics_subtitle')}</p>
          </div>
        </div>

        <div className="flex items-center gap-2 flex-wrap justify-end">
          {syncBanner && (
            <span
              className={`px-2.5 py-1 rounded-xl text-[11px] font-medium border animate-in fade-in duration-150 ${
                syncBanner.isError
                  ? 'bg-rose-50 text-label-rose-700 border-rose-200'
                  : 'bg-emerald-50 text-label-emerald-700 border-emerald-200'
              }`}
            >
              {syncBanner.text}
            </span>
          )}

          <button
            type="button"
            onClick={handleManualSync}
            disabled={syncing || loading}
            title={t('logs.sync_tooltip')}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 active:bg-slate-100 text-xs font-medium text-label-slate-700 shadow-2xs transition-all cursor-pointer disabled:opacity-60"
          >
            <RefreshCw className={`w-3.5 h-3.5 text-label-cyan-600 ${syncing || loading ? 'animate-spin' : ''}`} />
            <span>{syncTimeLabel}</span>
          </button>
        </div>
      </div>

      <div className="p-3 bg-panel rounded-2xl border border-slate-200/80 shadow-2xs flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex flex-wrap items-center gap-2.5">
          <div className="w-32">
            <CustomSelect
              value={timeRange}
              onChange={(val) => {
                setTimeRange(val)
                setPage(1)
              }}
              options={timeRangeOptions}
              searchable={false}
              menuMinWidth={150}
            />
          </div>

          <div className="flex items-center gap-1 bg-slate-100/80 p-1 rounded-xl border border-slate-200/60 overflow-x-auto max-w-full">
            <button
              type="button"
              onClick={() => {
                setSelectedClient('all')
                setPage(1)
              }}
              className={`px-2.5 py-1 rounded-lg text-xs font-medium whitespace-nowrap transition-all cursor-pointer ${
                selectedClient === 'all'
                  ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                  : 'text-label-slate-500 hover:text-label-slate-700'
              }`}
            >
              {t('logs.filter_all_short')}
            </button>
            {AGENT_CLIENTS.map((cli) => {
              const isSel = selectedClient.toLowerCase() === cli.toLowerCase()
              return (
                <button
                  key={cli}
                  type="button"
                  onClick={() => {
                    setSelectedClient(isSel ? 'all' : cli)
                    setPage(1)
                  }}
                  title={cli}
                  aria-label={cli}
                  aria-pressed={isSel}
                  className={`inline-flex items-center justify-center px-2 py-1 rounded-lg text-xs font-medium whitespace-nowrap transition-all cursor-pointer ${
                    isSel
                      ? 'bg-panel text-label-slate-900 shadow-2xs ring-2 ring-violet-500/25'
                      : 'text-label-slate-600 hover:bg-panel/70'
                  }`}
                >
                  {getClientIcon(cli, 'w-4 h-4 shrink-0')}
                </button>
              )
            })}
            <button
              type="button"
              onClick={() => {
                setSelectedClient(selectedClient === 'other' ? 'all' : 'other')
                setPage(1)
              }}
              aria-pressed={selectedClient === 'other'}
              className={`px-2.5 py-1 rounded-lg text-xs font-medium whitespace-nowrap transition-all cursor-pointer ${
                selectedClient === 'other'
                  ? 'bg-panel text-label-slate-900 shadow-2xs ring-2 ring-violet-500/25 font-semibold'
                  : 'text-label-slate-500 hover:text-label-slate-700'
              }`}
            >
              {t('logs.filter_other_short')}
            </button>
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2 flex-1 sm:flex-initial justify-end">
          <div className="w-40">
            <CustomSelect
              value={selectedProvider}
              onChange={(val) => {
                setSelectedProvider(val)
                setPage(1)
              }}
              options={providerSelectOptions}
              placeholder={t('logs.all_providers')}
              menuMinWidth={200}
            />
          </div>
          <div className="w-48">
            <CustomSelect
              value={selectedModel}
              onChange={(val) => {
                setSelectedModel(val)
                setPage(1)
              }}
              options={modelSelectOptions}
              placeholder={t('logs.all_models')}
              mono
              menuMinWidth={260}
            />
          </div>
          {hasActiveFilters && (
            <button
              type="button"
              onClick={resetFilters}
              title={t('providers.btn_reset_filters')}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl border border-slate-200 bg-slate-50 hover:bg-slate-100 text-[11px] font-medium text-label-slate-600 cursor-pointer"
            >
              <Filter className="w-3 h-3" />
              <span>{t('logs.btn_reset_filters')}</span>
            </button>
          )}
        </div>
      </div>

      {analyticsUnavailable ? <p role="status" className="rounded-xl border border-slate-200 bg-panel p-4 text-sm text-label-slate-600">
        {t('logs.analytics_unavailable')} <button className="underline" onClick={() => void loadData()}>{t('setup.retry')}</button>
      </p> :
      <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs">
        <div className="grid grid-cols-2 lg:grid-cols-4 border-b border-slate-100">
          <button
            type="button"
            onClick={() => setActiveMetric('requests')}
            className={`text-left px-5 py-4 transition-colors cursor-pointer border-b-2 rounded-tl-2xl ${
              activeMetric === 'requests'
                ? 'border-violet-600 bg-violet-50/35'
                : 'border-transparent hover:bg-slate-50/40'
            }`}
          >
            <div className="text-xs font-medium text-label-slate-500">{t('logs.kpi_requests')}</div>
            <div className="text-2xl font-bold text-label-slate-900 mt-1 tabular-nums tracking-tight">
              {summary.total_requests.toLocaleString()}
            </div>
            <div className="text-[11px] text-label-slate-400 mt-0.5 tabular-nums">
              {t('logs.kpi_requests_sub', { count: summary.success_requests })}
            </div>
          </button>

          <div
            role="button"
            tabIndex={0}
            onClick={() => setActiveMetric('tokens')}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') setActiveMetric('tokens')
            }}
            className={`text-left px-5 py-4 transition-colors cursor-pointer border-b-2 outline-none focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-violet-500/35 ${
              activeMetric === 'tokens'
                ? 'border-violet-600 bg-violet-50/35'
                : 'border-transparent hover:bg-slate-50/40'
            }`}
          >
            <div className="flex items-center gap-1 text-xs font-medium text-label-slate-500">
              <span>{t('logs.kpi_tokens')}</span>
              <span
                className="relative group inline-flex items-center"
                onClick={(e) => e.stopPropagation()}
              >
                <HelpCircle className="w-3.5 h-3.5 text-label-slate-400 hover:text-label-slate-600 cursor-help" />
                <span className="pointer-events-none opacity-0 group-hover:opacity-100 transition-opacity duration-150 absolute left-0 top-full mt-1.5 z-40 w-64 p-2.5 rounded-xl bg-slate-900 text-white text-[11px] leading-relaxed shadow-xl font-normal">
                  <div className="font-semibold mb-1">{t('logs.kpi_tokens_breakdown')}</div>
                  <div className="flex justify-between">
                    <span className="text-zinc-400">{t('logs.col_uncached_input')}:</span>
                    <span className="font-mono">{summary.uncached_input_tokens.toLocaleString()}</span>
                  </div>
                  <div className="flex justify-between">
                    <span className="text-zinc-400">{t('logs.col_output')}:</span>
                    <span className="font-mono">{summary.completion_tokens.toLocaleString()}</span>
                  </div>
                  <div className="flex justify-between">
                    <span className="text-zinc-400">{t('logs.col_cached_hit')}:</span>
                    <span className="font-mono">{summary.cached_tokens.toLocaleString()}</span>
                  </div>
                  <div className="flex justify-between">
                    <span className="text-zinc-400">{t('logs.reasoning_tokens')}:</span>
                    <span className="font-mono">{summary.reasoning_tokens.toLocaleString()}</span>
                  </div>
                </span>
              </span>
            </div>
            <div className="text-2xl font-bold text-label-slate-900 mt-1 tabular-nums tracking-tight">
              {formatCompactCount(summary.total_tokens)}
            </div>
            <div className="text-[11px] text-label-slate-400 mt-0.5 tabular-nums truncate">
              {t('logs.kpi_tokens_sub', {
                input: formatCompactCount(summary.uncached_input_tokens),
                output: formatCompactCount(summary.completion_tokens),
              })}
            </div>
          </div>

          <div
            role="button"
            tabIndex={0}
            onClick={() => setActiveMetric('cache_hit_rate')}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') setActiveMetric('cache_hit_rate')
            }}
            className={`text-left px-5 py-4 transition-colors cursor-pointer border-b-2 outline-none focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-violet-500/35 ${
              activeMetric === 'cache_hit_rate'
                ? 'border-violet-600 bg-violet-50/35'
                : 'border-transparent hover:bg-slate-50/40'
            }`}
          >
            <div className="flex items-center gap-1 text-xs font-medium text-label-slate-500">
              <span>{t('logs.kpi_cache_hit_rate')}</span>
              <span
                className="relative group inline-flex items-center"
                onClick={(e) => e.stopPropagation()}
              >
                <HelpCircle className="w-3.5 h-3.5 text-label-slate-400 hover:text-label-slate-600 cursor-help" />
                <span className="pointer-events-none opacity-0 group-hover:opacity-100 transition-opacity duration-150 absolute right-0 sm:left-0 top-full mt-1.5 z-40 w-60 p-2.5 rounded-xl bg-slate-900 text-white text-[11px] leading-relaxed shadow-xl font-normal">
                  {t('logs.kpi_cache_tooltip', {
                    cached: formatCompactCount(summary.cached_tokens),
                    prompt: formatCompactCount(summary.prompt_tokens),
                  })}
                </span>
              </span>
            </div>
            <div className="text-2xl font-bold text-label-slate-900 mt-1 tabular-nums tracking-tight">
              {summary.cache_hit_rate.toFixed(1)}%
            </div>
            <div className="text-[11px] text-label-slate-400 mt-0.5 tabular-nums">
              {t('logs.kpi_cache_sub', { cached: formatCompactCount(summary.cached_tokens) })}
            </div>
          </div>

          <button
            type="button"
            onClick={() => setActiveMetric('success_rate')}
            className={`text-left px-5 py-4 transition-colors cursor-pointer border-b-2 rounded-tr-2xl ${
              activeMetric === 'success_rate'
                ? 'border-violet-600 bg-violet-50/35'
                : 'border-transparent hover:bg-slate-50/40'
            }`}
          >
            <div className="text-xs font-medium text-label-slate-500">{t('logs.kpi_success_rate')}</div>
            <div className="text-2xl font-bold text-label-slate-900 mt-1 tabular-nums tracking-tight">
              {summary.success_rate.toFixed(1)}%
            </div>
            <div className="text-[11px] text-label-slate-400 mt-0.5 tabular-nums truncate">
              {summary.avg_ttft_ms > 0 || summary.avg_tps > 0
                ? `${summary.avg_ttft_ms > 0 ? `TTFT ≈${formatDurationShort(summary.avg_ttft_ms)}` : ''}${
                    summary.avg_ttft_ms > 0 && summary.avg_tps > 0 ? ' · ' : ''
                  }${summary.avg_tps > 0 ? `≈${Math.round(summary.avg_tps)} tok/s` : ''}`
                : t('logs.kpi_success_sub', {
                    ok: summary.success_requests,
                    total: summary.total_requests,
                  })}
            </div>
          </button>
        </div>

        <div className="relative h-0 flex justify-center">
          <button
            type="button"
            onClick={() => setChartCollapsed((v) => !v)}
            title={chartCollapsed ? t('logs.chart_expand') : t('logs.chart_collapse')}
            aria-label={chartCollapsed ? t('logs.chart_expand') : t('logs.chart_collapse')}
            className="-translate-y-1/2 z-10 w-6 h-6 rounded-full bg-panel border border-slate-200 hover:border-slate-300 hover:bg-slate-50 text-label-slate-500 flex items-center justify-center shadow-2xs transition-all cursor-pointer"
          >
            {chartCollapsed ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronUp className="w-3.5 h-3.5" />}
          </button>
        </div>

        {!chartCollapsed && (
          <div className="px-5 pt-4 pb-5">
            <div className="flex items-center justify-between mb-3">
              <div className="text-xs font-semibold text-label-slate-600">
                {activeMetricLabel} · {isHourlySeries ? t('logs.chart_by_hour') : t('logs.chart_by_day')}
              </div>
              {summary.total_requests > 0 && (
                <div className="text-[11px] text-label-slate-400 tabular-nums">
                  {series.length} {isHourlySeries ? t('logs.chart_unit_hours') : t('logs.chart_unit_days')}
                </div>
              )}
            </div>

            {series.length === 0 ? (
              <div className="h-44 flex items-center justify-center text-xs text-label-slate-400 border border-dashed border-slate-200/80 rounded-xl bg-slate-50/40">
                {loading ? t('common.loading') : t('logs.chart_empty')}
              </div>
            ) : (
              <div className="relative flex gap-2.5 h-48 select-none">
                <div className="flex flex-col justify-between text-right text-[10px] font-mono text-label-slate-400 pb-6 pr-1 shrink-0 w-12">
                  <span>{formatAxisNumber(chartMaxVal, activeMetric, isZh)}</span>
                  <span>{formatAxisNumber((chartMaxVal * 2) / 3, activeMetric, isZh)}</span>
                  <span>{formatAxisNumber(chartMaxVal / 3, activeMetric, isZh)}</span>
                  <span>0</span>
                </div>

                <div className="relative flex-1 flex flex-col min-h-0 min-w-0">
                  {(() => {
                    const width = 720
                    const topPad = 12
                    const bottomY = 144
                    const plotH = bottomY - topPad
                    const metricColor =
                      activeMetric === 'tokens'
                        ? '#4f46e5'
                        : activeMetric === 'cache_hit_rate'
                        ? '#0284c7'
                        : activeMetric === 'success_rate'
                        ? '#10b981'
                        : '#7c3aed'

                    const coords = series.map((pt, idx) => {
                      const val = getSeriesMetricValue(pt, activeMetric)
                      const x = series.length === 1 ? width / 2 : (idx / (series.length - 1)) * width
                      const ratio = chartMaxVal > 0 ? Math.min(1, Math.max(0, val / chartMaxVal)) : 0
                      const y = bottomY - ratio * plotH
                      return { x, y, val, pt, idx }
                    })

                    let lineD = ''
                    let areaD = ''
                    if (coords.length === 1) {
                      lineD = `M 0 ${coords[0].y.toFixed(1)} L ${width} ${coords[0].y.toFixed(1)}`
                      areaD = `${lineD} L ${width} ${bottomY} L 0 ${bottomY} Z`
                    } else if (coords.length > 1) {
                      const segs: string[] = [`M ${coords[0].x.toFixed(1)} ${coords[0].y.toFixed(1)}`]
                      for (let i = 0; i < coords.length - 1; i++) {
                        const p0 = coords[i]
                        const p1 = coords[i + 1]
                        const cx = ((p0.x + p1.x) / 2).toFixed(1)
                        segs.push(`C ${cx} ${p0.y.toFixed(1)}, ${cx} ${p1.y.toFixed(1)}, ${p1.x.toFixed(1)} ${p1.y.toFixed(1)}`)
                      }
                      lineD = segs.join(' ')
                      areaD = `${lineD} L ${coords[coords.length - 1].x.toFixed(1)} ${bottomY} L ${coords[0].x.toFixed(1)} ${bottomY} Z`
                    }

                    const activeCoord = hoveredBarIdx !== null && coords[hoveredBarIdx] ? coords[hoveredBarIdx] : null
                    const leftPercent =
                      activeCoord && series.length > 1 ? (activeCoord.idx / (series.length - 1)) * 100 : 50
                    const clampedLeft = Math.max(12, Math.min(88, leftPercent))

                    return (
                      <div className="relative flex-1 min-h-0">
                        {activeCoord && (
                          <div
                            style={{ left: `${clampedLeft}%` }}
                            className="pointer-events-none absolute top-0 -translate-x-1/2 -translate-y-2 z-30 w-44 p-2.5 rounded-xl bg-slate-900 text-white text-[11px] shadow-xl space-y-1"
                          >
                            <div className="font-mono font-semibold text-violet-300 border-b border-slate-700/80 pb-1">
                              {activeCoord.pt.label}
                            </div>
                            <div className="flex justify-between">
                              <span className="text-zinc-400">{t('logs.kpi_requests')}:</span>
                              <span className="font-mono font-semibold">{activeCoord.pt.requests.toLocaleString()}</span>
                            </div>
                            <div className="flex justify-between">
                              <span className="text-zinc-400">Tokens:</span>
                              <span className="font-mono font-semibold">{formatCompactCount(activeCoord.pt.tokens)}</span>
                            </div>
                            <div className="flex justify-between">
                              <span className="text-zinc-400">{t('logs.kpi_cache_hit_rate')}:</span>
                              <span className="font-mono">{activeCoord.pt.cache_hit_rate.toFixed(1)}%</span>
                            </div>
                            <div className="flex justify-between">
                              <span className="text-zinc-400">{t('logs.kpi_success_rate')}:</span>
                              <span className="font-mono">{activeCoord.pt.success_rate.toFixed(1)}%</span>
                            </div>
                          </div>
                        )}

                        <svg
                          viewBox={`0 0 ${width} 150`}
                          preserveAspectRatio="none"
                          className="absolute inset-0 w-full h-full overflow-visible cursor-crosshair"
                          onMouseMove={(e) => {
                            if (coords.length === 0) return
                            const rect = e.currentTarget.getBoundingClientRect()
                            if (rect.width <= 0) return
                            const relX = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
                            const idx = Math.round(relX * (coords.length - 1))
                            setHoveredBarIdx(idx)
                          }}
                          onMouseLeave={() => setHoveredBarIdx(null)}
                        >
                          <defs>
                            <linearGradient id="logsCurveGradient" x1="0" y1="0" x2="0" y2="1">
                              <stop offset="0%" stopColor={metricColor} stopOpacity="0.26" />
                              <stop offset="100%" stopColor={metricColor} stopOpacity="0.0" />
                            </linearGradient>
                          </defs>

                          <line x1="0" y1={topPad} x2={width} y2={topPad} stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                          <line x1="0" y1={topPad + plotH / 3} x2={width} y2={topPad + plotH / 3} stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                          <line x1="0" y1={topPad + (plotH * 2) / 3} x2={width} y2={topPad + (plotH * 2) / 3} stroke="var(--color-slate-100)" strokeDasharray="4 4" />
                          <line x1="0" y1={bottomY} x2={width} y2={bottomY} stroke="var(--color-slate-200)" strokeWidth="1" />

                          {areaD && <path d={areaD} fill="url(#logsCurveGradient)" />}
                          {lineD && (
                            <path
                              d={lineD}
                              fill="none"
                              stroke={metricColor}
                              strokeWidth="2.5"
                              strokeLinecap="round"
                              vectorEffect="non-scaling-stroke"
                            />
                          )}

                          {activeCoord && (
                            <>
                              <line
                                x1={activeCoord.x}
                                y1={topPad}
                                x2={activeCoord.x}
                                y2={bottomY}
                                stroke={metricColor}
                                strokeWidth="1.5"
                                strokeDasharray="3 3"
                                opacity="0.6"
                              />
                              <circle
                                cx={activeCoord.x}
                                cy={activeCoord.y}
                                r="4.5"
                                fill={metricColor}
                                stroke="var(--color-panel)"
                                strokeWidth="2"
                              />
                            </>
                          )}
                        </svg>
                      </div>
                    )
                  })()}

                  <div className="relative h-6 pt-2 text-[10px] font-mono text-label-slate-400">
                    {series.map((pt, idx) => {
                      const totalPts = series.length
                      const step = totalPts <= 10 ? 1 : Math.ceil(totalPts / 7)
                      const isLast = idx === totalPts - 1
                      const tooCloseToLast = !isLast && totalPts > 10 && totalPts - 1 - idx < Math.max(2, Math.floor(step * 0.6))
                      const showLabel = isLast || (!tooCloseToLast && idx % step === 0)
                      if (!showLabel) return null

                      const displayLabel = /^\d{4}-\d{2}-\d{2}$/.test(pt.label) ? pt.label.slice(5) : pt.label
                      const pct = totalPts === 1 ? 50 : (idx / (totalPts - 1)) * 100
                      const alignClass =
                        totalPts === 1
                          ? '-translate-x-1/2'
                          : idx === 0
                          ? ''
                          : isLast
                          ? '-translate-x-full'
                          : '-translate-x-1/2'

                      return (
                        <span
                          key={`x-${pt.label}-${idx}`}
                          style={{ left: `${pct}%` }}
                          className={`absolute top-2 whitespace-nowrap ${alignClass}`}
                        >
                          {displayLabel}
                        </span>
                      )
                    })}
                  </div>
                </div>
              </div>
            )}
          </div>
        )}
      </div>}

      <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs overflow-hidden flex flex-col">
          <div className="px-4 py-3 border-b border-slate-100 flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-1 bg-slate-100/80 p-1 rounded-xl border border-slate-200/60">
              <button
                type="button"
                onClick={() => setActiveTab('logs')}
                className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${
                  activeTab === 'logs'
                    ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                    : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
              >
                <span>{t('logs.tab_requests')}</span>
                <span className="px-1.5 py-0.2 rounded-md bg-slate-100 text-label-slate-600 font-mono text-[10px]">
                  {total}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setActiveTab('clients')}
                className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${
                  activeTab === 'clients'
                    ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                    : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
              >
                <span>{t('logs.tab_clients')}</span>
                <span className="px-1.5 py-0.2 rounded-md bg-slate-100 text-label-slate-600 font-mono text-[10px]">
                  {analytics?.clients?.length ?? 0}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setActiveTab('providers')}
                className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${
                  activeTab === 'providers'
                    ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                    : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
              >
                <span>{t('logs.tab_providers')}</span>
                <span className="px-1.5 py-0.2 rounded-md bg-slate-100 text-label-slate-600 font-mono text-[10px]">
                  {analytics?.providers?.length ?? 0}
                </span>
              </button>

              <button
                type="button"
                onClick={() => setActiveTab('models')}
                className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${
                  activeTab === 'models'
                    ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                    : 'text-label-slate-500 hover:text-label-slate-700'
                }`}
              >
                <span>{t('logs.tab_models')}</span>
                <span className="px-1.5 py-0.2 rounded-md bg-slate-100 text-label-slate-600 font-mono text-[10px]">
                  {analytics?.models?.length ?? 0}
                </span>
              </button>
            </div>

            <div className="flex items-center gap-2 flex-wrap justify-end flex-1 sm:flex-initial">
              {activeTab === 'logs' && (
                <>
                  <div className="relative min-w-[200px] sm:w-56">
                    <Search className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 text-label-slate-400" />
                    <input
                      type="text"
                      data-search-input="true"
                      placeholder={t('logs.search_id_placeholder')}
                      value={search}
                      onChange={(e) => setSearch(e.target.value)}
                      className="w-full pl-8 pr-8 py-1.5 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 transition-all shadow-2xs"
                    />
                    {search && (
                      <button
                        type="button"
                        onClick={() => {
                          setSearch('')
                          setDebouncedSearch('')
                          setPage(1)
                        }}
                        className="absolute right-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
                        title={t('common.clear_search')}
                      >
                        <X className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>

                  <div className="w-36">
                    <CustomSelect
                      value={selectedStatusCode}
                      onChange={(val) => {
                        setSelectedStatusCode(val)
                        setPage(1)
                      }}
                      options={statusSelectOptions}
                      searchable={false}
                      menuMinWidth={165}
                    />
                  </div>
                </>
              )}

              <button
                type="button"
                onClick={() => setClearModalOpen(true)}
                title={t('logs.btn_clear_logs')}
                className="p-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-rose-50 hover:border-rose-200 text-label-slate-500 hover:text-label-rose-600 transition-colors shadow-2xs cursor-pointer"
              >
                <Trash2 className="w-4 h-4" />
              </button>
            </div>
          </div>

          {activeTab === 'logs' && (
            <>
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead>
                    <tr className="border-b border-slate-100 bg-slate-50/50 text-[11px] text-label-slate-400 font-medium">
                      <th className="py-3 px-4 whitespace-nowrap">{t('logs.col_time')}</th>
                      <th className="py-3 px-3 whitespace-nowrap">{t('logs.col_app')}</th>
                      <th className="py-3 px-3 whitespace-nowrap">{t('logs.col_provider')}</th>
                      <th className="py-3 px-3 whitespace-nowrap">{t('logs.col_model')}</th>
                      <th className="py-3 px-3 text-right whitespace-nowrap">{t('logs.col_uncached_input')}</th>
                      <th className="py-3 px-3 text-right whitespace-nowrap">{t('logs.col_output')}</th>
                      <th className="py-3 px-3 text-right whitespace-nowrap">{t('logs.col_cached_hit')}</th>
                      <th className="py-3 px-3 text-right whitespace-nowrap">{t('logs.col_speed')}</th>
                      <th className="py-3 px-3 text-right whitespace-nowrap">{t('logs.col_ttft')}</th>
                      <th className="py-3 px-4 text-right whitespace-nowrap">{t('logs.col_status')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100 text-[11px]">
                    {logs.length === 0 ? (
                      <tr>
                        <td colSpan={10} className="py-12 text-center text-label-slate-400 text-xs">
                          {loading ? t('common.loading') : t(logsUnavailable ? 'overview.logs_failed' : 'logs.no_logs')}
                        </td>
                      </tr>
                    ) : (
                      logs.map((log) => {
                        const isSelected = currentSelected?.id === log.id
                        const clientLabel = log.client || log.client_name || ''
                        const providerLabel = log.provider || ''
                        const uncachedInput = getUncachedInputTokens(log)
                        const outputTokens = getCompletionTokens(log)
                        const cachedTokens = log.cached_tokens ?? 0
                        const isSessionLog = log.source === 'session_log'
                        const isSuccess = log.success !== false
                        const statusCode = log.status_code || (isSuccess ? 200 : 500)

                        return (
                          <tr
                            key={log.id}
                            onClick={event => {
                              event.currentTarget.querySelector('button')?.focus()
                              setSelectedLog(log)
                            }}
                            className={`cursor-pointer transition-colors ${
                              isSelected
                                ? 'bg-violet-50/70 border-l-2 border-l-violet-600'
                                : 'hover:bg-slate-50/70'
                            }`}
                          >
                            <td
                              className="py-3 px-4 font-mono text-label-slate-500 whitespace-nowrap"
                              title={formatFullDateTime(log.timestamp || log.created_at)}
                            >
                              <button type="button" aria-haspopup="dialog"
                                aria-label={`${t('logs.detail_title')} · ${log.model} · ${formatFullDateTime(log.timestamp || log.created_at)}`}
                                className="cursor-pointer rounded hover:underline">
                                {formatTimeOnly(log.timestamp || log.created_at)}
                              </button>
                            </td>

                            <td className="py-3 px-3 whitespace-nowrap">
                              {clientLabel ? (
                                <span className="inline-flex items-center gap-1.5 font-medium text-label-slate-800">
                                  {getClientIcon(clientLabel, 'w-4 h-4 shrink-0')}
                                  <span>{clientLabel}</span>
                                </span>
                              ) : (
                                <span className="text-label-slate-400 font-mono">-</span>
                              )}
                            </td>

                            <td className="py-3 px-3 whitespace-nowrap">
                              <div className="inline-flex items-center gap-1.5">
                                {providerLabel ? (
                                  <>
                                    {!isSessionLog && getProviderIcon(providerLabel, 'w-3.5 h-3.5 shrink-0')}
                                    <span className="font-medium text-label-slate-700">{providerLabel}</span>
                                  </>
                                ) : isSessionLog ? (
                                  <span className="px-1.5 py-0.2 rounded bg-slate-100 text-label-slate-600 border border-slate-200 text-[10px] font-medium">
                                    {t('logs.badge_direct')}
                                  </span>
                                ) : (
                                  <span className="text-label-slate-400 font-mono">-</span>
                                )}
                                {isSessionLog && (
                                  <span className="px-1.5 py-0.2 rounded bg-cyan-50 text-label-cyan-700 border border-cyan-200/70 text-[10px] font-medium">
                                    {t('logs.badge_session_log')}
                                  </span>
                                )}
                              </div>
                            </td>

                            <td
                              className="py-3 px-3 font-mono font-semibold text-label-slate-900 truncate max-w-[180px]"
                              title={log.requested_model || log.model}
                            >
                              {log.requested_model || log.model || '-'}
                            </td>

                            <td className="py-3 px-3 text-right font-mono text-label-slate-700 tabular-nums whitespace-nowrap">
                              {formatCompactCount(uncachedInput)}
                            </td>

                            <td className="py-3 px-3 text-right font-mono text-label-slate-700 tabular-nums whitespace-nowrap">
                              {formatCompactCount(outputTokens)}
                            </td>

                            <td className="py-3 px-3 text-right font-mono text-label-slate-500 tabular-nums whitespace-nowrap">
                              {cachedTokens > 0 ? formatCompactCount(cachedTokens) : '—'}
                            </td>

                            <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums whitespace-nowrap">
                              {formatSpeed(log.output_tps)}
                            </td>

                            <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums whitespace-nowrap">
                              {formatDurationShort(log.ttft_ms)}
                            </td>

                            <td className="py-3 px-4 text-right whitespace-nowrap">
                              {isSessionLog ? <span className="text-label-slate-500">{t('logs.badge_session_log')}</span> : isSuccess ? (
                                <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-emerald-50 text-label-emerald-700 font-mono text-[10px] font-medium">
                                  <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                                  {statusCode}
                                </span>
                              ) : (
                                <span
                                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-rose-50 text-label-rose-700 font-mono text-[10px] font-medium"
                                  title={log.error_msg}
                                >
                                  <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
                                  {statusCode}
                                </span>
                              )}
                            </td>
                          </tr>
                        )
                      })
                    )}
                  </tbody>
                </table>
              </div>

              <div className="px-4 py-3 border-t border-slate-100 bg-slate-50/40 flex flex-wrap items-center justify-between gap-2 text-xs text-label-slate-500">
                <span>
                  {t('logs.pagination_summary', {
                    start: startItem,
                    end: endItem,
                    total,
                    page,
                    totalPages,
                  })}
                </span>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    disabled={page <= 1 || loading}
                    onClick={() => setPage((p) => Math.max(1, p - 1))}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-700 font-medium transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
                  >
                    <ChevronLeft className="w-3.5 h-3.5" />
                    <span>{t('logs.btn_prev_page')}</span>
                  </button>
                  <span className="px-2 font-mono text-[11px] text-label-slate-600">
                    {page} / {totalPages}
                  </span>
                  <button
                    type="button"
                    disabled={page >= totalPages || loading}
                    onClick={() => setPage((p) => Math.min(totalPages, p + 1))}
                    className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-700 font-medium transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
                  >
                    <span>{t('logs.btn_next_page')}</span>
                    <ChevronRight className="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
            </>
          )}

          {activeTab === 'clients' && (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="border-b border-slate-100 bg-slate-50/50 text-[11px] text-label-slate-500 font-medium select-none">
                    <th
                      onClick={() => toggleSort(setClientSort, 'name')}
                      className="py-3 px-4 cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_client')}
                      {renderSortIcon(clientSort, 'name')}
                    </th>
                    <th
                      onClick={() => toggleSort(setClientSort, 'requests')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_requests')}
                      {renderSortIcon(clientSort, 'requests')}
                    </th>
                    <th
                      onClick={() => toggleSort(setClientSort, 'total_tokens')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      Tokens
                      {renderSortIcon(clientSort, 'total_tokens')}
                    </th>
                    <th
                      onClick={() => toggleSort(setClientSort, 'cache_hit_rate')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_cache_hit_rate')}
                      {renderSortIcon(clientSort, 'cache_hit_rate')}
                    </th>
                    <th
                      onClick={() => toggleSort(setClientSort, 'success_rate')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_success_rate')}
                      {renderSortIcon(clientSort, 'success_rate')}
                    </th>
                    <th
                      onClick={() => toggleSort(setClientSort, 'avg_tps')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_speed')}
                      {renderSortIcon(clientSort, 'avg_tps')}
                    </th>
                    <th
                      onClick={() => toggleSort(setClientSort, 'avg_ttft_ms')}
                      className="py-3 px-4 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_ttft')}
                      {renderSortIcon(clientSort, 'avg_ttft_ms')}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 text-[11px]">
                  {sortedClients.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="py-12 text-center text-label-slate-400 text-xs">
                        {loading ? t('common.loading') : t(analyticsUnavailable ? 'logs.analytics_unavailable' : 'logs.no_logs')}
                      </td>
                    </tr>
                  ) : (
                    sortedClients.map((row) => (
                      <tr
                        key={row.client}
                        onClick={() => {
                          setSelectedClient(row.client)
                          setPage(1)
                          setActiveTab('logs')
                        }}
                        title={t('logs.tip_click_filter_client', { name: row.client })}
                        className="hover:bg-slate-50/80 cursor-pointer transition-colors"
                      >
                        <td className="py-3 px-4 font-medium text-label-slate-900 whitespace-nowrap">
                          <span className="inline-flex items-center gap-2">
                            {getClientIcon(row.client, 'w-4 h-4 shrink-0')}
                            <span>{row.client || '-'}</span>
                          </span>
                        </td>
                        <td className="py-3 px-3 text-right font-mono font-semibold text-label-slate-800 tabular-nums">
                          {row.requests.toLocaleString()}
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-700 tabular-nums">
                          {formatCompactCount(row.total_tokens)}
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums">
                          {row.cache_hit_rate.toFixed(1)}%
                        </td>
                        <td className="py-3 px-3 text-right font-mono tabular-nums">
                          <span
                            className={`px-1.5 py-0.5 rounded-md ${
                              row.success_rate >= 95
                                ? 'bg-emerald-50 text-label-emerald-700'
                                : row.success_rate >= 80
                                ? 'bg-amber-50 text-label-amber-700'
                                : 'bg-rose-50 text-label-rose-700'
                            }`}
                          >
                            {row.success_rate.toFixed(1)}%
                          </span>
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums">
                          {formatSpeed(row.avg_tps)}
                        </td>
                        <td className="py-3 px-4 text-right font-mono text-label-slate-600 tabular-nums">
                          {formatDurationShort(row.avg_ttft_ms)}
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}

          {activeTab === 'providers' && (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="border-b border-slate-100 bg-slate-50/50 text-[11px] text-label-slate-500 font-medium select-none">
                    <th
                      onClick={() => toggleSort(setProviderSort, 'name')}
                      className="py-3 px-4 cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_provider')}
                      {renderSortIcon(providerSort, 'name')}
                    </th>
                    <th
                      onClick={() => toggleSort(setProviderSort, 'requests')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_requests')}
                      {renderSortIcon(providerSort, 'requests')}
                    </th>
                    <th
                      onClick={() => toggleSort(setProviderSort, 'total_tokens')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      Tokens
                      {renderSortIcon(providerSort, 'total_tokens')}
                    </th>
                    <th
                      onClick={() => toggleSort(setProviderSort, 'cache_hit_rate')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_cache_hit_rate')}
                      {renderSortIcon(providerSort, 'cache_hit_rate')}
                    </th>
                    <th
                      onClick={() => toggleSort(setProviderSort, 'success_rate')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_success_rate')}
                      {renderSortIcon(providerSort, 'success_rate')}
                    </th>
                    <th
                      onClick={() => toggleSort(setProviderSort, 'avg_tps')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_speed')}
                      {renderSortIcon(providerSort, 'avg_tps')}
                    </th>
                    <th
                      onClick={() => toggleSort(setProviderSort, 'avg_ttft_ms')}
                      className="py-3 px-4 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_ttft')}
                      {renderSortIcon(providerSort, 'avg_ttft_ms')}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 text-[11px]">
                  {sortedProviders.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="py-12 text-center text-label-slate-400 text-xs">
                        {loading ? t('common.loading') : t(analyticsUnavailable ? 'logs.analytics_unavailable' : 'logs.no_logs')}
                      </td>
                    </tr>
                  ) : (
                    sortedProviders.map((row) => (
                      <tr
                        key={row.provider}
                        onClick={() => {
                          setSelectedProvider(row.provider)
                          setPage(1)
                          setActiveTab('logs')
                        }}
                        title={t('logs.tip_click_filter_provider', { name: row.provider })}
                        className="hover:bg-slate-50/80 cursor-pointer transition-colors"
                      >
                        <td className="py-3 px-4 font-medium text-label-slate-900 whitespace-nowrap">
                          <span className="inline-flex items-center gap-2">
                            {getProviderIcon(row.provider, 'w-4 h-4 shrink-0')}
                            <span>{row.provider || '-'}</span>
                          </span>
                        </td>
                        <td className="py-3 px-3 text-right font-mono font-semibold text-label-slate-800 tabular-nums">
                          {row.requests.toLocaleString()}
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-700 tabular-nums">
                          {formatCompactCount(row.total_tokens)}
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums">
                          {row.cache_hit_rate.toFixed(1)}%
                        </td>
                        <td className="py-3 px-3 text-right font-mono tabular-nums">
                          <span
                            className={`px-1.5 py-0.5 rounded-md ${
                              row.success_rate >= 95
                                ? 'bg-emerald-50 text-label-emerald-700'
                                : row.success_rate >= 80
                                ? 'bg-amber-50 text-label-amber-700'
                                : 'bg-rose-50 text-label-rose-700'
                            }`}
                          >
                            {row.success_rate.toFixed(1)}%
                          </span>
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums">
                          {formatSpeed(row.avg_tps)}
                        </td>
                        <td className="py-3 px-4 text-right font-mono text-label-slate-600 tabular-nums">
                          {formatDurationShort(row.avg_ttft_ms)}
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}

          {activeTab === 'models' && (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead>
                  <tr className="border-b border-slate-100 bg-slate-50/50 text-[11px] text-label-slate-500 font-medium select-none">
                    <th
                      onClick={() => toggleSort(setModelSort, 'name')}
                      className="py-3 px-4 cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_model')}
                      {renderSortIcon(modelSort, 'name')}
                    </th>
                    <th
                      onClick={() => toggleSort(setModelSort, 'requests')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_requests')}
                      {renderSortIcon(modelSort, 'requests')}
                    </th>
                    <th
                      onClick={() => toggleSort(setModelSort, 'total_tokens')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      Tokens
                      {renderSortIcon(modelSort, 'total_tokens')}
                    </th>
                    <th
                      onClick={() => toggleSort(setModelSort, 'cache_hit_rate')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_cache_hit_rate')}
                      {renderSortIcon(modelSort, 'cache_hit_rate')}
                    </th>
                    <th
                      onClick={() => toggleSort(setModelSort, 'success_rate')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.kpi_success_rate')}
                      {renderSortIcon(modelSort, 'success_rate')}
                    </th>
                    <th
                      onClick={() => toggleSort(setModelSort, 'avg_tps')}
                      className="py-3 px-3 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_speed')}
                      {renderSortIcon(modelSort, 'avg_tps')}
                    </th>
                    <th
                      onClick={() => toggleSort(setModelSort, 'avg_ttft_ms')}
                      className="py-3 px-4 text-right cursor-pointer hover:text-label-slate-800 whitespace-nowrap"
                    >
                      {t('logs.col_ttft')}
                      {renderSortIcon(modelSort, 'avg_ttft_ms')}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100 text-[11px]">
                  {sortedModels.length === 0 ? (
                    <tr>
                      <td colSpan={7} className="py-12 text-center text-label-slate-400 text-xs">
                        {loading ? t('common.loading') : t(analyticsUnavailable ? 'logs.analytics_unavailable' : 'logs.no_logs')}
                      </td>
                    </tr>
                  ) : (
                    sortedModels.map((row) => (
                      <tr
                        key={row.model}
                        onClick={() => {
                          setSelectedModel(row.model)
                          setPage(1)
                          setActiveTab('logs')
                        }}
                        title={t('logs.tip_click_filter_model', { name: row.model })}
                        className="hover:bg-slate-50/80 cursor-pointer transition-colors"
                      >
                        <td className="py-3 px-4 font-mono font-semibold text-label-slate-900 truncate max-w-[240px]">
                          {row.model || '-'}
                        </td>
                        <td className="py-3 px-3 text-right font-mono font-semibold text-label-slate-800 tabular-nums">
                          {row.requests.toLocaleString()}
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-700 tabular-nums">
                          {formatCompactCount(row.total_tokens)}
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums">
                          {row.cache_hit_rate.toFixed(1)}%
                        </td>
                        <td className="py-3 px-3 text-right font-mono tabular-nums">
                          <span
                            className={`px-1.5 py-0.5 rounded-md ${
                              row.success_rate >= 95
                                ? 'bg-emerald-50 text-label-emerald-700'
                                : row.success_rate >= 80
                                ? 'bg-amber-50 text-label-amber-700'
                                : 'bg-rose-50 text-label-rose-700'
                            }`}
                          >
                            {row.success_rate.toFixed(1)}%
                          </span>
                        </td>
                        <td className="py-3 px-3 text-right font-mono text-label-slate-600 tabular-nums">
                          {formatSpeed(row.avg_tps)}
                        </td>
                        <td className="py-3 px-4 text-right font-mono text-label-slate-600 tabular-nums">
                          {formatDurationShort(row.avg_ttft_ms)}
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          )}
      </div>

      {currentSelected && activeTab === 'logs' && (
        <ModalSurface placement="end" label={t('logs.detail_title')} onDismiss={() => setSelectedLog(null)}>
          <div className="relative h-full bg-panel border-l border-slate-200/80 p-5 shadow-2xl flex flex-col justify-between overflow-y-auto animate-in fade-in slide-in-from-right-4 duration-200">
            <div>
              <div className="flex items-center justify-between pb-3 border-b border-slate-100">
                <h3 className="text-sm font-bold text-label-slate-900">{t('logs.detail_title')}</h3>
                <button
                  type="button"
                  onClick={() => setSelectedLog(null)}
                  className="p-1 rounded-lg hover:bg-slate-100 text-label-slate-400 hover:text-label-slate-700 transition-all cursor-pointer"
                  data-initial-focus
                  aria-label={t('logs.close_detail')}
                >
                  <X className="w-4 h-4" />
                </button>
              </div>

              <div className="space-y-3 py-3 text-xs">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">ID</span>
                  <span className="font-mono text-[11px] text-label-slate-700 truncate max-w-[190px]">
                    {currentSelected.id}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.detail_time')}</span>
                  <span className="font-mono text-label-slate-700">
                    {formatFullDateTime(currentSelected.timestamp || currentSelected.created_at)}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.detail_source')}</span>
                  <span
                    className={`px-2 py-0.5 rounded-md text-[10px] font-semibold ${
                      currentSelected.source === 'session_log'
                        ? 'bg-cyan-50 text-label-cyan-700 border border-cyan-200/70'
                        : 'bg-slate-100 text-label-slate-700'
                    }`}
                  >
                    {currentSelected.source === 'session_log'
                      ? t('logs.source_session_log')
                      : t('logs.source_gateway')}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_app')}</span>
                  <span className="inline-flex items-center gap-1.5 font-medium text-label-slate-800">
                    {getClientIcon(currentSelected.client || currentSelected.client_name || '', 'w-4 h-4 shrink-0')}
                    <span>{currentSelected.client || currentSelected.client_name || '-'}</span>
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_req_model')}</span>
                  <span
                    className="font-mono text-label-slate-800 truncate max-w-[180px]"
                    title={currentSelected.requested_model || currentSelected.model}
                  >
                    {currentSelected.requested_model || currentSelected.model}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_actual_model')}</span>
                  <span
                    className="font-mono text-label-slate-800 truncate max-w-[180px]"
                    title={currentSelected.model || currentSelected.actual_model}
                  >
                    {currentSelected.model || currentSelected.actual_model || '-'}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_provider')}</span>
                  <span className="font-medium text-label-slate-800">{currentSelected.provider || '-'}</span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_status')}</span>
                  {currentSelected.source === 'session_log' ? <span className="text-label-slate-500">{t('logs.source_session_log')}</span> : currentSelected.success !== false ? (
                    <span className="inline-flex items-center gap-1.5 text-label-emerald-600 font-medium">
                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                      <span>
                        {t('logs.badge_success')}
                        {currentSelected.status_code ? ` (${currentSelected.status_code})` : ''}
                      </span>
                    </span>
                  ) : (
                    <span className="inline-flex items-center gap-1.5 text-label-rose-600 font-medium">
                      <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
                      <span>
                        {t('logs.badge_error')}
                        {currentSelected.status_code ? ` (${currentSelected.status_code})` : ''}
                      </span>
                    </span>
                  )}
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.detail_duration')}</span>
                  <span className="font-mono text-label-slate-800">{formatDurationSpace(currentSelected.duration_ms)}</span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_ttft')}</span>
                  <span className="font-mono text-label-slate-800">{formatDurationShort(currentSelected.ttft_ms)}</span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span className="text-label-slate-400 font-medium">{t('logs.col_speed')}</span>
                  <span className="font-mono text-label-slate-800">{formatSpeed(currentSelected.output_tps)}</span>
                </div>

                <div className="pt-2 border-t border-slate-100 space-y-1.5">
                  <div className="flex items-center justify-between">
                    <span className="text-label-slate-400 font-medium">{t('logs.col_token')}</span>
                    <span className="font-mono font-semibold text-label-slate-900">
                      {(currentSelected.total_tokens ?? 0).toLocaleString()}
                    </span>
                  </div>
                  <div className="p-2.5 rounded-xl bg-slate-50/90 border border-slate-100 space-y-1 text-[11px] font-mono">
                    <div className="flex justify-between">
                      <span className="font-sans text-label-slate-500">{t('logs.col_uncached_input')}</span>
                      <span className="text-label-slate-800">{getUncachedInputTokens(currentSelected).toLocaleString()}</span>
                    </div>
                    <div className="flex justify-between">
                      <span className="font-sans text-label-slate-500">{t('logs.col_output')}</span>
                      <span className="text-label-slate-800">{getCompletionTokens(currentSelected).toLocaleString()}</span>
                    </div>
                    <div className="flex justify-between">
                      <span className="font-sans text-label-slate-500">{t('logs.col_cached_hit')}</span>
                      <span className="text-label-slate-800">{(currentSelected.cached_tokens ?? 0).toLocaleString()}</span>
                    </div>
                    {(currentSelected.reasoning_tokens ?? 0) > 0 && (
                      <div className="flex justify-between">
                        <span className="font-sans text-label-slate-500">{t('logs.reasoning_tokens')}</span>
                        <span className="text-label-slate-800">{currentSelected.reasoning_tokens!.toLocaleString()}</span>
                      </div>
                    )}
                  </div>
                </div>

                {currentSelected.attempts && currentSelected.attempts.length > 1 && (
                  <div className="pt-2 border-t border-slate-100 space-y-2">
                    <div className="flex items-center justify-between">
                      <span className="text-label-slate-400 font-medium">{t('logs.attempts_title')}</span>
                      <span className="text-[11px] font-mono text-label-slate-500">
                        {t('logs.attempts_count', { count: currentSelected.attempts.length })}
                      </span>
                    </div>
                    <ol className="space-y-1.5">
                      {currentSelected.attempts.map((att) => {
                        const isOk = att.outcome === 'ok'
                        return (
                          <li
                            key={`${att.ordinal}-${att.provider}-${att.model}`}
                            className="p-2 rounded-xl bg-slate-50/90 border border-slate-100 space-y-1 text-[11px]"
                          >
                            <div className="flex items-center justify-between gap-2">
                              <span className="font-mono font-medium text-label-slate-800 truncate">
                                #{att.ordinal} {att.provider} / {att.model}
                              </span>
                              <span className="flex items-center gap-1.5 shrink-0 font-mono">
                                <span
                                  className={`px-1.5 py-0.5 rounded text-[10px] font-semibold ${
                                    isOk
                                      ? 'bg-emerald-50 text-label-emerald-700'
                                      : att.outcome === 'rate_limited'
                                      ? 'bg-amber-50 text-label-amber-700'
                                      : 'bg-rose-50 text-label-rose-700'
                                  }`}
                                >
                                  {att.status_code ? `${att.outcome} (${att.status_code})` : att.outcome}
                                </span>
                                <span className="text-label-slate-500">{formatDurationSpace(att.duration_ms)}</span>
                              </span>
                            </div>
                            {att.error_summary && (
                              <p className="font-mono text-[10px] text-label-rose-700 break-all">
                                {att.error_summary}
                              </p>
                            )}
                          </li>
                        )
                      })}
                    </ol>
                  </div>
                )}

                {currentSelected.error_msg && (
                  <div className="mt-3 p-3 bg-rose-50/90 rounded-xl border border-rose-200/80 text-[11px] text-label-rose-800 font-mono break-all max-h-48 overflow-y-auto">
                    <div className="font-semibold text-label-rose-900 mb-1 flex items-center gap-1">
                      <span>{t('logs.error_details')}:</span>
                    </div>
                    {currentSelected.error_msg}
                  </div>
                )}
              </div>
            </div>

            <div className="pt-3 border-t border-slate-100 text-center">
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(JSON.stringify(currentSelected, null, 2))
                  if (ok) {
                    setCopiedDetail(true)
                    setTimeout(() => setCopiedDetail(false), 2000)
                  }
                }}
                className="inline-flex items-center gap-1.5 text-xs font-semibold text-label-violet-600 hover:text-label-violet-700 transition-colors cursor-pointer"
              >
                {copiedDetail ? (
                  <>
                    <Check className="w-3.5 h-3.5 text-label-emerald-600" />
                    <span className="text-label-emerald-600">{t('common.copied')}</span>
                  </>
                ) : (
                  <span>{t('logs.copy_json_detail')}</span>
                )}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}

      <ConfirmModal
        isOpen={clearModalOpen}
        onClose={() => {
          if (!clearing) setClearModalOpen(false)
        }}
        onConfirm={handleConfirmClearLogs}
        loading={clearing}
        variant="danger"
        icon={
          <div className="w-9 h-9 rounded-xl bg-rose-50 border border-rose-200/80 flex items-center justify-center">
            <Trash2 className="w-4 h-4 text-label-rose-600" />
          </div>
        }
        title={t('settings.confirm_clear_logs_title')}
        description={t('settings.confirm_clear_logs')}
        confirmText={clearing ? t('common.cleaning') : t('logs.btn_clear_confirm')}
      />
    </div>
  )
}
