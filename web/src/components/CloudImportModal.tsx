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
import {
  api,
  CloudAccountState,
  CloudCatalogSyncMeta,
  CloudImportError,
  CloudResourcePreview,
  CloudResourcePreviewItem,
  CloudSession,
  CloudSyncResult,
} from '../api'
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

const MAX_COLLAPSED_MODEL_CHIPS = 4

function formatCatalogDate(version?: string): string {
  if (!version) return ''
  const m = version.match(/^(\d{4}-\d{2}-\d{2})/)
  return m ? m[1] : version
}

function isProviderFreeEligible(p: CloudResourcePreviewItem, freeSlugs?: string[]): boolean {
  if (typeof p.free_eligible === 'boolean') return p.free_eligible
  if (freeSlugs && freeSlugs.length > 0) {
    const normalized = new Set(freeSlugs.map((s) => s.trim().toLowerCase()))
    const slug = (p.slug || '').trim().toLowerCase()
    const id = (p.id || '').trim().toLowerCase().replace(/^curated:/, '')
    return (slug !== '' && normalized.has(slug)) || (id !== '' && normalized.has(id))
  }
  return false
}

function hasProviderCatalogDiff(p: CloudResourcePreviewItem): boolean {
  if (p.diff_status === 'custom') return false
  if (p.provider_deprecated) {
    return p.diff_status !== 'new'
  }
  return (
    !p.diff_status ||
    p.diff_status === 'new' ||
    (p.added_models?.length ?? 0) > 0 ||
    (p.deprecated_models?.length ?? 0) > 0
  )
}

function hasProviderModelDelta(p: CloudResourcePreviewItem): boolean {
  return (
    (p.added_models?.length ?? 0) > 0 ||
    (p.deprecated_models?.length ?? 0) > 0 ||
    Boolean(p.provider_deprecated)
  )
}

interface DiffChip {
  kind: 'added' | 'deprecated'
  model: string
}

function buildProviderDiffChips(p: CloudResourcePreviewItem, includeAllModelsAsAdded: boolean): DiffChip[] {
  const addedList =
    p.added_models && p.added_models.length > 0
      ? p.added_models
      : includeAllModelsAsAdded && p.models && p.models.length > 0 && !p.provider_deprecated
      ? p.models
      : []
  const deprecatedList = p.deprecated_models || []

  const chips: DiffChip[] = []
  for (const m of addedList) {
    chips.push({ kind: 'added', model: m })
  }
  for (const m of deprecatedList) {
    chips.push({ kind: 'deprecated', model: m })
  }
  return chips
}

function sliceCollapsedChips(chips: DiffChip[], limit: number): DiffChip[] {
  if (chips.length <= limit) return chips
  const added = chips.filter((c) => c.kind === 'added')
  const deprecated = chips.filter((c) => c.kind === 'deprecated')
  if (added.length > 0 && deprecated.length > 0) {
    const depTake = Math.min(deprecated.length, Math.max(1, Math.floor(limit / 2)))
    const addTake = Math.min(added.length, limit - depTake)
    const extraDep = Math.min(deprecated.length - depTake, limit - depTake - addTake)
    return [...added.slice(0, addTake), ...deprecated.slice(0, depTake + extraDep)]
  }
  return chips.slice(0, limit)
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
  const [onlyChanged, setOnlyChanged] = useState(false)
  const [showSyncedList, setShowSyncedList] = useState(false)
  const [showUpgrade, setShowUpgrade] = useState(false)
  const [upgradeReason, setUpgradeReason] = useState<'' | 'plus_provider_selected'>('')
  const [isRestoreMode, setIsRestoreMode] = useState(false)
  const [syncError, setSyncError] = useState<CloudImportError | null>(null)
  const [publicPlusHintName, setPublicPlusHintName] = useState('')
  const [expandedModelRows, setExpandedModelRows] = useState<Record<string, boolean>>({})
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

  const loadPublicCatalogPreview = async () => {
    const reqId = ++reqIdRef.current
    setLoading(true)
    setError('')
    setInfo('')
    setPreview(null)
    setSelected([])
    setSearchQuery('')
    setOnlyChanged(false)
    setShowSyncedList(false)
    setShowUpgrade(false)
    setUpgradeReason('')
    setIsRestoreMode(false)
    setSyncError(null)
    setPublicPlusHintName('')
    setExpandedModelRows({})

    try {
      const data = await api.cloudPreviewResources('catalog')
      if (reqId !== reqIdRef.current) return
      setPreview(data)
    } catch (e: any) {
      if (reqId !== reqIdRef.current) return
      setError(e?.message || msg('failed'))
    } finally {
      if (reqId === reqIdRef.current) setLoading(false)
    }
  }

  const loadPreview = async (forceRestore = false) => {
    const reqId = ++reqIdRef.current
    setLoading(true)
    setError('')
    setInfo('')
    setPreview(null)
    setSelected([])
    setSearchQuery('')
    setOnlyChanged(false)
    setShowSyncedList(false)
    setShowUpgrade(false)
    setUpgradeReason('')
    setIsRestoreMode(forceRestore)
    setSyncError(null)
    setPublicPlusHintName('')
    setExpandedModelRows({})

    try {
      const acc = await api.cloudAccount()
      if (reqId !== reqIdRef.current) return
      setLiveSession(acc.session)
      setAccount(acc.account_state)

      if (!acc.session?.logged_in) {
        if (mode === 'catalog') {
          const publicData = await api.cloudPreviewResources('catalog')
          if (reqId !== reqIdRef.current) return
          setPreview(publicData)
        }
        return
      }

      setPendingAuthUrl('')
      if (initialUpgrade && !acc.session.is_pro && !forceRestore) {
        setShowUpgrade(true)
        return
      }

      const data = await api.cloudPreviewResources(mode, forceRestore ? { restore: true } : undefined)
      if (reqId !== reqIdRef.current) return
      setPreview(data)

      const isProNow = !!acc.session.is_pro
      const claimedNow =
        !!data.catalog_claimed || !!acc.account_state?.catalog_claimed || !!acc.session?.catalog_claimed
      const slugsNow = data.free_catalog_slugs ?? acc.account_state?.free_catalog_slugs

      if (data.providers?.length) {
        if (mode === 'vault') {
          const newIDs = data.providers
            .filter((p) => !p.diff_status || p.diff_status === 'new')
            .map((p) => p.id)
          if (!isProNow) {
            const limit = data.vault_free_limit ?? acc.account_state?.vault_free_limit ?? 5
            const boundSet = new Set(data.vault_imported_ids || acc.account_state?.vault_imported_ids || [])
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
            setSelected(newIDs.slice(0, 100))
          }
        } else if (forceRestore) {
          const restoreIDs = data.providers
            .filter(
              (p) =>
                p.diff_status !== 'custom' &&
                !p.provider_deprecated &&
                (!p.diff_status || p.diff_status === 'new')
            )
            .map((p) => p.id)
          setSelected(restoreIDs)
        } else if (!isProNow && !claimedNow) {
          // Branch 1: Free user first sync -> pre-select ONLY free-eligible providers
          const freeIDs = data.providers
            .filter(
              (p) =>
                isProviderFreeEligible(p, slugsNow) &&
                p.diff_status !== 'custom' &&
                !p.provider_deprecated
            )
            .map((p) => p.id)
          setSelected(freeIDs)
        } else if (isProNow) {
          if (!claimedNow) {
            const initialIDs = data.providers
              .filter(
                (p) =>
                  p.diff_status !== 'custom' &&
                  !p.provider_deprecated &&
                  (!p.diff_status || p.diff_status === 'new')
              )
              .map((p) => p.id)
            setSelected(initialIDs)
          } else {
            const modelDeltaIDs = data.providers
              .filter(
                (p) =>
                  p.diff_status !== 'custom' &&
                  hasProviderModelDelta(p) &&
                  !(p.provider_deprecated && p.diff_status === 'new')
              )
              .map((p) => p.id)
            if (modelDeltaIDs.length > 0) {
              setSelected(modelDeltaIDs)
            } else {
              const changedIDs = data.providers.filter((p) => hasProviderCatalogDiff(p)).map((p) => p.id)
              if (changedIDs.length > 0) {
                setSelected(changedIDs)
              } else if (data.has_catalog_changes === true) {
                setSelected(data.providers.filter((p) => p.diff_status !== 'custom').map((p) => p.id))
              } else {
                setSelected([])
              }
            }
          }
        } else {
          setSelected([])
        }
      }
    } catch (e: any) {
      if (reqId !== reqIdRef.current) return
      const cloudErr = e as CloudImportError
      if (cloudErr?.code === 'pro_required') {
        setLiveSession((prev) => (prev ? { ...prev, is_pro: false } : prev))
        setSyncError(cloudErr)
        if (mode === 'catalog' && cloudErr.has_catalog_changes === false) {
          setShowUpgrade(false)
        } else if (mode === 'catalog' && cloudErr.reason === 'plus_provider_selected') {
          setUpgradeReason('plus_provider_selected')
          setShowUpgrade(true)
        } else if (
          mode === 'catalog' &&
          !forceRestore &&
          cloudErr.has_catalog_changes !== false &&
          (cloudErr.reason === 'catalog_update_requires_plus' ||
            cloudErr.has_catalog_changes === true ||
            cloudErr.can_free_sync === false)
        ) {
          setShowUpgrade(false)
        } else {
          setShowUpgrade(true)
        }
      } else {
        setError(cloudErr?.message || msg('failed'))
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
      setAccount(null)
      setPendingAuthUrl('')
      if (mode === 'catalog') {
        void loadPublicCatalogPreview()
      } else {
        setError('')
        setInfo('')
        setPreview(null)
        setSelected([])
        setSearchQuery('')
        setOnlyChanged(false)
        setShowSyncedList(false)
        setShowUpgrade(false)
        setUpgradeReason('')
        setIsRestoreMode(false)
        setSyncError(null)
        setPublicPlusHintName('')
        setExpandedModelRows({})
        setLoading(false)
      }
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

  const isLoggedIn = !!liveSession?.logged_in
  const isPro = !!liveSession?.is_pro

  const freeSlugs = useMemo(
    () => syncError?.free_catalog_slugs ?? preview?.free_catalog_slugs ?? account?.free_catalog_slugs,
    [syncError?.free_catalog_slugs, preview?.free_catalog_slugs, account?.free_catalog_slugs]
  )

  const hasUpdateBlockedError =
    Boolean(syncError) &&
    mode === 'catalog' &&
    !isRestoreMode &&
    syncError?.reason !== 'plus_provider_selected' &&
    syncError?.has_catalog_changes !== false &&
    (syncError?.reason === 'catalog_update_requires_plus' ||
      syncError?.has_catalog_changes === true ||
      syncError?.can_free_sync === false)

  const claimed =
    hasUpdateBlockedError ||
    !!preview?.catalog_claimed ||
    !!account?.catalog_claimed ||
    !!liveSession?.catalog_claimed

  const catalogDelta = useMemo(() => {
    const list = preview?.providers || []
    const derivedAddedProviders = list.filter(
      (p) => !p.provider_deprecated && (!p.diff_status || p.diff_status === 'new')
    ).length
    const derivedAddedModels = list.reduce((sum, p) => sum + (p.added_models?.length || 0), 0)
    const derivedDeprecatedModels = list.reduce((sum, p) => sum + (p.deprecated_models?.length || 0), 0)
    const derivedDeprecatedProviders = list.filter((p) => Boolean(p.provider_deprecated)).length

    // Go serializes 0 counts with omitempty, so once server diff metadata is present
    // treat omitted counts as 0 instead of falling back to local diff_status === 'new' counts.
    const serverDiffSource: CloudCatalogSyncMeta | null =
      typeof syncError?.has_catalog_changes === 'boolean'
        ? syncError
        : typeof preview?.has_catalog_changes === 'boolean'
        ? preview
        : typeof account?.has_catalog_changes === 'boolean'
        ? account
        : null

    const addedProviders = serverDiffSource
      ? serverDiffSource.added_providers_count ?? 0
      : syncError?.added_providers_count ??
        preview?.added_providers_count ??
        account?.added_providers_count ??
        derivedAddedProviders
    const addedModels = serverDiffSource
      ? serverDiffSource.added_models_count ?? 0
      : syncError?.added_models_count ??
        preview?.added_models_count ??
        account?.added_models_count ??
        derivedAddedModels
    const deprecatedModels = serverDiffSource
      ? serverDiffSource.deprecated_models_count ?? 0
      : syncError?.deprecated_models_count ??
        preview?.deprecated_models_count ??
        account?.deprecated_models_count ??
        derivedDeprecatedModels
    const deprecatedProviders = serverDiffSource
      ? serverDiffSource.deprecated_providers_count ?? 0
      : syncError?.deprecated_providers_count ??
        preview?.deprecated_providers_count ??
        account?.deprecated_providers_count ??
        derivedDeprecatedProviders

    return {
      addedProviders,
      addedModels,
      deprecatedModels,
      deprecatedProviders,
      hasAnyDelta:
        addedProviders > 0 || addedModels > 0 || deprecatedModels > 0 || deprecatedProviders > 0,
    }
  }, [preview, account, syncError])

  const freeProviderCount = useMemo(() => {
    const explicit =
      syncError?.free_provider_count ?? preview?.free_provider_count ?? account?.free_provider_count
    if (typeof explicit === 'number' && explicit > 0) return explicit
    const list = preview?.providers || []
    const derived = list.filter((p) => isProviderFreeEligible(p, freeSlugs)).length
    if (derived > 0) return derived
    if (freeSlugs?.length) return freeSlugs.length
    return 2
  }, [syncError?.free_provider_count, preview, account?.free_provider_count, freeSlugs])

  const plusProviderCount = useMemo(() => {
    const explicit =
      syncError?.plus_provider_count ?? preview?.plus_provider_count ?? account?.plus_provider_count
    if (typeof explicit === 'number' && explicit >= 0) return explicit
    const list = preview?.providers || []
    return list.filter((p) => !isProviderFreeEligible(p, freeSlugs)).length
  }, [syncError?.plus_provider_count, preview, account?.plus_provider_count, freeSlugs])

  const totalProviderCount = useMemo(() => {
    const explicit =
      syncError?.total_provider_count ?? preview?.total_provider_count ?? account?.total_provider_count
    if (typeof explicit === 'number' && explicit > 0) return explicit
    if (freeProviderCount + plusProviderCount > 0) return freeProviderCount + plusProviderCount
    return preview?.providers?.length ?? freeProviderCount
  }, [syncError?.total_provider_count, preview, account?.total_provider_count, freeProviderCount, plusProviderCount])

  const totalModelCount = useMemo(() => {
    const explicit =
      syncError?.total_model_count ?? preview?.total_model_count ?? account?.total_model_count
    if (typeof explicit === 'number' && explicit > 0) return explicit
    return (preview?.providers || []).reduce((sum, p) => sum + (p.model_count ?? p.models?.length ?? 0), 0)
  }, [syncError?.total_model_count, preview, account?.total_model_count])

  const hasCatalogChangesRaw =
    syncError?.has_catalog_changes ?? preview?.has_catalog_changes ?? account?.has_catalog_changes
  const hasCatalogChanges = hasUpdateBlockedError
    ? true
    : typeof hasCatalogChangesRaw === 'boolean'
    ? hasCatalogChangesRaw
    : claimed
    ? catalogDelta.hasAnyDelta
    : (preview?.providers?.length ?? 0) > 0

  const isFreeVaultQuotaActive = isLoggedIn && mode === 'vault' && !isPro
  const vaultFreeLimit = isFreeVaultQuotaActive
    ? syncError?.vault_free_limit ?? preview?.vault_free_limit ?? account?.vault_free_limit ?? 5
    : 0
  const vaultBoundSet = useMemo(
    () => new Set(syncError?.vault_imported_ids || preview?.vault_imported_ids || account?.vault_imported_ids || []),
    [syncError?.vault_imported_ids, preview?.vault_imported_ids, account?.vault_imported_ids]
  )
  const vaultUsedSlots = isFreeVaultQuotaActive ? vaultBoundSet.size : 0
  const vaultRemainingNewSlots = isFreeVaultQuotaActive ? Math.max(0, vaultFreeLimit - vaultUsedSlots) : 100
  const selectedNewVaultCount = isFreeVaultQuotaActive
    ? selected.filter((id) => !vaultBoundSet.has(id)).length
    : 0

  const isUnauthPublicCatalog = !isLoggedIn && mode === 'catalog' && preview !== null && preview.providers.length > 0

  // Finalized 4-branch logged-in Catalog state machine (mutually exclusive & exhaustive when isLoggedIn && mode==='catalog' && !isRestoreMode && !showUpgrade)
  const isCatalogFreeFirstClaim =
    isLoggedIn && mode === 'catalog' && !isRestoreMode && !showUpgrade && !isPro && !claimed
  const isCatalogZeroChanges =
    isLoggedIn && mode === 'catalog' && !isRestoreMode && !showUpgrade && !isPro && claimed && hasCatalogChanges === false
  const isCatalogFreeUpdateBlocked =
    isLoggedIn && mode === 'catalog' && !isRestoreMode && !showUpgrade && !isPro && claimed && hasCatalogChanges === true
  const isCatalogProSync =
    isLoggedIn && mode === 'catalog' && !isRestoreMode && !showUpgrade && isPro

  const diffStats = useMemo(() => {
    const list = preview?.providers || []
    let newCount = 0
    let updatedCount = 0
    let existingCount = 0
    let customCount = 0
    let plusLockedCount = 0
    for (const p of list) {
      if (isCatalogFreeFirstClaim && !isProviderFreeEligible(p, freeSlugs)) {
        plusLockedCount++
        continue
      }
      if (p.diff_status === 'custom') {
        customCount++
      } else if (p.provider_deprecated) {
        if (p.diff_status !== 'new') {
          updatedCount++
        } else {
          existingCount++
        }
      } else if (p.diff_status === 'existing') {
        if (mode === 'catalog' && !isRestoreMode && hasProviderModelDelta(p)) {
          updatedCount++
        } else {
          existingCount++
        }
      } else {
        newCount++
      }
    }
    return { newCount, updatedCount, existingCount, customCount, plusLockedCount, total: list.length }
  }, [preview, mode, isRestoreMode, isCatalogFreeFirstClaim, freeSlugs])

  // In Branch 2 (free claimed, zero changes), count ONLY free-eligible channels missing locally
  const freeLocallyRemovedCount = useMemo(() => {
    if (mode !== 'catalog' || !preview?.providers?.length) return 0
    return preview.providers.filter(
      (p) =>
        isProviderFreeEligible(p, freeSlugs) &&
        !p.provider_deprecated &&
        (!p.diff_status || p.diff_status === 'new')
    ).length
  }, [mode, preview, freeSlugs])

  const sortedProviders = useMemo(() => {
    const list = preview?.providers || []
    if (isUnauthPublicCatalog || isCatalogFreeFirstClaim) {
      // Keep free_eligible providers pinned to top, preserving server model-count ordering within each group
      const freeItems = list.filter((p) => isProviderFreeEligible(p, freeSlugs))
      const plusItems = list.filter((p) => !isProviderFreeEligible(p, freeSlugs))
      return [...freeItems, ...plusItems]
    }
    const rank = (p: CloudResourcePreviewItem) => {
      if (p.diff_status === 'custom') return 3
      if (!p.diff_status || p.diff_status === 'new') return p.provider_deprecated ? 1 : 0
      if (mode === 'catalog' && !isRestoreMode && hasProviderModelDelta(p)) return 1
      return 2
    }
    return [...list].sort((a, b) => rank(a) - rank(b))
  }, [preview, mode, isRestoreMode, isUnauthPublicCatalog, isCatalogFreeFirstClaim, freeSlugs])

  const filteredProviders = useMemo(() => {
    const q = searchQuery.trim().toLowerCase()
    return sortedProviders.filter((p) => {
      if (onlyChanged && !isUnauthPublicCatalog && !isCatalogFreeFirstClaim) {
        if (mode === 'catalog' && !isRestoreMode) {
          if (!hasProviderCatalogDiff(p)) return false
        } else if (p.diff_status && p.diff_status !== 'new') {
          return false
        }
      }
      if (!q) return true
      if (
        p.name.toLowerCase().includes(q) ||
        (p.slug || '').toLowerCase().includes(q) ||
        (p.base_url || '').toLowerCase().includes(q) ||
        p.id.toLowerCase().includes(q)
      ) {
        return true
      }
      if (mode === 'catalog') {
        const modelPools = [p.added_models, p.deprecated_models, p.models]
        return modelPools.some((arr) => arr?.some((m) => m.toLowerCase().includes(q)))
      }
      return false
    })
  }, [sortedProviders, searchQuery, onlyChanged, mode, isRestoreMode, isUnauthPublicCatalog, isCatalogFreeFirstClaim])

  // Branch 4: show ONLY free-eligible providers with actual model/provider deltas
  const affectedUpdateProviders = useMemo(() => {
    if (mode !== 'catalog') return []
    return sortedProviders.filter(
      (p) =>
        p.diff_status !== 'custom' &&
        isProviderFreeEligible(p, freeSlugs) &&
        hasProviderModelDelta(p) &&
        !(p.provider_deprecated && p.diff_status === 'new')
    )
  }, [sortedProviders, mode, freeSlugs])

  const selectableIds = useMemo(() => {
    const eligible = sortedProviders.filter((p) => {
      if (p.diff_status === 'custom') return false
      if (p.provider_deprecated && p.diff_status === 'new') return false
      if (isCatalogFreeFirstClaim && !isProviderFreeEligible(p, freeSlugs)) return false
      return true
    })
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
  }, [sortedProviders, mode, isCatalogFreeFirstClaim, freeSlugs, isFreeVaultQuotaActive, vaultBoundSet, vaultRemainingNewSlots])

  if (!open) return null

  const buildImportSuccessMessage = (res: CloudSyncResult): string => {
    if (mode !== 'catalog') {
      return msg('imported')
    }
    if (res.not_modified) {
      return t('cloud.toast_catalog_up_to_date')
    }
    const parts: string[] = []
    if ((res.added_count ?? 0) > 0) {
      parts.push(t('cloud.toast_part_added_providers', { count: res.added_count }))
    }
    if ((res.added_models_count ?? 0) > 0) {
      parts.push(t('cloud.toast_part_added_models', { count: res.added_models_count }))
    }
    if ((res.deprecated_models_count ?? 0) > 0) {
      parts.push(t('cloud.toast_part_deprecated_models', { count: res.deprecated_models_count }))
    }
    if ((res.deprecated_providers_count ?? 0) > 0) {
      parts.push(t('cloud.toast_part_deprecated_providers', { count: res.deprecated_providers_count }))
    }
    if (parts.length > 0) {
      return t('cloud.toast_catalog_synced_summary', { summary: parts.join(t('cloud.toast_part_sep')) })
    }
    return isRestoreMode ? t('cloud.toast_catalog_restored') : msg('imported')
  }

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
      const importMode: 'claim' | 'update' | 'restore' | '' =
        mode === 'vault'
          ? ''
          : isRestoreMode
          ? 'restore'
          : isPro
          ? 'update'
          : claimed
          ? 'update'
          : 'claim'

      const res = await api.cloudImportResources(mode, importMode, selected)
      await onSessionChanged()
      await onImported(buildImportSuccessMessage(res))
      onClose()
    } catch (e: any) {
      const cloudErr = e as CloudImportError
      if (cloudErr?.code === 'pro_required') {
        setLiveSession((prev) => (prev ? { ...prev, is_pro: false } : prev))
        setSyncError(cloudErr)
        if (mode === 'vault') {
          setShowUpgrade(true)
        } else if (cloudErr.has_catalog_changes === false) {
          setShowUpgrade(false)
        } else if (cloudErr.reason === 'plus_provider_selected') {
          setUpgradeReason('plus_provider_selected')
          setShowUpgrade(true)
        } else if (
          !isRestoreMode &&
          (cloudErr.reason === 'catalog_update_requires_plus' ||
            cloudErr.has_catalog_changes === true ||
            cloudErr.can_free_sync === false)
        ) {
          setShowUpgrade(false)
        } else {
          setShowUpgrade(true)
        }
      } else {
        setError(cloudErr?.message || msg('failed'))
      }
    } finally {
      setSubmitting(false)
    }
  }

  const toggleExpandModels = (providerId: string, e: React.MouseEvent) => {
    e.stopPropagation()
    setExpandedModelRows((prev) => ({ ...prev, [providerId]: !prev[providerId] }))
  }

  const renderModelDiffChips = (p: CloudResourcePreviewItem, includeAllModelsAsAdded: boolean) => {
    const chips = buildProviderDiffChips(p, includeAllModelsAsAdded)
    if (chips.length === 0 && !p.provider_deprecated) return null

    const expanded = Boolean(expandedModelRows[p.id])
    const visibleChips = expanded ? chips : sliceCollapsedChips(chips, MAX_COLLAPSED_MODEL_CHIPS)
    const hiddenCount = Math.max(0, chips.length - visibleChips.length)

    return (
      <div className="mt-1.5 space-y-1">
        {p.provider_deprecated && (
          <p className="text-[11px] text-label-amber-700 leading-snug">
            {t('cloud.diff_provider_deprecated_hint')}
          </p>
        )}
        {visibleChips.length > 0 && (
          <div className="flex flex-wrap items-center gap-1">
            {visibleChips.map((chip) =>
              chip.kind === 'added' ? (
                <span
                  key={`add-${chip.model}`}
                  title={`+ ${chip.model}`}
                  className="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-md text-[10px] font-mono bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 max-w-[210px]"
                >
                  <span className="shrink-0 font-bold">+</span>
                  <span className="truncate">{chip.model}</span>
                </span>
              ) : (
                <span
                  key={`dep-${chip.model}`}
                  title={`${chip.model} — ${t('cloud.diff_model_deprecated_tip')}`}
                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md text-[10px] bg-amber-50/80 text-label-amber-800 border border-amber-200/70 max-w-[250px]"
                >
                  <span className="font-mono line-through opacity-85 truncate">{chip.model}</span>
                  <span className="shrink-0 text-[9px] font-medium opacity-80">
                    {t('cloud.diff_model_deprecated_short')}
                  </span>
                </span>
              )
            )}
            {hiddenCount > 0 && (
              <button
                type="button"
                onClick={(e) => toggleExpandModels(p.id, e)}
                className="inline-flex items-center px-1.5 py-0.5 rounded-md text-[10px] font-semibold bg-slate-100 hover:bg-slate-200/80 text-label-slate-600 transition-colors cursor-pointer"
              >
                {t('cloud.diff_chips_more', { count: hiddenCount })}
              </button>
            )}
            {expanded && chips.length > MAX_COLLAPSED_MODEL_CHIPS && (
              <button
                type="button"
                onClick={(e) => toggleExpandModels(p.id, e)}
                className="inline-flex items-center px-1.5 py-0.5 rounded-md text-[10px] font-semibold bg-slate-100 hover:bg-slate-200/80 text-label-slate-600 transition-colors cursor-pointer"
              >
                {t('cloud.diff_chips_less')}
              </button>
            )}
          </div>
        )}
      </div>
    )
  }

  const renderDeltaBadges = (forPlusGate = false) => {
    const badges: React.ReactNode[] = []
    if (catalogDelta.addedProviders > 0) {
      badges.push(
        <span
          key="added-prov"
          className="inline-flex items-center px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-emerald-50 text-label-emerald-700 border border-emerald-200/80"
        >
          {t('cloud.delta_added_providers', { count: catalogDelta.addedProviders })}
        </span>
      )
    }
    if (catalogDelta.addedModels > 0) {
      badges.push(
        <span
          key="added-models"
          className="inline-flex items-center px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-emerald-50 text-label-emerald-700 border border-emerald-200/80"
        >
          {t('cloud.delta_added_models', { count: catalogDelta.addedModels })}
        </span>
      )
    }
    if (catalogDelta.deprecatedModels > 0) {
      badges.push(
        <span
          key="dep-models"
          className="inline-flex items-center px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-amber-50 text-label-amber-800 border border-amber-200/80"
        >
          {forPlusGate
            ? t('cloud.delta_deprecated_models_future', { count: catalogDelta.deprecatedModels })
            : t('cloud.delta_deprecated_models', { count: catalogDelta.deprecatedModels })}
        </span>
      )
    }
    if (catalogDelta.deprecatedProviders > 0) {
      badges.push(
        <span
          key="dep-prov"
          className="inline-flex items-center px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-amber-50 text-label-amber-800 border border-amber-200/80"
        >
          {forPlusGate
            ? t('cloud.delta_deprecated_providers_future', { count: catalogDelta.deprecatedProviders })
            : t('cloud.delta_deprecated_providers', { count: catalogDelta.deprecatedProviders })}
        </span>
      )
    }
    if (badges.length === 0) return null
    return <div className="flex items-center gap-1.5 flex-wrap">{badges}</div>
  }

  const maxSelect = selectableIds.length
  const allSelected = maxSelect > 0 && selectableIds.every((id) => selected.includes(id))
  const allUpToDate =
    mode === 'vault'
      ? diffStats.total > 0 && diffStats.newCount === 0
      : isRestoreMode
      ? diffStats.total > 0 && diffStats.newCount === 0
      : isCatalogProSync && claimed && hasCatalogChanges === false && diffStats.newCount === 0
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
  const effectiveVersion =
    syncError?.catalog_version || preview?.catalog_version || account?.catalog_version

  const handleOpenDashboard = (campaign: 'empty_vault' | 'manage_vault' = 'empty_vault') => {
    openedDashboardRef.current = true
    void api.openExternal(`https://freellm.net/dashboard?utm_source=lapwing&utm_campaign=${campaign}`)
  }

  const title = !isLoggedIn
    ? mode === 'catalog' && preview
      ? t('cloud.public_preview_title')
      : msg('connect')
    : showUpgrade
    ? msg('plus')
    : mode === 'vault'
    ? msg('vault')
    : isRestoreMode
    ? t('cloud.panel_restore_snapshot')
    : isCatalogZeroChanges
    ? t('cloud.panel_up_to_date_title')
    : isCatalogFreeUpdateBlocked
    ? t('cloud.update_gate_modal_title')
    : isCatalogFreeFirstClaim
    ? msg('claim')
    : msg('update')

  const HeaderIcon =
    mode === 'vault'
      ? KeyRound
      : showUpgrade
      ? Sparkles
      : isRestoreMode
      ? RefreshCw
      : isCatalogZeroChanges
      ? CheckCircle2
      : Cloud

  const headerIconClass = isCatalogZeroChanges
    ? 'bg-emerald-50 border-emerald-100 text-label-emerald-600'
    : 'bg-violet-50 border-violet-100 text-label-violet-600'

  const changedProviderCount = diffStats.newCount + diffStats.updatedCount
  const unchangedOrCustomCount = diffStats.existingCount + diffStats.customCount

  return (
    <ModalSurface label={title} onDismiss={() => { if (!submitting) onClose() }}>
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-[calc(100vw-2rem)] max-w-xl rounded-2xl bg-panel border border-slate-200/90 shadow-2xl overflow-hidden flex flex-col max-h-[85vh] animate-in zoom-in-95 duration-150"
      >
        <div className="px-5 py-4 border-b border-slate-100 flex items-center gap-3 shrink-0">
          <div className={`w-9 h-9 rounded-xl border flex items-center justify-center shrink-0 ${headerIconClass}`}>
            <HeaderIcon className="w-4 h-4" />
          </div>
          <div className="min-w-0 flex-1">
            <h2 className="text-sm font-bold text-label-slate-900 truncate">{title}</h2>
            {isLoggedIn && !showUpgrade ? (
              <p className="text-[11px] text-label-slate-400 truncate mt-0.5">
                {liveSession?.email || liveSession?.name}
                {effectiveVersion ? ` · ${msg('directory_date')} ${formatCatalogDate(effectiveVersion)}` : ''}
              </p>
            ) : !isLoggedIn && isUnauthPublicCatalog && effectiveVersion ? (
              <p className="text-[11px] text-label-slate-400 truncate mt-0.5">
                {msg('directory_date')} {formatCatalogDate(effectiveVersion)}
              </p>
            ) : null}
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
              <span className="break-words flex-1">{error}</span>
              {!isLoggedIn && mode === 'catalog' && (
                <button
                  type="button"
                  onClick={() => void loadPublicCatalogPreview()}
                  className="shrink-0 inline-flex items-center gap-1 font-semibold text-label-rose-700 hover:underline cursor-pointer"
                >
                  <RefreshCw className="w-3 h-3" />
                  <span>{t('cloud.public_preview_retry')}</span>
                </button>
              )}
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

          {loading ? (
            <div className="py-12 flex flex-col items-center justify-center gap-2.5 text-label-slate-400">
              <Loader2 className="w-5 h-5 animate-spin text-label-violet-600" />
              <span className="text-xs">{t('common.loading')}</span>
            </div>
          ) : !isLoggedIn ? (
            isUnauthPublicCatalog && preview ? (
              /* Unauthenticated Public Catalog Preview (all curated providers: 2 Free + 17 Plus) */
              <div className="space-y-3.5">
                <div className="space-y-2">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-emerald-50 text-label-emerald-700 border border-emerald-200/80">
                      {t('cloud.public_badge_free_summary', { count: freeProviderCount })}
                    </span>
                    {plusProviderCount > 0 && (
                      <span className="inline-flex items-center gap-1 px-2.5 py-0.5 rounded-full text-[11px] font-semibold bg-violet-50 text-label-violet-700 border border-violet-200/80">
                        <Lock className="w-2.5 h-2.5" />
                        <span>{t('cloud.public_badge_plus_summary', { count: plusProviderCount })}</span>
                      </span>
                    )}
                    {totalModelCount > 0 && (
                      <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-[11px] font-medium bg-slate-100 text-label-slate-600">
                        {t('cloud.public_badge_models_summary', { count: totalModelCount })}
                      </span>
                    )}
                  </div>
                  <p className="text-xs leading-relaxed text-label-slate-500">
                    {t('cloud.public_preview_desc', {
                      freeCount: freeProviderCount,
                      totalCount: totalProviderCount,
                    })}
                  </p>
                </div>

                {publicPlusHintName && (
                  <div className="rounded-xl border border-violet-200/80 bg-violet-50/60 px-3.5 py-2.5 flex items-center justify-between gap-3 flex-wrap">
                    <p className="text-xs text-label-slate-700 leading-relaxed flex-1 min-w-[200px]">
                      {t('cloud.public_plus_row_hint', {
                        name: publicPlusHintName,
                        totalCount: totalProviderCount,
                      })}
                    </p>
                    <button
                      type="button"
                      onClick={() => void api.openExternal(pricingUrl)}
                      className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-semibold transition-colors cursor-pointer shrink-0"
                    >
                      <span>{t('cloud.public_unlock_all_cta', { totalCount: totalProviderCount })}</span>
                      <ExternalLink className="w-3 h-3" />
                    </button>
                  </div>
                )}

                {pendingAuthUrl && (
                  <CloudLoginFallback authUrl={pendingAuthUrl} onNotify={onNotify} />
                )}

                {preview.providers.length > 5 && (
                  <div className="relative">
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

                <div className="max-h-[290px] overflow-y-auto space-y-1.5 pr-0.5">
                  {filteredProviders.length === 0 ? (
                    <p className="text-xs text-label-slate-400 text-center py-8">{msg('empty')}</p>
                  ) : (
                    filteredProviders.map((p) => {
                      const isFreeItem = isProviderFreeEligible(p, freeSlugs)
                      const modelCount = p.model_count ?? p.models?.length ?? 0
                      return (
                        <div
                          key={p.id}
                          onClick={() => {
                            if (!isFreeItem) {
                              setPublicPlusHintName(p.name)
                            }
                          }}
                          className={`flex justify-between gap-3 p-2.5 rounded-xl border text-xs transition-colors ${
                            isFreeItem
                              ? 'items-start border-emerald-200/80 bg-emerald-50/35'
                              : 'items-center border-slate-200/70 bg-slate-50/50 hover:border-violet-200 cursor-pointer'
                          }`}
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <span className="font-semibold text-label-slate-800 truncate">{p.name}</span>
                              {modelCount > 0 && (
                                <span className="text-[10px] text-label-slate-400 shrink-0">
                                  {modelCount} {msg('models')}
                                </span>
                              )}
                            </div>
                            {isFreeItem && p.base_url && (
                              <span className="block text-[11px] text-label-slate-400 font-mono truncate mt-0.5 select-text">
                                {p.base_url}
                              </span>
                            )}
                          </div>
                          {isFreeItem ? (
                            <span className="shrink-0 inline-flex items-center text-[10px] px-2 py-0.5 rounded-full font-semibold bg-emerald-50 text-label-emerald-700 border border-emerald-200/80">
                              {t('cloud.tier_badge_free')}
                            </span>
                          ) : (
                            <span className="shrink-0 inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-full font-semibold bg-violet-50 text-label-violet-700 border border-violet-200/80">
                              <Lock className="w-2.5 h-2.5" />
                              <span>{t('cloud.tier_badge_plus')}</span>
                            </span>
                          )}
                        </div>
                      )
                    })
                  )}
                </div>
              </div>
            ) : (
              /* Fallback login view (Vault unauthenticated, or offline public catalog fallback) */
              <div className="py-3 text-center space-y-4">
                <div className="mx-auto w-12 h-12 rounded-2xl bg-violet-50 border border-violet-100 flex items-center justify-center text-label-violet-600">
                  {mode === 'vault' ? <KeyRound className="w-6 h-6" /> : <Cloud className="w-6 h-6" />}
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
            )
          ) : showUpgrade ? (
            <div className="space-y-4">
              <div className="rounded-xl bg-violet-50/60 border border-violet-100 p-4 space-y-2">
                <p className="text-xs leading-relaxed text-label-slate-700">
                  {mode === 'vault'
                    ? t('cloud.panel_vault_plus_detail', {
                        limit: syncError?.vault_free_limit ?? preview?.vault_free_limit ?? account?.vault_free_limit ?? 5,
                      })
                    : upgradeReason === 'plus_provider_selected'
                    ? t('cloud.plus_provider_unlock_detail', {
                        freeCount: freeProviderCount,
                        plusCount: plusProviderCount,
                        totalCount: totalProviderCount,
                      })
                    : t('cloud.panel_plus_detail', {
                        limit: account?.vault_free_limit ?? preview?.vault_free_limit ?? 5,
                        totalCount: totalProviderCount,
                      })}
                </p>
                <p className="text-[11px] leading-relaxed text-label-slate-500">{msg('keep_local')}</p>
              </div>
              <div className="flex items-center justify-between gap-3 pt-1">
                {preview && !initialUpgrade ? (
                  <button
                    type="button"
                    onClick={() => {
                      setShowUpgrade(false)
                      setUpgradeReason('')
                    }}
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
          ) : isCatalogZeroChanges ? (
            /* Branch 2: Free user claimed + ZERO changes -> Calm honest "Up to date" view, ZERO Plus paywall */
            <div className="space-y-3.5">
              <div className="rounded-xl border border-emerald-200/80 bg-emerald-50/70 p-4 space-y-2">
                <div className="flex items-center gap-2 text-label-emerald-800">
                  <CheckCircle2 className="w-4 h-4 text-label-emerald-600 shrink-0" />
                  <span className="text-xs font-bold">{t('cloud.panel_up_to_date_title')}</span>
                </div>
                <p className="text-xs leading-relaxed text-label-emerald-800/90">
                  {t('cloud.catalog_zero_changes_desc')}
                </p>
              </div>

              {freeLocallyRemovedCount > 0 && (
                <div className="flex items-start gap-2 rounded-xl border border-slate-200/80 bg-slate-50/80 px-3.5 py-2.5 text-xs text-label-slate-600">
                  <AlertCircle className="w-4 h-4 shrink-0 mt-0.5 text-label-slate-400" />
                  <span>{t('cloud.catalog_local_removed_hint', { count: freeLocallyRemovedCount })}</span>
                </div>
              )}

              {plusProviderCount > 0 && (
                <p className="text-[11px] leading-relaxed text-label-slate-400 px-0.5">
                  {t('cloud.zero_changes_plus_note', { plusCount: plusProviderCount })}
                </p>
              )}
            </div>
          ) : isCatalogFreeUpdateBlocked ? (
            /* Branch 4: Free user claimed + REAL changes on free providers -> Lead with concrete model delta FIRST */
            <div className="space-y-4">
              <div className="rounded-xl border border-slate-200/80 bg-slate-50/70 p-4 space-y-3">
                <div className="flex items-center justify-between gap-2 flex-wrap">
                  <span className="text-xs font-bold text-label-slate-800">
                    {t('cloud.update_gate_changes_title')}
                  </span>
                  {effectiveVersion && (
                    <span className="text-[11px] text-label-slate-400 font-mono">
                      {formatCatalogDate(effectiveVersion)}
                    </span>
                  )}
                </div>

                {renderDeltaBadges(true)}

                {affectedUpdateProviders.length > 0 && (
                  <div className="max-h-[180px] overflow-y-auto space-y-1.5 pr-0.5 pt-0.5">
                    {affectedUpdateProviders.map((p) => {
                      const status = p.diff_status || 'new'
                      return (
                        <div
                          key={p.id}
                          className="rounded-xl border border-slate-200/70 bg-panel px-3 py-2 text-xs"
                        >
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <span className="font-semibold text-label-slate-800 truncate">{p.name}</span>
                              {!p.provider_deprecated && (p.model_count ?? p.models?.length ?? 0) > 0 && (
                                <span className="text-[10px] text-label-slate-400 shrink-0">
                                  {p.model_count ?? p.models?.length} {msg('models')}
                                </span>
                              )}
                            </div>
                            <span
                              className={`shrink-0 text-[10px] px-2 py-0.5 rounded-full font-medium ${
                                p.provider_deprecated
                                  ? 'bg-amber-50 text-label-amber-800 border border-amber-200/70'
                                  : status === 'new'
                                  ? 'bg-emerald-50 text-label-emerald-700 border border-emerald-200/70'
                                  : 'bg-sky-50 text-label-sky-700 border border-sky-200/70'
                              }`}
                            >
                              {p.provider_deprecated
                                ? t('cloud.diff_provider_deprecated_badge')
                                : status === 'new'
                                ? t('cloud.diff_new')
                                : t('cloud.diff_models_updated')}
                            </span>
                          </div>
                          {renderModelDiffChips(p, status === 'new')}
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>

              <div className="rounded-xl border border-violet-200/70 bg-violet-50/50 p-3.5 space-y-2">
                <div className="flex items-start gap-2">
                  <Sparkles className="w-4 h-4 text-label-violet-600 shrink-0 mt-0.5" />
                  <div className="space-y-1.5">
                    <p className="text-xs leading-relaxed text-label-slate-700">
                      {t('cloud.update_gate_notice_desc', {
                        freeCount: freeProviderCount,
                        totalCount: totalProviderCount,
                      })}
                    </p>
                    <p className="text-[11px] leading-relaxed text-label-slate-500">{msg('keep_local')}</p>
                  </div>
                </div>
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
                      {mode === 'vault'
                        ? t('cloud.panel_vault_up_to_date_title')
                        : isRestoreMode
                        ? t('cloud.panel_restore_all_present_title')
                        : t('cloud.panel_up_to_date_title')}
                    </span>
                  </div>
                  <p className="text-xs leading-relaxed text-label-emerald-800/90">
                    {mode === 'vault'
                      ? t('cloud.panel_vault_up_to_date_desc', { count: diffStats.total })
                      : isRestoreMode
                      ? t('cloud.panel_restore_all_present_desc', { count: diffStats.total })
                      : t('cloud.catalog_zero_changes_desc')}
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
                      {isFreeVaultQuotaActive ? t('cloud.panel_select_keys_free') : msg('select_keys')}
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
                ) : isRestoreMode ? (
                  <p className="text-xs leading-relaxed text-label-slate-500">
                    {t('cloud.panel_restore_snapshot_hint')}
                  </p>
                ) : isCatalogFreeFirstClaim ? (
                  <div className="space-y-2.5">
                    <p className="text-xs leading-relaxed text-label-slate-500">
                      {t('cloud.panel_once_hint', { freeCount: freeProviderCount })}
                    </p>
                    {plusProviderCount > 0 && (
                      <div className="rounded-xl border border-violet-200/80 bg-violet-50/55 px-3.5 py-2.5 flex items-center justify-between gap-3 flex-wrap">
                        <p className="text-[11px] text-label-slate-600 leading-relaxed flex-1 min-w-[180px]">
                          {t('cloud.free_claim_plus_banner', {
                            freeCount: freeProviderCount,
                            plusCount: plusProviderCount,
                          })}
                        </p>
                        <button
                          type="button"
                          onClick={() => void api.openExternal(pricingUrl)}
                          className="inline-flex items-center gap-1 px-3 py-1.5 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-[11px] font-semibold transition-colors cursor-pointer shrink-0"
                        >
                          <span>{t('cloud.unlock_more_providers_btn', { count: plusProviderCount })}</span>
                          <ExternalLink className="w-3 h-3" />
                        </button>
                      </div>
                    )}
                  </div>
                ) : (
                  <div className="space-y-2.5">
                    {catalogDelta.hasAnyDelta && <div>{renderDeltaBadges(false)}</div>}
                    <p className="text-xs leading-relaxed text-label-slate-500">{msg('catalog_hint')}</p>
                  </div>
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
                      {isCatalogFreeFirstClaim ? (
                        <>
                          <span className="px-2 py-0.5 rounded-full bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 font-medium">
                            {t('cloud.public_badge_free_summary', { count: freeProviderCount })}
                          </span>
                          {diffStats.plusLockedCount > 0 && (
                            <span className="px-2 py-0.5 rounded-full bg-violet-50 text-label-violet-700 border border-violet-200/70 font-medium">
                              {t('cloud.public_badge_plus_summary', { count: diffStats.plusLockedCount })}
                            </span>
                          )}
                          {diffStats.customCount > 0 && (
                            <span className="px-2 py-0.5 rounded-full bg-amber-50 text-label-amber-700 border border-amber-200/70 font-medium">
                              {t('cloud.diff_summary_custom', { count: diffStats.customCount })}
                            </span>
                          )}
                        </>
                      ) : (
                        <>
                          {diffStats.newCount > 0 && (
                            <span className="px-2 py-0.5 rounded-full bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 font-medium">
                              {t('cloud.diff_summary_new', { count: diffStats.newCount })}
                            </span>
                          )}
                          {diffStats.updatedCount > 0 && (
                            <span className="px-2 py-0.5 rounded-full bg-sky-50 text-label-sky-700 border border-sky-200/70 font-medium">
                              {t('cloud.diff_summary_updated', { count: diffStats.updatedCount })}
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
                        </>
                      )}
                    </div>
                    {!isCatalogFreeFirstClaim && changedProviderCount > 0 && unchangedOrCustomCount > 0 && (
                      <button
                        type="button"
                        onClick={() => setOnlyChanged((v) => !v)}
                        className="text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-700 cursor-pointer"
                      >
                        {onlyChanged
                          ? t('cloud.diff_show_all')
                          : diffStats.updatedCount > 0
                          ? t('cloud.diff_only_changed')
                          : t('cloud.diff_only_new')}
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
                          onClick={() => setSelected(allSelected ? [] : selectableIds)}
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
                        const isFreeItem = isProviderFreeEligible(p, freeSlugs)
                        const isPlusLockedProvider = isCatalogFreeFirstClaim && !isFreeItem
                        const isModelUpdated =
                          mode === 'catalog' &&
                          !isRestoreMode &&
                          !isCustom &&
                          !isPlusLockedProvider &&
                          hasProviderModelDelta(p)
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
                          isPlusLockedProvider ||
                          (mode === 'vault' && !checked && selected.length >= 100)
                        const modelCount = p.model_count ?? p.models?.length ?? 0

                        return (
                          <div
                            key={p.id}
                            title={
                              isCustom && p.local_base_url
                                ? t('cloud.diff_custom_tip', { url: p.local_base_url })
                                : isQuotaLocked
                                ? t('cloud.vault_quota_locked_tip', { limit: vaultFreeLimit })
                                : isPlusLockedProvider
                                ? t('cloud.plus_provider_locked_tip')
                                : undefined
                            }
                            onClick={() => {
                              if (isQuotaLocked) {
                                setShowUpgrade(true)
                                return
                              }
                              if (isPlusLockedProvider) {
                                setUpgradeReason('plus_provider_selected')
                                setShowUpgrade(true)
                                return
                              }
                              if (disabledCheck) return
                              setSelected(checked ? selected.filter((id) => id !== p.id) : [...selected, p.id])
                            }}
                            className={`flex gap-2.5 p-2.5 rounded-xl border text-xs transition-colors ${
                              isPlusLockedProvider ? 'items-center' : 'items-start'
                            } ${
                              isCustom
                                ? 'border-amber-200/70 bg-amber-50/40 opacity-80 cursor-not-allowed'
                                : isQuotaLocked
                                ? 'border-slate-200/70 bg-slate-50/50 opacity-75 hover:border-violet-200 cursor-pointer'
                                : isPlusLockedProvider
                                ? 'border-slate-200/70 bg-slate-50/50 opacity-85 hover:border-violet-200 cursor-pointer'
                                : checked
                                ? 'border-violet-200 bg-violet-50/50 cursor-pointer'
                                : status === 'existing' && !isModelUpdated
                                ? 'border-slate-100 bg-slate-50/40 hover:border-slate-200 opacity-80 cursor-pointer'
                                : 'border-slate-100 bg-slate-50/60 hover:border-slate-200 cursor-pointer'
                            }`}
                          >
                            {!isPlusLockedProvider && (
                              <Checkbox
                                disabled={disabledCheck}
                                checked={checked}
                                onChange={(next) => {
                                  if (disabledCheck) return
                                  setSelected(next ? [...selected, p.id] : selected.filter((id) => id !== p.id))
                                }}
                                className="mt-0.5"
                              />
                            )}
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center justify-between gap-2">
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <span className="font-semibold text-label-slate-800 truncate">{p.name}</span>
                                  {mode === 'catalog' && !p.provider_deprecated && modelCount > 0 && (
                                    <span className="text-[10px] text-label-slate-400 shrink-0">
                                      {modelCount} {msg('models')}
                                    </span>
                                  )}
                                </div>
                                {isQuotaLocked ? (
                                  <span className="shrink-0 inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-full font-semibold bg-violet-50 text-label-violet-700 border border-violet-200/80">
                                    <Lock className="w-2.5 h-2.5" />
                                    <span>{t('cloud.vault_quota_locked_badge')}</span>
                                  </span>
                                ) : isPlusLockedProvider ? (
                                  <span className="shrink-0 inline-flex items-center gap-1 text-[10px] px-2 py-0.5 rounded-full font-semibold bg-violet-50 text-label-violet-700 border border-violet-200/80">
                                    <Lock className="w-2.5 h-2.5" />
                                    <span>{t('cloud.tier_badge_plus')}</span>
                                  </span>
                                ) : isCatalogFreeFirstClaim && !isCustom ? (
                                  <span className="shrink-0 text-[10px] px-2 py-0.5 rounded-full font-semibold bg-emerald-50 text-label-emerald-700 border border-emerald-200/80">
                                    {t('cloud.tier_badge_free')}
                                  </span>
                                ) : p.provider_deprecated ? (
                                  <span className="shrink-0 text-[10px] px-2 py-0.5 rounded-full font-medium bg-amber-50 text-label-amber-800 border border-amber-200/70">
                                    {t('cloud.diff_provider_deprecated_badge')}
                                  </span>
                                ) : (
                                  <span
                                    className={`shrink-0 text-[10px] px-2 py-0.5 rounded-full font-medium ${
                                      status === 'new'
                                        ? 'bg-emerald-50 text-label-emerald-700 border border-emerald-200/70'
                                        : isCustom
                                        ? 'bg-amber-50 text-label-amber-700 border border-amber-200/70'
                                        : isModelUpdated
                                        ? 'bg-sky-50 text-label-sky-700 border border-sky-200/70'
                                        : 'bg-panel border border-slate-200/80 text-label-slate-500'
                                    }`}
                                  >
                                    {status === 'new'
                                      ? t('cloud.diff_new')
                                      : isCustom
                                      ? t('cloud.diff_custom')
                                      : isModelUpdated
                                      ? t('cloud.diff_models_updated')
                                      : mode === 'vault'
                                      ? t('cloud.diff_existing_vault')
                                      : t('cloud.diff_existing')}
                                  </span>
                                )}
                              </div>
                              {!isPlusLockedProvider && p.base_url && (
                                <span className="block text-[11px] text-label-slate-400 font-mono truncate mt-0.5 select-text">
                                  {p.base_url}
                                </span>
                              )}
                              {mode === 'catalog' &&
                                !isRestoreMode &&
                                !isCustom &&
                                !isPlusLockedProvider &&
                                renderModelDiffChips(p, isCatalogFreeFirstClaim || status === 'new')}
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

        {/* Footer for Unauthenticated Public Catalog Preview */}
        {!isLoggedIn && !loading && isUnauthPublicCatalog && (
          <div className="px-5 py-3.5 border-t border-slate-100 bg-slate-50/60 space-y-2.5 shrink-0">
            <div className="flex items-center justify-end gap-2.5 flex-wrap">
              <button
                type="button"
                disabled={submitting}
                onClick={onClose}
                className="px-3.5 py-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer disabled:opacity-50"
              >
                {msg('close')}
              </button>
              <button
                type="button"
                disabled={submitting}
                onClick={() => void handleLogin()}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-[0.99] text-white text-xs font-semibold shadow-xs transition-all cursor-pointer disabled:opacity-50"
              >
                {submitting ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <ExternalLink className="w-3.5 h-3.5" />}
                <span>{t('cloud.public_login_sync_free_btn', { count: freeProviderCount })}</span>
              </button>
            </div>
            <p className="text-[11px] text-label-slate-400 flex items-center gap-1.5 flex-wrap">
              <Lock className="w-3 h-3 text-label-emerald-600 shrink-0" />
              <span>{t('cloud.local_only_privacy_note')}</span>
              <span aria-hidden="true">·</span>
              <span>{msg('local_free')}</span>
            </p>
          </div>
        )}

        {/* Footer for Branch 2 (Free claimed + Zero changes -> NO Plus CTA, on-demand restore link + Close) */}
        {isLoggedIn && !loading && isCatalogZeroChanges && (
          <div
            className={`px-5 py-3.5 border-t border-slate-100 bg-slate-50/60 flex items-center gap-3 flex-wrap shrink-0 ${
              freeLocallyRemovedCount > 0 ? 'justify-between' : 'justify-end'
            }`}
          >
            {freeLocallyRemovedCount > 0 && (
              <button
                type="button"
                onClick={() => void loadPreview(true)}
                className="inline-flex items-center gap-1.5 text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer"
              >
                <RefreshCw className="w-3.5 h-3.5" />
                <span>{t('cloud.panel_restore_snapshot')}</span>
              </button>
            )}
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-semibold text-label-slate-700 transition-colors cursor-pointer"
            >
              {msg('close')}
            </button>
          </div>
        )}

        {/* Footer for Branch 4 (Free claimed + Real model updates -> Upgrade Plus CTA + Not now + on-demand restore link) */}
        {isLoggedIn && !loading && isCatalogFreeUpdateBlocked && (
          <div className="px-5 py-3.5 border-t border-slate-100 bg-slate-50/60 space-y-2.5 shrink-0">
            <div className="flex items-center justify-end gap-2.5 flex-wrap">
              <button
                type="button"
                onClick={onClose}
                className="px-3.5 py-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer"
              >
                {msg('later')}
              </button>
              <button
                type="button"
                onClick={() => void api.openExternal(pricingUrl)}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-[0.99] text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
              >
                <Sparkles className="w-3.5 h-3.5" />
                <span>{t('cloud.update_gate_upgrade_btn')}</span>
                <ExternalLink className="w-3.5 h-3.5" />
              </button>
            </div>
            {freeLocallyRemovedCount > 0 && (
              <div className="flex items-center justify-start">
                <button
                  type="button"
                  onClick={() => void loadPreview(true)}
                  className="inline-flex items-center gap-1.5 text-[11px] font-medium text-label-slate-400 hover:text-label-violet-700 transition-colors cursor-pointer"
                >
                  <RefreshCw className="w-3 h-3" />
                  <span>{t('cloud.panel_restore_snapshot_no_updates')}</span>
                </button>
              </div>
            )}
          </div>
        )}

        {/* Footer for Vault (Free 5-key quota & Plus), Branch 1 (Free First Claim), Branch 3 (Plus Catalog), and Restore Mode */}
        {isLoggedIn &&
          !loading &&
          !showUpgrade &&
          !isCatalogZeroChanges &&
          !isCatalogFreeUpdateBlocked &&
          preview && (
            <div className="px-5 py-3.5 border-t border-slate-100 bg-slate-50/60 flex items-center justify-between gap-2.5 shrink-0">
              <div>
                {isRestoreMode && (
                  <button
                    type="button"
                    disabled={submitting}
                    onClick={() => void loadPreview(false)}
                    className="text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors cursor-pointer disabled:opacity-50"
                  >
                    {msg('back')}
                  </button>
                )}
              </div>
              <div className="flex items-center justify-end gap-2.5 flex-wrap">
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
                        : isRestoreMode
                        ? `${t('cloud.panel_restore_confirm')} (${selected.length})`
                        : allUpToDate
                        ? `${t('cloud.panel_resync')} (${selected.length})`
                        : isCatalogFreeFirstClaim
                        ? t('cloud.free_claim_sync_selected_btn', { count: selected.length })
                        : isCatalogProSync && claimed
                        ? `${t('cloud.panel_sync_changes')} (${selected.length})`
                        : `${msg('confirm')} (${selected.length})`}
                    </span>
                  </button>
                )}
              </div>
            </div>
          )}
      </div>
    </ModalSurface>
  )
}
