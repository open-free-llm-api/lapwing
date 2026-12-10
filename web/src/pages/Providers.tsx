import React, { useEffect, useState, useMemo, useRef, useCallback } from 'react'
import { createPortal } from 'react-dom'
import { api, GatewayConfig, ProviderConfig, ProviderHealth, LogItem } from '../api'
import {
  Plus,
  Edit2,
  Wifi,
  MoreHorizontal,
  Layers,
  Check,
  Server,
  Copy,
  X,
  Eye,
  EyeOff,
  Sparkles,
  KeyRound,
  Globe,
  Trash2,
  RefreshCw,
  Play,
  Zap,
  Loader2,
  SlidersHorizontal,
  Save,
  ShieldCheck,
  Search,
  ExternalLink,
  Clock,
  Upload,
  AlertCircle,
  Info,
  Cloud,
  ChevronDown,
  ArrowUpDown,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import i18n from '../i18n'
import {
  GcpIcon,
  AiStudioIcon,
  OpenRouterIcon,
  NvidiaIcon,
  DeepSeekIcon,
  AnthropicIcon,
  OpenAIIcon,
  GroqIcon,
  OpenCodeMark,
  getProviderIcon,
} from '../components/ProviderIcons'
import { ConfirmModal } from '../components/ConfirmModal'
import { ModalSurface } from '../components/ModalSurface'
import { CustomSelect } from '../components/CustomSelect'
import { Checkbox } from '../components/Checkbox'
import { copyToClipboard } from '../utils/clipboard'
import { formatProviderLabel } from '../utils/providerDisplay'

export interface ModelCategoryInfo {
  type: 'chat' | 'tts' | 'transcribe' | 'image' | 'music' | 'robotics' | 'computer_use' | 'omni' | 'other'
  label: string
  badge: string
  isChat: boolean
  desc: string
  badgeStyle: string
}

export function getModelCategoryInfo(name: string): ModelCategoryInfo {
  const nl = name.toLowerCase()
  if (nl.includes('transcribe')) {
    return {
      type: 'transcribe',
      label: i18n.t('providers.cat_transcribe_label'),
      badge: i18n.t('providers.cat_transcribe_badge'),
      isChat: false,
      desc: i18n.t('providers.cat_transcribe_desc'),
      badgeStyle: 'bg-sky-50 text-label-sky-700 border-sky-200/80',
    }
  }
  if (nl.includes('-tts') || nl.endsWith('-tts') || nl.includes('tts-preview')) {
    return {
      type: 'tts',
      label: i18n.t('providers.cat_tts_label'),
      badge: i18n.t('providers.cat_tts_badge'),
      isChat: false,
      desc: i18n.t('providers.cat_tts_desc'),
      badgeStyle: 'bg-purple-50 text-label-purple-700 border-purple-200/80',
    }
  }
  if (nl.includes('lyria')) {
    return {
      type: 'music',
      label: i18n.t('providers.cat_music_label'),
      badge: i18n.t('providers.cat_music_badge'),
      isChat: false,
      desc: i18n.t('providers.cat_music_desc'),
      badgeStyle: 'bg-pink-50 text-label-pink-700 border-pink-200/80',
    }
  }
  if (nl.includes('omni')) {
    return {
      type: 'omni',
      label: i18n.t('providers.cat_omni_label'),
      badge: i18n.t('providers.cat_omni_badge'),
      isChat: true,
      desc: i18n.t('providers.cat_omni_desc'),
      badgeStyle: 'bg-indigo-50 text-label-indigo-700 border-indigo-200/80',
    }
  }
  if (nl.includes('fable') || nl.includes('claude')) {
    return {
      type: 'chat',
      label: i18n.t('providers.cat_claude_label'),
      badge: i18n.t('providers.cat_claude_badge'),
      isChat: true,
      desc: i18n.t('providers.cat_claude_desc'),
      badgeStyle: 'bg-amber-50 text-label-amber-700 border-amber-200/80',
    }
  }
  if (nl.includes('image') || nl.includes('banana') || nl.includes('imagen')) {
    return {
      type: 'image',
      label: i18n.t('providers.cat_image_label'),
      badge: i18n.t('providers.cat_image_badge'),
      isChat: false,
      desc: i18n.t('providers.cat_image_desc'),
      badgeStyle: 'bg-emerald-50 text-label-emerald-700 border-emerald-200/80',
    }
  }
  if (nl.includes('robotics')) {
    return {
      type: 'robotics',
      label: i18n.t('providers.cat_robotics_label'),
      badge: i18n.t('providers.cat_robotics_badge'),
      isChat: false,
      desc: i18n.t('providers.cat_robotics_desc'),
      badgeStyle: 'bg-amber-50 text-label-amber-700 border-amber-200/80',
    }
  }
  if (nl.includes('computer-use')) {
    return {
      type: 'computer_use',
      label: i18n.t('providers.cat_computer_use_label'),
      badge: i18n.t('providers.cat_computer_use_badge'),
      isChat: false,
      desc: i18n.t('providers.cat_computer_use_desc'),
      badgeStyle: 'bg-indigo-50 text-label-indigo-700 border-indigo-200/80',
    }
  }
  if (nl.includes('embedding')) {
    return {
      type: 'other',
      label: i18n.t('providers.cat_embedding_label'),
      badge: 'Embedding',
      isChat: false,
      desc: i18n.t('providers.cat_embedding_desc'),
      badgeStyle: 'bg-slate-100 text-label-slate-700 border-slate-200/80',
    }
  }
  return {
    type: 'chat',
    label: i18n.t('providers.cat_chat_label'),
    badge: 'Chat',
    isChat: true,
    desc: i18n.t('providers.cat_chat_desc'),
    badgeStyle: 'bg-violet-50 text-label-violet-700 border-violet-200/80',
  }
}

const normalizeFormProviderType = (rawType?: string): string => {
  const t = (rawType || '').trim().toLowerCase()
  if (t === 'gcp' || t === 'vertex_ai' || t === 'gcp_vertex_ai') return 'gcp_vertex_ai'
  if (t === 'ai_studio' || t === 'google_ai_studio') return 'google_ai_studio'
  if (t === 'openai_responses' || t === 'responses') return 'openai_responses'
  if (t === 'anthropic' || t === 'anthropic_messages' || t === 'anthropic_compatible') return 'anthropic'
  if (t === 'openai_compatible' || t === 'openrouter' || t === 'nvidia') return 'openai_compatible'
  return 'openai_chat'
}

const isVertexProviderType = (type?: string) =>
  ['gcp_vertex_ai', 'vertex_ai', 'gcp'].includes((type || '').trim().toLowerCase())

const isAiStudioProviderType = (type?: string) =>
  ['google_ai_studio', 'ai_studio'].includes((type || '').trim().toLowerCase())

const isMaskedSecretValue = (val?: string) => {
  const trimmed = (val || '').trim()
  return trimmed !== '' && (trimmed === '••••••••' || /^[•*]+$/.test(trimmed))
}

const isLocalNoAuthEndpoint = (rawUrl?: string) => {
  const s = (rawUrl || '').trim().toLowerCase()
  if (!s) return false
  try {
    const u = new URL(s.includes('://') ? s : `http://${s}`)
    const host = u.hostname.replace(/^\[|\]$/g, '')
    return (
      host === 'localhost' ||
      host === '127.0.0.1' ||
      host === '0.0.0.0' ||
      host === '::1' ||
      host === 'host.docker.internal' ||
      host.endsWith('.local')
    )
  } catch {
    return false
  }
}

const toFreeLLMPathSlug = (raw: string) =>
  raw
    .trim()
    .toLowerCase()
    .replace(/:free$/, '')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-|-$/g, '')

const buildFreeLLMProviderUrl = (slug: string, campaign?: string): string => {
  const path = slug ? `/providers/${slug}` : '/providers/'
  const params = new URLSearchParams({ utm_source: 'lapwing' })
  if (campaign) params.set('utm_campaign', campaign)
  return `https://freellm.net${path}?${params.toString()}`
}

const resolveFreeLLMProviderUrl = (
  p: {
    cloudId?: string
    source?: string
    name?: string
    baseUrl?: string
    type?: string
  },
  campaign?: string
): string => {
  const url = resolveFreeLLMProviderUrlBase(p, campaign)
  // The key flow lands on the provider page's "How to get a free API key"
  // section instead of the top of a long page. Named provider pages only:
  // the generic /providers/ index has no such section.
  if (url && campaign === 'get_key') {
    try {
      const path = new URL(url).pathname
      if (path.startsWith('/providers/') && path !== '/providers/') {
        return `${url}#quick-start`
      }
    } catch {
      // Not a parseable URL: return it untouched.
    }
  }
  return url
}

const resolveFreeLLMProviderUrlBase = (
  p: {
    cloudId?: string
    source?: string
    name?: string
    baseUrl?: string
    type?: string
  },
  campaign?: string
): string => {
  if (isLocalNoAuthEndpoint(p.baseUrl)) return ''

  const cid = (p.cloudId || '').trim()
  if (cid.toLowerCase().startsWith('curated:')) {
    const slug = toFreeLLMPathSlug(cid.slice('curated:'.length))
    if (slug) return buildFreeLLMProviderUrl(slug, campaign)
  }

  const url = (p.baseUrl || '').toLowerCase()
  const type = (p.type || '').toLowerCase()
  const domainMap: Array<[string, string]> = [
    ['openrouter.ai', 'openrouter'],
    ['groq.com', 'groq'],
    ['mistral.ai', 'mistral-ai'],
    ['generativelanguage.googleapis.com', 'google-gemini'],
    ['cerebras.ai', 'cerebras'],
    ['integrate.api.nvidia.com', 'nvidia-nim'],
    ['glhf.chat', 'glhf-chat'],
    ['chutes.ai', 'chutes-ai'],
    ['api.x.ai', 'grok-xai'],
    ['cohere.ai', 'cohere'],
    ['cohere.com', 'cohere'],
    ['cloudflare.com', 'cloudflare-workers-ai'],
    ['models.inference.ai.azure.com', 'github-models'],
    ['models.github.ai', 'github-models'],
    ['siliconflow.cn', 'siliconflow'],
    ['siliconflow.com', 'siliconflow'],
    ['huggingface.co', 'hugging-face'],
    ['modelscope.cn', 'modelscope'],
    ['bigmodel.cn', 'z-ai-zhipu-ai'],
    ['deepseek.com', 'deepseek'],
    ['kilo.ai', 'kilo-code'],
    ['ai21.com', 'ai21-labs'],
    ['aionlabs.ai', 'aion-labs'],
    ['llm7.io', 'llm7-io'],
    ['ollama.com', 'ollama-cloud'],
    ['dashscope.aliyuncs.com', 'alibaba-cloud-model-studio'],
    ['dashscope-intl.aliyuncs.com', 'alibaba-cloud-model-studio'],
    ['nebius.com', 'nebius'],
    ['nscale.com', 'nscale'],
    ['ovh.net', 'ovhcloud-ai-endpoints'],
    ['sambanova.ai', 'sambanova'],
    ['opencode.ai', 'opencode'],
    ['agnes-ai.com', 'agnes-ai'],
    ['cline.bot', 'cline'],
    ['perch.ai', 'perch-ai'],
  ]
  for (const [host, slug] of domainMap) {
    if (url.includes(host)) {
      return buildFreeLLMProviderUrl(slug, campaign)
    }
  }
  if (type === 'google_ai_studio') {
    return buildFreeLLMProviderUrl('google-gemini', campaign)
  }
  if (p.source === 'freellm_curated' || p.source === 'freellm_vault') {
    return buildFreeLLMProviderUrl('', campaign)
  }
  return ''
}

const inferProviderAuthType = (p: ProviderConfig): 'api_key' | 'credentials_json' => {
  const raw = (p.auth_type || '').trim().toLowerCase()
  if (raw === 'credentials_json') return 'credentials_json'
  if (raw === 'api_key') return 'api_key'
  if ((p.credentials_json || '').trim() !== '' && !(p.api_key || '').trim()) {
    return 'credentials_json'
  }
  return 'api_key'
}

const sleepWithSignal = (ms: number, signal?: AbortSignal): Promise<void> =>
  new Promise((resolve) => {
    if (signal?.aborted) {
      resolve()
      return
    }
    const timer = window.setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = () => {
      window.clearTimeout(timer)
      resolve()
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })

const vertexHostForLocation = (location?: string): string => {
  const loc = (location || '').trim().toLowerCase() || 'global'
  if (loc === 'global') return 'https://aiplatform.googleapis.com'
  if (loc === 'us' || loc === 'eu') return `https://aiplatform.${loc}.rep.googleapis.com`
  return `https://${loc}-aiplatform.googleapis.com`
}

type ProviderPresetId =
  | 'deepseek'
  | 'anthropic'
  | 'openai_chat'
  | 'openai_responses'
  | 'openrouter'
  | 'groq'
  | 'opencode'
  | 'opencode_go'
  | 'aistudio'
  | 'vertex'
  | 'nvidia'
  | 'custom'

const inferProviderPreset = (type?: string, baseURL?: string): ProviderPresetId | null => {
  const t = (type || '').trim().toLowerCase()
  const u = (baseURL || '').trim().toLowerCase()
  if (t === 'gcp_vertex_ai' || t === 'vertex_ai' || t === 'gcp') return 'vertex'
  if (t === 'google_ai_studio' || t === 'ai_studio') return 'aistudio'
  if (u.includes('opencode.ai/inference/go') || u.includes('opencode.ai/zen/go')) return 'opencode_go'
  if (u.includes('opencode.ai/zen') || u.includes('opencode.ai/inference')) return 'opencode'
  if (u.includes('deepseek.com')) return 'deepseek'
  if (u.includes('openrouter.ai')) return 'openrouter'
  if (u.includes('groq.com')) return 'groq'
  if (u.includes('nvidia.com')) return 'nvidia'
  if (t === 'anthropic' || t === 'anthropic_messages' || u.includes('anthropic.com')) return 'anthropic'
  if (t === 'openai_responses' || t === 'responses') return 'openai_responses'
  if (u.includes('api.openai.com')) return 'openai_chat'
  return null
}

interface ProviderItem {
  id: string
  label?: string
  name: string
  type: string
  source?: string
  rawType?: string
  isGcp?: boolean
  isAiStudio?: boolean
  enabled?: boolean
  status: 'normal' | 'error' | 'untested'
  priority: string
  modelsCount: number
  lastTested: string
  icon: React.ReactNode
  projectId?: string
  authMethod?: string
  authType?: 'api_key' | 'credentials_json'
  hasCredentials?: boolean
  missingApiKey?: boolean
  getApiKeyUrl?: string
  providerGuideUrl?: string
  location?: string
  apiUrl?: string
}

interface ProvidersPageProps {
  initialSelectedId?: string | null
  openAddNonce?: number
  onAddNonceConsumed?: () => void
  openEditNonce?: number
  onEditNonceConsumed?: () => void
  onNavigateTab?: (tab: string, extra?: any) => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  cloudRefreshNonce?: number
  onConfigSaved?: () => Promise<void> | void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

export const ProvidersPage: React.FC<ProvidersPageProps> = ({
  initialSelectedId,
  openAddNonce,
  onAddNonceConsumed,
  openEditNonce,
  onEditNonceConsumed,
  onNavigateTab,
  onOpenCloudImport,
  cloudRefreshNonce,
  onConfigSaved,
  onNotify,
}) => {
  const { t } = useTranslation()
  const [selectedId, setSelectedId] = useState<string>(initialSelectedId || '')
  const lastRow = useRef<HTMLElement | null>(null)
  const lastRowWasKeyboard = useRef(false)
  const selectedIdRef = useRef<string>(selectedId)
  selectedIdRef.current = selectedId
  const [logResponse, setLogResponse] = useState<{ id: string; items: LogItem[]; failed?: boolean } | null>(null)
  const [loadingConfig, setLoadingConfig] = useState(true)
  const [configLoadError, setConfigLoadError] = useState<string | null>(null)

  useEffect(() => {
    if (initialSelectedId) {
      setSelectedId(initialSelectedId)
      setTestResult('')
    }
  }, [initialSelectedId])

  const batchBusyRef = useRef(false)

  useEffect(() => {
    if (!cloudRefreshNonce || batchBusyRef.current) return
    void loadConfigData()
  }, [cloudRefreshNonce])

  const [cloudImportMenuOpen, setCloudImportMenuOpen] = useState(false)
  const cloudImportMenuRef = useRef<HTMLDivElement | null>(null)

  useEffect(() => {
    if (!cloudImportMenuOpen) return
    const onPointerDown = (e: PointerEvent) => {
      if (!cloudImportMenuRef.current?.contains(e.target as Node)) {
        setCloudImportMenuOpen(false)
      }
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setCloudImportMenuOpen(false)
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [cloudImportMenuOpen])
  const [activeTab, setActiveTab] = useState<'overview' | 'logs'>('overview')
  const [connectionTests, setConnectionTests] = useState<Record<string, { busy?: boolean; message: string; ok?: boolean }>>({})
  const [openMenuId, setOpenMenuId] = useState<string | null>(null)
  const [menuPos, setMenuPos] = useState<{ top?: number; bottom?: number; right: number }>({ right: 16 })
  const menuTriggerRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const menuRef = useRef<HTMLDivElement | null>(null)
  const [copiedId, setCopiedId] = useState<string | null>(null)

  const [isAddModalOpen, setIsAddModalOpen] = useState(false)
  const [modalMode, setModalMode] = useState<'add' | 'edit'>('add')
  const [isSaving, setIsSaving] = useState(false)
  const [showKey, setShowKey] = useState(false)
  const [copiedModalKey, setCopiedModalKey] = useState(false)
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'error' | 'info' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)
  const showToast = useCallback((text: string, type: 'success' | 'error' | 'info' = 'success') => {
    if (onNotify && !isAddModalOpen) {
      onNotify(text, type)
      return
    }
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToastMsg(null)
      toastTimerRef.current = null
    }, 3500)
  }, [onNotify, isAddModalOpen])
  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current)
      }
    }
  }, [])
  const [isFetchingModels, setIsFetchingModels] = useState(false)

  const [selectedPreset, setSelectedPreset] = useState<ProviderPresetId | null>('deepseek')
  const [showEndpointConfig, setShowEndpointConfig] = useState(false)
  const [formName, setFormName] = useState('')
  const [formLabel, setFormLabel] = useState('')
  const [formType, setFormType] = useState('openai_chat')
  const [formAuthType, setFormAuthType] = useState<'api_key' | 'credentials_json'>('api_key')
  const [formBaseURL, setFormBaseURL] = useState('https://api.deepseek.com/v1')
  const [formApiKey, setFormApiKey] = useState('')
  const [formCredentialsJSON, setFormCredentialsJSON] = useState('')
  const [formProjectID, setFormProjectID] = useState('')
  const [formLocation, setFormLocation] = useState('')
  const [formModels, setFormModels] = useState('deepseek-chat, deepseek-reasoner')
  const [isRevealingCreds, setIsRevealingCreds] = useState(false)
  const [localGcpAdc, setLocalGcpAdc] = useState<{
    found: boolean
    type?: string
    project_id?: string
    client_email?: string
    display_path?: string
  } | null>(null)
  const [isImportingLocalAdc, setIsImportingLocalAdc] = useState(false)
  const credentialsFileInputRef = useRef<HTMLInputElement | null>(null)
  const secretFetchSeqRef = useRef<number>(0)
  const cardBatchRunRef = useRef<number>(0)
  const cardBatchAbortRef = useRef<AbortController | null>(null)
  const modalBatchRunRef = useRef<number>(0)
  const modalBatchAbortRef = useRef<AbortController | null>(null)

  const cancelCardBatchProbe = useCallback(() => {
    cardBatchRunRef.current += 1
    cardBatchAbortRef.current?.abort()
    cardBatchAbortRef.current = null
    setCardBatchTesting(false)
    setCardBatchProgress(null)
  }, [])

  const cancelModalBatchProbe = useCallback(() => {
    modalBatchRunRef.current += 1
    modalBatchAbortRef.current?.abort()
    modalBatchAbortRef.current = null
    setIsBatchTesting(false)
    setModalBatchProgress(null)
  }, [])

  const [confirmDiscard, setConfirmDiscard] = useState(false)
  const [newModelInput, setNewModelInput] = useState('')
  const draftValues = JSON.stringify([formName, formLabel, formType, formAuthType, formBaseURL,
    formApiKey, formCredentialsJSON, formProjectID, formLocation, formModels, newModelInput])
  const originalDraft = useRef('')
  React.useLayoutEffect(() => {
    if (!isAddModalOpen) { originalDraft.current = ''; return }
    if (!originalDraft.current) originalDraft.current = draftValues
  }, [isAddModalOpen, draftValues])

  const closeAddModal = useCallback(() => {
    secretFetchSeqRef.current++
    setConfirmDiscard(false)
    cancelModalBatchProbe()
    setIsAddModalOpen(false)
  }, [cancelModalBatchProbe])

  useEffect(() => {
    return () => {
      cancelCardBatchProbe()
      cancelModalBatchProbe()
    }
  }, [cancelCardBatchProbe, cancelModalBatchProbe])

  interface ModelPill {
    name: string
    status: 'idle' | 'testing' | 'success' | 'error'
    latency?: number
    error?: string
  }

  const [modelPills, setModelPills] = useState<ModelPill[]>([
    { name: 'deepseek-chat', status: 'idle' },
    { name: 'deepseek-reasoner', status: 'idle' }
  ])
  const [modelViewMode, setModelViewMode] = useState<'pills' | 'text'>('pills')
  const [isBatchTesting, setIsBatchTesting] = useState(false)

  const requestCloseEditor = () => {
    if (isSaving || isBatchTesting) return
    if (draftValues !== originalDraft.current) setConfirmDiscard(true)
    else closeAddModal()
  }
  const [rawConfig, setRawConfig] = useState<GatewayConfig | null>(null)
  const [liveProviderHealth, setLiveProviderHealth] = useState<Record<string, ProviderHealth>>({})
  const cardDirtyEnabledRef = useRef<{ provider: string; overrides: Record<string, boolean> }>({
    provider: '',
    overrides: {},
  })

  const [cardModelStatus, setCardModelStatus] = useState<
    Record<
      string,
      {
        status: 'idle' | 'testing' | 'success' | 'error' | 'skipped'
        latency?: number
        error?: string
        enabled: boolean
      }
    >
  >({})
  const [modelCategoryFilter, setModelCategoryFilter] = useState<'all' | 'chat' | 'special'>('all')
  const [sourceFilter, setSourceFilter] = useState<'all' | 'local' | 'cloud'>('all')
  const [availabilityFilter, setAvailabilityFilter] = useState<'all' | 'available' | 'unavailable'>('all')
  const [sortMode, setSortMode] = useState<'name' | 'priority'>('name')
  const [checkedProviderIds, setCheckedProviderIds] = useState<string[]>([])
  const [bulkTesting, setBulkTesting] = useState(false)
  const [bulkProgress, setBulkProgress] = useState<{ done: number; total: number; ok: number; fail: number } | null>(null)
  const [rowTestResults, setRowTestResults] = useState<
    Record<string, { status: 'testing' | 'ok' | 'fail'; latencyMs?: number; error?: string }>
  >({})
  const clearRowTestResult = useCallback((providerId: string) => {
    setRowTestResults((prev) => {
      if (!(providerId in prev)) return prev
      const next = { ...prev }
      delete next[providerId]
      return next
    })
  }, [])
  const bulkAbortRef = useRef(false)
  const [cardStatusFilter, setCardStatusFilter] = useState<'all' | 'available' | 'unavailable'>('available')
  const [cardSearchKeyword, setCardSearchKeyword] = useState('')
  const [cardBatchTesting, setCardBatchTesting] = useState(false)
  const cardFetchSequence = useRef(0)
  const cardFetchedExtraModelsRef = useRef<{ provider: string; models: string[] }>({ provider: '', models: [] })
  const [cardFetching, setCardFetching] = useState(false)
  const [cardSaving, setCardSaving] = useState(false)
  batchBusyRef.current = cardBatchTesting || bulkTesting || isBatchTesting
  const [cardBatchProgress, setCardBatchProgress] = useState<{
    total: number
    completed: number
    available: number
    unavailable: number
  } | null>(null)
  const [modalBatchProgress, setModalBatchProgress] = useState<{
    total: number
    completed: number
    available: number
    unavailable: number
  } | null>(null)

  const cardModelData = useMemo(() => {
    const all = Object.keys(cardModelStatus)
    const chat = all.filter((m) => getModelCategoryInfo(m).isChat)
    const special = all.filter((m) => !getModelCategoryInfo(m).isChat)

    const isAvailableModel = (item?: { status: string; enabled: boolean }) =>
      item ? item.enabled && item.status !== 'error' : true

    const available = all.filter((m) => isAvailableModel(cardModelStatus[m]))

    const unavailable = all.filter((m) => !isAvailableModel(cardModelStatus[m]))

    const filtered = all.filter((m) => {
      if (modelCategoryFilter === 'chat' && !getModelCategoryInfo(m).isChat) return false
      if (modelCategoryFilter === 'special' && getModelCategoryInfo(m).isChat) return false

      const item = cardModelStatus[m]
      if (cardStatusFilter === 'available') {
        if (!isAvailableModel(item)) return false
      } else if (cardStatusFilter === 'unavailable') {
        if (isAvailableModel(item)) return false
      }

      if (cardSearchKeyword.trim()) {
        const kw = cardSearchKeyword.trim().toLowerCase()
        if (!m.toLowerCase().includes(kw)) return false
      }

      return true
    })

    return { all, chat, special, available, unavailable, filtered }
  }, [cardModelStatus, modelCategoryFilter, cardStatusFilter, cardSearchKeyword])

  // Abort stale batch probe and reset status filter on provider change; keep filter on config-only updates.
  useEffect(() => {
    cancelCardBatchProbe()
    setCardStatusFilter('available')
    cardFetchSequence.current++
    cardFetchedExtraModelsRef.current = { provider: '', models: [] }
    cardDirtyEnabledRef.current = { provider: selectedId, overrides: {} }
    setCardFetching(false)
  }, [selectedId, cancelCardBatchProbe])

  useEffect(() => {
    if (rawConfig && selectedId && (!rawConfig.providers || !rawConfig.providers.some((item) => item.name === selectedId))) {
      setSelectedId('')
      setTestResult('')
      return
    }
    const prov = rawConfig?.providers?.find((item) => item.name === selectedId)
    if (prov && prov.models) {
      const extraModels =
        cardFetchedExtraModelsRef.current.provider === prov.name
          ? cardFetchedExtraModelsRef.current.models
          : []
      const dirtyOverrides =
        cardDirtyEnabledRef.current.provider === prov.name
          ? cardDirtyEnabledRef.current.overrides
          : {}
      const mergedList = Array.from(new Set([...prov.models, ...extraModels]))
      const next: Record<
        string,
        {
          status: 'idle' | 'testing' | 'success' | 'error' | 'skipped'
          latency?: number
          error?: string
          enabled: boolean
        }
      > = {}
      mergedList.forEach((m) => {
        const saved = prov.model_status?.[m]
        const hasDirty = Object.prototype.hasOwnProperty.call(dirtyOverrides, m)
        next[m] = {
          status: saved
            ? !saved.available
              ? 'error'
              : (saved.latency_ms && saved.latency_ms > 0) || (saved.updated_at && saved.updated_at > 0)
                ? 'success'
                : 'idle'
            : 'idle',
          latency: saved?.latency_ms,
          error: saved?.error,
          enabled: hasDirty ? dirtyOverrides[m] : saved !== undefined ? saved.available : true,
        }
      })
      setCardModelStatus(next)
    } else {
      setCardModelStatus({})
    }
  }, [selectedId, rawConfig])

  const applyLocalModelProbeStatuses = useCallback(
    (
      providerName: string,
      updates: Record<string, { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }>
    ) => {
      const entries = Object.entries(updates)
      if (!providerName || entries.length === 0) return
      const fallbackTs = Math.floor(Date.now() / 1000)
      setRawConfig((prev) => {
        if (!prev?.providers) return prev
        let changed = false
        const providers = prev.providers.map((p) => {
          if (p.name !== providerName) return p
          changed = true
          const nextMap = { ...(p.model_status || {}) }
          entries.forEach(([modelName, next]) => {
            const prevStatus = nextMap[modelName]
            nextMap[modelName] = {
              ...prevStatus,
              available: next.available,
              latency_ms: next.latencyMs,
              error: next.error || '',
              updated_at: next.updatedAt && next.updatedAt > 0 ? next.updatedAt : fallbackTs,
            }
          })
          return {
            ...p,
            model_status: nextMap,
          }
        })
        return changed ? { ...prev, providers } : prev
      })
    },
    []
  )

  const applyLocalProviderDisabled = useCallback((providerName: string) => {
    if (!providerName) return
    const targetLower = providerName.toLowerCase()
    setRawConfig((prev) => {
      if (!prev) return prev
      const baseActive =
        prev.active_providers == null
          ? (prev.providers || []).map((p) => p.name)
          : prev.active_providers
      const nextActive = baseActive.filter((n) => n.toLowerCase() !== targetLower)
      if (prev.active_providers != null && nextActive.length === prev.active_providers.length) {
        return prev
      }
      return { ...prev, active_providers: nextActive }
    })
  }, [])

  const disableProviderOnServer = useCallback(async (providerName: string): Promise<boolean> => {
    if (!providerName) return false
    try {
      const current = (await api.getConfig()).config
      if (!current) return false
      const currentActive = getEffectiveActiveList(current)
      const targetLower = providerName.toLowerCase()
      if (!currentActive.some((n) => n.toLowerCase() === targetLower)) {
        return false
      }
      const updatedActive = currentActive.filter((n) => n.toLowerCase() !== targetLower)
      await api.saveConfig({
        ...current,
        active_providers: updatedActive,
      })
      applyLocalProviderDisabled(providerName)
      return true
    } catch {
      return false
    }
  }, [applyLocalProviderDisabled])

  const hasZeroAvailableModelsAfterTest = (
    models: string[],
    modelStatus?: Record<string, { available: boolean }>
  ): boolean => {
    if (!models.length || !modelStatus || Object.keys(modelStatus).length === 0) return false
    let totalChat = 0
    let testedChat = 0
    let testedAll = 0
    for (const m of models) {
      const st = modelStatus[m]
      if (st && st.available) return false
      if (st) testedAll++
      if (getModelCategoryInfo(m).isChat) {
        totalChat++
        if (!st) return false
        testedChat++
      }
    }
    return totalChat > 0 ? testedChat === totalChat : testedAll === models.length
  }

  const applyLocalModelProbeStatus = useCallback(
    (
      providerName: string,
      modelName: string,
      next: { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }
    ) => {
      if (!providerName || !modelName) return
      applyLocalModelProbeStatuses(providerName, { [modelName]: next })
    },
    [applyLocalModelProbeStatuses]
  )

  const handleCardTestSingleModel = async (modelName: string) => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return
    const targetProviderName = prov.name

    const cat = getModelCategoryInfo(modelName)
    if (!cat.isChat) {
      setCardModelStatus((prev) => ({
        ...prev,
        [modelName]: {
          status: 'skipped',
          error: cat.desc,
          enabled: prev[modelName]?.enabled ?? true,
        },
      }))
      showToast(t('providers.toast_skip_non_chat', { model: modelName, label: cat.label, desc: cat.desc }), 'info')
      return
    }

    setCardModelStatus((prev) => ({
      ...prev,
      [modelName]: {
        ...(prev[modelName] || { enabled: true }),
        status: 'testing',
        error: undefined,
      },
    }))

    try {
      const res = await api.testModel({
        project_id: prov.project_id,
        location: prov.location,
        provider: prov.name,
        type: prov.type,
        auth_type: prov.auth_type,
        base_url: prov.base_url,
        api_key: prov.api_key,
        credentials_json: prov.credentials_json,
        model: modelName,
        persist: true,
      })
      if (res.status !== 'skipped') {
        if (cardDirtyEnabledRef.current.provider === targetProviderName) {
          delete cardDirtyEnabledRef.current.overrides[modelName]
        }
        applyLocalModelProbeStatus(targetProviderName, modelName, {
          available: res.status === 'healthy',
          latencyMs: res.latency_ms,
          error: res.error,
          updatedAt: res.updated_at,
        })
        if (res.status === 'healthy') {
          setConnectionTests((prev) =>
            prev[targetProviderName]?.ok === false ? { ...prev, [targetProviderName]: { busy: false, message: '' } } : prev
          )
          setLiveProviderHealth((prev) => ({
            ...prev,
            [targetProviderName]: {
              ...(prev[targetProviderName] || { name: targetProviderName, type: prov.type, active: true, success_rate: 100 }),
              status: 'healthy',
              last_error: '',
              last_latency_ms: res.latency_ms || 0,
            },
          }))
          clearRowTestResult(targetProviderName)
        } else if (res.provider_disabled) {
          applyLocalProviderDisabled(targetProviderName)
          showToast(t('providers.toast_auto_disabled_zero_models', { name: targetProviderName }), 'info')
        }
        void onConfigSaved?.()
      }
      if (selectedIdRef.current !== targetProviderName) return
      setCardModelStatus((prev) => ({
        ...prev,
        [modelName]: {
          status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'skipped' : 'error',
          latency: res.latency_ms,
          error: res.error,
          enabled: res.status === 'healthy' ? true : res.status === 'skipped' ? (prev[modelName]?.enabled ?? true) : false,
        },
      }))
    } catch (err: any) {
      if (selectedIdRef.current !== targetProviderName) return
      setCardModelStatus((prev) => ({
        ...prev,
        [modelName]: {
          ...(prev[modelName] || { enabled: true }),
          status: 'error',
          error: err.message || String(err),
        },
      }))
    }
  }

  const handleCardBatchTestAll = async () => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return
    const allModels = Object.keys(cardModelStatus)
    if (allModels.length === 0) return

    cardBatchAbortRef.current?.abort()
    const runId = ++cardBatchRunRef.current
    const controller = new AbortController()
    cardBatchAbortRef.current = controller

    setCardBatchTesting(true)

    const chatModels: string[] = []
    const specialModels: string[] = []

    allModels.forEach((m) => {
      const cat = getModelCategoryInfo(m)
      if (cat.isChat) {
        chatModels.push(m)
      } else {
        specialModels.push(m)
      }
    })

    setCardBatchProgress({
      total: chatModels.length,
      completed: 0,
      available: 0,
      unavailable: 0,
    })

    setCardModelStatus((prev) => {
      const next = { ...prev }
      chatModels.forEach((m) => {
        next[m] = { ...(next[m] || { enabled: true }), status: 'testing', error: undefined }
      })
      specialModels.forEach((m) => {
        const cat = getModelCategoryInfo(m)
        next[m] = {
          ...(next[m] || { enabled: true }),
          status: 'skipped',
          error: cat.desc,
          enabled: prev[m]?.enabled ?? true,
        }
      })
      return next
    })

    let completedCount = 0
    let testedCount = 0
    let availableCount = 0
    let unavailableCount = 0
    const batchUpdates: Record<string, { available: boolean; latencyMs?: number; error?: string; updatedAt?: number }> = {}

    const isVertex = isVertexProviderType(prov.type)
    for (let i = 0; i < chatModels.length; i++) {
      if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
        applyLocalModelProbeStatuses(prov.name, batchUpdates)
        return
      }
      if (isVertex && i > 0) {
        await sleepWithSignal(1000, controller.signal)
        if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
          applyLocalModelProbeStatuses(prov.name, batchUpdates)
          return
        }
      }
      const m = chatModels[i]
      let probeOutcome: 'healthy' | 'error' | 'skipped' = 'error'
      try {
        const res = await api.testModel(
          {
            project_id: prov.project_id,
            location: prov.location,
            provider: prov.name,
            type: prov.type,
            auth_type: prov.auth_type,
            base_url: prov.base_url,
            api_key: prov.api_key,
            credentials_json: prov.credentials_json,
            model: m,
            persist: true,
            defer_auto_disable: true,
          },
          { signal: controller.signal }
        )
        if (res.status !== 'skipped') {
          batchUpdates[m] = {
            available: res.status === 'healthy',
            latencyMs: res.latency_ms,
            error: res.error,
            updatedAt: res.updated_at,
          }
        }
        if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
          applyLocalModelProbeStatuses(prov.name, batchUpdates)
          return
        }
        probeOutcome = res.status
        setCardModelStatus((prev) => ({
          ...prev,
          [m]: {
            status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'skipped' : 'error',
            latency: res.latency_ms,
            error: res.error,
            enabled: res.status === 'healthy' ? true : res.status === 'skipped' ? (prev[m]?.enabled ?? true) : false,
          },
        }))
      } catch (err: any) {
        if (runId !== cardBatchRunRef.current || controller.signal.aborted || err?.name === 'AbortError') {
          applyLocalModelProbeStatuses(prov.name, batchUpdates)
          return
        }
        probeOutcome = 'error'
        setCardModelStatus((prev) => ({
          ...prev,
          [m]: {
            status: 'error',
            error: err.message || String(err),
            enabled: false,
          },
        }))
      }
      if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
        applyLocalModelProbeStatuses(prov.name, batchUpdates)
        return
      }
      completedCount++
      if (probeOutcome === 'healthy') {
        testedCount++
        availableCount++
      } else if (probeOutcome === 'error') {
        testedCount++
        unavailableCount++
      }
      setCardBatchProgress({
        total: chatModels.length,
        completed: completedCount,
        available: availableCount,
        unavailable: unavailableCount,
      })
    }
    if (runId !== cardBatchRunRef.current || controller.signal.aborted) {
      applyLocalModelProbeStatuses(prov.name, batchUpdates)
      return
    }
    cardBatchAbortRef.current = null
    setCardBatchTesting(false)
    applyLocalModelProbeStatuses(prov.name, batchUpdates)
    let autoDisabled = false
    if (availableCount > 0) {
      setConnectionTests((prev) =>
        prev[prov.name]?.ok === false ? { ...prev, [prov.name]: { busy: false, message: '' } } : prev
      )
      clearRowTestResult(prov.name)
    } else if (testedCount > 0) {
      autoDisabled = await disableProviderOnServer(prov.name)
    }
    if (autoDisabled) {
      showToast(
        t('providers.toast_batch_done_disabled', {
          name: prov.name,
          total: testedCount,
        }),
        'error'
      )
    } else {
      showToast(
        t('providers.toast_batch_done', {
          total: testedCount,
          avail: availableCount,
          unavail: unavailableCount,
        }),
        availableCount > 0 ? 'success' : 'error'
      )
    }
  }

  const handleCardFetchModels = async () => {
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return
    const sequence = ++cardFetchSequence.current
    setCardFetching(true)
    try {
      const res = await api.fetchProviderModels({
        name: prov.name,
        type: prov.type,
        base_url: prov.base_url,
        api_key: prov.api_key,
      })
      if (sequence !== cardFetchSequence.current || selectedIdRef.current !== prov.name) return
      if (res && res.models && res.models.length > 0) {
        const mergedModels = Array.from(new Set([...prov.models, ...res.models]))
        cardFetchedExtraModelsRef.current = { provider: prov.name, models: mergedModels }
        setCardModelStatus((prev) => {
          const next = { ...prev }
          mergedModels.forEach((m) => {
            if (!next[m]) {
              next[m] = { status: 'idle', enabled: true }
            }
          })
          return next
        })
        showToast(t('providers.toast_fetch_card_ok', { count: res.count }), 'success')
      } else {
        showToast(t('providers.toast_fetch_empty'), 'error')
      }
    } catch (err: any) {
      if (sequence !== cardFetchSequence.current) return
      showToast(t('providers.toast_fetch_err', { err: err.message || err }), 'error')
    } finally {
      if (sequence === cardFetchSequence.current) setCardFetching(false)
    }
  }

  const handleCardSaveStatus = async () => {
    if (cardBatchTesting) {
      showToast(t('providers.toast_wait_card_batch'), 'info')
      return
    }
    const prov = rawConfig?.providers?.find((p) => p.name === selectedId) || rawConfig?.providers?.[0]
    if (!prov) return
    setCardSaving(true)
    try {
      const modelKeys = Object.keys(cardModelStatus)
      const modelsToSave = modelKeys.length > 0 ? modelKeys : prov.models
      const statusMap: Record<string, any> = {}
      modelsToSave.forEach((m) => {
        const item = cardModelStatus[m]
        const prevSaved = prov.model_status?.[m]
        if (item && !item.enabled) {
          statusMap[m] = {
            available: false,
            latency_ms: item.latency,
            error: item.error,
            updated_at: Math.floor(Date.now() / 1000),
          }
        } else if (item && item.status === 'success') {
          statusMap[m] = {
            available: true,
            latency_ms: item.latency,
            updated_at: prevSaved?.updated_at || Math.floor(Date.now() / 1000),
          }
        } else if (prevSaved && prevSaved.available) {
          statusMap[m] = prevSaved
        }
        // Leave untested (idle) models absent from model_status so they are not
        // falsely marked verified and admitted into the auto pool without probing.
      })
      const saveRes = await api.saveProviderModelsStatus({
        provider: prov.name,
        models: modelsToSave,
        model_status: statusMap,
      })
      cardFetchedExtraModelsRef.current = { provider: '', models: [] }
      cardDirtyEnabledRef.current = { provider: prov.name, overrides: {} }
      clearRowTestResult(prov.name)
      await loadConfigData(true)
      showToast(
        saveRes?.provider_disabled
          ? t('providers.toast_save_status_disabled', { name: prov.name })
          : t('providers.toast_save_status_ok', { name: prov.name }),
        saveRes?.provider_disabled ? 'info' : 'success'
      )
    } catch (err: any) {
      showToast(t('providers.toast_save_failed', { error: err.message || err }), 'error')
    } finally {
      setCardSaving(false)
    }
  }

  const handleCardToggleModelEnabled = (modelName: string) => {
    setCardModelStatus((prev) => {
      const current = prev[modelName] || { status: 'idle', enabled: true }
      const nextEnabled = !current.enabled
      if (selectedIdRef.current) {
        if (cardDirtyEnabledRef.current.provider !== selectedIdRef.current) {
          cardDirtyEnabledRef.current = { provider: selectedIdRef.current, overrides: {} }
        }
        cardDirtyEnabledRef.current.overrides[modelName] = nextEnabled
      }
      return {
        ...prev,
        [modelName]: {
          ...current,
          enabled: nextEnabled,
        },
      }
    })
  }

  const handleCardDisableAllFailed = () => {
    setCardModelStatus((prev) => {
      const next = { ...prev }
      if (selectedIdRef.current && cardDirtyEnabledRef.current.provider !== selectedIdRef.current) {
        cardDirtyEnabledRef.current = { provider: selectedIdRef.current, overrides: {} }
      }
      Object.keys(next).forEach((m) => {
        if (next[m].status === 'error') {
          next[m] = { ...next[m], enabled: false }
          if (selectedIdRef.current) {
            cardDirtyEnabledRef.current.overrides[m] = false
          }
        }
      })
      return next
    })
    showToast(t('providers.toast_disable_failed_ok'), 'success')
  }

  const parsePillsFromString = (str: string) => {
    const names = Array.from(
      new Set(
        str
          .split(/[,\uFF0C\s]+/)
          .map((s) => s.trim())
          .filter(Boolean)
      )
    )
    setModelPills((prev) => {
      const existingMap = new Map(prev.map((p) => [p.name, p]))
      return names.map((n) => existingMap.get(n) || { name: n, status: 'idle' as const })
    })
  }

  const syncPillsFromString = (str: string) => {
    const names = Array.from(
      new Set(
        str
          .split(/[,\uFF0C\s]+/)
          .map((s) => s.trim())
          .filter(Boolean)
      )
    )
    setModelPills((prev) => {
      const existingMap = new Map(prev.map((p) => [p.name, p]))
      return names.map((n) => existingMap.get(n) || { name: n, status: 'idle' as const })
    })
    setFormModels(names.join(', '))
  }

  const applyCredentialsJSONText = (rawText: string) => {
    setFormCredentialsJSON(rawText)
    const trimmed = rawText.trim()
    if (!trimmed || isMaskedSecretValue(trimmed)) return
    try {
      const parsed = JSON.parse(trimmed)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        const detectedProjectId =
          typeof parsed.project_id === 'string' && parsed.project_id.trim()
            ? parsed.project_id.trim()
            : typeof parsed.quota_project_id === 'string' && parsed.quota_project_id.trim()
              ? parsed.quota_project_id.trim()
              : ''
        if (detectedProjectId) {
          setFormProjectID((cur) => (cur.trim() ? cur : detectedProjectId))
        }
      }
    } catch {
      // Partial JSON while typing; full validation runs on save.
    }
  }

  const handleCredentialsFileUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    try {
      const text = await file.text()
      applyCredentialsJSONText(text)
      try {
        const parsed = JSON.parse(text.trim())
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          showToast(t('providers.credentials_json_invalid_format'), 'error')
        } else if (parsed.type !== 'service_account' && parsed.type !== 'authorized_user') {
          showToast(t('providers.credentials_json_invalid_type'), 'error')
        }
      } catch {
        showToast(t('providers.credentials_json_invalid_format'), 'error')
      }
    } catch (err: any) {
      showToast(t('providers.credentials_json_upload_error', { error: err?.message || String(err) }), 'error')
    }
  }

  const handleRevealCredentialsJSON = async () => {
    if (!formName || isRevealingCreds) return
    setIsRevealingCreds(true)
    try {
      const res = await api.getProviderSecret(formName)
      if (res && typeof res.credentials_json === 'string' && res.credentials_json.trim()) {
        setFormCredentialsJSON(res.credentials_json)
      }
    } catch (err: any) {
      showToast(t('providers.credentials_json_reveal_failed', { error: err?.message || String(err) }), 'error')
    } finally {
      setIsRevealingCreds(false)
    }
  }

  useEffect(() => {
    if (!isAddModalOpen || !isVertexProviderType(formType)) {
      setLocalGcpAdc(null)
      return
    }
    let cancelled = false
    api
      .discoverLocalGcpAdc()
      .then((res) => {
        if (!cancelled) {
          setLocalGcpAdc(res && res.found ? res : null)
        }
      })
      .catch(() => {
        if (!cancelled) setLocalGcpAdc(null)
      })
    return () => {
      cancelled = true
    }
  }, [isAddModalOpen, formType])

  const handleImportLocalGcpAdc = async () => {
    if (isImportingLocalAdc) return
    setIsImportingLocalAdc(true)
    try {
      const res = await api.importLocalGcpAdc()
      if (res && res.credentials_json) {
        setFormAuthType('credentials_json')
        applyCredentialsJSONText(res.credentials_json)
        if (res.project_id && res.project_id.trim()) {
          setFormProjectID((cur) => (cur.trim() ? cur : res.project_id!.trim()))
        }
        showToast(t('providers.local_adc_import_success'), 'success')
      }
    } catch (err: any) {
      showToast(t('providers.local_adc_import_failed', { error: err?.message || String(err) }), 'error')
    } finally {
      setIsImportingLocalAdc(false)
    }
  }

  const buildModalTestParams = (modelName: string) => {
    const isVertex = isVertexProviderType(formType)
    const isCredsMode = isVertex && formAuthType === 'credentials_json'
    if (isCredsMode) {
      const credsTrimmed = formCredentialsJSON.trim()
      return {
        project_id: formProjectID.trim(),
        location: formLocation.trim(),
        provider: formName,
        type: formType,
        auth_type: 'credentials_json',
        base_url: '',
        api_key: '',
        credentials_json: isMaskedSecretValue(credsTrimmed) ? '••••••••' : credsTrimmed,
        model: modelName,
      }
    }
    const isMaskedOrEmpty = !formApiKey || formApiKey.includes('•') || formApiKey.includes('*')
    return {
      project_id: formProjectID.trim(),
      ...(isVertex ? { location: formLocation.trim(), auth_type: 'api_key' } : {}),
      provider: formName,
      type: formType,
      base_url: formBaseURL,
      api_key: isMaskedOrEmpty ? '' : formApiKey.trim(),
      model: modelName,
    }
  }

  const nextUniqueProviderName = (base: string) => {
    const existing = new Set((rawConfig?.providers || []).map((p) => p.name.toLowerCase()))
    if (!existing.has(base.toLowerCase())) return base
    let idx = 2
    while (existing.has(`${base}-${idx}`.toLowerCase())) {
      idx++
    }
    return `${base}-${idx}`
  }

  const handleOpenAdd = () => {
    cancelModalBatchProbe()
    secretFetchSeqRef.current += 1
    setModalMode('add')
    setShowKey(false)
    setCopiedModalKey(false)
    setIsRevealingCreds(false)
    setNewModelInput('')
    setSelectedPreset('deepseek')
    setShowEndpointConfig(false)
    setFormName(nextUniqueProviderName('deepseek'))
    setFormLabel('')
    setFormType('openai_chat')
    setFormAuthType('api_key')
    setFormBaseURL('https://api.deepseek.com/v1')
    setFormApiKey('')
    setFormCredentialsJSON('')
    setFormProjectID('')
    setFormLocation('')
    setFormModels('deepseek-chat, deepseek-reasoner')
    setModelPills([
      { name: 'deepseek-chat', status: 'idle' },
      { name: 'deepseek-reasoner', status: 'idle' }
    ])
    setIsAddModalOpen(true)
  }

  useEffect(() => {
    if (openAddNonce && openAddNonce > 0) {
      handleOpenAdd()
      onAddNonceConsumed?.()
    }
  }, [openAddNonce, onAddNonceConsumed])

  useEffect(() => {
    if (openEditNonce && openEditNonce > 0) {
      // Wait for rawConfig to finish loading before opening the editor; otherwise
      // handleOpenEdit falls back to blank defaults and could overwrite base_url/models.
      if (!rawConfig) return
      // Close the drawer first: two modal dialogs mounting in the same
      // commit stack in tree order, and the drawer would end up above the
      // edit form, leaving it unclickable. One modal at a time.
      const targetId = selectedIdRef.current || initialSelectedId || ''
      setSelectedId('')
      handleOpenEdit(targetId || undefined)
      onEditNonceConsumed?.()
    }
  }, [openEditNonce, rawConfig, initialSelectedId, onEditNonceConsumed])

  const handleOpenAddSameType = (sourceId: string) => {
    cancelModalBatchProbe()
    secretFetchSeqRef.current += 1
    const src = rawConfig?.providers?.find((p) => p.name === sourceId)
    const basePrefix = sourceId.replace(/-\d+$/, '')
    setModalMode('add')
    setShowKey(false)
    setCopiedModalKey(false)
    setIsRevealingCreds(false)
    setNewModelInput('')
    const inferredPreset = src ? inferProviderPreset(src.type, src.base_url) : 'vertex'
    setSelectedPreset(inferredPreset)
    setShowEndpointConfig(!inferredPreset || inferredPreset === 'custom')
    setFormName(nextUniqueProviderName(basePrefix))
    setFormLabel('')
    setFormType(src ? normalizeFormProviderType(src.type) : 'gcp_vertex_ai')
    setFormAuthType(src ? inferProviderAuthType(src) : 'api_key')
    setFormBaseURL(src?.base_url || '')
    setFormApiKey('')
    setFormCredentialsJSON('')
    setFormProjectID('')
    setFormLocation(src?.location || '')
    const models = src?.models?.length ? src.models : ['gemini-2.5-pro', 'gemini-2.5-flash']
    setFormModels(models.join(', '))
    setModelPills(models.map((m) => ({ name: m, status: 'idle' as const })))
    setIsAddModalOpen(true)
  }

  const handleTestSingleModel = async (modelName: string) => {
    const cat = getModelCategoryInfo(modelName)
    if (!cat.isChat) {
      setModelPills((prev) =>
        prev.map((p) =>
          p.name === modelName
            ? { ...p, status: 'idle', error: cat.desc }
            : p
        )
      )
      showToast(t('providers.toast_skip_non_chat', { model: modelName, label: cat.label, desc: cat.desc }), 'info')
      return
    }

    setModelPills((prev) =>
      prev.map((p) => (p.name === modelName ? { ...p, status: 'testing', error: undefined } : p))
    )

    try {
      const res = await api.testModel(buildModalTestParams(modelName))
      setModelPills((prev) =>
        prev.map((p) =>
          p.name === modelName
            ? {
              ...p,
              status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'idle' : 'error',
              latency: res.latency_ms,
              error: res.error,
            }
            : p
        )
      )
    } catch (err: any) {
      setModelPills((prev) =>
        prev.map((p) =>
          p.name === modelName ? { ...p, status: 'error', error: err.message || String(err) } : p
        )
      )
    }
  }

  const handleBatchTestAll = async () => {
    if (modelPills.length === 0) return

    modalBatchAbortRef.current?.abort()
    const runId = ++modalBatchRunRef.current
    const controller = new AbortController()
    modalBatchAbortRef.current = controller

    setIsBatchTesting(true)

    const chatPills = modelPills.filter((p) => getModelCategoryInfo(p.name).isChat)

    setModalBatchProgress({
      total: chatPills.length,
      completed: 0,
      available: 0,
      unavailable: 0,
    })

    setModelPills((prev) =>
      prev.map((p) => {
        const cat = getModelCategoryInfo(p.name)
        if (cat.isChat) {
          return { ...p, status: 'testing', error: undefined }
        }
        return { ...p, status: 'idle', error: cat.desc }
      })
    )

    let completedCount = 0
    let availableCount = 0
    let unavailableCount = 0

    const isVertex = isVertexProviderType(formType)
    for (let i = 0; i < chatPills.length; i++) {
      if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
      if (isVertex && i > 0) {
        await sleepWithSignal(1000, controller.signal)
        if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
      }
      const item = chatPills[i]
      let probeOutcome: 'healthy' | 'error' | 'skipped' = 'error'
      try {
        const res = await api.testModel(buildModalTestParams(item.name), { signal: controller.signal })
        if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
        probeOutcome = res.status
        setModelPills((prev) =>
          prev.map((p) =>
            p.name === item.name
              ? {
                ...p,
                status: res.status === 'healthy' ? 'success' : res.status === 'skipped' ? 'idle' : 'error',
                latency: res.latency_ms,
                error: res.error,
              }
              : p
          )
        )
      } catch (err: any) {
        if (runId !== modalBatchRunRef.current || controller.signal.aborted || err?.name === 'AbortError') return
        probeOutcome = 'error'
        setModelPills((prev) =>
          prev.map((p) =>
            p.name === item.name ? { ...p, status: 'error', error: err.message || String(err) } : p
          )
        )
      }
      if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
      completedCount++
      if (probeOutcome === 'healthy') {
        availableCount++
      } else if (probeOutcome === 'error') {
        unavailableCount++
      }
      setModalBatchProgress({
        total: chatPills.length,
        completed: completedCount,
        available: availableCount,
        unavailable: unavailableCount,
      })
    }
    if (runId !== modalBatchRunRef.current || controller.signal.aborted) return
    modalBatchAbortRef.current = null
    setIsBatchTesting(false)
    showToast(
      t('providers.toast_batch_done', {
        total: chatPills.length,
        avail: availableCount,
        unavail: unavailableCount,
      }),
      availableCount > 0 ? 'success' : 'error'
    )
  }

  const handleRemoveFailedModels = () => {
    const keep = modelPills.filter((p) => p.status !== 'error')
    setModelPills(keep)
    setFormModels(keep.map((p) => p.name).join(', '))
    showToast(t('providers.toast_removed_failed_pills', { count: keep.length }), 'success')
  }

  const handleRemoveSinglePill = (nameToRemove: string) => {
    const next = modelPills.filter((p) => p.name !== nameToRemove)
    setModelPills(next)
    setFormModels(next.map((p) => p.name).join(', '))
  }

  const handleAddCustomPill = () => {
    const trimmed = newModelInput.trim()
    if (!trimmed) return
    if (!modelPills.some((p) => p.name === trimmed)) {
      const next = [...modelPills, { name: trimmed, status: 'idle' as const }]
      setModelPills(next)
      setFormModels(next.map((p) => p.name).join(', '))
    }
    setNewModelInput('')
  }

  const handleFetchModels = async () => {
    const isMaskedOrEmpty = !formApiKey || formApiKey.includes('•') || formApiKey.includes('*')
    if (modalMode === 'add' && isMaskedOrEmpty && !isVertexProviderType(formType)) {
      showToast(t('providers.toast_enter_key_before_fetch'), 'error')
      return
    }
    const apiKeyToSend = isMaskedOrEmpty ? '' : formApiKey.trim()
    setIsFetchingModels(true)
    try {
      const res = await api.fetchProviderModels({
        name: formName,
        type: formType,
        base_url: formBaseURL,
        api_key: apiKeyToSend,
      })
      if (res && res.models && res.models.length > 0) {
        setFormModels(res.models.join(', '))
        setModelPills(res.models.map((m) => ({ name: m, status: 'idle' })))
        showToast(t('providers.toast_fetch_pills_ok', { count: res.count }), 'success')
      } else {
        showToast(t('providers.toast_fetch_empty'), 'error')
      }
    } catch (err: any) {
      let msg = err.message || String(err)
      if (msg.includes('401') || msg.includes('Authentication Fails')) {
        msg = t('providers.err_auth_401')
      }
      showToast(t('providers.toast_fetch_err', { err: msg }), 'error')
    } finally {
      setIsFetchingModels(false)
    }
  }

  const handleOpenEdit = (targetId?: string) => {
    cancelModalBatchProbe()
    const seq = ++secretFetchSeqRef.current
    const id = targetId || selectedProvider?.id || ''
    const p = rawConfig?.providers?.find((item) => item.name === id)
    setModalMode('edit')
    setShowEndpointConfig(true)
    setShowKey(false)
    setCopiedModalKey(false)
    setNewModelInput('')
    if (p) {
      const initialKey = p.api_key || ''
      setFormName(p.name)
      setFormLabel(p.label || '')
      setFormType(normalizeFormProviderType(p.type))
      setFormAuthType(inferProviderAuthType(p))
      setFormBaseURL(p.base_url || '')
      setFormApiKey(initialKey)
      setFormCredentialsJSON(p.credentials_json || '')
      setFormProjectID(p.project_id || '')
      setFormLocation(p.location || '')
      setIsRevealingCreds(false)
      const models = p.models || []
      setFormModels(models.join(', '))
      setModelPills(models.map((m) => ({ name: m, status: 'idle' })))
      api
        .getProviderSecret(p.name)
        .then((res) => {
          if (seq === secretFetchSeqRef.current && res && typeof res.api_key === 'string') {
            if (originalDraft.current) {
              const baseline = JSON.parse(originalDraft.current)
              baseline[5] = res.api_key
              originalDraft.current = JSON.stringify(baseline)
            }
            setFormApiKey((cur) => (cur === initialKey ? res.api_key : cur))
          }
        })
        .catch(() => { })
    } else {
      setFormName(id)
      setFormLabel('')
      setFormType('openai_chat')
      setFormAuthType('api_key')
      setFormBaseURL(selectedProvider?.apiUrl || '')
      setFormApiKey('')
      setFormCredentialsJSON('')
      setFormProjectID(selectedProvider?.projectId || '')
      setFormLocation(selectedProvider?.location || '')
      setIsRevealingCreds(false)
      setFormModels('')
      setModelPills([])
    }
    setIsAddModalOpen(true)
  }

  const getEffectiveActiveList = (cfg: GatewayConfig): string[] => {
    if (cfg.active_providers == null) {
      return (cfg.providers || []).map((p) => p.name)
    }
    return cfg.active_providers
  }

  const [deleteConfirmName, setDeleteConfirmName] = useState<string | null>(null)
  const [bulkDeleteConfirmIds, setBulkDeleteConfirmIds] = useState<string[] | null>(null)

  const handleDeleteProvider = (providerName: string) => {
    if (!providerName || isSaving) return
    setDeleteConfirmName(providerName)
  }

  const confirmDeleteProvider = async () => {
    const providerName = deleteConfirmName
    if (!providerName || isSaving) return
    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config
      const updatedProviders = (current.providers || []).filter((p) => p.name !== providerName)
      const updatedActive = getEffectiveActiveList(current).filter((name) => name !== providerName)
      const newConfig: GatewayConfig = {
        ...current,
        providers: updatedProviders,
        active_providers: updatedActive
      }
      await api.saveConfig(newConfig)
      await loadConfigData(true)
      if (selectedId === providerName) {
        setSelectedId(updatedProviders[0]?.name || '')
        setTestResult('')
      }
      setDeleteConfirmName(null)
      setIsAddModalOpen(false)
      showToast(t('providers.delete_success', { name: providerName }), 'success')
    } catch (err: any) {
      showToast(t('providers.delete_failed', { error: err.message || t('providers.gateway_error_hint') }), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const confirmBulkDeleteProviders = async () => {
    const ids = bulkDeleteConfirmIds
    if (!ids || ids.length === 0 || isSaving) return
    setIsSaving(true)
    try {
      const removeSet = new Set(ids)
      const current = (await api.getConfig()).config
      const updatedProviders = (current.providers || []).filter((p) => !removeSet.has(p.name))
      const updatedActive = getEffectiveActiveList(current).filter((name) => !removeSet.has(name))
      await api.saveConfig({
        ...current,
        providers: updatedProviders,
        active_providers: updatedActive,
      })
      await loadConfigData(true)
      setCheckedProviderIds((prev) => prev.filter((id) => !removeSet.has(id)))
      if (selectedId && removeSet.has(selectedId)) {
        setSelectedId('')
        setTestResult('')
      }
      setBulkDeleteConfirmIds(null)
      showToast(t('providers.bulk_delete_success', { count: ids.length }), 'success')
    } catch (err: any) {
      showToast(t('providers.delete_failed', { error: err.message || t('providers.gateway_error_hint') }), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const handleToggleProviderEnabled = async (providerName: string, nextEnabled: boolean) => {
    if (isSaving) return
    if (nextEnabled) {
      const target = providers.find((item) => item.id === providerName)
      if (target && target.hasCredentials === false) {
        showToast(t('providers.toast_need_api_key_before_enable'), 'info')
        handleOpenEdit(providerName)
        return
      }
    }
    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config
      const currentActive = getEffectiveActiveList(current)
      let updatedActive: string[]
      if (nextEnabled) {
        updatedActive = currentActive.some((n) => n.toLowerCase() === providerName.toLowerCase())
          ? currentActive
          : [...currentActive, providerName]
      } else {
        updatedActive = currentActive.filter((n) => n.toLowerCase() !== providerName.toLowerCase())
      }
      await api.saveConfig({
        ...current,
        active_providers: updatedActive,
      })
      await loadConfigData(true)
      showToast(
        nextEnabled
          ? t('providers.toast_provider_enabled', { name: providerName })
          : t('providers.toast_provider_disabled', { name: providerName }),
        nextEnabled ? 'success' : 'info'
      )
    } catch (err: any) {
      showToast(err.message || t('providers.toast_toggle_err'), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const handleSetPrimaryProvider = async (providerName: string) => {
    if (isSaving) return
    const target = providers.find((item) => item.id === providerName)
    if (target && target.hasCredentials === false) {
      showToast(t('providers.toast_need_api_key_before_enable'), 'info')
      handleOpenEdit(providerName)
      return
    }
    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config
      const rest = getEffectiveActiveList(current).filter((n) => n.toLowerCase() !== providerName.toLowerCase())
      const updatedActive = [providerName, ...rest]
      await api.saveConfig({
        ...current,
        active_providers: updatedActive,
      })
      await loadConfigData(true)
      showToast(t('providers.toast_set_primary_ok', { name: providerName }), 'success')
    } catch (err: any) {
      showToast(err.message || t('providers.toast_set_primary_err'), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  const loadConfigData = async (notifyParent = false) => {
    setConfigLoadError(null)
    try {
      const [res, statsRes] = await Promise.all([api.getConfig(), api.getStats().catch(() => null)])
      if (res && res.config) {
        setRawConfig(res.config)
      }
      if (statsRes?.providers) {
        const nextHealth: Record<string, ProviderHealth> = {}
        statsRes.providers.forEach((hp) => {
          if (hp?.name) nextHealth[hp.name] = hp
        })
        setLiveProviderHealth(nextHealth)
      }
      if (notifyParent) {
        void onConfigSaved?.()
      }
    } catch (e: any) {
      console.error(e)
      setConfigLoadError(e?.message || t('common.err_read_config'))
    } finally {
      setLoadingConfig(false)
    }
  }

  useEffect(() => {
    loadConfigData()
  }, [])

  const updateMenuPosition = useCallback((id: string) => {
    const el = menuTriggerRefs.current[id]
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const right = Math.max(8, vw - rect.right)
    const spaceBelow = vh - rect.bottom - 12
    const spaceAbove = rect.top - 12
    if (spaceBelow < 240 && spaceAbove > spaceBelow) {
      setMenuPos({ bottom: vh - rect.top + 6, right })
    } else {
      setMenuPos({ top: rect.bottom + 6, right })
    }
  }, [])

  useEffect(() => {
    if (!openMenuId) return
    updateMenuPosition(openMenuId)
    const handleOutsideClick = (e: MouseEvent) => {
      const target = e.target as Node
      if (menuRef.current?.contains(target)) return
      const trigger = menuTriggerRefs.current[openMenuId]
      if (trigger?.contains(target)) return
      setOpenMenuId(null)
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpenMenuId(null)
    }
    const handleScrollOrResize = () => updateMenuPosition(openMenuId)
    window.addEventListener('mousedown', handleOutsideClick)
    window.addEventListener('keydown', handleKeyDown)
    window.addEventListener('resize', handleScrollOrResize)
    window.addEventListener('scroll', handleScrollOrResize, true)
    return () => {
      window.removeEventListener('mousedown', handleOutsideClick)
      window.removeEventListener('keydown', handleKeyDown)
      window.removeEventListener('resize', handleScrollOrResize)
      window.removeEventListener('scroll', handleScrollOrResize, true)
    }
  }, [openMenuId, updateMenuPosition])

  const formatLastTested = useCallback(
    (modelStatus?: Record<string, { available: boolean; updated_at?: number }>) => {
      if (!modelStatus) return t('providers.status_untested')
      let latestTs = 0
      Object.values(modelStatus).forEach((st) => {
        if (st && typeof st.updated_at === 'number' && st.updated_at > latestTs) {
          latestTs = st.updated_at
        }
      })
      if (!latestTs) return t('providers.status_untested')
      const diffSec = Math.max(0, Math.floor(Date.now() / 1000) - latestTs)
      if (diffSec < 60) return t('providers.just_now')
      if (diffSec < 3600) return t('providers.minutes_ago', { n: Math.floor(diffSec / 60) })
      if (diffSec < 86400) return t('providers.hours_ago', { n: Math.floor(diffSec / 3600) })
      return new Date(latestTs * 1000).toLocaleDateString()
    },
    [t]
  )

  const providers: ProviderItem[] = useMemo(() => {
    if (!rawConfig || !rawConfig.providers) {
      return []
    }
    const activeList = rawConfig.active_providers || []
    return rawConfig.providers.map((p) => {
      let icon = <Server className="w-5 h-5 shrink-0 text-label-violet-500" />
      let typeLabel = t('providers.type_openai_compat')
      const lowerNameForIcon = p.name.toLowerCase()
      const lowerBaseForIcon = (p.base_url || '').toLowerCase()
      if (lowerNameForIcon.includes('gcp') || p.type.includes('vertex')) {
        icon = <GcpIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Google Cloud'
      } else if (lowerNameForIcon.includes('aistudio') || p.type.includes('studio') || lowerNameForIcon.includes('gemini')) {
        icon = <AiStudioIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'AI Studio'
      } else if (lowerNameForIcon.includes('openrouter') || lowerBaseForIcon.includes('openrouter.ai')) {
        icon = <OpenRouterIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'OpenRouter'
      } else if (lowerNameForIcon.includes('nvidia') || lowerBaseForIcon.includes('nvidia.com')) {
        icon = <NvidiaIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'NVIDIA'
      } else if (lowerNameForIcon.includes('deepseek') || lowerBaseForIcon.includes('deepseek.com')) {
        icon = <DeepSeekIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'DeepSeek'
      } else if (lowerNameForIcon.includes('opencode') || lowerBaseForIcon.includes('opencode.ai')) {
        icon = <OpenCodeMark className="w-4 h-4 shrink-0 text-label-slate-800" />
        typeLabel = lowerBaseForIcon.includes('/go/') || lowerNameForIcon.includes('opencode-go') ? 'OpenCode Go' : 'OpenCode'
      } else if (lowerNameForIcon.includes('groq') || lowerBaseForIcon.includes('groq.com')) {
        icon = <GroqIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Groq'
      } else if (p.type === 'anthropic' || p.type === 'anthropic_messages' || p.type === 'anthropic_compatible' || lowerNameForIcon.includes('anthropic')) {
        icon = <AnthropicIcon className="w-5 h-5 shrink-0" />
        typeLabel = 'Anthropic Messages'
      } else if (lowerNameForIcon.includes('openai') || lowerBaseForIcon.includes('api.openai.com')) {
        icon = <OpenAIIcon className="w-5 h-5 shrink-0 text-label-slate-800" />
        typeLabel = p.type === 'openai_responses' ? 'Responses API' : 'Chat Completions'
      } else if (p.type === 'openai_chat') {
        typeLabel = 'Chat Completions'
      } else if (p.type === 'openai_responses') {
        typeLabel = 'Responses API'
      }

      const availableModelsCount = p.models?.filter((m) => {
        if (p.model_status?.[m] !== undefined) {
          return p.model_status[m].available
        }
        return true
      }).length || 0

      const lowerName = p.name.toLowerCase()
      const isGcp = isVertexProviderType(p.type) || lowerName === 'gcp' || lowerName.startsWith('gcp-')
      const isAiStudio = isAiStudioProviderType(p.type)
      const effectiveAuth = isGcp ? inferProviderAuthType(p) : undefined
      const resolvedLocation = isGcp ? (p.location?.trim() || 'global') : ''
      let resolvedApiUrl = p.base_url || ''
      if (isGcp && effectiveAuth === 'credentials_json') {
        resolvedApiUrl = vertexHostForLocation(resolvedLocation)
      } else if (isAiStudio && !resolvedApiUrl) {
        resolvedApiUrl = 'https://generativelanguage.googleapis.com'
      } else if (isGcp && !resolvedApiUrl) {
        resolvedApiUrl = vertexHostForLocation(resolvedLocation)
      } else if ((p.type === 'anthropic' || p.type === 'anthropic_messages' || p.type === 'anthropic_compatible') && !resolvedApiUrl) {
        resolvedApiUrl = 'https://api.anthropic.com'
      } else if (!resolvedApiUrl) {
        resolvedApiUrl = 'https://api.openai.com/v1'
      }

      const isLocalEndpoint = !isGcp && !isAiStudioProviderType(p.type) && isLocalNoAuthEndpoint(resolvedApiUrl)
      const hasCredentials = isGcp
        ? effectiveAuth === 'credentials_json'
          ? Boolean((p.credentials_json || '').trim())
          : Boolean((p.api_key || '').trim())
        : isLocalEndpoint || Boolean((p.api_key || '').trim())

      const missingApiKey = !isGcp && !p.api_key && !isLocalEndpoint
      const providerUrlInput = {
        cloudId: p.cloud_id,
        source: p.source,
        name: p.name,
        baseUrl: resolvedApiUrl,
        type: p.type,
      }
      const getApiKeyUrl = resolveFreeLLMProviderUrl(providerUrlInput, 'get_key')
      const providerGuideUrl = resolveFreeLLMProviderUrl(providerUrlInput, 'provider_guide')

      const resolvedAuthMethod = isGcp
        ? effectiveAuth === 'credentials_json'
          ? hasCredentials
            ? t('providers.auth_method_service_account')
            : t('providers.missing_credentials_warning')
          : p.api_key
            ? t('providers.auth_method_api_key')
            : t('providers.missing_credentials_warning')
        : p.api_key
          ? t('providers.auth_method_api_key')
          : isLocalEndpoint
            ? t('providers.auth_method_none')
            : t('providers.auth_method_missing_key')

      const activeRank = activeList.findIndex((n) => n.toLowerCase() === lowerName)
      const isEnabled = hasCredentials && (rawConfig.active_providers == null ? true : activeRank !== -1)

      const modelSet = new Set(p.models || [])
      const statusEntries = p.model_status
        ? Object.entries(p.model_status)
            .filter(([m]) => modelSet.size === 0 || modelSet.has(m))
            .map(([, st]) => st)
        : []
      const nonDeprecatedStatusEntries = statusEntries.filter(
        (st) => !(st.available === false && st.error?.startsWith('cloud_deprecated:'))
      )
      const runtimeHealth = liveProviderHealth[p.name]
      let derivedStatus: 'normal' | 'error' | 'untested' = 'untested'
      if (isGcp && !hasCredentials) {
        derivedStatus = 'error'
      } else if (runtimeHealth?.status === 'degraded') {
        derivedStatus = 'error'
      } else if (nonDeprecatedStatusEntries.length > 0) {
        const anyAvail = nonDeprecatedStatusEntries.some((st) => st.available !== false)
        derivedStatus = anyAvail ? 'normal' : 'error'
      } else if (statusEntries.length > 0 && availableModelsCount === 0 && (p.models?.length ?? 0) > 0) {
        derivedStatus = 'error'
      } else if (runtimeHealth?.status === 'healthy') {
        derivedStatus = 'normal'
      }

      return {
        id: p.name,
        label: p.label,
        name: formatProviderLabel(p),
        type: typeLabel,
        source: p.source || 'manual',
        rawType: p.type,
        isGcp,
        isAiStudio,
        enabled: isEnabled,
        status: derivedStatus,
        priority: isEnabled ? `P${activeRank >= 0 ? activeRank + 1 : 1}` : 'OFF',
        modelsCount: availableModelsCount,
        lastTested: formatLastTested(p.model_status),
        icon,
        projectId: p.project_id || '',
        authMethod: resolvedAuthMethod,
        authType: effectiveAuth,
        hasCredentials,
        missingApiKey,
        getApiKeyUrl,
        providerGuideUrl,
        location: resolvedLocation,
        apiUrl: resolvedApiUrl,
      }
    })
  }, [rawConfig, liveProviderHealth, t, formatLastTested])

  const closeDetailDrawer = () => {
    const shouldRestoreFocus = lastRowWasKeyboard.current
    lastRowWasKeyboard.current = false
    setSelectedId('')
    if (shouldRestoreFocus) {
      requestAnimationFrame(() => {
        lastRow.current?.focus({ preventScroll: true })
      })
    }
  }
  const selectedProvider = selectedId ? providers.find((p) => p.id === selectedId) : undefined

  useEffect(() => {
    if (activeTab !== 'logs' || !selectedProvider) return
    let current = true
    const id = selectedProvider.id
    setLogResponse(null)
    api.getLogs({ provider: id, page: 1, page_size: 10 })
      .then(res => { if (current) setLogResponse({ id, items: res.items || [] }) })
      .catch(() => { if (current) setLogResponse({ id, items: [], failed: true }) })
    return () => { current = false }
  }, [activeTab, selectedProvider?.id])

  const loadingLogs = logResponse?.id !== selectedId
  const providerLogs = logResponse?.id === selectedId ? logResponse.items : []
  const testing = Boolean(connectionTests[selectedId]?.busy)
  const testResult = connectionTests[selectedId]?.message || ''
  const setTestResult = (message: string) => setConnectionTests(prev => ({
    ...prev, [selectedId]: { ...prev[selectedId], message }
  }))
  const handleTestConnection = async (targetId?: string) => {
    const target = targetId || selectedProvider?.id
    if (!target || connectionTests[target]?.busy) return
    setSelectedId(target)
    if (!cardBatchTesting) {
      setCardBatchProgress(null)
    }
    setConnectionTests(prev => ({ ...prev, [target]: { busy: true, message: '' } }))
    setRowTestResults(prev => ({ ...prev, [target]: { status: 'testing' } }))
    let message: string
    let ok = false
    let latencyMs: number | undefined
    let failErr: string | undefined
    try {
      const res = await api.testProvider(target)
      ok = res.status === 'healthy' && !res.error
      latencyMs = res.latency_ms
      failErr = res.error || res.status || 'Error'
      const modelTag = res.model ? ` (${res.model})` : ''
      message = ok
        ? `${t('providers.test_success')}${modelTag}: ${res.latency_ms}ms`
        : `${t('providers.test_failed')}${modelTag}: ${failErr}`
      if (res.model) {
        applyLocalModelProbeStatus(target, res.model, {
          available: ok,
          latencyMs: res.latency_ms,
          error: res.error,
          updatedAt: res.updated_at,
        })
        if (selectedIdRef.current === target) {
          setCardModelStatus((prev) => {
            if (!prev[res.model!]) return prev
            return {
              ...prev,
              [res.model!]: {
                ...prev[res.model!],
                status: ok ? 'success' : 'error',
                latency: res.latency_ms,
                error: res.error,
                enabled: ok ? true : false,
              },
            }
          })
        }
      }
      if (res.provider_disabled) {
        applyLocalProviderDisabled(target)
        showToast(t('providers.toast_auto_disabled_zero_models', { name: target }), 'info')
      }
      setLiveProviderHealth((prev) => ({
        ...prev,
        [target]: {
          ...(prev[target] || { name: target, type: '', active: !res.provider_disabled, success_rate: ok ? 100 : 0 }),
          status: ok ? 'healthy' : 'degraded',
          last_error: ok ? '' : failErr || '',
          last_latency_ms: res.latency_ms || 0,
        },
      }))
      void onConfigSaved?.()
      if (!ok) {
        // Refresh full config if server marked intermediate 404 candidates unavailable before final result.
        void loadConfigData()
      }
    } catch (err: any) {
      failErr = err.message || 'Timeout'
      message = `${t('providers.test_failed')}: ${failErr}`
    }
    setConnectionTests(prev => ({ ...prev, [target]: { busy: false, message, ok } }))
    setRowTestResults(prev => ({
      ...prev,
      [target]: ok ? { status: 'ok', latencyMs } : { status: 'fail', error: failErr },
    }))
  }

  const handleBulkTestProviders = async (targetIds: string[]) => {
    if (bulkTesting || targetIds.length === 0) return
    bulkAbortRef.current = false
    setBulkTesting(true)
    setBulkProgress({ done: 0, total: targetIds.length, ok: 0, fail: 0 })

    let cursor = 0
    let done = 0
    let okCount = 0
    let failCount = 0
    const concurrency = Math.min(3, targetIds.length)

    const worker = async () => {
      while (!bulkAbortRef.current) {
        const idx = cursor++
        if (idx >= targetIds.length) break
        const id = targetIds[idx]
        setRowTestResults((prev) => ({ ...prev, [id]: { status: 'testing' } }))
        try {
          const res = await api.testProvider(id)
          if (res.status === 'healthy' && !res.error) {
            okCount++
            setRowTestResults((prev) => ({ ...prev, [id]: { status: 'ok', latencyMs: res.latency_ms } }))
          } else {
            failCount++
            if (res.provider_disabled) {
              applyLocalProviderDisabled(id)
            }
            setRowTestResults((prev) => ({
              ...prev,
              [id]: { status: 'fail', error: res.error || res.status || 'Error' },
            }))
          }
        } catch (e: any) {
          failCount++
          setRowTestResults((prev) => ({
            ...prev,
            [id]: { status: 'fail', error: e?.message || 'Timeout' },
          }))
        }
        done++
        setBulkProgress({ done, total: targetIds.length, ok: okCount, fail: failCount })
      }
    }

    await Promise.all(Array.from({ length: concurrency }, () => worker()))
    setBulkTesting(false)
    await loadConfigData()
    if (bulkAbortRef.current) {
      showToast(
        t('providers.toast_bulk_test_stopped', { done, total: targetIds.length, ok: okCount, fail: failCount }),
        'info'
      )
    } else {
      showToast(
        t('providers.toast_bulk_test_done', { ok: okCount, fail: failCount }),
        failCount > 0 ? 'info' : 'success'
      )
    }
  }

  // Apply preset and auto-allocate a unique ID (e.g. gcp, gcp-2, gcp-3).
  const applyPreset = (preset: ProviderPresetId) => {
    if (isSaving || isBatchTesting) return
    const hadUserInput = Boolean(
      formApiKey.trim() ||
        formCredentialsJSON.trim() ||
        formLabel.trim() ||
        formProjectID.trim() ||
        newModelInput.trim()
    )
    if (!hadUserInput) {
      originalDraft.current = ''
    }
    setSelectedPreset(preset)
    setShowEndpointConfig(preset === 'custom')
    setFormAuthType('api_key')
    setFormCredentialsJSON('')
    setFormProjectID('')
    setFormLocation('')
    const setPresetModels = (csv: string) => {
      setFormModels(csv)
      const list = csv.split(',').map((s) => s.trim()).filter(Boolean)
      setModelPills(list.map((m) => ({ name: m, status: 'idle' as const })))
    }
    switch (preset) {
      case 'deepseek':
        setFormName(nextUniqueProviderName('deepseek'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.deepseek.com/v1')
        setPresetModels('deepseek-chat, deepseek-reasoner')
        break
      case 'anthropic':
        setFormName(nextUniqueProviderName('anthropic'))
        setFormType('anthropic')
        setFormBaseURL('https://api.anthropic.com')
        setPresetModels('claude-sonnet-4-6, claude-haiku-4-5')
        break
      case 'openai_chat':
        setFormName(nextUniqueProviderName('openai-chat'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.openai.com/v1')
        setPresetModels('gpt-4o, gpt-4o-mini, o1, o3-mini')
        break
      case 'openai_responses':
        setFormName(nextUniqueProviderName('openai-responses'))
        setFormType('openai_responses')
        setFormBaseURL('https://api.openai.com/v1')
        setPresetModels('gpt-4o, gpt-4o-mini, o1, o3-mini')
        break
      case 'openrouter':
        setFormName(nextUniqueProviderName('openrouter'))
        setFormType('openai_chat')
        setFormBaseURL('https://openrouter.ai/api/v1')
        setPresetModels('anthropic/claude-3.5-sonnet, meta-llama/llama-3.3-70b-instruct')
        break
      case 'groq':
        setFormName(nextUniqueProviderName('groq'))
        setFormType('openai_chat')
        setFormBaseURL('https://api.groq.com/openai/v1')
        setPresetModels('llama-3.3-70b-versatile, openai/gpt-oss-120b')
        break
      case 'opencode':
        setFormName(nextUniqueProviderName('opencode'))
        setFormType('openai_chat')
        setFormBaseURL('https://opencode.ai/zen/v1')
        setPresetModels('big-pickle, deepseek-v4.1-flash-free')
        break
      case 'opencode_go':
        setFormName(nextUniqueProviderName('opencode-go'))
        setFormType('openai_chat')
        setFormBaseURL('https://opencode.ai/inference/go/openai/v1')
        setPresetModels('deepseek-v4.1-flash, glm-5.3, kimi-k3.1-pro, minimax-m4')
        break
      case 'aistudio':
        setFormName(nextUniqueProviderName('aistudio'))
        setFormType('google_ai_studio')
        setFormBaseURL('https://generativelanguage.googleapis.com')
        setPresetModels('gemini-2.5-flash, gemini-2.5-pro')
        break
      case 'vertex':
        setFormName(nextUniqueProviderName('gcp'))
        setFormType('gcp_vertex_ai')
        setFormAuthType('api_key')
        setFormCredentialsJSON('')
        setFormLocation('')
        setFormBaseURL('https://aiplatform.googleapis.com')
        setPresetModels('gemini-2.5-pro, gemini-2.5-flash')
        break
      case 'nvidia':
        setFormName(nextUniqueProviderName('nvidia'))
        setFormType('openai_chat')
        setFormBaseURL('https://integrate.api.nvidia.com/v1')
        setPresetModels('meta/llama-3.3-70b-instruct, deepseek-ai/deepseek-r1')
        break
      case 'custom':
        setFormName('')
        setFormType('openai_chat')
        setFormBaseURL('')
        setPresetModels('')
        break
    }
  }

  const handleSaveUpstream = async (e: React.FormEvent) => {
    e.preventDefault()
    if (isBatchTesting) {
      showToast(t('providers.toast_wait_batch_test'), 'info')
      return
    }
    if (!formName.trim()) {
      showToast(t('providers.toast_name_required'), 'error')
      return
    }

    const isVertex = isVertexProviderType(formType)
    const isCredsMode = isVertex && formAuthType === 'credentials_json'
    const credsTrimmed = formCredentialsJSON.trim()
    let resolvedProjectId = formProjectID.trim()

    if (isCredsMode) {
      if (!credsTrimmed) {
        showToast(t('providers.credentials_json_invalid_empty'), 'error')
        return
      }
      if (!isMaskedSecretValue(credsTrimmed)) {
        let parsed: any
        try {
          parsed = JSON.parse(credsTrimmed)
        } catch {
          showToast(t('providers.credentials_json_invalid_format'), 'error')
          return
        }
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          showToast(t('providers.credentials_json_invalid_format'), 'error')
          return
        }
        if (parsed.type !== 'service_account' && parsed.type !== 'authorized_user') {
          showToast(t('providers.credentials_json_invalid_type'), 'error')
          return
        }
        const jsonProjectId =
          typeof parsed.project_id === 'string' && parsed.project_id.trim()
            ? parsed.project_id.trim()
            : typeof parsed.quota_project_id === 'string' && parsed.quota_project_id.trim()
              ? parsed.quota_project_id.trim()
              : ''
        if (!resolvedProjectId && !jsonProjectId) {
          showToast(t('providers.credentials_json_project_id_required'), 'error')
          return
        }
        if (!resolvedProjectId && jsonProjectId) {
          resolvedProjectId = jsonProjectId
        }
      }
    }

    setIsSaving(true)
    try {
      const current = (await api.getConfig()).config || rawConfig
      if (!current) {
        throw new Error(t('common.err_read_config'))
      }
      const rawModelText = newModelInput.trim()
        ? `${formModels}, ${newModelInput.trim()}`
        : formModels
      const modelList = Array.from(
        new Set(
          rawModelText
            .split(/[,\uFF0C\s]+/)
            .map((m) => m.trim())
            .filter(Boolean)
        )
      )

      const buildMergedModelStatus = (prevStatus?: Record<string, any>) => {
        const merged: Record<string, any> = { ...(prevStatus || {}) }
        const nowTs = Math.floor(Date.now() / 1000)
        modelPills.forEach((pill) => {
          if (pill.status === 'success') {
            merged[pill.name] = {
              available: true,
              latency_ms: pill.latency,
              updated_at: nowTs,
            }
          } else if (pill.status === 'error') {
            merged[pill.name] = {
              available: false,
              error: pill.error,
              updated_at: nowTs,
            }
          }
        })
        return Object.keys(merged).length > 0 ? merged : undefined
      }

      const isAiStudioForm = isAiStudioProviderType(formType)
      if (modalMode === 'edit') {
        const targetExisting = (current.providers || []).find((p) => p.name === formName.trim())
        const isLocalEditEndpoint = !isVertex && !isAiStudioForm && isLocalNoAuthEndpoint(formBaseURL.trim())
        if (!isCredsMode && !isLocalEditEndpoint && !formApiKey.trim() && !(targetExisting?.api_key || '').trim()) {
          showToast(t('providers.toast_api_key_required'), 'error')
          setIsSaving(false)
          return
        }

        const targetLowerName = (targetExisting?.name || '').trim().toLowerCase()
        const targetIsVertex = targetExisting
          ? isVertexProviderType(targetExisting.type) || targetLowerName === 'gcp' || targetLowerName.startsWith('gcp-')
          : false
        const targetIsAiStudio = targetExisting ? isAiStudioProviderType(targetExisting.type) : false
        const hadCredsBefore = targetExisting
          ? targetIsVertex
            ? inferProviderAuthType(targetExisting) === 'credentials_json'
              ? Boolean((targetExisting.credentials_json || '').trim())
              : Boolean((targetExisting.api_key || '').trim())
            : (!targetIsAiStudio && isLocalNoAuthEndpoint(targetExisting.base_url || '')) || Boolean((targetExisting.api_key || '').trim())
          : false

        const mergedEditStatus = buildMergedModelStatus(targetExisting?.model_status)
        const finalEditModels = modelList.length > 0 ? modelList : (targetExisting?.models || [])
        const ranModalProbes = modelPills.some((p) => p.status === 'success' || p.status === 'error')
        const zeroAvailAfterEdit = ranModalProbes && hasZeroAvailableModelsAfterTest(finalEditModels, mergedEditStatus)

        const updatedProviders = (current.providers || []).map((p) => {
          if (p.name === formName.trim()) {
            return {
              ...p,
              label: formLabel.trim() || undefined,
              type: formType,
              auth_type: isVertex ? formAuthType : undefined,
              base_url: isCredsMode ? undefined : (formBaseURL.trim() || undefined),
              project_id: isVertex ? (resolvedProjectId || undefined) : undefined,
              location: isVertex ? (formLocation.trim() || undefined) : undefined,
              api_key: isCredsMode ? '' : (formApiKey.trim() ? formApiKey.trim() : p.api_key),
              credentials_json: isCredsMode ? credsTrimmed : undefined,
              models: modelList.length > 0 ? modelList : p.models,
              model_status: mergedEditStatus,
            }
          }
          return p
        })

        const hasCredsAfter = isCredsMode
          ? Boolean(credsTrimmed)
          : isLocalEditEndpoint || Boolean(formApiKey.trim() || (targetExisting?.api_key || '').trim())

        // Auto-enable when transitioning from unconfigured (no credentials) to configured,
        // while preserving manual disabled state on already-configured providers;
        // if all tested models are unavailable, disable the provider directly.
        const baseActive = getEffectiveActiveList(current)
        const updatedActive = zeroAvailAfterEdit
          ? baseActive.filter((n) => n.toLowerCase() !== formName.trim().toLowerCase())
          : !hadCredsBefore &&
              hasCredsAfter &&
              !baseActive.some((n) => n.toLowerCase() === formName.trim().toLowerCase())
            ? [...baseActive, formName.trim()]
            : current.active_providers

        const newConfig: GatewayConfig = {
          ...current,
          providers: updatedProviders,
          ...(updatedActive !== undefined ? { active_providers: updatedActive } : {}),
        }

        await api.saveConfig(newConfig)
        cardFetchedExtraModelsRef.current = { provider: '', models: [] }
        clearRowTestResult(formName.trim())
        await loadConfigData(true)
        setNewModelInput('')
        setIsAddModalOpen(false)
        showToast(
          zeroAvailAfterEdit
            ? t('providers.toast_save_status_disabled', { name: formName.trim() })
            : t('providers.toast_update_success', { name: formName.trim() }),
          zeroAvailAfterEdit ? 'info' : 'success'
        )
      } else {
        const isLocalAddEndpoint = !isVertex && !isAiStudioForm && isLocalNoAuthEndpoint(formBaseURL.trim())
        if (!isCredsMode && !isLocalAddEndpoint && !formApiKey.trim()) {
          showToast(t('providers.toast_api_key_required'), 'error')
          setIsSaving(false)
          return
        }

        const exists = (current.providers || []).some((p) => p.name.toLowerCase() === formName.trim().toLowerCase())
        if (exists) {
          showToast(t('providers.toast_provider_exists', { name: formName.trim() }), 'error')
          setIsSaving(false)
          return
        }

        const mergedAddStatus = buildMergedModelStatus(undefined)
        const finalAddModels = modelList.length > 0 ? modelList : ['default-model']
        const zeroAvailOnAdd = hasZeroAvailableModelsAfterTest(finalAddModels, mergedAddStatus)
        const newProvider: ProviderConfig = {
          name: formName.trim(),
          ...(formLabel.trim() ? { label: formLabel.trim() } : {}),
          type: formType,
          ...(isVertex ? { auth_type: formAuthType } : {}),
          base_url: isCredsMode ? undefined : (formBaseURL.trim() || undefined),
          project_id: isVertex ? (resolvedProjectId || undefined) : undefined,
          ...(isVertex && formLocation.trim() ? { location: formLocation.trim() } : {}),
          api_key: isCredsMode ? '' : formApiKey.trim(),
          ...(isCredsMode ? { credentials_json: credsTrimmed } : {}),
          models: finalAddModels,
          model_status: mergedAddStatus,
        }

        const updatedProviders = [...(current.providers || []), newProvider]
        const baseActive = getEffectiveActiveList(current)
        const updatedActive = zeroAvailOnAdd
          ? baseActive.filter((n) => n.toLowerCase() !== newProvider.name.toLowerCase())
          : baseActive.some((n) => n.toLowerCase() === newProvider.name.toLowerCase())
            ? baseActive
            : [...baseActive, newProvider.name]

        const newConfig: GatewayConfig = {
          ...current,
          providers: updatedProviders,
          active_providers: updatedActive
        }

        await api.saveConfig(newConfig)
        clearRowTestResult(formName.trim())
        await loadConfigData(true)
        setSelectedId(newProvider.name)
        setNewModelInput('')
        setIsAddModalOpen(false)
        showToast(
          zeroAvailOnAdd
            ? t('providers.toast_save_status_disabled', { name: newProvider.name })
            : t('providers.toast_add_success', { name: newProvider.name }),
          zeroAvailOnAdd ? 'info' : 'success'
        )
      }
      setFormName('')
      setFormAuthType('api_key')
      setFormBaseURL('')
      setFormApiKey('')
      setFormCredentialsJSON('')
      setFormProjectID('')
      setFormLocation('')
      setFormModels('')
    } catch (err: any) {
      showToast(t('providers.toast_save_failed', { error: err.message || t('providers.gateway_error_hint') }), 'error')
    } finally {
      setIsSaving(false)
    }
  }

  return (
    <div className="space-y-5 pb-8 relative">
      {toastMsg && !isAddModalOpen && (
        <div className="fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none animate-in fade-in slide-in-from-top-2 duration-200">
          <div
            className={`flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-2xl border text-xs font-semibold backdrop-blur-md ${toastMsg.type === 'error'
              ? 'bg-rose-50/95 text-label-rose-700 border-rose-200 shadow-rose-900/15'
              : toastMsg.type === 'info'
                ? 'bg-amber-50/95 text-label-amber-800 border-amber-200 shadow-amber-900/15'
                : 'bg-emerald-50/95 text-label-emerald-800 border-emerald-200 shadow-emerald-900/15'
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
        </div>
      )}

      {(() => {
        const isCloud = (p: ProviderItem) =>
          p.source === 'freellm_vault' || p.source === 'freellm_curated'
        const isProviderAvailable = (p: ProviderItem) => {
          if (p.hasCredentials === false || !p.enabled) return false
          const live = rowTestResults[p.id]
          if (live?.status === 'fail') return false
          if (live?.status === 'ok') return true
          return p.status !== 'error'
        }
        const cloudCount = providers.filter(isCloud).length
        const localCount = providers.length - cloudCount
        const prioNum = (v?: string | number) => {
          const m = String(v ?? '').match(/\d+/)
          return m ? Number(m[0]) : 9999
        }
        const sourceProviders = providers.filter((p) => {
          if (sourceFilter === 'cloud') return isCloud(p)
          if (sourceFilter === 'local') return !isCloud(p)
          return true
        })
        const availableCount = sourceProviders.filter(isProviderAvailable).length
        const unavailableCount = sourceProviders.length - availableCount
        const visibleProviders = sourceProviders
          .filter((p) => {
            if (availabilityFilter === 'available') return isProviderAvailable(p)
            if (availabilityFilter === 'unavailable') return !isProviderAvailable(p)
            return true
          })
          .sort((a, b) => {
            if (sortMode === 'priority') {
              const aEnabled = a.enabled ? 1 : 0
              const bEnabled = b.enabled ? 1 : 0
              if (aEnabled !== bEnabled) return bEnabled - aEnabled
              if (a.enabled && b.enabled) {
                return prioNum(a.priority) - prioNum(b.priority)
              }
              const aHasCred = a.hasCredentials !== false ? 1 : 0
              const bHasCred = b.hasCredentials !== false ? 1 : 0
              if (aHasCred !== bHasCred) return bHasCred - aHasCred
            }
            const nameCmp = (a.name || a.id).localeCompare(b.name || b.id, undefined, {
              sensitivity: 'base',
              numeric: true,
            })
            return nameCmp !== 0 ? nameCmp : a.id.localeCompare(b.id)
          })
        const availabilityTabs: Array<{
          key: 'all' | 'available' | 'unavailable'
          label: string
          count: number
          dotClass?: string
        }> = [
          { key: 'all', label: t('providers.filter_all'), count: sourceProviders.length },
          {
            key: 'available',
            label: t('providers.filter_available'),
            count: availableCount,
            dotClass: 'bg-emerald-500',
          },
          {
            key: 'unavailable',
            label: t('providers.filter_unavailable'),
            count: unavailableCount,
            dotClass: 'bg-rose-400',
          },
        ]
        const visibleIds = visibleProviders.map((p) => p.id)
        const testableVisibleIds = visibleProviders
          .filter((p) => p.hasCredentials !== false)
          .map((p) => p.id)
        const testableSet = new Set(testableVisibleIds)
        const selectedVisibleIds = visibleIds.filter((id) => checkedProviderIds.includes(id))
        const selectedTestableIds = selectedVisibleIds.filter((id) => testableSet.has(id))
        const allVisibleSelected =
          visibleIds.length > 0 && selectedVisibleIds.length === visibleIds.length
        const someVisibleSelected = selectedVisibleIds.length > 0 && !allVisibleSelected
        const batchTargetIds = selectedVisibleIds.length > 0 ? selectedTestableIds : testableVisibleIds
        const tabs: Array<{ key: 'all' | 'local' | 'cloud'; label: string; count: number }> = [
          { key: 'all', label: t('providers.filter_all'), count: providers.length },
          { key: 'local', label: t('providers.filter_local'), count: localCount },
          { key: 'cloud', label: t('providers.filter_cloud'), count: cloudCount },
        ]

        return (
          <>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('providers.title')}</h2>
                <p className="text-xs text-label-slate-500 mt-0.5">{t('providers.subtitle')}</p>
              </div>

              <div className="flex items-center gap-2.5 flex-wrap">
                {selectedVisibleIds.length > 0 && !bulkTesting && (
                  <button
                    type="button"
                    disabled={isSaving}
                    onClick={() => setBulkDeleteConfirmIds(selectedVisibleIds)}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-200 bg-rose-50 hover:bg-rose-100 text-label-rose-700 text-xs font-semibold transition-all cursor-pointer whitespace-nowrap disabled:opacity-45 disabled:cursor-not-allowed"
                  >
                    <Trash2 className="w-3.5 h-3.5 shrink-0" />
                    <span>{t('providers.btn_delete_selected', { count: selectedVisibleIds.length })}</span>
                  </button>
                )}
                {bulkTesting ? (
                  <button
                    type="button"
                    onClick={() => {
                      bulkAbortRef.current = true
                    }}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-amber-50 hover:bg-amber-100 border border-amber-200 text-label-amber-800 text-xs font-semibold transition-all cursor-pointer whitespace-nowrap"
                    title={t('providers.btn_stop_test')}
                  >
                    <Loader2 className="w-3.5 h-3.5 animate-spin text-label-amber-600 shrink-0" />
                    <span>
                      {t('providers.btn_testing_progress', {
                        done: bulkProgress?.done ?? 0,
                        total: bulkProgress?.total ?? 0,
                      })}
                    </span>
                    <span className="text-[10px] px-1.5 py-0.2 rounded bg-amber-200/70 text-label-amber-900">
                      {t('providers.btn_stop_test')}
                    </span>
                  </button>
                ) : (
                  <div className="relative group">
                    <button
                      type="button"
                      disabled={batchTargetIds.length === 0}
                      onClick={() => void handleBulkTestProviders(batchTargetIds)}
                      className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border text-xs font-semibold transition-all cursor-pointer whitespace-nowrap disabled:opacity-45 disabled:cursor-not-allowed ${selectedTestableIds.length > 0
                        ? 'bg-violet-50 hover:bg-violet-100 border-violet-200 text-label-violet-700'
                        : 'bg-panel hover:bg-slate-50 border-slate-200 text-label-slate-700 shadow-2xs'
                        }`}
                    >
                      <Wifi className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span>
                        {selectedVisibleIds.length > 0
                          ? t('providers.btn_test_selected', { count: selectedTestableIds.length })
                          : t('providers.btn_test_all', { count: testableVisibleIds.length })}
                      </span>
                    </button>
                    <div
                      role="tooltip"
                      className="pointer-events-none opacity-0 translate-y-0.5 group-hover:opacity-100 group-hover:translate-y-0 transition-all duration-150 absolute top-full left-1/2 -translate-x-1/2 mt-2 w-64 rounded-xl bg-slate-900/95 text-white px-3 py-2 shadow-xl z-40 text-left"
                    >
                      <p className="text-[11px] font-semibold leading-snug text-white">
                        {t('providers.tip_bulk_test_title')}
                      </p>
                      <p className="text-[10px] leading-relaxed text-zinc-400 mt-1">
                        {t('providers.tip_bulk_test')}
                      </p>
                    </div>
                  </div>
                )}

                <div
                  role="tablist"
                  aria-label={t('providers.title')}
                  className="inline-flex items-center gap-1 p-1 rounded-full bg-slate-100/90 border border-slate-200/80"
                >
                  {tabs.map((tab) => {
                    const active = sourceFilter === tab.key
                    return (
                      <button
                        key={tab.key}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        onClick={() => setSourceFilter(tab.key)}
                        className={`inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-xs font-medium transition-all cursor-pointer ${active
                          ? 'bg-violet-600 text-white shadow-xs'
                          : 'text-label-slate-600 hover:text-label-slate-900 hover:bg-panel/70'
                          }`}
                      >
                        <span>{tab.label}</span>
                        <span
                          className={`text-[10px] font-mono px-1.5 py-0.2 rounded-full ${active ? 'bg-white/20 text-white' : 'bg-slate-200/80 text-label-slate-500'
                            }`}
                        >
                          {tab.count}
                        </span>
                      </button>
                    )
                  })}
                </div>

                {onOpenCloudImport && (
                  <div ref={cloudImportMenuRef} className="relative">
                    <button
                      type="button"
                      onClick={() => setCloudImportMenuOpen((prev) => !prev)}
                      className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 hover:border-violet-200 text-label-slate-700 text-xs font-semibold shadow-2xs transition-all cursor-pointer whitespace-nowrap"
                    >
                      <Cloud className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span>{t('cloud.import_btn')}</span>
                      <ChevronDown className={`w-3.5 h-3.5 text-label-slate-400 transition-transform ${cloudImportMenuOpen ? 'rotate-180' : ''}`} />
                    </button>
                    {cloudImportMenuOpen && (
                      <div
                        role="menu"
                        className="absolute right-0 mt-1.5 w-60 rounded-xl border border-slate-200 bg-panel shadow-xl py-1.5 z-40 animate-in fade-in duration-100"
                      >
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => {
                            setCloudImportMenuOpen(false)
                            onOpenCloudImport('vault')
                          }}
                          className="w-full px-3.5 py-2.5 text-left hover:bg-violet-50/70 transition-colors cursor-pointer flex items-start gap-2.5"
                        >
                          <KeyRound className="w-4 h-4 text-label-violet-600 shrink-0 mt-0.5" />
                          <div className="min-w-0">
                            <div className="text-xs font-semibold text-label-slate-800">{t('cloud.panel_vault')}</div>
                            <div className="text-[11px] text-label-slate-400 mt-0.5">{t('cloud.import_vault_desc')}</div>
                          </div>
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          onClick={() => {
                            setCloudImportMenuOpen(false)
                            onOpenCloudImport('catalog')
                          }}
                          className="w-full px-3.5 py-2.5 text-left hover:bg-violet-50/70 transition-colors cursor-pointer flex items-start gap-2.5"
                        >
                          <Cloud className="w-4 h-4 text-label-sky-600 shrink-0 mt-0.5" />
                          <div className="min-w-0">
                            <div className="text-xs font-semibold text-label-slate-800">{t('cloud.panel_update')}</div>
                            <div className="text-[11px] text-label-slate-400 mt-0.5">{t('cloud.import_catalog_desc')}</div>
                          </div>
                        </button>
                      </div>
                    )}
                  </div>
                )}

                <button
                  onClick={handleOpenAdd}
                  className="flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 active:scale-95 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                >
                  <Plus className="w-4 h-4 stroke-[2.5]" />
                  <span>{t('providers.add_upstream')}</span>
                </button>
              </div>
            </div>

            <div className="bg-panel rounded-2xl border border-slate-200/80 shadow-xs overflow-hidden">
              {providers.length > 0 && (
                <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2 border-b border-slate-100 bg-slate-50/60">
                  <div
                    role="tablist"
                    aria-label={t('providers.filter_availability_label')}
                    className="inline-flex items-center gap-1"
                  >
                    {availabilityTabs.map((tab) => {
                      const active = availabilityFilter === tab.key
                      return (
                        <button
                          key={tab.key}
                          type="button"
                          role="tab"
                          aria-selected={active}
                          onClick={() => setAvailabilityFilter(tab.key)}
                          className={`inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer border ${
                            active
                              ? 'bg-panel text-label-slate-900 border-slate-200/90 shadow-2xs font-semibold'
                              : 'border-transparent text-label-slate-500 hover:text-label-slate-800 hover:bg-panel/60'
                          }`}
                        >
                          {tab.dotClass && <span className={`w-1.5 h-1.5 rounded-full ${tab.dotClass}`} />}
                          <span>{tab.label}</span>
                          <span
                            className={`text-[10px] font-mono px-1.5 py-0.2 rounded-md ${
                              active ? 'bg-slate-100 text-label-slate-700' : 'text-label-slate-400'
                            }`}
                          >
                            {tab.count}
                          </span>
                        </button>
                      )
                    })}
                  </div>

                  <div className="inline-flex items-center gap-1.5 text-[11px] text-label-slate-500">
                    <ArrowUpDown className="w-3 h-3 text-label-slate-400 shrink-0" />
                    <span className="sr-only">{t('providers.sort_label')}</span>
                    <div className="inline-flex items-center p-0.5 rounded-lg bg-slate-100/90 border border-slate-200/70">
                      {(['name', 'priority'] as const).map((mode) => {
                        const active = sortMode === mode
                        return (
                          <button
                            key={mode}
                            type="button"
                            onClick={() => setSortMode(mode)}
                            className={`px-2 py-0.5 rounded-md text-[11px] font-medium transition-all cursor-pointer ${
                              active
                                ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                                : 'text-label-slate-500 hover:text-label-slate-800'
                            }`}
                          >
                            {mode === 'name' ? t('providers.sort_name') : t('providers.sort_priority')}
                          </button>
                        )
                      })}
                    </div>
                  </div>
                </div>
              )}
              <div className="overflow-auto max-h-[calc(100vh-168px)]">
                <table className="w-full text-left text-xs">
                  <thead className="sticky top-0 z-10 bg-slate-50 shadow-[0_1px_0_0_rgb(241,245,249)]">
                    <tr className="text-[11px] text-label-slate-400 font-medium whitespace-nowrap">
                      <th className="py-3 pl-4 pr-1 w-9">
                        <Checkbox
                          disabled={bulkTesting || visibleIds.length === 0}
                          checked={allVisibleSelected}
                          indeterminate={someVisibleSelected}
                          onChange={(checked) => {
                            if (checked) {
                              setCheckedProviderIds((prev) => Array.from(new Set([...prev, ...visibleIds])))
                            } else {
                              const removeSet = new Set(visibleIds)
                              setCheckedProviderIds((prev) => prev.filter((id) => !removeSet.has(id)))
                            }
                          }}
                          ariaLabel={t('providers.tip_select_all_testable')}
                        />
                      </th>
                      <th className="py-3 px-4">{t('providers.col_name')}</th>
                      <th className="py-3 px-4">{t('providers.col_type')}</th>
                      <th className="py-3 px-4">{t('providers.col_status')}</th>
                      <th className="py-3 px-4">{t('providers.col_priority')}</th>
                      <th className="py-3 px-4 text-center">{t('providers.col_models_count')}</th>
                      <th className="py-3 px-4">{t('providers.col_last_test')}</th>
                      <th className="py-3 px-5 text-right">{t('providers.col_actions')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {loadingConfig ? (
                      <tr>
                        <td colSpan={8} className="py-10 text-center text-label-slate-400">
                          <div className="inline-flex items-center gap-2">
                            <Loader2 className="w-4 h-4 animate-spin text-label-violet-600" />
                            <span>{t('common.loading')}</span>
                          </div>
                        </td>
                      </tr>
                    ) : configLoadError ? (
                      <tr>
                        <td colSpan={8} className="py-10 text-center text-label-rose-600 space-y-2.5">
                          <div>{configLoadError}</div>
                          <button
                            type="button"
                            onClick={() => {
                              setLoadingConfig(true)
                              void loadConfigData()
                            }}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-200 bg-rose-50 hover:bg-rose-100 text-xs font-semibold text-label-rose-700 transition-colors cursor-pointer"
                          >
                            <RefreshCw className="w-3.5 h-3.5" />
                            <span>{t('common.refresh')}</span>
                          </button>
                        </td>
                      </tr>
                    ) : providers.length === 0 ? (
                      <tr>
                        <td colSpan={8} className="py-10 text-center text-label-slate-400 space-y-3">
                          <div>{t('providers.empty_providers')}</div>
                          <div className="flex items-center justify-center gap-2.5 flex-wrap">
                            <button
                              type="button"
                              onClick={handleOpenAdd}
                              className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                            >
                              <Plus className="w-3.5 h-3.5" />
                              <span>{t('providers.add_upstream')}</span>
                            </button>
                            {onOpenCloudImport && (
                              <button
                                type="button"
                                onClick={() => onOpenCloudImport('catalog')}
                                className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 hover:border-violet-200 text-label-slate-600 hover:text-label-violet-700 text-xs font-medium transition-all cursor-pointer"
                              >
                                <Cloud className="w-3.5 h-3.5 text-label-slate-400" />
                                <span>{t('providers.empty_cloud_import')}</span>
                              </button>
                            )}
                          </div>
                        </td>
                      </tr>
                    ) : null}
                    {!loadingConfig && !configLoadError && providers.length > 0 && visibleProviders.length === 0 ? (
                      <tr>
                        <td colSpan={8} className="py-10 text-center text-label-slate-400 space-y-2.5">
                          <div>{t('providers.empty_filtered')}</div>
                          <button
                            type="button"
                            onClick={() => {
                              setSourceFilter('all')
                              setAvailabilityFilter('all')
                            }}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full border border-slate-200 bg-slate-50 hover:bg-slate-100 text-xs font-medium text-label-slate-600 transition-colors cursor-pointer"
                          >
                            {t('providers.filter_all')}
                          </button>
                        </td>
                      </tr>
                    ) : (
                      visibleProviders.map((p) => {
                        const isSelected = p.id === selectedId
                        const isChecked = checkedProviderIds.includes(p.id)
                        const liveRes = rowTestResults[p.id]
                        return (
                          <tr
                            key={p.id}
                            tabIndex={0}
                            onKeyDown={e => {
                              if (e.key === 'Enter' && e.target === e.currentTarget) {
                                lastRowWasKeyboard.current = true
                                lastRow.current = e.currentTarget
                                setSelectedId(p.id)
                              }
                            }}
                            onClick={event => {
                              lastRowWasKeyboard.current = false
                              lastRow.current = event.currentTarget
                              setSelectedId(p.id)
                            }}
                            className={`cursor-pointer transition-colors outline-none focus:outline-none focus-visible:bg-violet-50/60 focus-visible:shadow-[inset_3px_0_0_0_var(--color-violet-500)] ${isSelected ? 'bg-violet-50/70 shadow-[inset_3px_0_0_0_var(--color-violet-500)]' : isChecked ? 'bg-violet-50/25 hover:bg-violet-50/40' : 'hover:bg-slate-50/70'
                              }`}
                          >
                            <td className="py-3.5 pl-4 pr-1 w-9" onClick={(e) => e.stopPropagation()}>
                              <Checkbox
                                disabled={bulkTesting}
                                checked={isChecked}
                                onChange={(checked) => {
                                  if (checked) {
                                    setCheckedProviderIds((prev) => (prev.includes(p.id) ? prev : [...prev, p.id]))
                                  } else {
                                    setCheckedProviderIds((prev) => prev.filter((id) => id !== p.id))
                                  }
                                }}
                                ariaLabel={`${t('providers.tip_select_for_test')} · ${p.name}`}
                              />
                            </td>
                            <td className="py-3.5 px-4">
                              <div className="flex items-center gap-3">
                                {p.icon}
                                <span className="font-semibold text-label-slate-800 text-xs">{p.name}</span>
                              </div>
                            </td>
                            <td className="py-3.5 px-4">
                              <div className="flex items-center gap-1.5 flex-wrap">
                                <span className="px-2.5 py-1 rounded-full text-[11px] font-medium bg-sky-50 text-label-sky-700 border border-sky-100">
                                  {p.type}
                                </span>
                                {(p.source === 'manual' || p.source === 'imported') && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-slate-50 text-label-slate-500 border border-slate-200">
                                    {t(p.source === 'imported' ? 'cloud.source_imported' : 'cloud.source_local')}
                                  </span>
                                )}
                                {p.source === 'freellm_curated' && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-emerald-50 text-label-emerald-700 border border-emerald-200/70">
                                    FreeLLM Curated
                                  </span>
                                )}
                                {p.source === 'freellm_vault' && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-indigo-50 text-label-indigo-700 border border-indigo-200/70">
                                    FreeLLM Vault
                                  </span>
                                )}
                                {p.isGcp && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-medium bg-violet-50 text-label-violet-700 border border-violet-200/70">
                                    {p.authType === 'credentials_json'
                                      ? t('providers.badge_service_account')
                                      : t('providers.badge_api_key')}
                                  </span>
                                )}
                                {p.isGcp && p.location && (
                                  <span className="px-2 py-0.5 rounded-full text-[10px] font-mono font-medium bg-slate-100 text-label-slate-600 border border-slate-200/70">
                                    {p.location}
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className="py-3.5 px-4 whitespace-nowrap" onClick={(e) => e.stopPropagation()}>
                              <div className="flex items-center gap-2 flex-nowrap">
                                <label
                                  className="relative inline-flex items-center cursor-pointer shrink-0"
                                  title={
                                    p.hasCredentials === false
                                      ? t('providers.toast_need_api_key_before_enable')
                                      : p.enabled !== false
                                        ? t('providers.tip_disable_account')
                                        : t('providers.tip_enable_account')
                                  }
                                >
                                  <input
                                    type="checkbox"
                                    checked={p.hasCredentials !== false && p.enabled !== false}
                                    disabled={isSaving}
                                    onChange={(e) => handleToggleProviderEnabled(p.id, e.target.checked)}
                                    className="sr-only peer"
                                  />
                                  <div className={`w-8 h-4.5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-3.5 after:w-3.5 after:transition-all peer-checked:bg-emerald-500 ${p.hasCredentials === false ? 'opacity-50' : ''}`}></div>
                                </label>
                                {p.hasCredentials === false && (
                                  <button
                                    type="button"
                                    onClick={() => handleOpenEdit(p.id)}
                                    className="px-1.5 py-0.5 rounded-md bg-amber-50 hover:bg-amber-100 text-label-amber-700 border border-amber-200/80 text-[10px] font-medium transition-colors cursor-pointer whitespace-nowrap"
                                  >
                                    {p.isGcp ? t('providers.badge_configure_credentials') : t('providers.badge_missing_key')}
                                  </button>
                                )}
                              </div>
                            </td>
                            <td className="py-3.5 px-4 whitespace-nowrap">
                              <span
                                className={`px-2 py-0.5 rounded text-[10px] font-mono font-semibold ${p.priority === 'OFF'
                                  ? 'bg-slate-100 text-label-slate-400 border border-slate-200/60'
                                  : p.priority === 'P1'
                                    ? 'bg-amber-50 text-label-amber-700 border border-amber-200/60'
                                    : 'bg-violet-50 text-label-violet-700 border border-violet-200/60'
                                  }`}
                              >
                                {p.priority}
                              </span>
                            </td>
                            <td className="py-3.5 px-4 text-center font-mono font-medium text-label-slate-700 whitespace-nowrap">{p.modelsCount}</td>
                            <td className="py-3.5 px-4 text-label-slate-400 text-[11px] whitespace-nowrap">
                              {liveRes?.status === 'testing' ? (
                                <span className="inline-flex items-center gap-1 text-label-violet-600 font-medium">
                                  <Loader2 className="w-3 h-3 animate-spin" />
                                  <span>{t('common.testing')}</span>
                                </span>
                              ) : liveRes?.status === 'ok' ? (
                                <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 font-mono text-[10px] font-semibold">
                                  <Check className="w-3 h-3" />
                                  <span>{liveRes.latencyMs ? `${liveRes.latencyMs}ms` : t('providers.test_success')}</span>
                                </span>
                              ) : liveRes?.status === 'fail' ? (
                                <span
                                  title={liveRes.error}
                                  className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-rose-50 text-label-rose-700 border border-rose-200/70 text-[10px] font-medium"
                                >
                                  <X className="w-3 h-3" />
                                  <span>{t('providers.test_failed')}</span>
                                </span>
                              ) : (
                                p.lastTested
                              )}
                            </td>
                            <td className="py-3.5 px-5 text-right relative" onClick={(e) => e.stopPropagation()}>
                              <div className="relative inline-block text-left">
                                <button
                                  ref={(el) => {
                                    menuTriggerRefs.current[p.id] = el
                                  }}
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation()
                                    setOpenMenuId(openMenuId === p.id ? null : p.id)
                                  }}
                                  className={`p-1.5 rounded-lg transition-all cursor-pointer ${openMenuId === p.id
                                    ? 'bg-violet-100 text-label-violet-700'
                                    : 'text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100'
                                    }`}
                                  title={t('providers.col_actions')}
                                >
                                  <MoreHorizontal className="w-4 h-4" />
                                </button>
                              </div>
                            </td>
                          </tr>
                        )
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </div>
          </>
        )
      })()}

      {/* Render row action menu in a portal so overflow-hidden table containers do not clip it. */}
      {openMenuId &&
        (() => {
          const menuProv = providers.find((p) => p.id === openMenuId)
          if (!menuProv) return null
          return createPortal(
            <div
              ref={menuRef}
              style={{
                position: 'fixed',
                top: menuPos.top,
                bottom: menuPos.bottom,
                right: menuPos.right,
              }}
              onClick={(e) => e.stopPropagation()}
              className="w-44 bg-panel rounded-xl shadow-xl border border-slate-200/80 py-1 z-[80] text-xs text-label-slate-700 animate-in fade-in duration-100 divide-y divide-slate-100"
            >
              <div className="py-1">
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    handleTestConnection(menuProv.id)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                >
                  <Wifi className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('providers.btn_test_conn')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    if (menuProv.id !== selectedId) setTestResult('')
                    setSelectedId(menuProv.id)
                    setOpenMenuId(null)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                >
                  <Server className="w-3.5 h-3.5 text-label-slate-400" />
                  <span>{t('providers.tab_overview')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    onNavigateTab?.('playground', { provider: menuProv.id })
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                >
                  <Play className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('providers.btn_open_playground')}</span>
                </button>
              </div>
              <div className="py-1">
                {menuProv.apiUrl && (
                  <button
                    type="button"
                    onClick={async () => {
                      const ok = await copyToClipboard(menuProv.apiUrl!)
                      if (ok) {
                        setCopiedId(menuProv.id)
                        setTimeout(() => setCopiedId(null), 2000)
                        showToast(t('providers.toast_url_copied'), 'success')
                      } else {
                        showToast(t('common.copy_failed'), 'error')
                      }
                      setOpenMenuId(null)
                    }}
                    className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                  >
                    {copiedId === menuProv.id ? (
                      <Check className="w-3.5 h-3.5 text-label-emerald-500" />
                    ) : (
                      <Copy className="w-3.5 h-3.5 text-label-slate-400" />
                    )}
                    <span>{copiedId === menuProv.id ? t('common.copied') : t('settings.copy_url')}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setOpenMenuId(null)
                    handleOpenAddSameType(menuProv.id)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-violet-50 hover:text-label-violet-700 font-medium transition-colors cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('providers.menu_add_same_type')}</span>
                </button>
                {menuProv.priority !== 'P1' && menuProv.hasCredentials !== false && (
                  <button
                    type="button"
                    onClick={() => {
                      setOpenMenuId(null)
                      void handleSetPrimaryProvider(menuProv.id)
                    }}
                    className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-amber-50 hover:text-label-amber-700 font-medium transition-colors cursor-pointer"
                  >
                    <Zap className="w-3.5 h-3.5 text-label-amber-500" />
                    <span>{t('providers.menu_set_primary')}</span>
                  </button>
                )}
                <button
                  type="button"
                  onClick={() => {
                    setSelectedId(menuProv.id)
                    handleOpenEdit(menuProv.id)
                    setOpenMenuId(null)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left hover:bg-slate-50 transition-colors cursor-pointer"
                >
                  <Edit2 className="w-3.5 h-3.5 text-label-slate-400" />
                  <span>{t('providers.btn_edit')}</span>
                </button>
                <button
                  type="button"
                  disabled={isSaving || cardBatchTesting || isBatchTesting}
                  onClick={() => {
                    setOpenMenuId(null)
                    void handleDeleteProvider(menuProv.id)
                  }}
                  className="w-full flex items-center gap-2.5 px-3.5 py-2 text-left text-label-rose-600 hover:bg-rose-50 transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  <span>{t('providers.btn_delete')}</span>
                </button>
              </div>
            </div>,
            document.body
          )
        })()}

      {selectedProvider && (
        <ModalSurface
          placement="end"
          maxWidthClass="max-w-2xl"
          label={selectedProvider.name}
          onDismiss={closeDetailDrawer}
        >
          <div className="relative h-full bg-panel border-l border-slate-200/80 p-6 shadow-2xl space-y-4 overflow-y-auto animate-in fade-in slide-in-from-right-4 duration-200">
            <div className="flex items-start justify-between gap-4 pb-3 border-b border-slate-100">
              <div className="min-w-0 flex-1 flex items-center gap-2.5 flex-wrap">
                <span className="shrink-0">{selectedProvider.icon}</span>
                <h3 className="text-base font-bold text-label-slate-900 break-words min-w-0">{selectedProvider.name}</h3>
                {(() => {
                  const drawerLive = rowTestResults[selectedProvider.id]
                  const drawerStatus =
                    drawerLive?.status === 'ok'
                      ? 'normal'
                      : drawerLive?.status === 'fail'
                      ? 'error'
                      : selectedProvider.status
                  if (selectedProvider.enabled === false) {
                    return (
                      <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-500 text-xs font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-slate-400"></span>
                        {t('providers.status_disabled')}
                      </span>
                    )
                  }
                  if (selectedProvider.isGcp && selectedProvider.hasCredentials === false) {
                    return (
                      <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-amber-50 text-label-amber-700 text-xs font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-amber-500"></span>
                        {t('providers.missing_credentials_warning')}
                      </span>
                    )
                  }
                  if (drawerStatus === 'error') {
                    return (
                      <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-rose-50 text-label-rose-600 text-xs font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-rose-500"></span>
                        {t('overview.status_warning')}
                      </span>
                    )
                  }
                  if (drawerStatus === 'untested') {
                    return (
                      <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 text-xs font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-slate-400"></span>
                        {t('providers.status_untested')}
                      </span>
                    )
                  }
                  return (
                    <span className="flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-50 text-label-emerald-600 text-xs font-medium">
                      <span className="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>
                      {t('overview.status_normal')}
                    </span>
                  )
                })()}
                {selectedProvider.isGcp && (
                  <span className="px-2 py-0.5 rounded-full bg-violet-50 text-label-violet-700 border border-violet-200/70 text-[11px] font-medium">
                    {selectedProvider.authType === 'credentials_json'
                      ? t('providers.badge_service_account')
                      : t('providers.badge_api_key')}
                  </span>
                )}
                {selectedProvider.isGcp && selectedProvider.location && (
                  <span className="px-2 py-0.5 rounded-full bg-slate-100 text-label-slate-600 border border-slate-200/70 text-[11px] font-mono">
                    {selectedProvider.location}
                  </span>
                )}
              </div>

              <div className="flex items-center gap-2 shrink-0">
                <label
                  className="relative inline-flex items-center cursor-pointer shrink-0"
                  title={
                    selectedProvider.hasCredentials === false
                      ? t('providers.toast_need_api_key_before_enable')
                      : selectedProvider.enabled !== false
                        ? t('providers.tip_disable_account')
                        : t('providers.tip_enable_account')
                  }
                >
                  <input
                    type="checkbox"
                    checked={selectedProvider.hasCredentials !== false && selectedProvider.enabled !== false}
                    disabled={isSaving}
                    onChange={(e) => handleToggleProviderEnabled(selectedProvider.id, e.target.checked)}
                    className="sr-only peer"
                  />
                  <div className={`w-8 h-4.5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-3.5 after:w-3.5 after:transition-all peer-checked:bg-emerald-500 ${selectedProvider.hasCredentials === false ? 'opacity-50' : ''}`}></div>
                </label>
                <button
                  onClick={() => handleOpenEdit(selectedProvider.id)}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 text-xs font-medium text-label-slate-700 hover:bg-slate-50 transition-all shadow-xs cursor-pointer active:scale-95 whitespace-nowrap shrink-0"
                >
                  <Edit2 className="w-3.5 h-3.5 text-label-slate-500 shrink-0" />
                  <span>{t('providers.btn_edit')}</span>
                </button>
                <button
                  onClick={() => handleTestConnection()}
                  data-tour="provider-test"
                  disabled={testing}
                  className="flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 whitespace-nowrap shrink-0"
                >
                  <Wifi className="w-3.5 h-3.5 shrink-0" />
                  <span>{testing ? t('common.testing') : t('providers.btn_test_conn')}</span>
                </button>
                <button
                  type="button"
                  data-initial-focus
                  onClick={closeDetailDrawer}
                  aria-label={t('common.close')}
                  className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer shrink-0"
                >
                  <X className="w-4 h-4" />
                </button>
              </div>
            </div>

            {testResult && (() => {
              const isErr = connectionTests[selectedId]?.ok === false
              return (
                <div
                  className={`flex items-start gap-2 rounded-xl border px-3 py-2 text-xs leading-relaxed ${isErr
                    ? 'border-rose-200 bg-rose-50/80 text-label-rose-700'
                    : 'border-emerald-200 bg-emerald-50/80 text-label-emerald-700'
                    }`}
                >
                  {isErr ? (
                    <AlertCircle className="w-3.5 h-3.5 shrink-0 mt-0.5 text-label-rose-500" />
                  ) : (
                    <Check className="w-3.5 h-3.5 shrink-0 mt-0.5 text-label-emerald-600" />
                  )}
                  <span className="flex-1 min-w-0 break-all select-text max-h-24 overflow-y-auto font-mono text-[11px]">
                    {testResult}
                  </span>
                  <button
                    type="button"
                    onClick={() => setTestResult('')}
                    aria-label={t('common.close')}
                    className="p-0.5 rounded hover:bg-black/5 shrink-0 cursor-pointer opacity-70 hover:opacity-100"
                  >
                    <X className="w-3.5 h-3.5" />
                  </button>
                </div>
              )
            })()}

            <div className="flex items-center gap-4 border-b border-slate-100 text-xs font-medium text-label-slate-500 pb-2">
              <button
                onClick={() => setActiveTab('overview')}
                className={`pb-1 transition-colors cursor-pointer ${activeTab === 'overview'
                  ? 'text-label-violet-600 font-bold border-b-2 border-violet-600'
                  : 'hover:text-label-slate-800'
                  }`}
              >
                {t('providers.tab_overview')}
              </button>
              <button
                onClick={() => setActiveTab('logs')}
                className={`pb-1 transition-colors cursor-pointer ${activeTab === 'logs'
                  ? 'text-label-violet-600 font-bold border-b-2 border-violet-600'
                  : 'hover:text-label-slate-800'
                  }`}
              >
                {t('providers.tab_logs')}
              </button>
            </div>

            {activeTab === 'overview' && (
              <div className="space-y-5 pt-1">
              <div className="grid grid-cols-1 md:grid-cols-2 gap-y-3.5 gap-x-8 text-xs">
                <div className="flex items-center justify-between py-1 border-b border-slate-50">
                  <span className="text-label-slate-400 font-medium">{t('providers.lbl_type')}</span>
                  <span className="font-semibold text-label-slate-800">{selectedProvider.name.split(' (')[0]}</span>
                </div>

                <div className="flex items-center justify-between gap-2 py-1 border-b border-slate-50">
                  <span className="text-label-slate-400 font-medium shrink-0">{t('providers.lbl_auth_method')}</span>
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`font-medium truncate ${selectedProvider.missingApiKey ? 'text-label-amber-700' : 'text-label-slate-800'
                        }`}
                    >
                      {selectedProvider.authMethod}
                    </span>
                    {selectedProvider.missingApiKey && selectedProvider.getApiKeyUrl && (
                      <button
                        type="button"
                        onClick={() => void api.openExternal(selectedProvider.getApiKeyUrl!)}
                        className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-violet-50 hover:bg-violet-100 border border-violet-200/80 text-[11px] font-semibold text-label-violet-700 transition-colors shrink-0 cursor-pointer"
                      >
                        <span>{t('providers.btn_get_api_key')}</span>
                        <ExternalLink className="w-3 h-3" />
                      </button>
                    )}
                  </div>
                </div>

                {selectedProvider.providerGuideUrl && (
                  <div className="flex items-center justify-between gap-2 py-1 border-b border-slate-50">
                    <span className="text-label-slate-400 font-medium shrink-0">{t('providers.lbl_provider_guide')}</span>
                    <button
                      type="button"
                      onClick={() => void api.openExternal(selectedProvider.providerGuideUrl!)}
                      className="inline-flex items-center gap-1 text-xs font-semibold text-label-violet-600 hover:text-label-violet-800 transition-colors cursor-pointer truncate"
                    >
                      <span className="truncate">{t('providers.btn_view_provider_guide')}</span>
                      <ExternalLink className="w-3 h-3 shrink-0" />
                    </button>
                  </div>
                )}

                {selectedProvider.isGcp ? (
                  <>
                    <div className="flex items-center justify-between py-1 border-b border-slate-50">
                      <span className="text-label-slate-400 font-medium">{t('providers.lbl_project_id')}</span>
                      <span className="font-mono text-label-slate-800">{selectedProvider.projectId || 'auto'}</span>
                    </div>
                    <div className="flex items-center justify-between py-1 border-b border-slate-50">
                      <div>
                        <span className="text-label-slate-400 font-medium block">{t('providers.lbl_location')}</span>
                        <span className="text-[10px] text-label-slate-400">{t('providers.lbl_location_sub')}</span>
                      </div>
                      <span className="font-mono text-label-slate-800">{selectedProvider.location || 'global'}</span>
                    </div>
                  </>
                ) : selectedProvider.isAiStudio ? (
                  <div className="flex items-center justify-between py-1 border-b border-slate-50">
                    <span className="text-label-slate-400 font-medium">{t('providers.lbl_network')}</span>
                    <span className="font-medium text-label-slate-700 bg-slate-100 px-2 py-0.5 rounded text-[11px]">
                      {t('providers.val_global_anycast')}
                    </span>
                  </div>
                ) : (
                  <div className="flex items-center justify-between py-1 border-b border-slate-50">
                    <span className="text-label-slate-400 font-medium">{t('providers.lbl_wire_protocol')}</span>
                    <span className="font-mono text-label-slate-700 bg-slate-100 px-2 py-0.5 rounded text-[11px]">
                      {selectedProvider.rawType || 'OpenAI API'}
                    </span>
                  </div>
                )}

                <div className="md:col-span-2 flex items-center justify-between py-1">
                  <span className="text-label-slate-400 font-medium">{t('providers.lbl_api_url')}</span>
                  <span className="font-mono text-label-violet-600 bg-violet-50/60 px-2 py-0.5 rounded text-[11px]">
                    {selectedProvider.apiUrl}
                  </span>
                </div>
              </div>

              <div className="space-y-4 pt-4 border-t border-slate-100 text-xs">
                {(() => {
                  const verifiedChatCount = cardModelData.chat.filter(
                    (m) => cardModelStatus[m]?.status === 'success' && cardModelStatus[m]?.enabled
                  ).length
                  const totalChatCount = cardModelData.chat.length
                  return (
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <h4 className="text-xs font-bold text-label-slate-900">
                          {t('providers.tab_models')}
                        </h4>
                        <span className="px-1.5 py-0.5 rounded-md bg-slate-100 text-label-slate-600 font-mono text-[10px] font-semibold">
                          {selectedProvider.modelsCount}
                        </span>
                      </div>
                      {totalChatCount > 0 && (
                        <span
                          className={`inline-flex items-center gap-1.5 px-2 py-0.5 rounded-md text-[11px] font-medium border ${
                            verifiedChatCount > 0 && selectedProvider.enabled
                              ? 'bg-emerald-50 text-label-emerald-700 border-emerald-200/80'
                              : 'bg-amber-50 text-label-amber-800 border-amber-200/80'
                          }`}
                        >
                          <span
                            className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                              verifiedChatCount > 0 && selectedProvider.enabled ? 'bg-emerald-500' : 'bg-amber-500'
                            }`}
                          />
                          <span>
                            {verifiedChatCount > 0
                              ? selectedProvider.enabled
                                ? t('providers.badge_auto_pool_verified', {
                                    verified: verifiedChatCount,
                                    total: totalChatCount,
                                  })
                                : t('providers.badge_auto_pool_provider_disabled', {
                                    verified: verifiedChatCount,
                                    total: totalChatCount,
                                  })
                              : t('providers.badge_auto_pool_unverified', { total: totalChatCount })}
                          </span>
                        </span>
                      )}
                    </div>
                  )
                })()}
                <div className="flex flex-wrap items-center justify-between gap-2.5 pb-3 border-b border-slate-100">
                  <div className="flex flex-wrap items-center gap-3">
                    <div className="flex items-center gap-1 bg-slate-100/80 p-0.5 rounded-xl border border-slate-200/60">
                      <button
                        type="button"
                        onClick={() => setModelCategoryFilter('all')}
                        className={`px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${modelCategoryFilter === 'all'
                          ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                          : 'text-label-slate-500 hover:text-label-slate-700'
                          }`}
                      >
                        {t('providers.filter_all_count', { count: cardModelData.all.length })}
                      </button>
                      <button
                        type="button"
                        onClick={() => setModelCategoryFilter('chat')}
                        className={`flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${modelCategoryFilter === 'chat'
                          ? 'bg-panel text-label-violet-700 shadow-2xs font-semibold'
                          : 'text-label-slate-500 hover:text-label-slate-700'
                          }`}
                      >
                        <span>{t('providers.filter_chat')}</span>
                        <span className="text-[10px] opacity-75 font-mono">({cardModelData.chat.length})</span>
                      </button>
                      <button
                        type="button"
                        onClick={() => setModelCategoryFilter('special')}
                        className={`flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-medium transition-all cursor-pointer ${modelCategoryFilter === 'special'
                          ? 'bg-panel text-label-sky-700 shadow-2xs font-semibold'
                          : 'text-label-slate-500 hover:text-label-slate-700'
                          }`}
                      >
                        <span>{t('providers.filter_special')}</span>
                        <span className="text-[10px] opacity-75 font-mono">({cardModelData.special.length})</span>
                      </button>
                    </div>

                    <span className="text-[11px] text-label-slate-400">
                      {t('providers.models_toggle_hint')}
                    </span>
                  </div>

                  <div className="flex flex-wrap items-center gap-2">
                    <button
                      type="button"
                      onClick={handleCardFetchModels}
                      disabled={cardFetching}
                      className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-700 hover:bg-slate-50 text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
                      title={t('providers.tip_refetch_models')}
                    >
                      <RefreshCw className={`w-3.5 h-3.5 ${cardFetching ? 'animate-spin text-label-violet-600' : 'text-label-slate-500'}`} />
                      <span>{cardFetching ? t('providers.modal_fetching') : t('providers.btn_refetch_models')}</span>
                    </button>

                    <button
                      type="button"
                      onClick={handleCardBatchTestAll}
                      disabled={cardBatchTesting || cardModelData.all.length === 0}
                      className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
                      title={t('providers.tip_batch_probe')}
                    >
                      {cardBatchTesting ? (
                        <Loader2 className="w-3.5 h-3.5 animate-spin text-label-violet-600" />
                      ) : (
                        <Zap className="w-3.5 h-3.5 text-label-violet-600 fill-violet-600" />
                      )}
                      <span>{cardBatchTesting ? t('providers.btn_batch_probing') : t('providers.btn_batch_probe')}</span>
                    </button>

                    {Object.values(cardModelStatus).some((v) => v.status === 'error' && v.enabled) && (
                      <button
                        type="button"
                        onClick={handleCardDisableAllFailed}
                        className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-rose-50 hover:bg-rose-100 text-label-rose-700 border border-rose-200 text-xs font-medium transition-all shadow-2xs cursor-pointer active:scale-95"
                        title={t('providers.tip_disable_failed')}
                      >
                        <ShieldCheck className="w-3.5 h-3.5 text-label-rose-600" />
                        <span>{t('providers.btn_disable_failed')}</span>
                      </button>
                    )}

                    <button
                      type="button"
                      onClick={handleCardSaveStatus}
                      disabled={cardSaving || cardBatchTesting}
                      className="flex items-center gap-1.5 px-3.5 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
                      title={cardBatchTesting ? t('providers.tip_save_status_busy') : t('providers.tip_save_status')}
                    >
                      {cardSaving ? (
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      ) : cardBatchTesting ? (
                        <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      ) : (
                        <Save className="w-3.5 h-3.5" />
                      )}
                      <span>
                        {cardSaving
                          ? t('common.saving')
                          : cardBatchTesting
                            ? t('providers.modal_testing_wait')
                            : t('providers.btn_save_status')}
                      </span>
                    </button>

                    <div className="relative">
                      <Search className="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 text-label-slate-400" />
                      <input
                        type="text"
                        data-search-input="true"
                        placeholder={t('providers.search_model_short')}
                        value={cardSearchKeyword}
                        onChange={(e) => setCardSearchKeyword(e.target.value)}
                        className="pl-7 pr-7 py-1.5 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-1 focus:ring-violet-500 focus:border-violet-500 transition-all w-32 sm:w-40 shadow-2xs"
                      />
                      {cardSearchKeyword && (
                        <button
                          type="button"
                          onClick={() => setCardSearchKeyword('')}
                          className="absolute right-2 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
                          title={t('common.clear_search')}
                        >
                          <X className="w-3 h-3" />
                        </button>
                      )}
                    </div>

                    <div className="flex items-center gap-1 bg-slate-100/90 p-1 rounded-xl border border-slate-200/80 shadow-2xs shrink-0">
                    {(() => {
                      const availCount = cardBatchTesting && cardBatchProgress ? cardBatchProgress.available : cardModelData.available.length
                      return (
                      <button
                        type="button"
                        onClick={() => setCardStatusFilter('available')}
                        className={`flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-bold transition-all cursor-pointer whitespace-nowrap active:scale-95 ${cardStatusFilter === 'available'
                          ? availCount > 0
                            ? 'bg-emerald-600 text-white ring-2 ring-emerald-500/40 shadow-xs'
                            : 'bg-slate-600 text-white ring-2 ring-slate-400/40 shadow-xs'
                          : availCount > 0
                            ? 'bg-emerald-50 text-label-emerald-700 hover:bg-emerald-100 border border-emerald-200/60'
                            : 'bg-slate-100 text-label-slate-500 hover:bg-slate-200 border border-slate-200/70'
                          }`}
                        title={t('providers.tip_filter_avail')}
                      >
                        <Check className="w-3 h-3 stroke-[3]" />
                        <span>{availCount}</span>
                      </button>
                      )
                    })()}

                      <button
                        type="button"
                        onClick={() => setCardStatusFilter('unavailable')}
                        className={`flex items-center gap-1 px-2.5 py-1 rounded-lg text-xs font-bold transition-all cursor-pointer whitespace-nowrap active:scale-95 ${cardStatusFilter === 'unavailable'
                          ? 'bg-slate-700 text-white ring-2 ring-slate-500/40 shadow-xs'
                          : 'bg-slate-200 text-label-slate-700 hover:bg-slate-300'
                          }`}
                        title={t('providers.tip_filter_unavail')}
                      >
                        <X className="w-3 h-3 stroke-[3]" />
                        <span>{cardBatchTesting && cardBatchProgress ? cardBatchProgress.unavailable : cardModelData.unavailable.length}</span>
                      </button>

                      <button
                        type="button"
                        onClick={() => setCardStatusFilter('all')}
                        className={`px-2 py-1 rounded-lg text-[11px] font-semibold transition-all whitespace-nowrap cursor-pointer ${cardStatusFilter === 'all'
                          ? 'bg-violet-600 text-white shadow-2xs'
                          : 'text-label-slate-600 hover:text-label-slate-900 hover:bg-slate-200/60'
                          }`}
                        title={t('providers.tip_filter_all')}
                      >
                        {t('providers.filter_all_count', { count: cardModelData.all.length })}
                      </button>
                    </div>

                    {cardBatchProgress && (
                      <div className="flex items-center gap-2 px-2.5 py-1.5 rounded-xl bg-panel border border-slate-200/90 shadow-2xs animate-in fade-in duration-200 shrink-0">
                        <div className="flex items-center gap-1.5">
                          <div className="w-16 sm:w-20 h-2 rounded-full bg-slate-100 border border-slate-200/80 overflow-hidden relative">
                            <div
                              className="h-full bg-gradient-to-r from-violet-500 via-indigo-500 to-emerald-500 transition-all duration-200 rounded-full"
                              style={{
                                width: `${cardBatchProgress.total > 0
                                  ? Math.min(100, Math.round((cardBatchProgress.completed / cardBatchProgress.total) * 100))
                                  : 0
                                  }%`,
                              }}
                            />
                          </div>
                          <span className="font-mono font-bold text-label-violet-700 text-xs">
                            {cardBatchProgress.total > 0
                              ? `${Math.round((cardBatchProgress.completed / cardBatchProgress.total) * 100)}%`
                              : '0%'}
                          </span>
                        </div>

                        <div className="h-3 w-px bg-slate-200" />

                        <div className="flex items-center gap-1 font-mono text-[11px] text-label-slate-600">
                          <span className="text-label-slate-400">{t('providers.lbl_tested_progress')}</span>
                          <span className="font-bold text-label-slate-800">{cardBatchProgress.completed}</span>
                          <span className="text-label-slate-400">/</span>
                          <span className="text-label-slate-500">{cardBatchProgress.total}</span>
                        </div>
                      </div>
                    )}
                  </div>
                </div>

                {cardModelData.filtered.length === 0 ? (
                  <div className="text-center py-8 bg-slate-50/60 rounded-2xl border border-dashed border-slate-200 text-xs text-label-slate-500 space-y-2.5">
                    <p>{t('providers.empty_filtered_models')}</p>
                    <button
                      type="button"
                      onClick={() => {
                        setCardStatusFilter('all')
                        setCardSearchKeyword('')
                        setModelCategoryFilter('all')
                      }}
                      className="px-3.5 py-1.5 rounded-xl bg-panel border border-slate-200 text-label-violet-600 font-medium hover:bg-violet-50 transition-all cursor-pointer shadow-2xs"
                    >
                      {t('providers.btn_reset_filters')}
                    </button>
                  </div>
                ) : (
                  <div className="grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 gap-2.5 pt-1">
                    {cardModelData.filtered.map((mName) => {
                      const item = cardModelStatus[mName] || { status: 'idle', enabled: true }
                      const cat = getModelCategoryInfo(mName)
                      return (
                        <div
                          key={mName}
                          className={`flex items-center justify-between p-2.5 rounded-xl border transition-all ${!item.enabled
                            ? 'bg-slate-50/60 border-slate-200 text-label-slate-400 opacity-75'
                            : item.status === 'success'
                              ? 'bg-panel border-emerald-200/80 shadow-2xs'
                              : item.status === 'skipped'
                                ? 'bg-slate-50/40 border-slate-200/90'
                                : item.status === 'error'
                                  ? 'bg-rose-50/30 border-rose-200'
                                  : 'bg-panel border-slate-200/80 shadow-2xs'
                            }`}
                        >
                          <div className="flex items-center gap-2 min-w-0 pr-2">
                            <span
                              className={`w-2 h-2 rounded-full shrink-0 ${!item.enabled
                                ? item.error?.startsWith('cloud_deprecated:')
                                  ? 'bg-amber-400'
                                  : 'bg-slate-300'
                                : item.status === 'success'
                                  ? 'bg-emerald-500 shadow-xs shadow-emerald-500/50'
                                  : item.status === 'skipped'
                                    ? 'bg-sky-400'
                                    : item.status === 'error'
                                      ? 'bg-rose-500'
                                      : item.status === 'testing'
                                        ? 'bg-violet-500 animate-pulse'
                                        : 'bg-slate-300'
                                }`}
                            />
                            <div className="min-w-0">
                              <div className="flex items-center gap-1.5">
                                <span className="font-mono font-medium text-label-slate-800 text-xs truncate" title={mName}>
                                  {mName}
                                </span>
                                {!cat.isChat && (
                                  <span
                                    className={`px-1.5 py-0.2 rounded text-[9px] font-medium border shrink-0 ${cat.badgeStyle}`}
                                    title={cat.desc}
                                  >
                                    {cat.badge}
                                  </span>
                                )}
                              </div>
                              <div className="text-[10px] text-label-slate-400 flex items-center gap-1.5 mt-0.5 min-w-0">
                                {item.status === 'testing' ? (
                                  <span className="text-label-violet-600 font-medium flex items-center gap-1 whitespace-nowrap">
                                    <Loader2 className="w-2.5 h-2.5 animate-spin shrink-0" /> {t('providers.status_probing')}
                                  </span>
                                ) : !item.enabled ? (
                                  item.error?.startsWith('cloud_deprecated:') ? (
                                    <span
                                      className="text-label-amber-700 font-medium truncate"
                                      title={t('cloud.model_deprecated_tooltip')}
                                    >
                                      {t('cloud.model_deprecated_badge')}
                                    </span>
                                  ) : item.status === 'error' && item.error ? (
                                    <span className="text-label-rose-600 font-medium truncate" title={item.error}>
                                      {item.error.slice(0, 24)}
                                    </span>
                                  ) : (
                                    <span className="inline-flex items-center gap-1 min-w-0 whitespace-nowrap">
                                      <span className="text-label-amber-600 font-medium">{t('providers.status_disabled')}</span>
                                      {item.status === 'success' && item.latency !== undefined && (
                                        <span className="text-label-slate-400 font-mono">· {item.latency}ms</span>
                                      )}
                                    </span>
                                  )
                                ) : item.status === 'success' ? (
                                  <span className="text-label-emerald-600 font-bold font-mono whitespace-nowrap">
                                    {item.latency !== undefined
                                      ? t('providers.status_avail_ms', { ms: item.latency })
                                      : t('providers.status_avail')}
                                  </span>
                                ) : item.status === 'skipped' ? (
                                  <span className="text-label-sky-600 font-medium truncate" title={item.error || cat.desc}>
                                    {item.error ? item.error.slice(0, 22) : t('providers.status_special_skip')}
                                  </span>
                                ) : item.status === 'error' ? (
                                  <span className="text-label-rose-600 font-medium truncate" title={item.error || t('providers.status_unavail')}>
                                    {item.error ? item.error.slice(0, 24) : t('providers.status_unavail')}
                                  </span>
                                ) : (
                                  <span className="truncate">{!cat.isChat ? cat.label : t('providers.status_untested')}</span>
                                )}
                              </div>
                            </div>
                          </div>

                          <div className="flex items-center gap-2 shrink-0">
                            <button
                              type="button"
                              onClick={() => handleCardTestSingleModel(mName)}
                              disabled={item.status === 'testing'}
                              className="p-1 rounded-lg text-label-slate-400 hover:text-label-violet-600 hover:bg-violet-50 transition-colors cursor-pointer"
                              title={cat.isChat ? t('providers.tip_test_single') : t('providers.tip_non_text', { desc: cat.desc })}
                            >
                              {item.status === 'testing' ? (
                                <Loader2 className="w-3.5 h-3.5 animate-spin text-label-violet-600" />
                              ) : (
                                <Play className="w-3.5 h-3.5" />
                              )}
                            </button>

                            <button
                              type="button"
                              onClick={() => handleCardToggleModelEnabled(mName)}
                              className={`relative inline-flex h-4.5 w-8 shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors duration-200 ease-in-out focus:outline-none ${item.enabled ? 'bg-emerald-500' : 'bg-slate-200'
                                }`}
                              title={item.enabled ? t('providers.tip_toggle_off') : t('providers.tip_toggle_on')}
                            >
                              <span
                                className={`pointer-events-none inline-block h-3.5 w-3.5 transform rounded-full bg-panel shadow ring-0 transition duration-200 ease-in-out ${item.enabled ? 'translate-x-3.5' : 'translate-x-0'
                                  }`}
                              />
                            </button>
                          </div>
                        </div>
                      )
                    })}
                  </div>
                )}
              </div>
              </div>
            )}

            {activeTab === 'logs' && (
              <div className="space-y-3 pt-1 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2.5 pb-2.5 border-b border-slate-100">
                  <div className="flex items-center gap-2 text-label-slate-700">
                    <Clock className="w-4 h-4 text-label-violet-600" />
                    <span className="font-bold text-label-slate-900 text-xs">
                      {t('providers.logs_recent_title', { name: selectedProvider.name.split(' (')[0] })}
                    </span>
                    <span className="text-[11px] text-label-slate-400">{t('providers.logs_recent_sub')}</span>
                  </div>

                  <button
                    type="button"
                    onClick={() => {
                      if (onNavigateTab) {
                        onNavigateTab('logs', { provider: selectedProvider.id })
                      }
                    }}
                    className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-violet-50 hover:bg-violet-100 text-label-violet-700 text-xs font-medium border border-violet-200/80 shadow-2xs transition-all cursor-pointer active:scale-95"
                  >
                    <span>{t('providers.btn_goto_all_logs')}</span>
                    <ExternalLink className="w-3.5 h-3.5" />
                  </button>
                </div>

                {loadingLogs ? (
                  <div className="flex items-center justify-center py-10 text-label-slate-400 gap-2">
                    <Loader2 className="w-4 h-4 animate-spin text-label-violet-600" />
                    <span>{t('providers.logs_loading', { name: selectedProvider.name.split(' (')[0] })}</span>
                  </div>
                ) : logResponse?.failed ? <p role="status">{t('overview.logs_failed')}</p> : providerLogs.length === 0 ? (
                  <div className="text-center py-10 bg-slate-50/50 rounded-2xl border border-dashed border-slate-200 text-label-slate-400 space-y-1.5">
                    <p className="font-medium text-label-slate-500">{t('providers.logs_empty_title')}</p>
                    <p className="text-[11px] text-label-slate-400">
                      {t('providers.logs_empty_sub')}
                    </p>
                  </div>
                ) : (
                  <div className="border border-slate-200/80 rounded-xl overflow-hidden shadow-2xs">
                    <table className="w-full text-left text-xs">
                      <thead>
                        <tr className="bg-slate-50/80 border-b border-slate-100 text-[11px] text-label-slate-400 font-medium whitespace-nowrap">
                          <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_time')}</th>
                          <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_client')}</th>
                          <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_model')}</th>
                          <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_tokens')}</th>
                          <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_latency')}</th>
                          <th className="py-2.5 px-3 whitespace-nowrap">{t('providers.logs_th_status')}</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-slate-100">
                        {providerLogs.map((log: any) => {
                          const isSuccess = log.success !== false && (log.status === 200 || log.status === 0 || !log.error_msg)
                          const timeStr = log.timestamp
                            ? new Date(log.timestamp).toLocaleTimeString()
                            : log.date || '-'
                          const modelLabel = log.requested_model || log.model || '-'
                          return (
                            <tr key={log.id} className="hover:bg-slate-50/60 transition-colors">
                              <td className="py-2.5 px-3 font-mono text-label-slate-600 text-[11px] whitespace-nowrap">{timeStr}</td>
                              <td className="py-2.5 px-3 whitespace-nowrap">
                                <span className="px-2 py-0.5 rounded-md text-[10px] font-medium bg-slate-100 text-label-slate-700 border border-slate-200/60 font-mono">
                                  {log.client || '-'}
                                </span>
                              </td>
                              <td
                                className="py-2.5 px-3 font-mono text-label-slate-800 text-[11px] font-medium truncate max-w-[170px]"
                                title={modelLabel}
                              >
                                {modelLabel}
                              </td>
                              <td className="py-2.5 px-3 font-mono text-label-slate-600 text-[11px]">
                                {log.total_tokens ? log.total_tokens.toLocaleString() : 0}
                              </td>
                              <td className="py-2.5 px-3 font-mono text-label-slate-600 text-[11px]">
                                {log.duration_ms ? `${log.duration_ms}ms` : '<10ms'}
                              </td>
                              <td className="py-2.5 px-3">
                                {isSuccess ? (
                                  <span className="inline-flex items-center gap-1 text-[11px] text-label-emerald-600 font-medium">
                                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shadow-xs shadow-emerald-500/50" />
                                    {t('overview.success')}
                                  </span>
                                ) : (
                                  <span
                                    className="inline-flex items-center gap-1 text-[11px] text-label-rose-600 font-medium truncate max-w-[200px]"
                                    title={log.error_msg || t('common.error')}
                                  >
                                    <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
                                    {t('overview.failed')} ({log.error_msg ? log.error_msg.slice(0, 18) + '...' : t('common.error')})
                                  </span>
                                )}
                              </td>
                            </tr>
                          )
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>
            )}
          </div>
        </ModalSurface>
      )}

      {isAddModalOpen && (() => {
        const presetEntries: { id: ProviderPresetId; label: string; icon: React.ReactNode }[] = [
          { id: 'deepseek', label: 'DeepSeek', icon: <DeepSeekIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'anthropic', label: 'Anthropic', icon: <AnthropicIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'openai_chat', label: 'OpenAI (Chat)', icon: <OpenAIIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'openai_responses', label: 'OpenAI (Responses)', icon: <OpenAIIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'openrouter', label: 'OpenRouter', icon: <OpenRouterIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'groq', label: 'Groq', icon: <GroqIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'opencode', label: 'OpenCode Zen', icon: <OpenCodeMark className="w-3 h-3.5 shrink-0" /> },
          { id: 'opencode_go', label: 'OpenCode Go', icon: <OpenCodeMark className="w-3 h-3.5 shrink-0 text-label-violet-600" /> },
          { id: 'aistudio', label: 'AI Studio', icon: <AiStudioIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'vertex', label: 'Vertex AI', icon: <GcpIcon className="w-3.5 h-3.5 shrink-0" /> },
          { id: 'nvidia', label: 'NVIDIA NIM', icon: <NvidiaIcon className="w-3.5 h-3.5 shrink-0" /> },
        ]
        const customPresetEntry = {
          id: 'custom' as ProviderPresetId,
          label: t('providers.modal_preset_custom'),
          icon: <SlidersHorizontal className="w-3.5 h-3.5 shrink-0 text-label-slate-500" />,
        }
        const activePresetItem = presetEntries.find((item) => item.id === selectedPreset) || null
        const isPresetSummaryCompact =
          modalMode === 'add' && !showEndpointConfig && Boolean(activePresetItem)
        const shortProtocolBadge =
          formType === 'openai_chat'
            ? 'OpenAI Chat'
            : formType === 'openai_responses'
            ? 'OpenAI Responses'
            : formType === 'anthropic'
            ? 'Anthropic'
            : formType === 'google_ai_studio'
            ? 'Gemini API'
            : formType === 'gcp_vertex_ai'
            ? 'Vertex AI'
            : 'OpenAI Compatible'
        return (
        <ModalSurface label={modalMode === 'edit' ? t('providers.modal_edit_title', { name: formName }) : t('providers.modal_add_title')} onDismiss={requestCloseEditor}>
          <div
            onClick={(e) => e.stopPropagation()}
            className={`bg-panel rounded-2xl shadow-2xl border border-slate-200/90 ${
              modalMode === 'add'
                ? 'w-[760px] h-[min(628px,88vh)]'
                : isVertexProviderType(formType)
                ? 'w-[540px] h-[min(620px,88vh)]'
                : 'w-[540px] max-h-[88vh]'
            } max-w-[calc(100vw-2rem)] flex flex-col overflow-hidden animate-in zoom-in-95 duration-150`}
          >
            {toastMsg && (
              <div
                role="status"
                className={`px-5 py-2 text-xs font-medium border-b shrink-0 ${
                  toastMsg.type === 'error'
                    ? 'bg-rose-50 border-rose-200/70 text-label-rose-800'
                    : 'bg-slate-50 border-slate-200/70 text-label-slate-700'
                }`}
              >
                {toastMsg.text}
              </div>
            )}

            {/* Fixed macOS Sheet Header */}
            <div className="px-5 py-3.5 border-b border-slate-200/70 flex items-center justify-between bg-slate-50/50 shrink-0">
              <div className="flex items-center gap-2.5 min-w-0">
                <div className="w-7 h-7 rounded-lg bg-violet-100 text-label-violet-700 flex items-center justify-center shrink-0">
                  {modalMode === 'edit' ? <Edit2 className="w-3.5 h-3.5" /> : <Plus className="w-4 h-4 stroke-[2.5]" />}
                </div>
                <div className="min-w-0">
                  <h3 className="text-sm font-bold text-label-slate-900 leading-tight truncate">
                    {modalMode === 'edit'
                      ? t('providers.modal_edit_title', { name: formName })
                      : t('providers.modal_add_title')}
                  </h3>
                  <p className="text-[11px] text-label-slate-400 mt-0.5 truncate">
                    {modalMode === 'edit'
                      ? t('providers.modal_edit_subtitle')
                      : t('providers.modal_add_subtitle')}
                  </p>
                </div>
              </div>
              <button
                type="button"
                aria-label={t('common.close')}
                disabled={isSaving || isBatchTesting}
                onClick={requestCloseEditor}
                className="p-1 rounded-lg text-label-slate-400 hover:text-label-slate-600 hover:bg-slate-200/50 transition-colors cursor-pointer disabled:opacity-50 shrink-0"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {/* Split Body: Left macOS Preset Sidebar (Add Mode) + Right Form Pane */}
            <div className="flex-1 min-h-0 flex flex-col sm:flex-row overflow-hidden">
              {modalMode === 'add' && (
                <aside className="sm:w-[196px] shrink-0 bg-slate-50/80 dark:bg-canvas/55 border-b sm:border-b-0 sm:border-r border-slate-200/70 flex flex-col min-h-0">
                  <div className="hidden sm:flex items-center gap-1.5 px-3 pt-3 pb-1.5 text-[10.5px] font-semibold uppercase tracking-wider text-label-slate-400 shrink-0">
                    <Sparkles className="w-3 h-3 text-label-violet-500" />
                    <span>{t('providers.modal_sidebar_presets')}</span>
                  </div>
                  <div
                    data-tour="form-presets"
                    className="flex sm:flex-col gap-1 sm:gap-0.5 px-2.5 py-2 sm:px-2 sm:py-1 overflow-x-auto sm:overflow-x-visible sm:overflow-y-auto flex-1"
                  >
                    {presetEntries.map((item) => {
                      const isSelected = selectedPreset === item.id
                      return (
                        <button
                          key={item.id}
                          type="button"
                          aria-pressed={isSelected}
                          disabled={isSaving || isBatchTesting}
                          onClick={() => applyPreset(item.id)}
                          className={`inline-flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-[11.5px] whitespace-nowrap sm:w-full text-left transition-all cursor-pointer shrink-0 disabled:opacity-50 disabled:cursor-not-allowed ${
                            isSelected
                              ? 'bg-violet-50 text-label-violet-900 font-semibold ring-1 ring-inset ring-violet-300/70 shadow-2xs'
                              : 'text-label-slate-700 hover:bg-slate-200/55 dark:hover:bg-slate-100/40 font-medium'
                          }`}
                        >
                          {item.icon}
                          <span className="truncate">{item.label}</span>
                        </button>
                      )
                    })}

                    <div className="hidden sm:block my-1.5 mx-1 border-t border-slate-200/70 shrink-0" />

                    <button
                      type="button"
                      aria-pressed={selectedPreset === 'custom'}
                      disabled={isSaving || isBatchTesting}
                      onClick={() => applyPreset('custom')}
                      className={`inline-flex items-center gap-2 px-2.5 py-1.5 rounded-lg text-[11.5px] whitespace-nowrap sm:w-full text-left transition-all cursor-pointer shrink-0 disabled:opacity-50 disabled:cursor-not-allowed ${
                        selectedPreset === 'custom'
                          ? 'bg-violet-50 text-label-violet-900 font-semibold ring-1 ring-inset ring-violet-300/70 shadow-2xs'
                          : 'text-label-slate-700 hover:bg-slate-200/55 dark:hover:bg-slate-100/40 font-medium'
                      }`}
                    >
                      {customPresetEntry.icon}
                      <span className="truncate">{customPresetEntry.label}</span>
                    </button>
                  </div>

                  {onOpenCloudImport && (
                    <div className="hidden sm:block px-2.5 py-2 border-t border-slate-200/70 shrink-0">
                      <button
                        type="button"
                        disabled={isSaving || isBatchTesting}
                        onClick={() => {
                          closeAddModal()
                          onOpenCloudImport('catalog')
                        }}
                        title={t('providers.modal_cloud_import_hint')}
                        className="w-full inline-flex items-center gap-1.5 px-2 py-1.5 rounded-lg text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 hover:bg-panel/80 transition-colors cursor-pointer disabled:opacity-50"
                      >
                        <Cloud className="w-3.5 h-3.5 text-label-slate-400 shrink-0" />
                        <span className="truncate">{t('providers.modal_cloud_import_short')}</span>
                      </button>
                    </div>
                  )}
                </aside>
              )}

              <form
                id="provider-editor-form"
                onSubmit={handleSaveUpstream}
                noValidate
                className="flex-1 min-w-0 overflow-y-auto [scrollbar-gutter:stable] px-5 py-4 space-y-3.5 text-xs"
              >
                {/* Compact Preset Connection Summary Bar (official presets in Add mode) */}
                {isPresetSummaryCompact && activePresetItem && (
                  <div className="flex items-center justify-between gap-2.5 px-3 py-2 rounded-xl bg-slate-50/90 border border-slate-200/80">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <div className="w-7 h-7 rounded-lg bg-panel border border-slate-200/80 flex items-center justify-center shrink-0 shadow-2xs">
                        {activePresetItem.icon}
                      </div>
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5">
                          <span className="text-xs font-semibold text-label-slate-900 truncate">
                            {activePresetItem.label}
                          </span>
                          <span
                            data-tour="form-type"
                            className="text-[10px] px-1.5 py-0.5 rounded-md bg-panel border border-slate-200/80 text-label-slate-600 font-medium shrink-0"
                          >
                            {shortProtocolBadge}
                          </span>
                        </div>
                        <div
                          data-tour="form-base-url"
                          title={
                            isVertexProviderType(formType) && formAuthType === 'credentials_json'
                              ? vertexHostForLocation(formLocation)
                              : formBaseURL
                          }
                          className="text-[10.5px] font-mono text-label-slate-400 truncate mt-0.5"
                        >
                          {isVertexProviderType(formType) && formAuthType === 'credentials_json'
                            ? vertexHostForLocation(formLocation)
                            : formBaseURL}
                        </div>
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={() => setShowEndpointConfig(true)}
                      className="px-2 py-1 rounded-lg text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 hover:bg-panel border border-transparent hover:border-slate-200/80 transition-colors cursor-pointer shrink-0"
                    >
                      {t('providers.modal_edit_connection')}
                    </button>
                  </div>
                )}

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">
                      {t('providers.modal_id_label')} <span className="text-label-rose-500">*</span>
                    </label>
                    <input
                      type="text"
                      data-tour="form-name"
                      disabled={modalMode === 'edit'}
                      placeholder={t('providers.modal_id_multi_placeholder')}
                      value={formName}
                      onChange={(e) => setFormName(e.target.value)}
                      className={`w-full px-3 py-1.5 rounded-xl border border-slate-200 font-mono text-xs transition-all ${modalMode === 'edit'
                        ? 'bg-slate-100 text-label-slate-500 cursor-not-allowed'
                        : 'text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500'
                        }`}
                    />
                    <span className="text-[10px] text-label-slate-400 mt-0.5 block">
                      {modalMode === 'edit' ? t('providers.modal_id_readonly_hint') : t('providers.modal_id_multi_hint')}
                    </span>
                  </div>

                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">
                      {t('providers.modal_label_title')}
                    </label>
                    <input
                      type="text"
                      placeholder={t('providers.modal_label_placeholder')}
                      value={formLabel}
                      onChange={(e) => setFormLabel(e.target.value)}
                      className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 text-xs transition-all"
                    />
                    <span className="text-[10px] text-label-slate-400 mt-0.5 block">
                      {t('providers.modal_label_hint')}
                    </span>
                  </div>
                </div>

                {!isPresetSummaryCompact && (
                  <div data-tour="form-type">
                    <div className="flex items-center justify-between mb-1">
                      <label className="block font-semibold text-label-slate-700">{t('providers.modal_type_label')}</label>
                      {modalMode === 'add' && activePresetItem && (
                        <button
                          type="button"
                          onClick={() => setShowEndpointConfig(false)}
                          className="text-[11px] font-medium text-label-slate-400 hover:text-label-violet-700 cursor-pointer"
                        >
                          {t('providers.modal_collapse_connection')}
                        </button>
                      )}
                    </div>
                    <CustomSelect
                      value={formType}
                      searchable={false}
                      triggerClassName="py-1.5"
                      options={[
                        { value: 'openai_chat', label: t('providers.modal_type_openai_chat') },
                        { value: 'openai_responses', label: t('providers.modal_type_openai_responses') },
                        { value: 'anthropic', label: t('providers.modal_type_anthropic') },
                        { value: 'google_ai_studio', label: t('providers.modal_type_google_ai_studio') },
                        { value: 'gcp_vertex_ai', label: t('providers.modal_type_gcp_vertex_ai') },
                        { value: 'openai_compatible', label: t('providers.modal_type_openai_compatible') },
                      ]}
                      onChange={(next) => {
                        setFormType(next)
                        if (next === 'google_ai_studio' && (!formBaseURL || formBaseURL.includes('deepseek') || formBaseURL.includes('openai.com') || formBaseURL.includes('anthropic.com'))) {
                          setFormBaseURL('https://generativelanguage.googleapis.com')
                        } else if (next === 'gcp_vertex_ai') {
                          setFormBaseURL('https://aiplatform.googleapis.com')
                        } else if (next === 'anthropic' && formBaseURL.includes('opencode.ai/inference/go/openai/v1')) {
                          setFormBaseURL('https://opencode.ai/inference/go/anthropic/v1')
                        } else if ((next === 'openai_chat' || next === 'openai_responses' || next === 'openai_compatible') && formBaseURL.includes('opencode.ai/inference/go/anthropic/v1')) {
                          setFormBaseURL('https://opencode.ai/inference/go/openai/v1')
                        } else if (next === 'anthropic' && (!formBaseURL || formBaseURL.includes('deepseek') || formBaseURL.includes('openai.com') || formBaseURL.includes('googleapis.com'))) {
                          setFormBaseURL('https://api.anthropic.com')
                        }
                      }}
                    />
                  </div>
                )}

              {isVertexProviderType(formType) && (
                <>
                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1">
                      {t('providers.auth_type_label')}
                    </label>
                    <div
                      role="tablist"
                      aria-label={t('providers.auth_type_label')}
                      className="grid grid-cols-2 p-[2px] h-[30px] rounded-[9px] bg-slate-200/75 dark:bg-canvas/90 ring-1 ring-inset ring-black/[0.05] dark:ring-white/[0.06] select-none"
                    >
                      <button
                        type="button"
                        role="tab"
                        aria-selected={formAuthType === 'api_key'}
                        onClick={() => setFormAuthType('api_key')}
                        className={`w-full h-full rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${
                          formAuthType === 'api_key'
                            ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                            : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                        }`}
                      >
                        {t('providers.auth_type_api_key')}
                      </button>
                      <button
                        type="button"
                        role="tab"
                        aria-selected={formAuthType === 'credentials_json'}
                        onClick={() => setFormAuthType('credentials_json')}
                        className={`w-full h-full rounded-[7px] text-xs font-medium leading-none transition-all duration-150 cursor-pointer ${
                          formAuthType === 'credentials_json'
                            ? 'bg-white dark:bg-slate-100 text-label-slate-900 shadow-[0_1px_2px_rgba(0,0,0,0.09),0_0_0_0.5px_rgba(0,0,0,0.06)] dark:shadow-[0_1px_2px_rgba(0,0,0,0.4),inset_0_0.5px_0_rgba(255,255,255,0.12)]'
                            : 'text-label-slate-500 dark:text-zinc-400 hover:text-label-slate-800 dark:hover:text-zinc-200'
                        }`}
                      >
                        {t('providers.auth_type_credentials_json')}
                      </button>
                    </div>

                    {localGcpAdc?.found && (formAuthType !== 'credentials_json' || formCredentialsJSON.trim() === '') && (
                      <div className="mt-2 flex items-center justify-between gap-2 px-3 py-2 rounded-xl bg-emerald-50/70 border border-emerald-200/70 text-[11px] text-label-emerald-800">
                        <div className="flex items-center gap-1.5 min-w-0">
                          <Sparkles className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
                          <span className="truncate font-medium">
                            {t('providers.local_adc_detected', {
                              path: localGcpAdc.display_path || 'gcloud',
                            })}
                          </span>
                        </div>
                        <button
                          type="button"
                          onClick={handleImportLocalGcpAdc}
                          disabled={isImportingLocalAdc}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-panel hover:bg-emerald-100/70 text-label-emerald-700 border border-emerald-200 text-[11px] font-semibold shadow-2xs transition-all cursor-pointer shrink-0 disabled:opacity-50"
                        >
                          {isImportingLocalAdc && <Loader2 className="w-3 h-3 animate-spin" />}
                          <span>{t('providers.local_adc_import_btn')}</span>
                        </button>
                      </div>
                    )}
                  </div>

                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label htmlFor="provider-project-id" className="block font-semibold text-label-slate-700 mb-1">
                        {t('providers.project_id_label')}
                        {formAuthType === 'credentials_json' && <span className="text-label-rose-500 ml-0.5">*</span>}
                      </label>
                      <input
                        id="provider-project-id"
                        type="text"
                        placeholder={t('providers.project_id_placeholder')}
                        value={formProjectID}
                        onChange={(e) => setFormProjectID(e.target.value)}
                        aria-describedby="provider-project-id-help"
                        className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                      />
                      <p id="provider-project-id-help" className="text-[10px] text-label-slate-400 mt-0.5">
                        {formAuthType === 'credentials_json'
                          ? t('providers.project_id_help_creds')
                          : t('providers.project_id_help')}
                      </p>
                    </div>

                    <div>
                      <label htmlFor="provider-location" className="block font-semibold text-label-slate-700 mb-1">
                        {t('providers.location_label')}
                      </label>
                      <input
                        id="provider-location"
                        type="text"
                        placeholder={t('providers.location_placeholder')}
                        value={formLocation}
                        onChange={(e) => setFormLocation(e.target.value)}
                        aria-describedby="provider-location-help"
                        className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                      />
                      <p id="provider-location-help" className="text-[10px] text-label-slate-400 mt-0.5">
                        {t('providers.location_help')}
                      </p>
                    </div>
                  </div>
                </>
              )}

              {isVertexProviderType(formType) && formAuthType === 'credentials_json' ? (
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between gap-2">
                    <label htmlFor="provider-credentials-json" className="font-semibold text-label-slate-700">
                      {t('providers.credentials_json_label')} <span className="text-label-rose-500">*</span>
                    </label>
                    <div className="flex items-center gap-1.5">
                      <input
                        ref={credentialsFileInputRef}
                        type="file"
                        accept=".json,application/json"
                        className="hidden"
                        onChange={handleCredentialsFileUpload}
                      />
                      {isMaskedSecretValue(formCredentialsJSON) && (
                        <button
                          type="button"
                          onClick={handleRevealCredentialsJSON}
                          disabled={isRevealingCreds}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-slate-100 hover:bg-slate-200/80 text-label-slate-700 text-[11px] font-medium transition-all cursor-pointer disabled:opacity-50"
                        >
                          {isRevealingCreds ? (
                            <Loader2 className="w-3 h-3 animate-spin" />
                          ) : (
                            <Eye className="w-3 h-3" />
                          )}
                          <span>{t('providers.credentials_json_reveal')}</span>
                        </button>
                      )}
                      {formCredentialsJSON.trim() !== '' && (
                        <button
                          type="button"
                          onClick={() => setFormCredentialsJSON('')}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-slate-100 hover:bg-rose-50 hover:text-label-rose-700 text-label-slate-600 text-[11px] font-medium transition-all cursor-pointer"
                        >
                          <X className="w-3 h-3" />
                          <span>{t('providers.credentials_json_clear')}</span>
                        </button>
                      )}
                      {localGcpAdc?.found && formCredentialsJSON.trim() !== '' && (
                        <button
                          type="button"
                          onClick={handleImportLocalGcpAdc}
                          disabled={isImportingLocalAdc}
                          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-emerald-50 hover:bg-emerald-100 text-label-emerald-700 border border-emerald-200/80 text-[11px] font-medium transition-all cursor-pointer disabled:opacity-50"
                        >
                          {isImportingLocalAdc ? (
                            <Loader2 className="w-3 h-3 animate-spin" />
                          ) : (
                            <Sparkles className="w-3 h-3" />
                          )}
                          <span>{t('providers.local_adc_use_btn')}</span>
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => credentialsFileInputRef.current?.click()}
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 text-[11px] font-medium transition-all cursor-pointer"
                      >
                        <Upload className="w-3 h-3" />
                        <span>{t('providers.credentials_json_upload')}</span>
                      </button>
                    </div>
                  </div>
                  <textarea
                    id="provider-credentials-json"
                    data-tour="form-auth"
                    rows={4}
                    readOnly={isMaskedSecretValue(formCredentialsJSON)}
                    value={isMaskedSecretValue(formCredentialsJSON) ? '••••••••' : formCredentialsJSON}
                    onChange={(e) => applyCredentialsJSONText(e.target.value)}
                    placeholder={t('providers.credentials_json_placeholder')}
                    className={`w-full px-3 py-2 rounded-xl border border-slate-200 font-mono text-[11px] leading-relaxed transition-all focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 ${isMaskedSecretValue(formCredentialsJSON)
                      ? 'bg-slate-50 text-label-slate-500 cursor-default'
                      : 'bg-panel text-label-slate-800 placeholder-slate-400'
                      }`}
                  />
                  {isMaskedSecretValue(formCredentialsJSON) && (
                    <p className="text-[10px] text-label-emerald-700 font-medium">
                      {t('providers.credentials_json_saved_hint')}
                    </p>
                  )}
                  <p className="text-[10px] text-label-slate-400">
                    {t('providers.credentials_json_base_url_hint')}
                  </p>
                </div>
              ) : (
                <>
                  {!isPresetSummaryCompact && (
                    <div>
                      <label className="block font-semibold text-label-slate-700 mb-1 flex items-center justify-between">
                        <span>{t('providers.modal_base_url_label')}</span>
                        <Globe className="w-3.5 h-3.5 text-label-slate-400" />
                      </label>
                      <input
                        type="text"
                        data-tour="form-base-url"
                        placeholder="https://api.deepseek.com/v1"
                        value={formBaseURL}
                        onChange={(e) => setFormBaseURL(e.target.value)}
                        className="w-full px-3 py-1.5 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                      />
                    </div>
                  )}

                  <div>
                    <label className="block font-semibold text-label-slate-700 mb-1 flex items-center justify-between">
                      <span>
                        {t('providers.modal_api_key_label')}{' '}
                        {modalMode === 'add' ? (
                          <span className="text-label-rose-500">*</span>
                        ) : (
                          <span className="text-label-slate-400 font-normal">{t('providers.modal_api_key_edit_hint')}</span>
                        )}
                      </span>
                      {(() => {
                        const editingRaw = modalMode === 'edit' ? rawConfig?.providers?.find((pr) => pr.name === formName) : undefined
                        const modalKeyUrl = resolveFreeLLMProviderUrl(
                          {
                            cloudId: editingRaw?.cloud_id,
                            source: editingRaw?.source,
                            name: formName,
                            baseUrl: formBaseURL,
                            type: formType,
                          },
                          'get_key'
                        )
                        return modalKeyUrl ? (
                          <button
                            type="button"
                            onClick={() => void api.openExternal(modalKeyUrl)}
                            className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-800 cursor-pointer"
                          >
                            <span>{t('providers.btn_get_api_key')}</span>
                            <ExternalLink className="w-3 h-3" />
                          </button>
                        ) : (
                          <KeyRound className="w-3.5 h-3.5 text-label-slate-400" />
                        )
                      })()}
                    </label>
                    <div className="relative">
                      <input
                        type={showKey ? 'text' : 'password'}
                        data-tour="form-auth"
                        data-initial-focus={modalMode === 'add' ? '' : undefined}
                        placeholder={formBaseURL.toLowerCase().includes('opencode.ai') ? 'oc_sk_...' : 'sk-...'}
                        value={formApiKey}
                        onChange={(e) => setFormApiKey(e.target.value)}
                        className="w-full px-3 py-1.5 pr-16 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                      />
                      <div className="absolute right-2 top-1/2 -translate-y-1/2 flex items-center gap-1">
                        {formApiKey && !formApiKey.includes('•') && (
                          <button
                            type="button"
                            onClick={async () => {
                              const ok = await copyToClipboard(formApiKey)
                              if (ok) {
                                setCopiedModalKey(true)
                                setTimeout(() => setCopiedModalKey(false), 1800)
                              } else {
                                showToast(t('common.copy_failed'), 'error')
                              }
                            }}
                            title={t('providers.modal_copy_key')}
                            className="p-1 rounded text-label-slate-400 hover:text-label-violet-600 hover:bg-slate-100 transition-colors cursor-pointer"
                          >
                            {copiedModalKey ? <Check className="w-3.5 h-3.5 text-label-emerald-600" /> : <Copy className="w-3.5 h-3.5" />}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => setShowKey(!showKey)}
                          title={showKey ? t('providers.modal_hide_key') : t('providers.modal_show_key')}
                          className="p-1 rounded text-label-slate-400 hover:text-label-slate-600 hover:bg-slate-100 transition-colors cursor-pointer"
                        >
                          {showKey ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                        </button>
                      </div>
                    </div>
                  </div>
                </>
              )}

              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-1.5">
                    <label className="font-semibold text-label-slate-700">
                      {t('providers.modal_models_label')} ({modelPills.length})
                    </label>
                    <button
                      type="button"
                      onClick={() => {
                        if (modelViewMode === 'pills') {
                          setModelViewMode('text')
                        } else {
                          syncPillsFromString(formModels)
                          setModelViewMode('pills')
                        }
                      }}
                      className="text-[10px] text-label-violet-600 hover:text-label-violet-800 underline cursor-pointer ml-1"
                    >
                      {modelViewMode === 'pills' ? t('providers.modal_switch_text') : t('providers.modal_switch_pills')}
                    </button>
                  </div>

                  <div className="flex items-center gap-1.5">
                    {modalBatchProgress && (
                      <div className="flex items-center gap-1.5 px-2 py-0.5 rounded-lg bg-slate-100 text-[10px] font-mono border border-slate-200">
                        <span className="font-bold text-label-violet-700">
                          {modalBatchProgress.total > 0
                            ? `${Math.round((modalBatchProgress.completed / modalBatchProgress.total) * 100)}%`
                            : '0%'}
                        </span>
                        <span className="text-label-slate-400">({modalBatchProgress.completed}/{modalBatchProgress.total})</span>
                        <span className="text-label-emerald-600 font-bold">✓{modalBatchProgress.available}</span>
                        <span className="text-label-rose-600 font-bold">✗{modalBatchProgress.unavailable}</span>
                      </div>
                    )}

                    <button
                      type="button"
                      onClick={handleBatchTestAll}
                      disabled={isBatchTesting || modelPills.length === 0}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-emerald-50 hover:bg-emerald-100 text-label-emerald-700 border border-emerald-200/80 text-[11px] font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
                      title={t('providers.modal_batch_test')}
                    >
                      {isBatchTesting ? (
                        <Loader2 className="w-3 h-3 animate-spin text-label-emerald-600" />
                      ) : (
                        <Zap className="w-3 h-3 text-label-emerald-500 fill-emerald-500" />
                      )}
                      <span>{isBatchTesting ? t('providers.modal_batch_testing') : t('providers.modal_batch_test')}</span>
                    </button>

                    <button
                      type="button"
                      data-tour="form-fetch-models"
                      onClick={handleFetchModels}
                      disabled={isFetchingModels}
                      className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-violet-50 hover:bg-violet-100 text-label-violet-700 border border-violet-200/80 text-[11px] font-medium transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-50"
                      title={t('providers.modal_fetch_now')}
                    >
                      <RefreshCw className={`w-3 h-3 ${isFetchingModels ? 'animate-spin' : ''}`} />
                      <span>{isFetchingModels ? t('providers.modal_fetching') : t('providers.modal_fetch_now')}</span>
                    </button>
                  </div>
                </div>

                {modelViewMode === 'pills' ? (
                  <div className="bg-slate-50/70 rounded-xl border border-slate-200/80 p-2.5 min-h-[80px] max-h-40 overflow-y-auto space-y-2">
                    <div className="flex flex-wrap gap-1.5 items-center">
                      {modelPills.map((pill) => (
                        <div
                          key={pill.name}
                          className={`inline-flex items-center gap-1.5 pl-2 pr-1.5 py-1 rounded-lg text-xs font-mono border transition-all ${pill.status === 'success'
                            ? 'bg-emerald-50 text-label-emerald-800 border-emerald-200'
                            : pill.status === 'error'
                              ? 'bg-rose-50 text-label-rose-700 border-rose-200'
                              : pill.status === 'testing'
                                ? 'bg-violet-50 text-label-violet-700 border-violet-200 animate-pulse'
                                : 'bg-panel text-label-slate-700 border-slate-200/80 hover:border-slate-300 shadow-2xs'
                            }`}
                        >
                          <button
                            type="button"
                            onClick={() => handleTestSingleModel(pill.name)}
                            disabled={pill.status === 'testing'}
                            className="flex items-center gap-1 cursor-pointer hover:opacity-80"
                            title={t('providers.tip_test_single')}
                          >
                            {pill.status === 'testing' ? (
                              <Loader2 className="w-3 h-3 animate-spin text-label-violet-600" />
                            ) : pill.status === 'success' ? (
                              <span className="flex items-center gap-0.5 text-[10px] text-label-emerald-600 font-bold">
                                <span className="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>
                                {pill.latency}ms
                              </span>
                            ) : pill.status === 'error' ? (
                              <span
                                className="flex items-center gap-0.5 text-[10px] text-label-rose-600 font-bold"
                                title={pill.error || t('providers.status_unavail')}
                              >
                                <span className="w-1.5 h-1.5 rounded-full bg-rose-500"></span>
                                {t('providers.status_unavail')}
                              </span>
                            ) : (
                              <Play className="w-2.5 h-2.5 text-label-slate-400 hover:text-label-violet-600" />
                            )}
                          </button>

                          <span className="font-medium">{pill.name}</span>

                          <button
                            type="button"
                            onClick={() => handleRemoveSinglePill(pill.name)}
                            className="p-0.5 rounded text-label-slate-400 hover:text-label-slate-600 hover:bg-slate-200/50 transition-colors cursor-pointer"
                            title={t('providers.tip_remove_from_list')}
                          >
                            <X className="w-3 h-3" />
                          </button>
                        </div>
                      ))}

                      <div className="inline-flex items-center gap-1">
                        <input
                          type="text"
                          data-tour="form-models"
                          placeholder={t('providers.modal_add_model_placeholder')}
                          value={newModelInput}
                          onChange={(e) => setNewModelInput(e.target.value)}
                          onKeyDown={(e) => {
                            if (e.key === 'Enter') {
                              e.preventDefault()
                              handleAddCustomPill()
                            }
                          }}
                          className="w-28 px-2 py-1 rounded-lg border border-dashed border-slate-300 text-label-slate-700 bg-panel placeholder-slate-400 text-[11px] focus:outline-none focus:border-violet-500 focus:w-40 transition-all font-mono"
                        />
                      </div>
                    </div>

                    {modelPills.some((p) => p.status === 'error') && (
                      <div className="pt-1.5 border-t border-slate-200/60 flex items-center justify-between text-[11px]">
                        <span className="text-label-rose-600 font-medium">
                          {t('models.tab_disabled')}: {modelPills.filter((p) => p.status === 'error').length}
                        </span>
                        <button
                          type="button"
                          onClick={handleRemoveFailedModels}
                          className="flex items-center gap-1 text-label-rose-600 hover:text-label-rose-800 font-semibold cursor-pointer underline"
                        >
                          <Trash2 className="w-3 h-3" />
                          <span>{t('providers.remove_failed_models')}</span>
                        </button>
                      </div>
                    )}
                  </div>
                ) : (
                  <div>
                    <input
                      type="text"
                      placeholder="deepseek-chat, deepseek-reasoner"
                      value={formModels}
                      onChange={(e) => {
                        setFormModels(e.target.value)
                        parsePillsFromString(e.target.value)
                      }}
                      className="w-full px-3 py-2 rounded-xl border border-slate-200 text-label-slate-800 placeholder-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 font-mono text-xs transition-all"
                    />
                    <span className="text-[10px] text-label-slate-400 mt-1 block">
                      {t('providers.modal_models_comma_hint')}
                    </span>
                  </div>
                )}
              </div>
              </form>
            </div>

            {/* Fixed macOS Sheet Footer */}
            <div className="px-5 py-3 border-t border-slate-200/80 bg-slate-50/50 flex items-center justify-between gap-2 shrink-0 text-xs">
              {modalMode === 'edit' ? (
                <button
                  type="button"
                  onClick={() => handleDeleteProvider(formName)}
                  disabled={isSaving}
                  className="flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-200 text-label-rose-600 hover:bg-rose-50 text-xs font-medium transition-colors cursor-pointer"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                  <span>{t('providers.btn_delete')}</span>
                </button>
              ) : onOpenCloudImport ? (
                <button
                  type="button"
                  disabled={isSaving || isBatchTesting}
                  onClick={() => {
                    closeAddModal()
                    onOpenCloudImport('catalog')
                  }}
                  className="sm:hidden inline-flex items-center gap-1.5 text-[11px] font-medium text-label-slate-500 hover:text-label-violet-700 cursor-pointer disabled:opacity-50"
                >
                  <Cloud className="w-3.5 h-3.5 text-label-slate-400 shrink-0" />
                  <span>{t('providers.modal_cloud_import_short')}</span>
                </button>
              ) : (
                <div />
              )}

              <div className="flex items-center gap-2 ml-auto">
                <button
                  type="button"
                  disabled={isSaving || isBatchTesting}
                  onClick={requestCloseEditor}
                  className="px-3.5 py-1.5 rounded-xl bg-panel border border-slate-200 text-label-slate-600 hover:bg-slate-50 transition-colors font-medium cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
                >
                  {t('common.cancel')}
                </button>
                <button
                  type="submit"
                  form="provider-editor-form"
                  data-tour="add-provider-confirm"
                  disabled={isSaving || isBatchTesting}
                  className="px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white font-semibold shadow-xs transition-all disabled:opacity-50 cursor-pointer active:scale-95 flex items-center gap-1.5"
                  title={isBatchTesting ? t('providers.toast_wait_batch_test') : undefined}
                >
                  {isSaving ? (
                    <>
                      <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      <span>{t('common.saving')}</span>
                    </>
                  ) : isBatchTesting ? (
                    <>
                      <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      <span>{t('providers.modal_testing_wait')}</span>
                    </>
                  ) : (
                    <>
                      <Check className="w-3.5 h-3.5 stroke-[2.5]" />
                      <span>{modalMode === 'edit' ? t('providers.modal_save_edit') : t('providers.modal_save_add')}</span>
                    </>
                  )}
                </button>
              </div>
            </div>
          </div>
        </ModalSurface>
        )
      })()}

      <ConfirmModal isOpen={confirmDiscard} variant="danger" title={t('providers.discard_title')}
        cancelText={t('providers.keep_editing')} confirmText={t('providers.discard')}
        onClose={() => setConfirmDiscard(false)} onConfirm={closeAddModal} />
      <ConfirmModal
        isOpen={Boolean(deleteConfirmName)}
        onClose={() => setDeleteConfirmName(null)}
        onConfirm={confirmDeleteProvider}
        loading={isSaving}
        variant="danger"
        icon={
          deleteConfirmName ? (
            getProviderIcon(deleteConfirmName, 'w-8 h-8 shrink-0')
          ) : undefined
        }
        confirmIcon={<Trash2 className="w-3.5 h-3.5" />}
        title={t('providers.delete_title')}
        description={t('providers.delete_confirm', { name: deleteConfirmName || '' })}
        confirmText={t('providers.btn_delete')}
      />

      <ConfirmModal
        isOpen={Boolean(bulkDeleteConfirmIds && bulkDeleteConfirmIds.length > 0)}
        onClose={() => setBulkDeleteConfirmIds(null)}
        onConfirm={confirmBulkDeleteProviders}
        loading={isSaving}
        variant="danger"
        confirmIcon={<Trash2 className="w-3.5 h-3.5" />}
        title={t('providers.bulk_delete_title')}
        description={t('providers.bulk_delete_confirm', { count: bulkDeleteConfirmIds?.length || 0 })}
        confirmText={t('providers.btn_delete_selected', { count: bulkDeleteConfirmIds?.length || 0 })}
      />
    </div>
  )
}
