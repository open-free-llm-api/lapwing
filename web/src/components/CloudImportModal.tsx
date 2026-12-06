import { ModalSurface } from './ModalSurface'
import React, { useEffect, useMemo, useRef, useState } from 'react'
import {
  Cloud,
  X,
  Download,
  ExternalLink,
  Loader2,
  Search,
  KeyRound,
  Sparkles,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  AlertCircle,
  RefreshCw,
  Lock,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, CloudAccountState, CloudResourcePreview, CloudSession } from '../api'
import { Checkbox } from './Checkbox'
import { CloudLoginFallback } from './CloudLoginFallback'

export interface CloudImportModalProps {
  open: boolean
  mode: 'vault' | 'catalog'
  initialUpgrade?: boolean
  session?: CloudSession | null
  onClose: () => void
  onImported: (message: string) => Promise<void> | void
  onSessionChanged: () => Promise<void> | void
  onLoginStarted?: (mode: 'vault' | 'catalog') => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

function formatCatalogDate(version?: string): string {
  if (!version) return ''
  const m = version.match(/^(\d{4}-\d{2}-\d{2})/)
  return m ? m[1] : version
}

export const CloudImportModal: React.FC<CloudImportModalProps> = ({
  open,
  mode,
  initialUpgrade = false,
  session,
  onClose,
  onImported,
  onSessionChanged,
  onLoginStarted,
  onNotify,
}) => {
  const { t } = useTranslation()
  const msg = (key: string) => t(`cloud.panel_${key}`)

  const [loading, setLoading] = useState(false)
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState('')
  const [info, setInfo] = useState('')
  const [pendingAuthUrl, setPendingAuthUrl] = useState('')
  const [account, setAccount] = useState<CloudAccountState | null>(null)
  const [liveSession, setLiveSession] = useState<CloudSession | null>(session || null)
  const [preview, setPreview] = useState<CloudResourcePreview | null>(null)
  const [selected, setSelected] = useState<string[]>([])
  const [searchQuery, setSearchQuery] = useState('')
  const [onlyNew, setOnlyNew] = useState(false)
  const [showSyncedList, setShowSyncedList] = useState(false)
  const [showUpgrade, setShowUpgrade] = useState(false)
  const reqIdRef = useRef(0)
  const openedDashboardRef = useRef(false)

  useEffect(() => {
    setLiveSession(session || null)
  }, [session])

  // Auto-refresh session on window focus when waiting for browser login
  useEffect(() => {
    if (!open || liveSession?.logged_in) return
    const onFocus = () => {
      void onSessionChanged()
    }
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [open, liveSession?.logged_in, onSessionChanged])

  const loadPreview = async (forceRestore = false) => {
    const reqId = ++reqIdRef.current
    setLoading(true)
    setError('')
    setInfo('')
    setPreview(null)
    setSelected([])
    setSearchQuery('')
    setOnlyNew(false)
    setShowSyncedList(false)
    setShowUpgrade(false)

    try {
      const acc = await api.cloudAccount()
      if (reqId !== reqIdRef.current) return
      setLiveSession(acc.session)
      setAccount(acc.account_state)

      if (!acc.session?.logged_in) {
        return
      }

      setPendingAuthUrl('')
      if (initialUpgrade && !acc.session.is_pro && !forceRestore) {
        setShowUpgrade(true)
        return
      }

      const claimed = !!acc.account_state?.catalog_claimed || !!acc.session?.catalog_claimed
      if (mode === 'catalog' && !acc.session.is_pro && claimed && !forceRestore) {
        setShowUpgrade(true)
        return
      }

      const data = await api.cloudPreview(mode)
      if (reqId !== reqIdRef.current) return
      setPreview(data)
      if (data.providers?.length) {
        const newIDs = data.providers
          .filter((p) => !p.diff_status || p.diff_status === 'new')
          .map((p) => p.id)
        if (mode === 'vault' && !acc.session.is_pro) {
          const limit = data.vault_free_limit ?? 5
          const boundSet = new Set(data.vault_imported_ids || [])
          const remaining = Math.max(0, limit - boundSet.size)
          const initial: string[] = []
          let usedNew = 0
          for (const id of newIDs) {
            if (boundSet.has(id)) {
              initial.push(id)
            } else if (usedNew < remaining) {
              initial.push(id)
              usedNew++
            }
          }
          setSelected(initial)
        } else {
          setSelected(mode === 'vault' ? newIDs.slice(0, 100) : newIDs)
        }
      }
    } catch (e: any) {
      if (reqId !== reqIdRef.current) return
      if (e?.code === 'pro_required') {
        setShowUpgrade(true)
      } else {
        setError(e?.message || msg('failed'))
      }
    } finally {
      if (reqId === reqIdRef.current) setLoading(false)
    }
  }

  useEffect(() => {
    if (!open) {
      openedDashboardRef.current = false
      setPendingAuthUrl('')
      return
    }
    if (!session?.logged_in) {
      setError('')
      setInfo('')
      setPreview(null)
      setSelected([])
      setSearchQuery('')
      setOnlyNew(false)
      setShowSyncedList(false)
      setShowUpgrade(false)
      setLoading(false)
      return
    }
    setPendingAuthUrl('')
    void loadPreview(false)
  }, [open, mode, initialUpgrade, session?.logged_in, session?.user_id])

  // Auto-refresh Vault preview once when returning from the browser after opening FreeLLM Dashboard.
  useEffect(() => {
    if (!open || !liveSession?.logged_in || mode !== 'vault') return
    const onFocus = () => {
      if (!openedDashboardRef.current) return
      openedDashboardRef.current = false
      void loadPreview(false)
    }
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [open, liveSession?.logged_in, mode])

  const diffStats = useMemo(() => {
    const list = preview?.providers || []
    let newCount = 0
    let existingCount = 0
    let customCount = 0
    for (const p of list) {
      if (p.diff_status === 'custom') customCount++
      else if (p.diff_status === 'existing') existingCount++
      else newCount++
    }
    return { newCount, existingCount, customCount, total: list.length }
  }, [preview])

  const sortedProviders = useMemo(() => {
    const list = preview?.providers || []
    const rank = (s?: string) => (s === 'custom' ? 2 : s === 'existing' ? 1 : 0)
    return [...list].sort((a, b) => rank(a.diff_status) - rank(b.diff_status))
  }, [preview])

  const filteredProviders = useMemo(() => {
    const q = searchQuery.trim().toLowerCase()
    return sortedProviders.filter((p) => {
      if (onlyNew && p.diff_status && p.diff_status !== 'new') return false
      if (!q) return true
      return (
        p.name.toLowerCase().includes(q) ||
        (p.base_url || '').toLowerCase().includes(q) ||
        p.id.toLowerCase().includes(q)
      )
    })
  }, [sortedProviders, searchQuery, onlyNew])

  const isLoggedIn = !!liveSession?.logged_in
  const isPro = !!liveSession?.is_pro
  const claimed = !!account?.catalog_claimed || !!liveSession?.catalog_claimed

  const isFreeVaultQuotaActive = mode === 'vault' && !isPro
  const vaultFreeLimit = isFreeVaultQuotaActive ? (preview?.vault_free_limit ?? 5) : 0
  const vaultBoundSet = useMemo(
    () => new Set(preview?.vault_imported_ids || []),
    [preview?.vault_imported_ids]
  )
  const vaultUsedSlots = isFreeVaultQuotaActive ? vaultBoundSet.size : 0
  const vaultRemainingNewSlots = isFreeVaultQuotaActive ? Math.max(0, vaultFreeLimit - vaultUsedSlots) : 100
  const selectedNewVaultCount = isFreeVaultQuotaActive
    ? selected.filter((id) => !vaultBoundSet.has(id)).length
    : 0
  const vaultFreeSelectableIds = useMemo(() => {
    const eligible = sortedProviders.filter((p) => p.diff_status !== 'custom')
    if (!isFreeVaultQuotaActive) {
      return (mode === 'vault' ? eligible.slice(0, 100) : eligible).map((p) => p.id)
    }
    const out: string[] = []
    let newTaken = 0
    for (const p of eligible) {
      if (vaultBoundSet.has(p.id)) {
        out.push(p.id)
      } else if (newTaken < vaultRemainingNewSlots) {
        out.push(p.id)
        newTaken++
      }
    }
    return out
  }, [sortedProviders, isFreeVaultQuotaActive, mode, vaultBoundSet, vaultRemainingNewSlots])

  if (!open) return null

  const handleLogin = async () => {
    setSubmitting(true)
    setError('')
    setInfo('')
    try {
      const res = await api.cloudLogin(true)
      if (res?.auth_url) {
        setPendingAuthUrl(res.auth_url)
      }
      onLoginStarted?.(mode)
      setInfo(msg('login_opened'))
    } catch (e: any) {
      setError(e?.message || msg('failed'))
    } finally {
      setSubmitting(false)
    }
  }

  const handleConfirmImport = async () => {
    if (submitting) return
    setSubmitting(true)
    setError('')
    try {
      await api.cloudImport(
        mode,
        mode === 'catalog' ? (isPro ? 'update' : 'claim') : '',
        selected
      )
      await onSessionChanged()
      await onImported(msg('imported'))
      onClose()
    } catch (e: any) {
      if (e?.code === 'pro_required') {
        setShowUpgrade(true)
      } else {
        setError(e?.message || msg('failed'))
      }
    } finally {
      setSubmitting(false)
    }
  }

  const maxSelect = vaultFreeSelectableIds.length
  const allSelected = maxSelect > 0 && vaultFreeSelectableIds.every((id) => selected.includes(id))
  const allUpToDate = diffStats.total > 0 && diffStats.newCount === 0
  const listVisible = !allUpToDate || showSyncedList
  const vaultUnboundEligibleCount = isFreeVaultQuotaActive
    ? sortedProviders.filter((p) => p.diff_status !== 'custom' && !vaultBoundSet.has(p.id)).length
    : 0
  const vaultLockedCount = isFreeVaultQuotaActive
    ? Math.max(0, vaultUnboundEligibleCount - vaultRemainingNewSlots)
    : 0
  const vaultHasLockedKeys = vaultLockedCount > 0
  const showFooterUnlockCTA =
    isFreeVaultQuotaActive && vaultRemainingNewSlots === 0 && vaultLockedCount > 0 && selected.length === 0
  const pricingUrl = initialUpgrade
    ? 'https://freellm.net/pricing?utm_source=lapwing&utm_campaign=auto_sync'
    : mode === 'vault'
    ? 'https://freellm.net/pricing?utm_source=lapwing&utm_campaign=vault_limit'
    : 'https://freellm.net/pricing?utm_source=lapwing&utm_campaign=catalog_update'
  const isEmptyVault = mode === 'vault' && preview !== null && preview.providers.length === 0

  const handleOpenDashboard = (campaign: 'empty_vault' | 'manage_vault' = 'empty_vault') => {
    openedDashboardRef.current = true
    void api.openExternal(`https://freellm.net/dashboard?utm_source=lapwing&utm_campaign=${campaign}`)
  }

  const title = !isLoggedIn
    ? msg('connect')
    : showUpgrade
    ? msg('plus')
    : mode === 'vault'
    ? msg('vault')
    : isPro
    ? msg('update')
    : claimed
    ? msg('restore')
    : msg('claim')

  const HeaderIcon = mode === 'vault' ? KeyRound : showUpgrade ? Sparkles : Cloud

  return (
    <ModalSurface label={title} onDismiss={() => { if (!submitting) onClose() }}>
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-[calc(100vw-2rem)] max-w-lg rounded-2xl bg-panel border border-slate-200/90 shadow-2xl overflow-hidden flex flex-col max-h-[85vh] animate-in zoom-in-95 duration-150"
      >
        <div className="px-5 py-4 border-b border-slate-100 flex items-center gap-3 shrink-0">
          <div className="w-9 h-9 rounded-xl bg-violet-50 border border-violet-100 flex items-center justify-center text-label-violet-600 shrink-0">
            <HeaderIcon className="w-4 h-4" />
          </div>
          <div className="min-w-0 flex-1">
            <h2 className="text-sm font-bold text-label-slate-900 truncate">{title}</h2>
            {isLoggedIn && !showUpgrade && (
              <p className="text-[11px] text-label-slate-400 truncate mt-0.5">
                {liveSession?.email || liveSession?.name}
                {preview?.catalog_version ? ` · ${msg('directory_date')} ${formatCatalogDate(preview.catalog_version)}` : ''}
              </p>
            )}
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label={msg('close')}
            className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-violet-500/40 transition-colors cursor-pointer disabled:opacity-40"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-5 overflow-y-auto space-y-4">
          {error && (
            <div
              role="alert"
              className="flex items-start gap-2 rounded-xl border border-rose-200 bg-rose-50/80 px-3.5 py-2.5 text-xs text-label-rose-700"
            >
              <AlertCircle className="w-4 h-4 shrink-0 mt-0.5 text-label-rose-500" />
              <span className="break-words">{error}</span>
            </div>
          )}

          {info && (
            <div
              role="status"
              className="flex items-start gap-2 rounded-xl border border-emerald-200 bg-emerald-50/80 px-3.5 py-2.5 text-xs text-label-emerald-700"
            >
              <Check className="w-4 h-4 shrink-0 mt-0.5 text-label-emerald-600" />
              <span>{info}</span>
            </div>
          )}

          {!isLoggedIn ? (
            <div className="py-3 text-center space-y-4">
              <div className="mx-auto w-12 h-12 rounded-2xl bg-violet-50 border border-violet-100 flex items-center justify-center text-label-violet-600">
                <Cloud className="w-6 h-6" />
              </div>
              <div className="space-y-1.5 max-w-sm mx-auto">
                <p className="text-sm font-semibold text-label-slate-800">{msg('title')}</p>
                <p className="text-xs leading-relaxed text-label-slate-500">{msg('intro')}</p>
                <p className="inline-flex items-center justify-center gap-1 pt-0.5 text-[11px] text-label-slate-500">
                  <Lock className="w-3 h-3 text-label-emerald-600 shrink-0" />
                  <span>{t('cloud.local_only_privacy_note')}</span>
                </p>
              </div>
              <div className="pt-1 flex flex-col items-center gap-2.5">
                <button
                  type="button"
                  disabled={submitting}
                  onClick={() => void handleLogin()}
                  className="inline-flex items-center justify-center gap-2 px-5 py-2.5 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-[0.99] text-white text-xs font-semibold shadow-sm transition-all cursor-pointer disabled:opacity-50"
                >
                  {submitting ? <Loader2 className="w-4 h-4 animate-spin" /> : <ExternalLink className="w-3.5 h-3.5" />}
                  <span>{msg('login')}</span>
                </button>
                {pendingAuthUrl && (
                  <div className="w-full max-w-sm">
                    <CloudLoginFallback authUrl={pendingAuthUrl} onNotify={onNotify} />
                  </div>
                )}
                <p className="text-[11px] text-label-slate-400 flex items-center justify-center gap-1.5 flex-wrap">
                  <span>{msg('local_free')}</span>
                  <span aria-hidden="true">·</span>
                  <button
                    type="button"
                    onClick={() => void api.openExternal('https://freellm.net/?utm_source=lapwing&utm_campaign=cloud_intro')}
                    className="inline-flex items-center gap-0.5 text-label-slate-500 hover:text-label-violet-600 transition-colors cursor-pointer"
                  >
                    <span>{t('cloud.panel_visit_site')}</span>
                    <ExternalLink className="w-2.5 h-2.5" />
                  </button>
                </p>
              </div>
            </div>
          ) : loading ? (
            <div className="py-12 flex flex-col items-center justify-center gap-2.5 text-label-slate-400">
              <Loader2 className="w-5 h-5 animate-spin text-label-violet-600" />
              <span className="text-xs">{t('common.loading')}</span>
            </div>
          ) : showUpgrade ? (
            <div className="space-y-4">
              <div className="rounded-xl bg-violet-50/60 border border-violet-100 p-4 space-y-2">
                <p className="text-xs leading-relaxed text-label-slate-700">
                  {mode === 'vault'
                    ? t('cloud.panel_vault_plus_detail', { limit: preview?.vault_free_limit ?? account?.vault_free_limit ?? 5 })
                    : t('cloud.panel_plus_detail', { limit: account?.vault_free_limit ?? preview?.vault_free_limit ?? 5 })}
                </p>
                <p className="text-[11px] leading-relaxed text-label-slate-500">{msg('keep_local')}</p>
              </div>
              <div className="flex items-center justify-between gap-3 pt-1">
                {mode === 'catalog' && claimed ? (
                  <button
                    type="button"
                    disabled={loading}
                    onClick={() => void loadPreview(true)}
                    className="inline-flex items-center gap-1.5 text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer"
                  >
                    <RefreshCw className="w-3.5 h-3.5" />
                    <span>{msg('restore')}</span>
                  </button>
                ) : mode === 'vault' && preview ? (
                  <button
                    type="button"
                    onClick={() => setShowUpgrade(false)}
                    className="text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer"
                  >
                    {msg('back')}
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={onClose}
                    className="text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer"
                  >
                    {msg('later')}
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => void api.openExternal(pricingUrl)}
                  className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                >
                  <span>{msg('pricing')}</span>
                  <ExternalLink className="w-3.5 h-3.5" />
                </button>
              </div>
            </div>
          ) : preview ? (
            <>
              {preview.providers.length === 0 && (preview.local_only_count ?? 0) > 0 ? (
                <div className="space-y-3">
                  <div
                    role="alert"
                    className="flex items-start gap-2.5 rounded-xl border border-amber-200 bg-amber-50/80 px-3.5 py-3 text-xs text-label-amber-800"
                  >
                    <AlertCircle className="w-4 h-4 shrink-0 mt-0.5 text-label-amber-600" />
                    <span>{t('cloud.panel_empty_protected', { count: preview.local_only_count })}</span>
                  </div>
                  {mode === 'vault' && (
                    <div className="flex items-center justify-center gap-2.5 pt-1">
                      <button
                        type="button"
                        onClick={() => handleOpenDashboard('empty_vault')}
                        className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                      >
                        <span>{t('cloud.panel_vault_empty_cta')}</span>
                        <ExternalLink className="w-3.5 h-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={() => void loadPreview(false)}
                        className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer"
                      >
                        <RefreshCw className="w-3.5 h-3.5" />
                        <span>{t('cloud.panel_vault_empty_refresh')}</span>
                      </button>
                    </div>
                  )}
                </div>
              ) : allUpToDate ? (
                <div className="rounded-xl border border-emerald-200/80 bg-emerald-50/70 p-4 space-y-2">
                  <div className="flex items-center gap-2 text-label-emerald-800">
                    <CheckCircle2 className="w-4 h-4 text-label-emerald-600 shrink-0" />
                    <span className="text-xs font-bold">
                      {mode === 'vault' ? t('cloud.panel_vault_up_to_date_title') : t('cloud.panel_up_to_date_title')}
                    </span>
                  </div>
                  <p className="text-xs leading-relaxed text-label-emerald-800/90">
                    {mode === 'vault'
                      ? t('cloud.panel_vault_up_to_date_desc', { count: diffStats.total })
                      : t('cloud.panel_up_to_date_desc', { count: diffStats.total })}
                  </p>
                  <div className="flex items-center justify-between gap-2 flex-wrap pt-0.5">
                    <button
                      type="button"
                      onClick={() => setShowSyncedList((v) => !v)}
                      className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-emerald-700 hover:underline cursor-pointer"
                    >
                      <span>
                        {showSyncedList
                          ? t('cloud.panel_hide_synced_list')
                          : t('cloud.panel_show_synced_list', { count: diffStats.total })}
                      </span>
                      {showSyncedList ? <ChevronUp className="w-3.5 h-3.5" /> : <ChevronDown className="w-3.5 h-3.5" />}
                    </button>
                    {mode === 'vault' && (
                      <button
                        type="button"
                        onClick={() => handleOpenDashboard('manage_vault')}
                        className="inline-flex items-center gap-1 text-[11px] font-medium text-label-emerald-700/90 hover:text-label-emerald-900 hover:underline cursor-pointer"
                      >
                        <span>{t('cloud.panel_manage_vault')}</span>
                        <ExternalLink className="w-3 h-3" />
                      </button>
                    )}
                  </div>
                </div>
              ) : preview.providers.length > 0 ? (
                mode === 'vault' ? (
                  <div className="flex items-baseline justify-between gap-3 flex-wrap">
                    <p className="text-xs leading-relaxed text-label-slate-500 flex-1 min-w-[200px]">
                      {msg('select_keys')}
                    </p>
                    <button
                      type="button"
                      onClick={() => handleOpenDashboard('manage_vault')}
                      className="inline-flex items-center gap-1 text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer shrink-0"
                    >
                      <span>{t('cloud.panel_manage_vault')}</span>
                      <ExternalLink className="w-3 h-3" />
                    </button>
                  </div>
                ) : (
                  <p className="text-xs leading-relaxed text-label-slate-500">
                    {isPro ? msg('catalog_hint') : msg('once_hint')}
                  </p>
                )
              ) : null}

              {isFreeVaultQuotaActive && preview.providers.length > 0 && (
                <div className="rounded-xl border border-violet-200/80 bg-violet-50/60 px-3.5 py-2.5 flex items-center justify-between gap-3 flex-wrap">
                  <div className="space-y-0.5 min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 text-xs font-semibold text-label-violet-900">
                      <Lock className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span>
                        {t('cloud.vault_quota_title', {
                          used: vaultUsedSlots,
                          limit: vaultFreeLimit,
                        })}
                      </span>
                    </div>
                    <p className="text-[11px] text-label-slate-600 leading-relaxed">
                      {vaultHasLockedKeys
                        ? t('cloud.vault_quota_upgrade_hint', {
                            limit: vaultFreeLimit,
                            total: preview.providers.length,
                          })
                        : t('cloud.vault_quota_desc', { limit: vaultFreeLimit })}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => void api.openExternal(pricingUrl)}
                    className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-semibold transition-colors cursor-pointer shrink-0"
                  >
                    <span>{t('cloud.vault_quota_unlock_btn')}</span>
                    <ExternalLink className="w-3 h-3" />
                  </button>
                </div>
              )}

              {(preview.local_only_count ?? 0) > 0 && preview.providers.length > 0 && (
                <div className="flex items-start gap-2 rounded-xl border border-slate-200/80 bg-slate-50/80 px-3 py-2 text-[11px] text-label-slate-600">
                  <AlertCircle className="w-3.5 h-3.5 shrink-0 mt-0.5 text-label-slate-400" />
                  <span>{t('cloud.panel_local_only_kept', { count: preview.local_only_count })}</span>
                </div>
              )}

              {listVisible && preview.providers.length > 0 && (
                <>
                  <div className="flex items-center justify-between gap-2 flex-wrap text-[11px]">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      {diffStats.newCount > 0 && (
                        <span className="px-2 py-0.5 rounded-full bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 font-medium">
                          {t('cloud.diff_summary_new', { count: diffStats.newCount })}
                        </span>
                      )}
                      {diffStats.existingCount > 0 && (
                        <span className="px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 font-medium">
                          {t('cloud.diff_summary_existing', { count: diffStats.existingCount })}
                        </span>
                      )}
                      {diffStats.customCount > 0 && (
                        <span className="px-2 py-0.5 rounded-full bg-amber-50 text-label-amber-700 border border-amber-200/70 font-medium">
                          {t('cloud.diff_summary_custom', { count: diffStats.customCount })}
                        </span>
                      )}
                    </div>
                    {diffStats.newCount > 0 && diffStats.existingCount + diffStats.customCount > 0 && (
                      <button
                        type="button"
                        onClick={() => setOnlyNew((v) => !v)}
                        className="text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-700 cursor-pointer"
                      >
                        {onlyNew ? t('cloud.diff_show_all') : t('cloud.diff_only_new')}
                      </button>
                    )}
                  </div>

                  <div className="flex items-center gap-2.5 flex-wrap">
                    {preview.providers.length > 5 && (
                      <div className="relative flex-1 min-w-[180px]">
                        <Search className="w-3.5 h-3.5 text-label-slate-400 absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
                        <input
                          type="text"
                          value={searchQuery}
                          onChange={(e) => setSearchQuery(e.target.value)}
                          placeholder={t('cloud.search_placeholder')}
                          className="w-full pl-8 pr-3 py-1.5 rounded-xl border border-slate-200 bg-slate-50/70 focus:bg-panel text-xs text-label-slate-700 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400"
                        />
                      </div>
                    )}
                    <div className="flex items-center gap-3 ml-auto">
                      <span className="text-[11px] text-label-slate-400">
                        {t('cloud.selected_count', { count: selected.length, total: maxSelect })}
                      </span>
                      {maxSelect > 0 && (
                        <button
                          type="button"
                          disabled={submitting}
                          onClick={() => setSelected(allSelected ? [] : vaultFreeSelectableIds)}
                          className="text-xs font-semibold text-label-violet-600 hover:text-label-violet-700 cursor-pointer"
                        >
                          {msg('select_all')}
                        </button>
                      )}
                    </div>
                  </div>

                  <div className="max-h-[300px] overflow-y-auto space-y-1.5 pr-0.5">
                    {filteredProviders.length === 0 ? (
                      <p className="text-xs text-label-slate-400 text-center py-8">{msg('empty')}</p>
                    ) : (
                      filteredProviders.map((p) => {
                        const status = p.diff_status || 'new'
                        const isCustom = status === 'custom'
                        const checked = selected.includes(p.id)
                        const isBoundFreeKey = isFreeVaultQuotaActive && vaultBoundSet.has(p.id)
                        const isQuotaLocked =
                          isFreeVaultQuotaActive &&
                          !isCustom &&
                          !checked &&
                          !isBoundFreeKey &&
                          selectedNewVaultCount >= vaultRemainingNewSlots
                        const disabledCheck =
                          submitting ||
                          isCustom ||
                          isQuotaLocked ||
                          (mode === 'vault' && !checked && selected.length >= 100)
                        return (
                          <div
                            key={p.id}
                            title={
                              isCustom && p.local_base_url
                                ? t('cloud.diff_custom_tip', { url: p.local_base_url })
                                : isQuotaLocked
                                ? t('cloud.vault_quota_locked_tip', { limit: vaultFreeLimit })
                                : undefined
                            }
                            onClick={() => {
                              if (isQuotaLocked) {
                                setShowUpgrade(true)
                                return
                              }
                              if (disabledCheck) return
                              setSelected(checked ? selected.filter((id) => id !== p.id) : [...selected, p.id])
                            }}
                            className={`flex items-start gap-2.5 p-2.5 rounded-xl border text-xs transition-colors ${
                              isCustom
                                ? 'border-amber-200/70 bg-amber-50/40 opacity-80 cursor-not-allowed'
                                : isQuotaLocked
                                ? 'border-slate-200/70 bg-slate-50/50 opacity-75 hover:border-violet-200 cursor-pointer'
                                : checked
                                ? 'border-violet-200 bg-violet-50/50 cursor-pointer'
                                : status === 'existing'
                                ? 'border-slate-100 bg-slate-50/40 hover:border-slate-200 opacity-80 cursor-pointer'
                                : 'border-slate-100 bg-slate-50/60 hover:border-slate-200 cursor-pointer'
                            }`}
                          >
                            <Checkbox
                              disabled={disabledCheck}
                              checked={checked}
                              onChange={(next) => {
                                if (disabledCheck) return
                                setSelected(next ? [...selected, p.id] : selected.filter((id) => id !== p.id))
                              }}
                              className="mt-0.5"
                            />
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center justify-between gap-2">
                                <span className="font-semibold text-label-slate-800 truncate">{p.name}</span>
                                {isQuotaLocked ? (
                                  <span className="shrink-0 inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-full font-semibold bg-violet-50 text-label-violet-700 border border-violet-200/80">
                                    <Lock className="w-2.5 h-2.5" />
                                    <span>{t('cloud.vault_quota_locked_badge')}</span>
                                  </span>
                                ) : (
                                  <span
                                    className={`shrink-0 text-[10px] px-2 py-0.5 rounded-full font-medium ${
                                      status === 'new'
                                        ? 'bg-emerald-50 text-label-emerald-700 border border-emerald-200/70'
                                        : isCustom
                                        ? 'bg-amber-50 text-label-amber-700 border border-amber-200/70'
                                        : 'bg-panel border border-slate-200/80 text-label-slate-500'
                                    }`}
                                  >
                                    {status === 'new'
                                      ? t('cloud.diff_new')
                                      : isCustom
                                      ? t('cloud.diff_custom')
                                      : mode === 'vault'
                                      ? t('cloud.diff_existing_vault')
                                      : t('cloud.diff_existing')}
                                  </span>
                                )}
                              </div>
                              {p.base_url && (
                                <span className="block text-[11px] text-label-slate-400 font-mono truncate mt-0.5 select-text">
                                  {p.base_url}
                                </span>
                              )}
                            </div>
                          </div>
                        )
                      })
                    )}
                  </div>
                </>
              )}

              {preview.providers.length === 0 && !(preview.local_only_count ?? 0) && (
                mode === 'vault' ? (
                  <div className="py-5 px-3 text-center space-y-3.5">
                    <div className="mx-auto w-11 h-11 rounded-2xl bg-violet-50 border border-violet-100 flex items-center justify-center text-label-violet-600">
                      <KeyRound className="w-5 h-5" />
                    </div>
                    <div className="space-y-1.5 max-w-sm mx-auto">
                      <p className="text-sm font-semibold text-label-slate-800">{t('cloud.panel_vault_empty_title')}</p>
                      <p className="text-xs leading-relaxed text-label-slate-500">{t('cloud.panel_vault_empty_desc')}</p>
                    </div>
                    <div className="pt-1 flex items-center justify-center gap-2.5 flex-wrap">
                      <button
                        type="button"
                        onClick={() => handleOpenDashboard('empty_vault')}
                        className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-[0.99] text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                      >
                        <span>{t('cloud.panel_vault_empty_cta')}</span>
                        <ExternalLink className="w-3.5 h-3.5" />
                      </button>
                      <button
                        type="button"
                        onClick={() => void loadPreview(false)}
                        className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer"
                      >
                        <RefreshCw className="w-3.5 h-3.5" />
                        <span>{t('cloud.panel_vault_empty_refresh')}</span>
                      </button>
                    </div>
                  </div>
                ) : (
                  <p className="text-xs text-label-slate-400 text-center py-8">{msg('empty')}</p>
                )
              )}
            </>
          ) : null}
        </div>

        {isLoggedIn && !loading && !showUpgrade && preview && (
          <div className="px-5 py-3.5 border-t border-slate-100 bg-slate-50/60 flex items-center justify-end gap-2.5 shrink-0">
            <button
              type="button"
              disabled={submitting}
              onClick={onClose}
              className="px-3.5 py-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer disabled:opacity-50"
            >
              {isEmptyVault || (allUpToDate && selected.length === 0) ? msg('close') : t('cloud.cancel')}
            </button>
            {isEmptyVault ? null : showFooterUnlockCTA ? (
              <button
                type="button"
                onClick={() => void api.openExternal(pricingUrl)}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-[0.99] text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
              >
                <Sparkles className="w-3.5 h-3.5" />
                <span>{t('cloud.vault_quota_unlock_remaining_btn', { count: vaultLockedCount })}</span>
                <ExternalLink className="w-3.5 h-3.5" />
              </button>
            ) : (
              <button
                type="button"
                disabled={submitting || !preview.providers.length || !selected.length}
                onClick={() => void handleConfirmImport()}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-[0.99] text-white text-xs font-semibold shadow-xs transition-all cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
              >
                {submitting ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                ) : allUpToDate && selected.length === 0 ? (
                  <Check className="w-3.5 h-3.5" />
                ) : (
                  <Download className="w-3.5 h-3.5" />
                )}
                <span>
                  {allUpToDate && selected.length === 0
                    ? t('cloud.panel_up_to_date_btn')
                    : allUpToDate
                    ? `${t('cloud.panel_resync')} (${selected.length})`
                    : `${msg('confirm')} (${selected.length})`}
                </span>
              </button>
            )}
          </div>
        )}
      </div>
    </ModalSurface>
  )
}
