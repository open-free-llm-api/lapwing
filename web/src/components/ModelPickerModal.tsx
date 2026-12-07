import { ModalSurface } from './ModalSurface'
import React, { useState, useMemo, useEffect } from 'react'
import { X, Search, Sparkles, Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ModelItem } from '../api'
import { getProviderIcon } from './ProviderIcons'

interface ModelPickerModalProps {
  isOpen: boolean
  onClose: () => void
  defaultModel: string
  defaultProvider?: string
  models: ModelItem[]
  onSetDefaultModel: (modelId: string, providerName?: string) => Promise<void> | void
  title?: string
  description?: string
  icon?: React.ReactNode
  actionLabel?: string
  selectedLabel?: string
  currentFooterLabel?: string
  allowAuto?: boolean
  closeOnSelect?: boolean
  providerScoped?: boolean
  providerOptionsOverride?: string[]
  providerLabels?: Record<string, string>
  allowCustomModel?: boolean
}

export const ModelPickerModal: React.FC<ModelPickerModalProps> = ({
  isOpen,
  onClose,
  defaultModel,
  defaultProvider,
  models,
  onSetDefaultModel,
  title,
  description,
  icon,
  actionLabel,
  selectedLabel,
  currentFooterLabel,
  allowAuto = true,
  closeOnSelect = false,
  providerScoped = false,
  providerOptionsOverride,
  providerLabels,
  allowCustomModel = false,
}) => {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [selectedProvider, setSelectedProvider] = useState<string>('all')
  const [rowProviderOverrides, setRowProviderOverrides] = useState<Record<string, string>>({})
  const [submittingModel, setSubmittingModel] = useState<string | null>(null)
  const [selectError, setSelectError] = useState<string | null>(null)


  // Reset filters only on open so parent re-renders do not clear user input.
  useEffect(() => {
    if (isOpen) {
      setSearch('')
      setSelectedProvider('all')
      setRowProviderOverrides({})
      setSelectError(null)
    }
  }, [isOpen])

  const { providerOptions, providerCounts, totalAvailableCount } = useMemo(() => {
    const counts: Record<string, number> = {}
    const provSet = new Set<string>(providerOptionsOverride || [])
    if (providerOptionsOverride) {
      providerOptionsOverride.forEach((p) => {
        counts[p] = 0
      })
    }
    let total = 0
    models.forEach((m) => {
      if (m.available !== false) {
        total++
        m.providers?.forEach((p) => {
          provSet.add(p)
          counts[p] = (counts[p] || 0) + 1
        })
      }
    })
    return {
      providerOptions: Array.from(provSet),
      providerCounts: counts,
      totalAvailableCount: total,
    }
  }, [models, providerOptionsOverride])

  const filteredModels = useMemo(() => {
    return models
      .filter((m) => m.available !== false)
      .filter((m) => selectedProvider === 'all' || m.providers?.includes(selectedProvider))
      .filter((m) => !search || m.id.toLowerCase().includes(search.toLowerCase()))
  }, [models, selectedProvider, search])

  if (!isOpen) return null

  const handleSelect = async (modelId: string, providerName?: string) => {
    const busyKey = providerName ? `${providerName}::${modelId}` : modelId
    setSubmittingModel(busyKey)
    setSelectError(null)
    try {
      await onSetDefaultModel(modelId, providerName)
      if (closeOnSelect) {
        onClose()
      }
    } catch (err: any) {
      setSelectError(err?.message || t('common.error'))
    } finally {
      setSubmittingModel(null)
    }
  }

  const trimmedSearch = search.trim()
  const targetCustomProvider =
    selectedProvider !== 'all' ? selectedProvider : defaultProvider || providerOptions[0] || ''
  const hasExactCustomMatch = trimmedSearch
    ? filteredModels.some(
        (m) => m.id === trimmedSearch && (!providerScoped || !targetCustomProvider || m.owned_by === targetCustomProvider)
      )
    : true

  const formatProviderWithLabel = (p: string) => {
    const lbl = providerLabels?.[p]
    return lbl && lbl !== p ? `${p} (${lbl})` : p
  }

  const effectiveActionLabel = actionLabel || t('models.set_default')
  const effectiveSelectedLabel = selectedLabel || t('models.is_default')
  const effectiveFooterLabel = currentFooterLabel || t('models.lbl_current_default')

  return (
    <ModalSurface label={title || t('models.select_default_model')} onDismiss={onClose}>
      <div
        className="bg-panel rounded-3xl border border-slate-200/90 shadow-2xl w-[calc(100vw-2rem)] max-w-2xl max-h-[85vh] flex flex-col overflow-hidden animate-in zoom-in-95 duration-200"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-6 pt-5 pb-4 flex items-center justify-between border-b border-slate-100 shrink-0">
          <div className="flex items-center gap-3">
            {icon ? (
              <div className="shrink-0">{icon}</div>
            ) : (
              <div className="w-10 h-10 rounded-2xl bg-purple-100/80 text-label-purple-600 flex items-center justify-center shrink-0">
                <Sparkles className="w-5 h-5" />
              </div>
            )}
            <div>
              <h3 className="text-base font-bold text-label-slate-900 leading-tight">
                {title || t('models.select_default_model')}
              </h3>
              <p className="text-xs text-label-slate-400 mt-0.5">
                {description || t('models.default_model_modal_desc')}
              </p>
            </div>
          </div>
          <button
            type="button"
            aria-label={t('common.close')}
            onClick={onClose}
            className="w-8 h-8 rounded-xl flex items-center justify-center text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-all cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="px-6 py-3.5 border-b border-slate-100 bg-slate-50/50 space-y-3 shrink-0">
          <div className="relative">
            <Search className="w-4 h-4 absolute left-3 top-1/2 -translate-y-1/2 text-label-slate-400" />
            <input
              type="text"
              placeholder={t('models.search_placeholder')}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              className="w-full pl-9 pr-8 py-2 rounded-xl border border-slate-200 bg-panel text-xs font-mono text-label-slate-800 placeholder:font-sans placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-purple-500/20 focus:border-purple-500 transition-all shadow-2xs"
              autoFocus
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch('')}
                className="absolute right-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-1.5 pt-0.5 max-h-24 overflow-y-auto pr-1">
            <button
              type="button"
              onClick={() => setSelectedProvider('all')}
              className={`px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${
                selectedProvider === 'all'
                  ? 'bg-purple-600 text-white shadow-2xs font-semibold'
                  : 'bg-panel hover:bg-slate-100 text-label-slate-600 border border-slate-200'
              }`}
            >
              <span>{t('models.tab_all')}</span>
              <span className="ml-1 opacity-80 font-mono text-[11px]">({totalAvailableCount})</span>
            </button>
            {providerOptions.map((p) => {
              const isSel = selectedProvider === p
              const cnt = providerCounts[p] || 0
              return (
                <button
                  key={p}
                  type="button"
                  onClick={() => setSelectedProvider(p)}
                  className={`flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${
                    isSel
                      ? 'bg-purple-600 text-white shadow-2xs font-semibold'
                      : 'bg-panel hover:bg-slate-100 text-label-slate-600 border border-slate-200'
                  }`}
                >
                  {getProviderIcon(p)}
                  <span>{formatProviderWithLabel(p)}</span>
                  <span className="opacity-80 font-mono text-[11px]">({cnt})</span>
                </button>
              )
            })}
          </div>
        </div>

        <div className="flex-1 overflow-y-auto px-6 py-3 space-y-2">
          {selectError && (
            <div className="p-2.5 rounded-xl bg-rose-50 border border-rose-200 text-label-rose-700 text-xs font-medium">
              {selectError}
            </div>
          )}
          {allowAuto && selectedProvider === 'all' && (!search || 'auto'.includes(search.toLowerCase())) && (
            <div
              className={`flex items-center justify-between p-3 rounded-2xl border transition-all ${
                defaultModel === 'auto'
                  ? 'bg-purple-50/80 border-purple-300 shadow-2xs'
                  : 'bg-panel hover:bg-purple-50/30 border-slate-200/80'
              }`}
            >
              <div className="flex items-center gap-3 min-w-0 pr-3">
                <div className="w-8 h-8 rounded-xl bg-purple-100 text-label-purple-600 flex items-center justify-center shrink-0">
                  <Sparkles className="w-4 h-4" />
                </div>
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-mono font-bold text-sm text-label-purple-900">auto</span>
                    <span className="text-[11px] px-2 py-0.5 rounded-md bg-purple-100 text-label-purple-700 font-semibold">
                      {t('models.lbl_auto_short')}
                    </span>
                  </div>
                  <p className="text-xs text-label-slate-500 mt-0.5">
                    {t('models.auto_row_desc')}
                  </p>
                </div>
              </div>

              {defaultModel === 'auto' ? (
                <div className="px-3 py-1.5 rounded-xl bg-purple-100 text-label-purple-800 text-xs font-bold flex items-center gap-1.5 shrink-0 border border-purple-200">
                  <Check className="w-3.5 h-3.5 text-label-purple-700" />
                  <span>{effectiveSelectedLabel}</span>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={submittingModel === 'auto'}
                  onClick={() => handleSelect('auto')}
                  className="px-3.5 py-1.5 rounded-xl bg-purple-600 hover:bg-purple-700 active:scale-95 text-white text-xs font-semibold transition-all shadow-xs cursor-pointer disabled:opacity-50 shrink-0"
                >
                  {effectiveActionLabel}
                </button>
              )}
            </div>
          )}

          {allowCustomModel && trimmedSearch && !hasExactCustomMatch && (
            <div className="flex items-center justify-between p-3 rounded-2xl border border-dashed border-purple-300 bg-purple-50/40 transition-all">
              <div className="flex items-center gap-3 min-w-0 pr-3">
                <div className="shrink-0">
                  {targetCustomProvider ? getProviderIcon(targetCustomProvider) : <Sparkles className="w-4 h-4 text-label-purple-600" />}
                </div>
                <div className="min-w-0">
                  <div className="flex items-center gap-2 flex-wrap">
                    <span className="font-mono font-semibold text-xs text-label-slate-900 truncate">
                      {trimmedSearch}
                    </span>
                    <span className="text-[10px] px-1.5 py-0.5 rounded bg-purple-100 text-label-purple-700 font-semibold">
                      {t('models.custom_model_badge')}
                    </span>
                  </div>
                  {targetCustomProvider && (
                    <div className="flex items-center gap-1.5 mt-0.5 text-[11px] text-label-slate-400 font-sans min-w-0">
                      <span className="shrink-0 whitespace-nowrap">{t('models.th_source_provider')}:</span>
                      <span className="font-mono text-label-slate-600 font-medium truncate min-w-0">
                        {formatProviderWithLabel(targetCustomProvider)}
                      </span>
                    </div>
                  )}
                </div>
              </div>

              <button
                type="button"
                disabled={submittingModel === `${targetCustomProvider}::${trimmedSearch}` || submittingModel === trimmedSearch}
                onClick={() => handleSelect(trimmedSearch, providerScoped ? targetCustomProvider : undefined)}
                className="px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-95 text-white text-xs font-semibold transition-all shadow-xs cursor-pointer disabled:opacity-50 shrink-0"
              >
                {effectiveActionLabel}
              </button>
            </div>
          )}

          {filteredModels.length === 0 && (!allowCustomModel || !trimmedSearch) && (
            <div className="py-10 text-center space-y-3">
              <div className="text-xs text-label-slate-400">
                {providerScoped && targetCustomProvider && !trimmedSearch
                  ? t('models.empty_provider_models_hint')
                  : t('playground.no_matching_models')}
              </div>
              {providerScoped && targetCustomProvider && !trimmedSearch && (
                <button
                  type="button"
                  onClick={() => handleSelect('', targetCustomProvider)}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold transition-all shadow-xs cursor-pointer"
                >
                  {getProviderIcon(targetCustomProvider)}
                  <span>
                    {t('models.btn_use_provider_default', {
                      provider: formatProviderWithLabel(targetCustomProvider),
                    })}
                  </span>
                </button>
              )}
            </div>
          )}

          {filteredModels.map((m) => {
            const scopedProv = providerScoped ? m.owned_by || m.providers?.[0] || '' : ''
            const matchedPinned = !providerScoped
              ? m.providers?.find((p) => defaultModel === `${p}/${m.id}`) || ''
              : ''
            const chosenGatewayProv = !providerScoped
              ? selectedProvider !== 'all'
                ? rowProviderOverrides[m.id] ?? selectedProvider
                : rowProviderOverrides[m.id] ?? matchedPinned
              : ''
            const targetModelValue = !providerScoped && chosenGatewayProv ? `${chosenGatewayProv}/${m.id}` : m.id
            const visibleProviders = !providerScoped && chosenGatewayProv ? [chosenGatewayProv] : m.providers || []
            const itemKey = providerScoped && scopedProv ? `${scopedProv}::${m.id}` : targetModelValue
            const isCur = providerScoped
              ? defaultModel === m.id && (!defaultProvider || defaultProvider === scopedProv)
              : defaultModel === targetModelValue
            const isSubmitting = submittingModel === itemKey
            return (
              <div
                key={itemKey}
                className={`flex items-center justify-between gap-2 p-3 rounded-2xl border transition-all ${
                  isCur
                    ? 'bg-violet-50/80 border-violet-300 shadow-2xs'
                    : 'bg-panel hover:bg-slate-50/80 border-slate-200/80'
                }`}
              >
                <div className="flex items-center gap-3 min-w-0 flex-1 pr-2">
                  <div className="shrink-0 flex items-center gap-1">
                    {visibleProviders.slice(0, 3).map((p) => (
                      <span key={p} title={formatProviderWithLabel(p)} className="shrink-0">
                        {getProviderIcon(p)}
                      </span>
                    ))}
                    {visibleProviders.length > 3 && (
                      <span className="text-[10px] font-mono font-semibold text-label-slate-400 px-1">
                        +{visibleProviders.length - 3}
                      </span>
                    )}
                  </div>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 flex-wrap">
                      <span className="font-mono font-semibold text-xs text-label-slate-900 select-all break-all">
                        {targetModelValue}
                      </span>
                      {m.latency_ms && m.latency_ms > 0 ? (
                        <span
                          className={`text-[10px] font-mono px-1.5 py-0.2 rounded font-medium shrink-0 ${
                            m.latency_ms < 1000
                              ? 'bg-emerald-50 text-label-emerald-700 border border-emerald-200/60'
                              : 'bg-amber-50 text-label-amber-700 border border-amber-200/60'
                          }`}
                        >
                          {(m.latency_ms / 1000).toFixed(1)}s
                        </span>
                      ) : null}
                    </div>
                    {visibleProviders.length > 0 && (
                      <div className="flex items-center gap-1.5 mt-0.5 text-[11px] text-label-slate-400 font-sans min-w-0">
                        <span className="shrink-0 whitespace-nowrap">{t('models.th_source_provider')}:</span>
                        <span
                          className="font-mono text-label-slate-600 font-medium truncate min-w-0"
                          title={visibleProviders.map((p) => formatProviderWithLabel(p)).join(', ')}
                        >
                          {visibleProviders.map((p) => formatProviderWithLabel(p)).join(', ')}
                        </span>
                      </div>
                    )}
                  </div>
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  {!providerScoped && m.providers && m.providers.length > 0 && (
                    <select
                      value={chosenGatewayProv}
                      onChange={(e) =>
                        setRowProviderOverrides((prev) => ({
                          ...prev,
                          [m.id]: e.target.value,
                        }))
                      }
                      aria-label={t('models.th_source_provider')}
                      className="px-2 py-1.5 rounded-xl border border-slate-200 bg-panel text-[11px] font-medium text-label-slate-700 shadow-2xs focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400 cursor-pointer max-w-[140px]"
                    >
                      <option value="">{t('models.route_auto')}</option>
                      {m.providers.map((p) => (
                        <option key={p} value={p}>
                          {formatProviderWithLabel(p)}
                        </option>
                      ))}
                    </select>
                  )}

                  {isCur ? (
                    <div className="px-3 py-1.5 rounded-xl bg-violet-100 text-label-violet-800 text-xs font-bold flex items-center gap-1.5 shrink-0 border border-violet-200">
                      <Check className="w-3.5 h-3.5 text-label-violet-700" />
                      <span>{effectiveSelectedLabel}</span>
                    </div>
                  ) : (
                    <button
                      type="button"
                      disabled={isSubmitting}
                      onClick={() => handleSelect(targetModelValue, providerScoped ? scopedProv : undefined)}
                      className="px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-95 text-white text-xs font-semibold transition-all shadow-xs cursor-pointer disabled:opacity-50 shrink-0"
                    >
                      {isSubmitting ? t('common.saving') : effectiveActionLabel}
                    </button>
                  )}
                </div>
              </div>
            )
          })}
        </div>

        <div className="px-6 py-3.5 border-t border-slate-100 bg-slate-50/60 flex items-center justify-between shrink-0">
          <div className="flex items-center gap-2 text-xs text-label-slate-600 min-w-0 pr-3">
            <span className="text-label-slate-400 shrink-0">{effectiveFooterLabel}:</span>
            <span className="font-mono font-bold text-label-violet-700 bg-violet-50 px-2 py-0.5 rounded-md border border-violet-200/60 truncate">
              {providerScoped && defaultProvider
                ? `${defaultProvider} / ${defaultModel || t('models.default_model_label')}`
                : defaultModel || '-'}
            </span>
          </div>

          <button
            type="button"
            onClick={onClose}
            className="px-4 py-1.5 rounded-xl bg-slate-200 hover:bg-slate-300 text-label-slate-800 text-xs font-semibold transition-all cursor-pointer"
          >
            {t('common.close')}
          </button>
        </div>
      </div>
    </ModalSurface>
  )
}

