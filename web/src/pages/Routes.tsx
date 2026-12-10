import React, { useCallback, useEffect, useMemo, useState } from 'react'
import {
  api,
  GatewayConfig,
  ModelItem,
  ProviderConfig,
  RouteConfig,
  RouteStatusItem,
  RouteTarget,
} from '../api'
import {
  AlertCircle,
  ArrowDown,
  ArrowLeftRight,
  ArrowRight,
  ArrowUp,
  Check,
  ChevronRight,
  Copy,
  Cpu,
  Edit3,
  GitBranch,
  Info,
  Play,
  Plus,
  RefreshCw,
  Search,
  Shuffle,
  Sliders,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ModalSurface } from '../components/ModalSurface'
import { ConfirmModal } from '../components/ConfirmModal'
import { CustomSelect } from '../components/CustomSelect'
import { ModelPickerModal } from '../components/ModelPickerModal'
import { copyToClipboard } from '../utils/clipboard'

interface RoutesPageProps {
  onConfigSaved?: () => Promise<void> | void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
  onNavigateToPlayground?: (modelId: string) => void
  onNavigateToProviders?: () => void
  refreshNonce?: number
}

interface DraftTarget {
  uid: string
  provider: string
  model: string
  enabled: boolean
}

let targetUidSeq = 1
const nextTargetUid = () => `rt_${Date.now()}_${targetUidSeq++}`

export const RoutesPage: React.FC<RoutesPageProps> = ({
  onConfigSaved,
  onNotify,
  onNavigateToPlayground,
  onNavigateToProviders,
  refreshNonce,
}) => {
  const { t } = useTranslation()

  const [routes, setRoutes] = useState<RouteStatusItem[]>([])
  const [config, setConfig] = useState<GatewayConfig | null>(null)
  const [modelList, setModelList] = useState<ModelItem[]>([])
  const [loading, setLoading] = useState(true)
  const [search, setSearch] = useState('')
  const [copiedId, setCopiedId] = useState<string | null>(null)

  // Global routing policy state (moved from Settings -> Model Policy).
  const [defaultModel, setDefaultModel] = useState('auto')
  const [affinityPolicy, setAffinityPolicy] = useState('sticky')
  const [autoFallback, setAutoFallback] = useState(true)
  const [defaultModelPickerOpen, setDefaultModelPickerOpen] = useState(false)
  const [policyExpanded, setPolicyExpanded] = useState(false)

  // Drawer editor state.
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [editingOriginalId, setEditingOriginalId] = useState<string | null>(null)
  const [editingBuiltin, setEditingBuiltin] = useState(false)
  const [draftMode, setDraftMode] = useState<'scene' | 'redirect'>('scene')
  const [draftId, setDraftId] = useState('')
  const [draftDescription, setDraftDescription] = useState('')
  const [draftStrategy, setDraftStrategy] = useState<'auto_pool' | 'priority' | 'round_robin'>('priority')
  const [draftEnabled, setDraftEnabled] = useState(true)
  const [draftTargets, setDraftTargets] = useState<DraftTarget[]>([])
  const [drawerSaving, setDrawerSaving] = useState(false)
  const [drawerError, setDrawerError] = useState<string | null>(null)

  const [deletingRouteId, setDeletingRouteId] = useState<string | null>(null)
  const [deletingBusy, setDeletingBusy] = useState(false)
  const [expandedChains, setExpandedChains] = useState<Record<string, boolean>>({})

  const loadData = useCallback(async () => {
    setLoading(true)
    try {
      const [routesRes, cfgRes, modelsRes] = await Promise.all([
        api.getRoutes(),
        api.getConfig(),
        api.getModels(true).catch(() => ({ data: [] })),
      ])
      setRoutes(routesRes?.routes || [])
      if (cfgRes?.config) {
        setConfig(cfgRes.config)
        setDefaultModel(cfgRes.config.default_model || 'auto')
        setAffinityPolicy(cfgRes.config.affinity_policy || 'sticky')
        setAutoFallback(cfgRes.config.auto_fallback ?? true)
      }
      if (modelsRes?.data) {
        setModelList(modelsRes.data.filter((m) => !m.is_auto))
      }
    } catch (e: any) {
      onNotify?.(e?.message || t('routes.err_load'), 'error')
    } finally {
      setLoading(false)
    }
  }, [onNotify, t])

  useEffect(() => {
    void loadData()
  }, [loadData, refreshNonce])

  const providers: ProviderConfig[] = useMemo(() => config?.providers || [], [config])
  const activeProviderSet = useMemo(() => {
    if (!config) return new Set<string>()
    if (!config.active_providers) {
      return new Set(providers.map((p) => p.name.toLowerCase()))
    }
    return new Set(config.active_providers.map((n) => n.toLowerCase()))
  }, [config, providers])

  const getAvailableModelsOfProvider = useCallback((p: ProviderConfig): string[] => {
    return (p.models || []).filter((m) => {
      const trimmed = m.trim()
      if (!trimmed) return false
      const st = p.model_status?.[trimmed]
      return st === undefined || st.available !== false
    })
  }, [])

  const allLocalModels = useMemo(() => {
    const seen = new Set<string>()
    const list: string[] = []
    for (const p of providers) {
      if (!activeProviderSet.has(p.name.toLowerCase())) continue
      for (const m of getAvailableModelsOfProvider(p)) {
        const trimmed = m.trim()
        if (!trimmed || seen.has(trimmed)) continue
        seen.add(trimmed)
        list.push(trimmed)
      }
    }
    return list.sort((a, b) => a.localeCompare(b))
  }, [providers, activeProviderSet, getAvailableModelsOfProvider])

  const realModelLowerSet = useMemo(() => {
    const set = new Set<string>()
    for (const p of providers) {
      for (const m of p.models || []) {
        const trimmed = m.trim()
        if (trimmed) set.add(trimmed.toLowerCase())
      }
    }
    return set
  }, [providers])

  const getModelsForProvider = useCallback(
    (providerName: string, currentModel?: string): string[] => {
      if (!providerName) {
        if (currentModel && !allLocalModels.includes(currentModel)) {
          return [currentModel, ...allLocalModels]
        }
        return allLocalModels
      }
      const prov = providers.find((p) => p.name.toLowerCase() === providerName.toLowerCase())
      if (!prov || !prov.models) return currentModel ? [currentModel] : []
      const avail = getAvailableModelsOfProvider(prov)
      if (currentModel && !avail.includes(currentModel)) {
        return [currentModel, ...avail]
      }
      return avail
    },
    [allLocalModels, providers, getAvailableModelsOfProvider]
  )

  const autoRoute = useMemo(() => routes.find((r) => r.builtin) || null, [routes])
  const customRouteCount = useMemo(() => routes.filter((r) => !r.builtin).length, [routes])
  const filteredRoutes = useMemo(() => {
    const q = search.trim().toLowerCase()
    return routes.filter((r) => {
      if (!q) return true
      if (r.id.toLowerCase().includes(q)) return true
      if ((r.description || '').toLowerCase().includes(q)) return true
      return (r.targets || []).some(
        (tgt) =>
          tgt.model.toLowerCase().includes(q) ||
          (tgt.provider || '').toLowerCase().includes(q)
      )
    })
  }, [routes, search])

  const saveGlobalPolicyPatch = async (patch: Partial<GatewayConfig>, successMsg?: string) => {
    try {
      const fresh = await api.getConfig().catch(() => null)
      const baseCfg = fresh?.config || config
      if (!baseCfg) return
      const updated: GatewayConfig = { ...baseCfg, ...patch }
      await api.saveConfig(updated)
      setConfig(updated)
      await onConfigSaved?.()
      if (successMsg) {
        onNotify?.(successMsg, 'success')
      }
    } catch (e: any) {
      onNotify?.(e?.message || t('routes.err_save'), 'error')
      await loadData()
    }
  }

  const handleSetDefaultModel = async (modelId: string) => {
    setDefaultModel(modelId)
    await saveGlobalPolicyPatch(
      { default_model: modelId },
      t('settings.set_default_msg', { model: modelId })
    )
  }

  const handleCopyId = async (id: string) => {
    const ok = await copyToClipboard(id)
    if (ok) {
      setCopiedId(id)
      setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 1800)
    }
  }

  const openCreateDrawer = (mode: 'scene' | 'redirect' = 'scene') => {
    setEditingOriginalId(null)
    setEditingBuiltin(false)
    setDraftMode(mode)
    setDraftId('')
    setDraftDescription('')
    setDraftStrategy('priority')
    setDraftEnabled(true)
    setDraftTargets([
      {
        uid: nextTargetUid(),
        provider: '',
        model: '',
        enabled: true,
      },
    ])
    setDrawerError(null)
    setDrawerOpen(true)
  }

  const openEditDrawer = (item: RouteStatusItem) => {
    setEditingOriginalId(item.id)
    setEditingBuiltin(item.builtin)
    setDraftMode(item.overrides_model ? 'redirect' : 'scene')
    setDraftId(item.id)
    setDraftDescription(item.description || '')
    setDraftStrategy(
      item.strategy === 'round_robin'
        ? 'round_robin'
        : item.strategy === 'auto_pool' && item.builtin
        ? 'auto_pool'
        : 'priority'
    )
    setDraftEnabled(item.enabled)
    const mapped: DraftTarget[] = (item.targets || []).map((tgt) => ({
      uid: nextTargetUid(),
      provider: tgt.provider || '',
      model: tgt.model,
      enabled: tgt.enabled,
    }))
    if (!item.builtin && mapped.length === 0) {
      mapped.push({
        uid: nextTargetUid(),
        provider: '',
        model: '',
        enabled: true,
      })
    }
    setDraftTargets(mapped)
    setDrawerError(null)
    setDrawerOpen(true)
  }

  const addDraftTarget = () => {
    setDraftTargets((prev) => [
      ...prev,
      {
        uid: nextTargetUid(),
        provider: '',
        model: '',
        enabled: true,
      },
    ])
  }

  const updateDraftTarget = (uid: string, patch: Partial<DraftTarget>) => {
    setDraftTargets((prev) =>
      prev.map((item) => {
        if (item.uid !== uid) return item
        const next = { ...item, ...patch }
        // If provider changed and current model is not in the new provider's fetched list, prefill its first model if empty.
        if (patch.provider !== undefined && patch.provider !== item.provider) {
          const provModels = getModelsForProvider(patch.provider)
          if (provModels.length > 0 && (!next.model || !provModels.includes(next.model))) {
            next.model = provModels[0]
          }
        }
        return next
      })
    )
  }

  const moveDraftTarget = (index: number, delta: -1 | 1) => {
    setDraftTargets((prev) => {
      const targetIndex = index + delta
      if (targetIndex < 0 || targetIndex >= prev.length) return prev
      const next = [...prev]
      const [moved] = next.splice(index, 1)
      next.splice(targetIndex, 0, moved)
      return next
    })
  }

  const removeDraftTarget = (uid: string) => {
    setDraftTargets((prev) => prev.filter((item) => item.uid !== uid))
  }

  const setAllDraftTargetsEnabled = (enabled: boolean) => {
    setDraftTargets((prev) => prev.map((item) => ({ ...item, enabled })))
  }

  const handleSaveDrawer = async () => {
    const trimmedId = draftId.trim()
    if (!trimmedId) {
      setDrawerError(t('routes.err_id_required'))
      return
    }
    if (/\s/.test(trimmedId)) {
      setDrawerError(t('routes.err_id_spaces'))
      return
    }

    const needTargets = !editingBuiltin || draftStrategy !== 'auto_pool'
    const cleanedTargets: RouteTarget[] = draftTargets
      .map((item) => ({
        provider: item.provider.trim(),
        model: item.model.trim(),
        enabled: item.enabled,
      }))
      .filter((item) => item.model !== '')

    if (needTargets && cleanedTargets.length === 0) {
      setDrawerError(t('routes.err_targets_required'))
      return
    }

    const payload: RouteConfig = {
      id: editingBuiltin ? 'auto' : trimmedId,
      description: draftDescription.trim(),
      strategy: draftStrategy,
      enabled: editingBuiltin ? true : draftEnabled,
      targets: editingBuiltin && draftStrategy === 'auto_pool' ? [] : cleanedTargets,
    }

    setDrawerSaving(true)
    setDrawerError(null)
    try {
      const res = editingOriginalId
        ? await api.updateRoute(editingOriginalId, payload)
        : await api.createRoute(payload)
      setRoutes(res.routes || [])
      setDrawerOpen(false)
      await onConfigSaved?.()
      onNotify?.(
        editingOriginalId
          ? t('routes.toast_updated', { id: payload.id })
          : t('routes.toast_created', { id: payload.id }),
        'success'
      )
    } catch (e: any) {
      setDrawerError(e?.message || t('routes.err_save'))
    } finally {
      setDrawerSaving(false)
    }
  }

  const handleToggleRouteEnabled = async (item: RouteStatusItem) => {
    if (item.builtin) return
    const nextEnabled = !item.enabled
    try {
      const res = await api.updateRoute(item.id, {
        id: item.id,
        description: item.description,
        strategy: item.strategy,
        enabled: nextEnabled,
        targets: item.targets.map((tgt) => ({
          provider: tgt.provider,
          model: tgt.model,
          enabled: tgt.enabled,
        })),
      })
      setRoutes(res.routes || [])
      await onConfigSaved?.()
      onNotify?.(
        nextEnabled
          ? t('routes.toast_enabled', { id: item.id })
          : t('routes.toast_disabled', { id: item.id }),
        'info'
      )
    } catch (e: any) {
      onNotify?.(e?.message || t('routes.err_save'), 'error')
    }
  }

  const handleConfirmDelete = async () => {
    if (!deletingRouteId) return
    setDeletingBusy(true)
    try {
      const res = await api.deleteRoute(deletingRouteId)
      setRoutes(res.routes || [])
      const removedId = deletingRouteId
      setDeletingRouteId(null)
      await onConfigSaved?.()
      onNotify?.(t('routes.toast_deleted', { id: removedId }), 'success')
    } catch (e: any) {
      onNotify?.(e?.message || t('routes.err_delete'), 'error')
    } finally {
      setDeletingBusy(false)
    }
  }

  const strategyLabel = (strategy: string) => {
    if (strategy === 'auto_pool') return t('routes.strategy_auto_pool')
    if (strategy === 'round_robin') return t('routes.strategy_round_robin')
    return t('routes.strategy_priority')
  }

  const targetReasonLabel = (reason?: string) => {
    switch (reason) {
      case 'disabled':
        return t('routes.reason_disabled')
      case 'provider_missing':
        return t('routes.reason_provider_missing')
      case 'provider_inactive':
        return t('routes.reason_provider_inactive')
      case 'model_disabled':
        return t('routes.reason_model_disabled')
      case 'no_matching_provider':
        return t('routes.reason_no_match')
      case 'cooldown':
        return t('routes.reason_cooldown')
      default:
        return ''
    }
  }

  const draftOverridesModel =
    !editingBuiltin && draftId.trim() !== '' && realModelLowerSet.has(draftId.trim().toLowerCase())

  return (
    <div className="space-y-5 pb-10">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('routes.title')}</h2>
          <p className="text-xs text-label-slate-500 mt-0.5">{t('routes.subtitle')}</p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => void loadData()}
            disabled={loading}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-panel border border-slate-200 hover:bg-slate-50 text-label-slate-600 text-xs font-medium transition-colors cursor-pointer disabled:opacity-50"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loading ? 'animate-spin' : ''}`} />
            <span>{t('common.refresh')}</span>
          </button>
          <button
            type="button"
            onClick={() => openCreateDrawer()}
            className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>{t('routes.btn_new')}</span>
          </button>
        </div>
      </div>

      {/* Unified Routes List (includes default built-in auto + custom routes) */}
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2">
            <h3 className="text-sm font-bold text-label-slate-900">{t('routes.list_section_title')}</h3>
            <span className="px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 text-[11px] font-semibold">
              {routes.length}
            </span>
          </div>

          <div className="relative w-full sm:w-64">
            <Search className="w-3.5 h-3.5 text-label-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
            <input
              type="search"
              data-search-input="true"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t('routes.search_placeholder')}
              className="w-full pl-8 pr-3 py-1.5 rounded-xl bg-panel border border-slate-200 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400"
            />
          </div>
        </div>

        <div className="flex items-center gap-2 px-3.5 py-2 rounded-xl bg-slate-50/90 border border-slate-200/70 text-[11px] text-label-slate-500">
          <Info className="w-3.5 h-3.5 text-label-violet-500 shrink-0" />
          <span>{t('routes.v1_models_hint')}</span>
        </div>

        {loading && routes.length === 0 ? (
          <div className="bg-panel rounded-2xl border border-slate-200/80 p-8 text-center text-xs text-label-slate-400">
            {t('common.loading')}
          </div>
        ) : filteredRoutes.length === 0 ? (
          <div className="bg-panel rounded-2xl border border-dashed border-slate-300/90 p-8 text-center space-y-2">
            <h4 className="text-sm font-bold text-label-slate-800">{t('routes.empty_search_title')}</h4>
            <p className="text-xs text-label-slate-500">{t('routes.empty_search_desc')}</p>
          </div>
        ) : (
          <div className="space-y-3">
            {filteredRoutes.map((item) => {
              const maxVisibleTargets = 8
              const isExpanded = Boolean(expandedChains[item.id])
              const visibleTargets =
                isExpanded || item.targets.length <= maxVisibleTargets
                  ? item.targets
                  : item.targets.slice(0, maxVisibleTargets)
              const hiddenTargetCount = item.targets.length - visibleTargets.length

              return (
                <div
                  key={item.id}
                  className={`bg-panel rounded-2xl border p-4 shadow-xs transition-all ${
                    item.builtin
                      ? 'border-violet-200/90 hover:border-violet-300'
                      : item.enabled
                      ? 'border-slate-200/80 hover:border-slate-300/90'
                      : 'border-slate-200/60 opacity-70 bg-slate-50/40'
                  }`}
                >
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0 flex-1 space-y-2">
                      <div className="flex flex-wrap items-center gap-2">
                        {item.builtin ? (
                          <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg bg-violet-50 border border-violet-200/80 font-mono text-xs font-bold text-label-violet-800">
                            <Sparkles className="w-3.5 h-3.5 text-label-violet-600" />
                            <span>{item.id}</span>
                          </span>
                        ) : (
                          <span className="font-mono text-xs font-bold text-label-slate-900 bg-slate-100/90 px-2.5 py-1 rounded-lg border border-slate-200/70">
                            {item.id}
                          </span>
                        )}
                        <button
                          type="button"
                          onClick={() => void handleCopyId(item.id)}
                          className="p-1 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
                          title={t('routes.tip_copy_id')}
                        >
                          {copiedId === item.id ? (
                            <Check className="w-3.5 h-3.5 text-label-emerald-600" />
                          ) : (
                            <Copy className="w-3.5 h-3.5" />
                          )}
                        </button>

                        {item.builtin && (
                          <span className="px-2 py-0.5 rounded-full bg-violet-100/80 text-label-violet-700 text-[10px] font-semibold">
                            {t('routes.badge_default')}
                          </span>
                        )}

                        <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 text-[10px] font-semibold">
                          {item.strategy === 'round_robin' ? (
                            <Shuffle className="w-2.5 h-2.5" />
                          ) : item.strategy === 'auto_pool' ? (
                            <Sparkles className="w-2.5 h-2.5" />
                          ) : (
                            <GitBranch className="w-2.5 h-2.5" />
                          )}
                          <span>{strategyLabel(item.strategy)}</span>
                        </span>

                        {item.overrides_model && (
                          <span
                            className="px-2 py-0.5 rounded-full bg-amber-50 border border-amber-200/80 text-label-amber-700 text-[10px] font-semibold"
                            title={t('routes.tip_overrides_model')}
                          >
                            {t('routes.badge_overrides')}
                          </span>
                        )}

                        <span
                          className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                            !item.enabled
                              ? 'bg-slate-100 text-label-slate-500'
                              : item.available
                              ? 'bg-emerald-50 text-label-emerald-700 border border-emerald-200/80'
                              : 'bg-rose-50 text-label-rose-700 border border-rose-200/80'
                          }`}
                        >
                          <span
                            className={`w-1.5 h-1.5 rounded-full ${
                              !item.enabled
                                ? 'bg-slate-400'
                                : item.available
                                ? 'bg-emerald-500'
                                : 'bg-rose-500'
                            }`}
                          />
                          <span>
                            {!item.enabled
                              ? t('routes.status_disabled')
                              : item.builtin && item.strategy === 'auto_pool'
                              ? item.targets.length > 0
                                ? t('routes.status_pool_ranked', {
                                    avail: item.available_targets,
                                    total: item.targets.length,
                                  })
                                : item.available
                                ? t('routes.status_ready')
                                : t('routes.status_unavailable')
                              : t('routes.status_targets_avail', {
                                  avail: item.available_targets,
                                  total: item.enabled_targets,
                                })}
                          </span>
                        </span>
                      </div>

                      <p className="text-xs text-label-slate-500">
                        {item.description ||
                          (item.builtin
                            ? item.strategy === 'auto_pool'
                              ? t('routes.auto_pool_desc')
                              : t('routes.auto_manual_desc')
                            : '')}
                      </p>

                      {/* Target model chain pills (including auto's live default ranked list) */}
                      {item.targets.length > 0 ? (
                        <div className="space-y-1.5 pt-0.5">
                          {item.builtin && item.strategy === 'auto_pool' && (
                            <div className="flex flex-wrap items-center gap-2 text-[11px] font-medium text-label-slate-400">
                              <span>
                                {t('routes.auto_live_list_label', {
                                  providers: item.pool_providers || item.targets.length,
                                  models: item.pool_models || item.targets.length,
                                })}
                              </span>
                              {onNavigateToProviders && (
                                <button
                                  type="button"
                                  onClick={onNavigateToProviders}
                                  className="inline-flex items-center gap-0.5 text-label-violet-600 hover:text-label-violet-800 hover:underline font-semibold cursor-pointer"
                                >
                                  <span>{t('routes.btn_test_models_in_providers')}</span>
                                  <ChevronRight className="w-3 h-3" />
                                </button>
                              )}
                            </div>
                          )}
                          <div className="flex flex-wrap items-center gap-1.5">
                            {visibleTargets.map((tgt, idx) => (
                              <React.Fragment key={`${item.id}-${tgt.provider || 'any'}-${tgt.model}-${idx}`}>
                                {idx > 0 && (
                                  <ArrowRight className="w-3 h-3 text-label-slate-300 shrink-0" />
                                )}
                                <span
                                  title={
                                    tgt.available && tgt.matched_providers && tgt.matched_providers.length > 0
                                      ? t('routes.tip_matched_providers', {
                                          providers: tgt.matched_providers.join(', '),
                                        })
                                      : targetReasonLabel(tgt.reason)
                                  }
                                  className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg border text-[11px] font-mono ${
                                    !tgt.enabled
                                      ? 'bg-slate-50 border-slate-200 text-label-slate-400 line-through opacity-65'
                                      : tgt.available
                                      ? 'bg-slate-50/90 border-slate-200/80 text-label-slate-800'
                                      : 'bg-amber-50/70 border-amber-200 text-label-amber-800'
                                  }`}
                                >
                                  <span className="text-[10px] font-sans font-semibold text-label-slate-400">
                                    #{idx + 1}
                                  </span>
                                  <span
                                    className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                                      !tgt.enabled
                                        ? 'bg-slate-300'
                                        : tgt.available
                                        ? 'bg-emerald-500'
                                        : 'bg-amber-500'
                                    }`}
                                  />
                                  <span className="text-label-slate-500 font-sans">
                                    {tgt.provider || t('routes.any_provider_short')}
                                  </span>
                                  <span className="text-label-slate-300">/</span>
                                  <span>{tgt.model}</span>
                                </span>
                              </React.Fragment>
                            ))}

                            {hiddenTargetCount > 0 && (
                              <button
                                type="button"
                                onClick={() =>
                                  setExpandedChains((prev) => ({ ...prev, [item.id]: true }))
                                }
                                className="px-2 py-1 rounded-lg bg-slate-100 hover:bg-slate-200/80 text-[11px] font-semibold text-label-slate-600 transition-colors cursor-pointer"
                              >
                                {t('routes.btn_show_more', { count: hiddenTargetCount })}
                              </button>
                            )}
                            {isExpanded && item.targets.length > maxVisibleTargets && (
                              <button
                                type="button"
                                onClick={() =>
                                  setExpandedChains((prev) => ({ ...prev, [item.id]: false }))
                                }
                                className="px-2 py-1 rounded-lg bg-slate-100 hover:bg-slate-200/80 text-[11px] font-semibold text-label-slate-600 transition-colors cursor-pointer"
                              >
                                {t('routes.btn_show_less')}
                              </button>
                            )}
                          </div>
                        </div>
                      ) : item.builtin ? (
                        <div className="flex flex-wrap items-center gap-2 pt-0.5">
                          <p className="text-[11px] text-label-amber-700">
                            {t('routes.auto_pool_empty')}
                          </p>
                          {onNavigateToProviders && (
                            <button
                              type="button"
                              onClick={onNavigateToProviders}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-amber-50 hover:bg-amber-100 border border-amber-200/80 text-[11px] font-semibold text-label-amber-800 transition-colors cursor-pointer"
                            >
                              <span>{t('routes.btn_test_models_in_providers')}</span>
                              <ChevronRight className="w-3 h-3" />
                            </button>
                          )}
                        </div>
                      ) : null}
                    </div>

                    {/* Right actions */}
                    <div className="flex items-center gap-1.5 shrink-0">
                      {!item.builtin && (
                        <button
                          type="button"
                          role="switch"
                          aria-checked={item.enabled}
                          onClick={() => void handleToggleRouteEnabled(item)}
                          title={item.enabled ? t('routes.tip_disable_route') : t('routes.tip_enable_route')}
                          className={`relative inline-flex h-5 w-9 items-center rounded-full transition-colors cursor-pointer mr-1 ${
                            item.enabled ? 'bg-violet-600' : 'bg-slate-200'
                          }`}
                        >
                          <span
                            className={`inline-block h-3.5 w-3.5 transform rounded-full bg-white shadow-xs transition-transform ${
                              item.enabled ? 'translate-x-4.5' : 'translate-x-1'
                            }`}
                          />
                        </button>
                      )}

                      {onNavigateToPlayground && item.enabled && (
                        <button
                          type="button"
                          onClick={() => onNavigateToPlayground(item.id)}
                          className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-xl bg-slate-50 hover:bg-slate-100 border border-slate-200/80 text-label-slate-700 text-xs font-medium transition-colors cursor-pointer"
                        >
                          <Play className="w-3 h-3" />
                          <span>{t('routes.btn_test')}</span>
                        </button>
                      )}

                      {item.builtin ? (
                        <button
                          type="button"
                          onClick={() => openEditDrawer(item)}
                          className="inline-flex items-center gap-1 px-3 py-1.5 rounded-xl bg-violet-50 hover:bg-violet-100 border border-violet-200/80 text-label-violet-700 text-xs font-semibold transition-colors cursor-pointer"
                        >
                          <Edit3 className="w-3 h-3" />
                          <span>{t('routes.btn_configure')}</span>
                        </button>
                      ) : (
                        <>
                          <button
                            type="button"
                            onClick={() => openEditDrawer(item)}
                            className="p-1.5 rounded-xl bg-slate-50 hover:bg-violet-50 border border-slate-200/80 hover:border-violet-200 text-label-slate-600 hover:text-label-violet-700 transition-colors cursor-pointer"
                            title={t('routes.btn_edit')}
                          >
                            <Edit3 className="w-3.5 h-3.5" />
                          </button>

                          <button
                            type="button"
                            onClick={() => setDeletingRouteId(item.id)}
                            className="p-1.5 rounded-xl bg-slate-50 hover:bg-rose-50 border border-slate-200/80 hover:border-rose-200 text-label-slate-500 hover:text-label-rose-600 transition-colors cursor-pointer"
                            title={t('common.delete')}
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </>
                      )}
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        )}

        {/* macOS-style grouped custom route starter cards when no custom routes exist yet */}
        {customRouteCount === 0 && !search.trim() && !loading && (
          <div className="space-y-2.5 pt-1">
            <div className="flex items-center justify-between gap-2 px-1">
              <span className="text-[11px] font-semibold text-label-slate-500">
                {t('routes.custom_section_title')}
              </span>
              <span className="text-[11px] text-label-slate-400">
                {t('routes.custom_section_hint')}
              </span>
            </div>

            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              <button
                type="button"
                onClick={() => openCreateDrawer('scene')}
                className="group bg-panel rounded-2xl border border-slate-200/80 hover:border-violet-300/90 hover:shadow-sm p-4 text-left transition-all cursor-pointer flex flex-col justify-between gap-3"
              >
                <div className="flex items-start gap-3">
                  <div className="w-9 h-9 rounded-xl bg-violet-50 border border-violet-200/70 text-label-violet-600 flex items-center justify-center shrink-0 group-hover:bg-violet-100/70 transition-colors">
                    <GitBranch className="w-4 h-4" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] font-semibold text-label-slate-900">
                        {t('routes.card_scene_title')}
                      </span>
                      <ChevronRight className="w-4 h-4 text-label-slate-400 group-hover:text-label-violet-600 group-hover:translate-x-0.5 transition-all shrink-0" />
                    </div>
                    <p className="text-[11.5px] text-label-slate-500 mt-1 leading-relaxed">
                      {t('routes.card_scene_desc')}
                    </p>
                  </div>
                </div>
                <div className="flex items-center gap-2 pt-2.5 border-t border-slate-100 text-[11px] text-label-slate-400">
                  <span className="px-1.5 py-0.5 rounded-md bg-slate-100 text-label-slate-500 text-[10px] font-medium shrink-0">
                    {t('routes.badge_example')}
                  </span>
                  <span className="font-mono truncate">coding · fast · reasoning</span>
                </div>
              </button>

              <button
                type="button"
                onClick={() => openCreateDrawer('redirect')}
                className="group bg-panel rounded-2xl border border-slate-200/80 hover:border-sky-300/90 hover:shadow-sm p-4 text-left transition-all cursor-pointer flex flex-col justify-between gap-3"
              >
                <div className="flex items-start gap-3">
                  <div className="w-9 h-9 rounded-xl bg-sky-50 border border-sky-200/70 text-label-sky-600 flex items-center justify-center shrink-0 group-hover:bg-sky-100/70 transition-colors">
                    <ArrowLeftRight className="w-4 h-4" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] font-semibold text-label-slate-900">
                        {t('routes.card_redirect_title')}
                      </span>
                      <ChevronRight className="w-4 h-4 text-label-slate-400 group-hover:text-label-sky-600 group-hover:translate-x-0.5 transition-all shrink-0" />
                    </div>
                    <p className="text-[11.5px] text-label-slate-500 mt-1 leading-relaxed">
                      {t('routes.card_redirect_desc')}
                    </p>
                  </div>
                </div>
                <div className="flex items-center gap-2 pt-2.5 border-t border-slate-100 text-[11px] text-label-slate-400">
                  <span className="px-1.5 py-0.5 rounded-md bg-slate-100 text-label-slate-500 text-[10px] font-medium shrink-0">
                    {t('routes.badge_example')}
                  </span>
                  <span className="font-mono truncate">claude-sonnet-4-6 → gemini-2.5-pro</span>
                </div>
              </button>
            </div>
          </div>
        )}
      </div>

      {/* Collapsible Global Routing Policy card */}
      <div className="bg-panel rounded-2xl border border-slate-200/80 px-4 py-3 shadow-xs">
        <button
          type="button"
          onClick={() => setPolicyExpanded((prev) => !prev)}
          className="w-full flex items-center justify-between gap-2 text-left text-xs text-label-slate-600 hover:text-label-slate-900 transition-colors cursor-pointer"
        >
          <span className="inline-flex items-center gap-2 font-semibold">
            <Sliders className="w-3.5 h-3.5 text-label-violet-500" />
            <span>{t('routes.global_policy_title')}</span>
            <span className="font-normal text-[11px] text-label-slate-400">
              ({t('routes.policy_summary', {
                model: defaultModel,
                affinity:
                  affinityPolicy === 'lowest_latency'
                    ? t('routes.affinity_latency_short')
                    : affinityPolicy === 'round_robin'
                    ? t('routes.affinity_rr_short')
                    : t('routes.affinity_sticky_short'),
              })})
            </span>
          </span>
          <ChevronRight
            className={`w-4 h-4 text-label-slate-400 transition-transform ${
              policyExpanded ? 'rotate-90' : ''
            }`}
          />
        </button>

        {policyExpanded && (
          <div className="mt-3 pt-3 border-t border-slate-100 space-y-3.5 text-xs">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
              <div>
                <div className="flex items-center justify-between mb-1">
                  <label className="text-label-slate-700 font-semibold">
                    {t('settings.lbl_default_model')}
                  </label>
                  {defaultModel !== 'auto' && (
                    <button
                      type="button"
                      onClick={() => void handleSetDefaultModel('auto')}
                      className="text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-800 cursor-pointer"
                    >
                      {t('routes.btn_reset_auto')}
                    </button>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setDefaultModelPickerOpen(true)}
                  className="w-full flex items-center justify-between gap-2 px-3 py-1.5 rounded-xl bg-panel hover:bg-purple-50/50 border border-slate-200 hover:border-purple-300 text-xs transition-all cursor-pointer group"
                >
                  <div className="flex items-center gap-1.5 min-w-0">
                    {defaultModel === 'auto' ? (
                      <>
                        <Sparkles className="w-3.5 h-3.5 text-label-purple-600 shrink-0" />
                        <span className="font-mono font-bold text-label-purple-900">auto</span>
                      </>
                    ) : (
                      <>
                        <Cpu className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                        <span className="font-mono font-semibold text-label-slate-800 truncate">
                          {defaultModel}
                        </span>
                      </>
                    )}
                  </div>
                  <ChevronRight className="w-3.5 h-3.5 text-label-slate-400 group-hover:text-label-purple-600 shrink-0" />
                </button>
                <p className="text-[10px] text-label-slate-400 mt-1">
                  {t('settings.default_model_hint')}
                </p>
              </div>

              <div>
                <label className="block text-label-slate-700 font-semibold mb-1">
                  {t('settings.lbl_affinity_policy')}
                </label>
                <CustomSelect
                  value={affinityPolicy}
                  searchable={false}
                  onChange={(val) => {
                    setAffinityPolicy(val)
                    void saveGlobalPolicyPatch({ affinity_policy: val })
                  }}
                  options={[
                    { value: 'sticky', label: t('settings.opt_sticky') },
                    { value: 'lowest_latency', label: t('settings.opt_latency') },
                    { value: 'round_robin', label: t('settings.opt_round_robin') },
                  ]}
                />
                <p className="text-[10px] text-label-slate-400 mt-1">
                  {t('settings.affinity_hint')}
                </p>
              </div>
            </div>

            <div className="flex items-center gap-2 pt-0.5">
              <input
                type="checkbox"
                id="routesAutoFallback"
                checked={autoFallback}
                onChange={(e) => {
                  const next = e.target.checked
                  setAutoFallback(next)
                  void saveGlobalPolicyPatch({ auto_fallback: next })
                }}
                className="rounded accent-violet-600 focus:ring-violet-500 w-3.5 h-3.5 cursor-pointer"
              />
              <label
                htmlFor="routesAutoFallback"
                className="text-label-slate-600 text-xs select-none cursor-pointer"
              >
                {t('settings.lbl_auto_fallback')}
              </label>
            </div>
          </div>
        )}
      </div>

      {/* Create / Edit Route Slide-Over Drawer */}
      {drawerOpen && (
        <ModalSurface
          label={editingOriginalId ? t('routes.drawer_edit_title') : t('routes.drawer_new_title')}
          placement="end"
          maxWidthClass="max-w-2xl"
          onDismiss={() => {
            if (!drawerSaving) setDrawerOpen(false)
          }}
        >
          <div className="bg-panel h-full shadow-2xl border-l border-slate-200/80 flex flex-col">
          {/* Drawer Header */}
          <div className="px-6 py-4 border-b border-slate-200/80 flex items-center justify-between gap-3 shrink-0">
            <div className="flex items-center gap-2.5 min-w-0">
              <div
                className={`w-8 h-8 rounded-xl border flex items-center justify-center shrink-0 ${
                  !editingBuiltin && draftMode === 'redirect'
                    ? 'bg-sky-50 border-sky-200/80'
                    : 'bg-violet-50 border-violet-200/80'
                }`}
              >
                {editingBuiltin ? (
                  <Sparkles className="w-4 h-4 text-label-violet-600" />
                ) : draftMode === 'redirect' ? (
                  <ArrowLeftRight className="w-4 h-4 text-label-sky-600" />
                ) : (
                  <GitBranch className="w-4 h-4 text-label-violet-600" />
                )}
              </div>
              <div className="min-w-0">
                <h3 className="text-sm font-bold text-label-slate-900 truncate">
                  {editingBuiltin
                    ? t('routes.drawer_auto_title')
                    : editingOriginalId
                    ? t('routes.drawer_edit_title')
                    : t('routes.drawer_new_title')}
                </h3>
                <p className="text-[11px] text-label-slate-500 truncate">
                  {editingBuiltin
                    ? t('routes.drawer_auto_subtitle')
                    : draftMode === 'redirect'
                    ? t('routes.drawer_redirect_subtitle')
                    : t('routes.drawer_custom_subtitle')}
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => !drawerSaving && setDrawerOpen(false)}
              className="p-1.5 rounded-xl text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          {/* Drawer Body */}
          <div className="flex-1 overflow-y-auto px-6 py-5 space-y-5 text-xs">
            {drawerError && (
              <div className="flex items-start gap-2 p-3 rounded-xl bg-rose-50 border border-rose-200 text-label-rose-700">
                <AlertCircle className="w-4 h-4 shrink-0 mt-0.5" />
                <span>{drawerError}</span>
              </div>
            )}

            {/* macOS Segmented Mode Switcher when creating a new custom route */}
            {!editingBuiltin && !editingOriginalId && (
              <div
                role="tablist"
                aria-label={t('routes.drawer_mode_aria')}
                className="inline-grid grid-cols-2 w-full p-[2px] h-[32px] rounded-[9px] bg-slate-200/75 dark:bg-canvas/90 ring-1 ring-inset ring-black/[0.05] dark:ring-white/[0.06] select-none"
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={draftMode === 'scene'}
                  onClick={() => setDraftMode('scene')}
                  className={`w-full h-full inline-flex items-center justify-center gap-1.5 rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${
                    draftMode === 'scene'
                      ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                      : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                  }`}
                >
                  <GitBranch className="w-3.5 h-3.5 text-label-violet-600" />
                  <span>{t('routes.mode_scene')}</span>
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={draftMode === 'redirect'}
                  onClick={() => setDraftMode('redirect')}
                  className={`w-full h-full inline-flex items-center justify-center gap-1.5 rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${
                    draftMode === 'redirect'
                      ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                      : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                  }`}
                >
                  <ArrowLeftRight className="w-3.5 h-3.5 text-label-sky-600" />
                  <span>{t('routes.mode_redirect')}</span>
                </button>
              </div>
            )}

            {/* Route ID & Description */}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5">
              <div>
                <label className="block font-semibold text-label-slate-700 mb-1">
                  {!editingBuiltin && draftMode === 'redirect'
                    ? t('routes.lbl_redirect_source')
                    : t('routes.lbl_route_id')}
                </label>
                <input
                  type="text"
                  data-initial-focus={!editingBuiltin && !editingOriginalId ? '' : undefined}
                  value={draftId}
                  disabled={editingBuiltin}
                  onChange={(e) => setDraftId(e.target.value)}
                  placeholder={
                    !editingBuiltin && draftMode === 'redirect'
                      ? t('routes.ph_redirect_source')
                      : t('routes.ph_scene_id')
                  }
                  className={`w-full px-3 py-2 rounded-xl border font-mono text-xs focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400 ${
                    editingBuiltin
                      ? 'bg-slate-100 border-slate-200 text-label-slate-500 cursor-not-allowed'
                      : 'bg-panel border-slate-200 text-label-slate-900'
                  }`}
                />
                {draftOverridesModel ? (
                  <p className="text-[11px] text-label-amber-700 mt-1">
                    {t('routes.warn_overrides_model')}
                  </p>
                ) : (
                  <p className="text-[11px] text-label-slate-400 mt-1">
                    {editingBuiltin
                      ? t('routes.hint_auto_id_locked')
                      : draftMode === 'redirect'
                      ? t('routes.hint_redirect_source')
                      : t('routes.hint_route_id')}
                  </p>
                )}
                {!editingBuiltin && !editingOriginalId && draftMode === 'scene' && (() => {
                  const existingIds = new Set(routes.map((r) => r.id.toLowerCase()))
                  const availableIdeas = (['coding', 'fast', 'reasoning'] as const).filter(
                    (idea) => !existingIds.has(idea)
                  )
                  if (availableIdeas.length === 0) return null
                  return (
                    <div className="flex flex-wrap items-center gap-1 mt-1.5">
                      <span className="text-[10.5px] text-label-slate-400">
                        {t('routes.suggested_names_label')}
                      </span>
                      {availableIdeas.map((idea) => (
                        <button
                          key={idea}
                          type="button"
                          onClick={() => setDraftId(idea)}
                          className={`px-1.5 py-0.5 rounded-md font-mono text-[10.5px] transition-colors cursor-pointer ${
                            draftId === idea
                              ? 'bg-violet-100 text-label-violet-700 font-semibold'
                              : 'bg-slate-100 hover:bg-violet-50 text-label-slate-500 hover:text-label-violet-700'
                          }`}
                        >
                          {idea}
                        </button>
                      ))}
                    </div>
                  )
                })()}
              </div>

              <div>
                <label className="block font-semibold text-label-slate-700 mb-1">
                  {t('routes.lbl_description')}
                </label>
                <input
                  type="text"
                  value={draftDescription}
                  onChange={(e) => setDraftDescription(e.target.value)}
                  placeholder={t('routes.ph_description')}
                  className="w-full px-3 py-2 rounded-xl bg-panel border border-slate-200 text-xs text-label-slate-900 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400"
                />
              </div>
            </div>

            {/* Strategy Selector */}
            <div className="space-y-2">
              <label className="block font-semibold text-label-slate-700">
                {t('routes.lbl_strategy')}
              </label>
              <div className={`grid gap-2.5 ${editingBuiltin ? 'grid-cols-1 sm:grid-cols-3' : 'grid-cols-1 sm:grid-cols-2'}`}>
                {editingBuiltin && (
                  <button
                    type="button"
                    onClick={() => setDraftStrategy('auto_pool')}
                    className={`p-3 rounded-xl border text-left transition-all cursor-pointer ${
                      draftStrategy === 'auto_pool'
                        ? 'bg-violet-50/80 border-violet-300 ring-2 ring-violet-500/15'
                        : 'bg-panel border-slate-200 hover:border-slate-300'
                    }`}
                  >
                    <div className="font-bold text-label-slate-900 flex items-center gap-1.5">
                      <Sparkles className="w-3.5 h-3.5 text-label-violet-600" />
                      <span>{t('routes.strategy_auto_pool')}</span>
                    </div>
                    <p className="text-[11px] text-label-slate-500 mt-1 leading-relaxed">
                      {t('routes.strategy_auto_pool_desc')}
                    </p>
                  </button>
                )}

                <button
                  type="button"
                  onClick={() => {
                    setDraftStrategy('priority')
                    if (draftTargets.length === 0) addDraftTarget()
                  }}
                  className={`p-3 rounded-xl border text-left transition-all cursor-pointer ${
                    draftStrategy === 'priority'
                      ? 'bg-violet-50/80 border-violet-300 ring-2 ring-violet-500/15'
                      : 'bg-panel border-slate-200 hover:border-slate-300'
                  }`}
                >
                  <div className="font-bold text-label-slate-900 flex items-center gap-1.5">
                    <GitBranch className="w-3.5 h-3.5 text-label-violet-600" />
                    <span>{t('routes.strategy_priority')}</span>
                  </div>
                  <p className="text-[11px] text-label-slate-500 mt-1 leading-relaxed">
                    {t('routes.strategy_priority_desc')}
                  </p>
                </button>

                <button
                  type="button"
                  onClick={() => {
                    setDraftStrategy('round_robin')
                    if (draftTargets.length === 0) addDraftTarget()
                  }}
                  className={`p-3 rounded-xl border text-left transition-all cursor-pointer ${
                    draftStrategy === 'round_robin'
                      ? 'bg-violet-50/80 border-violet-300 ring-2 ring-violet-500/15'
                      : 'bg-panel border-slate-200 hover:border-slate-300'
                  }`}
                >
                  <div className="font-bold text-label-slate-900 flex items-center gap-1.5">
                    <Shuffle className="w-3.5 h-3.5 text-label-violet-600" />
                    <span>{t('routes.strategy_round_robin')}</span>
                  </div>
                  <p className="text-[11px] text-label-slate-500 mt-1 leading-relaxed">
                    {t('routes.strategy_round_robin_desc')}
                  </p>
                </button>
              </div>
            </div>

            {/* Live auto pool preview inside drawer when auto is on auto_pool */}
            {editingBuiltin && draftStrategy === 'auto_pool' && (
              <div className="space-y-2.5 p-3.5 rounded-xl bg-slate-50/80 border border-slate-200/80">
                {autoRoute?.strategy === 'auto_pool' ? (
                  <>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="font-semibold text-label-slate-800">
                          {t('routes.auto_live_drawer_title')} ({autoRoute.targets.length})
                        </div>
                        <p className="text-[11px] text-label-slate-500">
                          {t('routes.auto_live_drawer_desc')}
                        </p>
                      </div>
                      {autoRoute.targets.length > 0 && (
                        <button
                          type="button"
                          onClick={() => setDraftStrategy('priority')}
                          className="px-2.5 py-1 rounded-lg bg-violet-50 hover:bg-violet-100 border border-violet-200/80 text-[11px] font-semibold text-label-violet-700 transition-colors cursor-pointer"
                        >
                          {t('routes.btn_customize_from_pool')}
                        </button>
                      )}
                    </div>

                    {autoRoute.targets.length > 0 ? (
                      <div className="space-y-1.5 max-h-60 overflow-y-auto pr-1">
                        {autoRoute.targets.map((tgt, idx) => (
                          <div
                            key={`preview-${tgt.provider}-${tgt.model}-${idx}`}
                            className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-panel border border-slate-200/80 text-[11px]"
                          >
                            <div className="flex items-center gap-2 min-w-0 font-mono">
                              <span className="text-[10px] font-sans font-semibold text-label-slate-400 w-5 shrink-0">
                                #{idx + 1}
                              </span>
                              <span
                                className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                                  tgt.available ? 'bg-emerald-500' : 'bg-amber-500'
                                }`}
                              />
                              <span className="font-sans text-label-slate-500 shrink-0">{tgt.provider}</span>
                              <span className="text-label-slate-300">/</span>
                              <span className="text-label-slate-900 truncate">{tgt.model}</span>
                            </div>
                            {!tgt.available && (
                              <span className="text-[10px] text-label-amber-700 shrink-0">
                                {targetReasonLabel(tgt.reason)}
                              </span>
                            )}
                          </div>
                        ))}
                      </div>
                    ) : (
                      <div className="flex flex-wrap items-center gap-2">
                        <p className="text-[11px] text-label-amber-700">{t('routes.auto_pool_empty')}</p>
                        {onNavigateToProviders && (
                          <button
                            type="button"
                            onClick={() => {
                              setDrawerOpen(false)
                              onNavigateToProviders()
                            }}
                            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-amber-50 hover:bg-amber-100 border border-amber-200/80 text-[11px] font-semibold text-label-amber-800 transition-colors cursor-pointer"
                          >
                            <span>{t('routes.btn_test_models_in_providers')}</span>
                            <ChevronRight className="w-3 h-3" />
                          </button>
                        )}
                      </div>
                    )}
                  </>
                ) : (
                  <div className="space-y-2">
                    <p className="text-[11px] text-label-slate-600 leading-relaxed">
                      {t('routes.auto_switch_to_pool_hint')}
                    </p>
                    {onNavigateToProviders && (
                      <button
                        type="button"
                        onClick={() => {
                          setDrawerOpen(false)
                          onNavigateToProviders()
                        }}
                        className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-800 hover:underline cursor-pointer"
                      >
                        <span>{t('routes.btn_test_models_in_providers')}</span>
                        <ChevronRight className="w-3 h-3" />
                      </button>
                    )}
                  </div>
                )}
              </div>
            )}

            {/* Target Model Chain Editor */}
            {(!editingBuiltin || draftStrategy !== 'auto_pool') && (
              <div className="space-y-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <label className="font-semibold text-label-slate-700">
                      {!editingBuiltin && draftMode === 'redirect'
                        ? t('routes.lbl_redirect_targets')
                        : t('routes.lbl_targets')}{' '}
                      ({draftTargets.length})
                    </label>
                    <p className="text-[11px] text-label-slate-400">
                      {t('routes.hint_targets')}
                    </p>
                  </div>
                  {draftTargets.length > 1 && (
                    <div className="flex items-center gap-2 text-[11px]">
                      <button
                        type="button"
                        onClick={() => setAllDraftTargetsEnabled(true)}
                        className="text-label-violet-600 hover:text-label-violet-800 font-medium cursor-pointer"
                      >
                        {t('routes.btn_enable_all')}
                      </button>
                      <span className="text-slate-300">|</span>
                      <button
                        type="button"
                        onClick={() => setAllDraftTargetsEnabled(false)}
                        className="text-label-slate-500 hover:text-label-slate-800 font-medium cursor-pointer"
                      >
                        {t('routes.btn_disable_all')}
                      </button>
                    </div>
                  )}
                </div>

                <div className="space-y-2.5">
                  {draftTargets.map((tgt, idx) => {
                    const modelSuggestions = getModelsForProvider(tgt.provider, tgt.model)
                    const providerSelectOptions = [
                      { value: '', label: t('routes.any_provider_opt') },
                      ...providers.map((p) => {
                        const isActive = activeProviderSet.has(p.name.toLowerCase())
                        const availCount = getAvailableModelsOfProvider(p).length
                        return {
                          value: p.name,
                          label: p.name,
                          subLabel: !isActive
                            ? t('routes.provider_inactive_tag')
                            : `${availCount}`,
                        }
                      }),
                    ]
                    const modelSelectOptions = modelSuggestions.map((m) => ({
                      value: m,
                      label: m,
                    }))
                    return (
                      <div
                        key={tgt.uid}
                        className={`p-3 rounded-xl border transition-colors ${
                          tgt.enabled
                            ? 'bg-slate-50/70 border-slate-200/90'
                            : 'bg-slate-50/40 border-slate-200/60 opacity-65'
                        }`}
                      >
                        <div className="flex items-center gap-2">
                          <span className="w-6 h-6 rounded-lg bg-panel border border-slate-200 text-[11px] font-bold text-label-slate-600 flex items-center justify-center shrink-0">
                            {idx + 1}
                          </span>

                          <div className="flex flex-col shrink-0">
                            <button
                              type="button"
                              disabled={idx === 0}
                              onClick={() => moveDraftTarget(idx, -1)}
                              className="p-0.5 text-label-slate-400 hover:text-label-slate-700 disabled:opacity-30 cursor-pointer"
                              title={t('routes.tip_move_up')}
                            >
                              <ArrowUp className="w-3 h-3" />
                            </button>
                            <button
                              type="button"
                              disabled={idx === draftTargets.length - 1}
                              onClick={() => moveDraftTarget(idx, 1)}
                              className="p-0.5 text-label-slate-400 hover:text-label-slate-700 disabled:opacity-30 cursor-pointer"
                              title={t('routes.tip_move_down')}
                            >
                              <ArrowDown className="w-3 h-3" />
                            </button>
                          </div>

                          <div className="grid grid-cols-1 sm:grid-cols-12 gap-2 flex-1 min-w-0">
                            {/* Searchable Provider selector */}
                            <div className="sm:col-span-5 min-w-0">
                              <CustomSelect
                                value={tgt.provider}
                                onChange={(val) => updateDraftTarget(tgt.uid, { provider: val })}
                                options={providerSelectOptions}
                                searchable={providers.length > 5}
                                menuMinWidth={240}
                              />
                            </div>

                            {/* Searchable Model selector with custom model input support */}
                            <div className="sm:col-span-7 min-w-0">
                              <CustomSelect
                                value={tgt.model}
                                onChange={(val) => updateDraftTarget(tgt.uid, { model: val })}
                                options={modelSelectOptions}
                                placeholder={t('routes.ph_target_model')}
                                searchable
                                allowCustom
                                mono
                                menuMinWidth={280}
                              />
                            </div>
                          </div>

                          {/* Per-target toggle */}
                          <button
                            type="button"
                            role="switch"
                            aria-checked={tgt.enabled}
                            onClick={() =>
                              updateDraftTarget(tgt.uid, { enabled: !tgt.enabled })
                            }
                            title={
                              tgt.enabled
                                ? t('routes.tip_disable_target')
                                : t('routes.tip_enable_target')
                            }
                            className={`relative inline-flex h-4.5 w-8 items-center rounded-full transition-colors cursor-pointer shrink-0 ${
                              tgt.enabled ? 'bg-emerald-500' : 'bg-slate-300'
                            }`}
                          >
                            <span
                              className={`inline-block h-3 w-3 transform rounded-full bg-white shadow-xs transition-transform ${
                                tgt.enabled ? 'translate-x-4' : 'translate-x-1'
                              }`}
                            />
                          </button>

                          <button
                            type="button"
                            onClick={() => removeDraftTarget(tgt.uid)}
                            className="p-1 rounded-lg text-label-slate-400 hover:text-label-rose-600 hover:bg-rose-50 transition-colors cursor-pointer shrink-0"
                            title={t('common.delete')}
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      </div>
                    )
                  })}
                </div>

                <button
                  type="button"
                  onClick={addDraftTarget}
                  className="w-full py-2 rounded-xl border border-dashed border-slate-300 hover:border-violet-400 hover:bg-violet-50/40 text-xs font-semibold text-label-slate-600 hover:text-label-violet-700 inline-flex items-center justify-center gap-1.5 transition-colors cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" />
                  <span>{t('routes.btn_add_target')}</span>
                </button>

                <div className="flex items-start gap-2 p-3 rounded-xl bg-slate-50 border border-slate-200/80 text-[11px] text-label-slate-500 leading-relaxed">
                  <Info className="w-3.5 h-3.5 text-label-slate-400 shrink-0 mt-0.5" />
                  <span>{t('routes.strict_chain_note')}</span>
                </div>
              </div>
            )}
          </div>

          {/* Drawer Footer */}
          <div className="px-6 py-4 border-t border-slate-200/80 bg-slate-50/50 flex items-center justify-end gap-2.5 shrink-0">
            <button
              type="button"
              disabled={drawerSaving}
              onClick={() => setDrawerOpen(false)}
              className="px-4 py-2 rounded-xl bg-panel border border-slate-200 hover:bg-slate-50 text-xs font-semibold text-label-slate-700 transition-colors cursor-pointer disabled:opacity-50"
            >
              {t('common.cancel')}
            </button>
            <button
              type="button"
              disabled={drawerSaving}
              onClick={() => void handleSaveDrawer()}
              className="px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
            >
              {drawerSaving ? t('common.saving') : t('routes.btn_save')}
            </button>
          </div>
          </div>
        </ModalSurface>
      )}

      {/* Delete confirmation */}
      <ConfirmModal
        isOpen={Boolean(deletingRouteId)}
        onClose={() => !deletingBusy && setDeletingRouteId(null)}
        onConfirm={() => void handleConfirmDelete()}
        loading={deletingBusy}
        variant="danger"
        icon={
          <div className="w-9 h-9 rounded-xl bg-rose-50 border border-rose-200/80 flex items-center justify-center">
            <Trash2 className="w-4 h-4 text-label-rose-600" />
          </div>
        }
        confirmIcon={<Trash2 className="w-3.5 h-3.5" />}
        title={t('routes.confirm_delete_title')}
        description={t('routes.confirm_delete_desc', { id: deletingRouteId || '' })}
        confirmText={deletingBusy ? t('common.deleting') : t('common.delete')}
      />

      <ModelPickerModal
        isOpen={defaultModelPickerOpen}
        onClose={() => setDefaultModelPickerOpen(false)}
        defaultModel={defaultModel}
        models={modelList}
        onSetDefaultModel={handleSetDefaultModel}
      />
    </div>
  )
}
