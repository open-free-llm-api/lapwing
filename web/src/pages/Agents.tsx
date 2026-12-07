import { ModalSurface } from '../components/ModalSurface'
import React, { useEffect, useState, useRef, useCallback } from 'react'
import { api, AgentInfo, ConfigOnlyInspection, ModelItem, ProviderConfig } from '../api'
import {
  HelpCircle,
  Terminal,
  RefreshCw,
  KeyRound,
  Check,
  X,
  Eye,
  EyeOff,
  Sparkles,
  Link2,
  Globe,
  Zap,
  RotateCcw,
  Cpu,
  ChevronRight,
  ChevronDown,
  Copy,
  ExternalLink,
  Download,
  AlertCircle,
  Info,
  Activity,
  Loader2,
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
import { ConfirmModal } from '../components/ConfirmModal'
import { ModelPickerModal } from '../components/ModelPickerModal'
import { copyToClipboard } from '../utils/clipboard'
import { formatProviderLabel } from '../utils/providerDisplay'

interface TestFeedback {
  ok: boolean
  msg: string
}

interface AgentsPageProps {
  onNavigateTab?: (tab: string) => void
}

interface DirectDraft {
  provider: string
  model: string
}

interface ActivationHint {
  kind: 'live' | 'restart'
  message: string
  runningCount: number
}

const isVertexProvider = (p: ProviderConfig) => {
  const t = (p.type || '').trim().toLowerCase()
  return t === 'gcp_vertex_ai' || t === 'vertex_ai' || t === 'gcp'
}

const isAiStudioProvider = (p: ProviderConfig) => {
  const t = (p.type || '').trim().toLowerCase()
  return t === 'google_ai_studio' || t === 'ai_studio'
}

const isOpenAIResponsesProvider = (p: ProviderConfig) => {
  const t = (p.type || '').trim().toLowerCase()
  return t === 'openai_responses' || t === 'responses'
}

const isOpenAIChatCompatibleProvider = (p: ProviderConfig) => {
  const t = (p.type || '').trim().toLowerCase()
  return ['openai_chat', 'openai_compatible', 'openrouter', 'nvidia'].includes(t)
}

const isAnthropicProvider = (p: ProviderConfig) => {
  const t = (p.type || '').trim().toLowerCase()
  return t === 'anthropic' || t === 'anthropic_messages' || t === 'anthropic_compatible'
}

const HoverTip: React.FC<{
  label?: string
  align?: 'center' | 'right' | 'left'
  children: React.ReactNode
}> = ({ label, align = 'center', children }) => {
  if (!label) return <>{children}</>
  const posClass =
    align === 'right'
      ? 'right-0'
      : align === 'left'
      ? 'left-0'
      : 'left-1/2 -translate-x-1/2'
  return (
    <span className="relative inline-flex group/tip">
      {children}
      <span
        role="tooltip"
        className={`pointer-events-none absolute bottom-full ${posClass} mb-1.5 z-50 px-2 py-1 rounded-lg bg-slate-900/95 text-white text-[11px] font-medium whitespace-nowrap shadow-lg opacity-0 translate-y-0.5 group-hover/tip:opacity-100 group-hover/tip:translate-y-0 transition-all duration-150`}
      >
        {label}
      </span>
    </span>
  )
}

export const AgentsPage: React.FC<AgentsPageProps> = ({ onNavigateTab }) => {
  const { t, i18n } = useTranslation()
  const isZh = i18n.language.startsWith('zh')
  const [agents, setAgents] = useState<AgentInfo[]>([])
  const [providers, setProviders] = useState<ProviderConfig[]>([])
  const [gatewayModels, setGatewayModels] = useState<ModelItem[]>([])
  const [gatewayDefaultModel, setGatewayDefaultModel] = useState<string>('auto')
  const [gatewayPort, setGatewayPort] = useState<string>('8399')
  const [gatewayHost, setGatewayHost] = useState<string>('127.0.0.1')

  const [viewMode, setViewMode] = useState<Record<string, 'gateway' | 'direct'>>({})
  const [gwModelDraft, setGwModelDraft] = useState<Record<string, string>>({})
  const [directDrafts, setDirectDrafts] = useState<Record<string, DirectDraft>>({})

  const [acting, setActing] = useState<Record<string, string>>({})
  const [switchingKey, setSwitchingKey] = useState<string>('')
  const [testResult, setTestResult] = useState<Record<string, TestFeedback>>({})
  const [activationHints, setActivationHints] = useState<Record<string, ActivationHint>>({})
  const [refreshing, setRefreshing] = useState(false)
  const [agentsLoaded, setAgentsLoaded] = useState(false)
  const [copiedInstallKey, setCopiedInstallKey] = useState<string>('')
  const [expandedInstallIds, setExpandedInstallIds] = useState<Record<string, boolean>>({})
  const [toast, setToast] = useState<{ text: string; type: 'success' | 'error' | 'info' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)
  const [restoreTarget, setRestoreTarget] = useState<{
    id: string
    name: string
    configPath?: string
    backupExists?: boolean
  } | null>(null)
  const [helpModalOpen, setHelpModalOpen] = useState(false)
  const [modelPickerState, setModelPickerState] = useState<{
    mode: 'gateway' | 'direct'
    agentId: string
    agentName: string
    isGatewayActive?: boolean
    providerName?: string
  } | null>(null)

  // Antigravity CLI (agy) credential / OAuth modal state
  const [credModalOpen, setCredModalOpen] = useState(false)
  const [credLoading, setCredLoading] = useState(false)
  const credReadVersion = useRef(0)
  const [credError, setCredError] = useState('')
  const [credSaving, setCredSaving] = useState(false)
  const [inspection, setInspection] = useState<ConfigOnlyInspection | null>(null)
  const [selectedSource, setSelectedSource] = useState<string>('provider')
  const [selectedProviderName, setSelectedProviderName] = useState<string>('')
  const [manualApiKey, setManualApiKey] = useState<string>('')
  const [showManualKey, setShowManualKey] = useState(false)
  const [officialModel, setOfficialModel] = useState<string>('')

  const showToast = useCallback((text: string, type: 'success' | 'error' | 'info' = 'success') => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToast({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToast(null)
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

  // Match each agent only to providers speaking its native protocol.
  const getDirectCompatibleProvidersFor = (agentId: string, list: ProviderConfig[]): ProviderConfig[] => {
    switch (agentId) {
      case 'codex':
        // Codex CLI (>= 0.169) uses OpenAI Responses (wire_api = "responses").
        return list.filter((p) => isOpenAIResponsesProvider(p))
      case 'opencode':
        // OpenCode uses @ai-sdk/openai-compatible (OpenAI Chat Completions).
        return list.filter((p) => isOpenAIChatCompatibleProvider(p))
      case 'claude':
        // Claude Code direct mode requires Anthropic Messages; GCP/AI Studio go via local gateway.
        return list.filter((p) => isAnthropicProvider(p))
      case 'openclaw':
        return list.filter((p) => isOpenAIChatCompatibleProvider(p) || isAnthropicProvider(p))
      case 'hermes':
        return list.filter((p) => isOpenAIChatCompatibleProvider(p) || isAnthropicProvider(p))
      case 'pi':
        return list.filter((p) => isOpenAIChatCompatibleProvider(p) || isOpenAIResponsesProvider(p) || isAnthropicProvider(p))
      case 'agy':
        return list.filter((p) => isVertexProvider(p) || isAiStudioProvider(p))
      default:
        return []
    }
  }

  const getAvailableModelsOfProvider = (p?: ProviderConfig): string[] => {
    if (!p || !Array.isArray(p.models)) return []
    const avail = p.models.filter((m) => {
      const st = p.model_status?.[m]
      return st === undefined || st.available !== false
    })
    return avail.length > 0 ? avail : p.models
  }

  const getDirectModelsOfProvider = (_agentId: string, p?: ProviderConfig): string[] => {
    return getAvailableModelsOfProvider(p)
  }

  const syncDraftsFromLiveState = (
    agList: AgentInfo[],
    provList: ProviderConfig[],
    defModel: string
  ) => {
    setViewMode((prev) => {
      const next = { ...prev }
      for (const ag of agList) {
        if (!ag.supports_proxy && ag.id !== 'agy') continue
        const compat = getDirectCompatibleProvidersFor(ag.id, provList)
        if (compat.length === 0) {
          next[ag.id] = 'gateway'
        } else if (ag.active_mode === 'direct_provider') {
          next[ag.id] = 'direct'
        } else if (ag.active_mode === 'gateway') {
          next[ag.id] = 'gateway'
        } else if (!next[ag.id]) {
          next[ag.id] = 'gateway'
        }
      }
      return next
    })

    setGwModelDraft((prev) => {
      const next = { ...prev }
      for (const ag of agList) {
        if (!ag.supports_proxy && ag.id !== 'agy') continue
        if (ag.active_mode === 'gateway' && ag.active_model) {
          next[ag.id] = ag.active_model
        } else if (!next[ag.id]) {
          next[ag.id] = defModel || 'auto'
        }
      }
      return next
    })

    setDirectDrafts((prev) => {
      const next = { ...prev }
      for (const ag of agList) {
        if (!ag.supports_proxy && ag.id !== 'agy') continue
        const compat = getDirectCompatibleProvidersFor(ag.id, provList)
        if (compat.length === 0) continue

        const activeProvName =
          ag.active_mode === 'direct_provider' && ag.active_provider && compat.some((c) => c.name === ag.active_provider)
            ? ag.active_provider
            : prev[ag.id]?.provider && compat.some((c) => c.name === prev[ag.id].provider)
            ? prev[ag.id].provider
            : compat[0].name

        const provObj = compat.find((c) => c.name === activeProvName) || compat[0]
        const provModels = getDirectModelsOfProvider(ag.id, provObj)

        const modelVal =
          ag.active_mode === 'direct_provider' && ag.active_provider === provObj.name && ag.active_model
            ? ag.active_model
            : prev[ag.id]?.provider === provObj.name && prev[ag.id]?.model
            ? prev[ag.id].model
            : provModels[0] || ''

        next[ag.id] = {
          provider: provObj.name,
          model: modelVal,
        }
      }
      return next
    })
  }

  const loadAll = async (isManual = false): Promise<AgentInfo[]> => {
    if (isManual) setRefreshing(true)
    try {
      const [agRes, cfgRes, modelsRes] = await Promise.all([
        api.getAgents(),
        api.getConfig().catch(() => null),
        api.getModels(true).catch(() => null),
      ])
      const agList = agRes.agents || []
      const provList = cfgRes?.config?.providers || []
      const defModel = cfgRes?.config?.default_model || 'auto'

      setAgents(agList)
      setProviders(provList)
      setGatewayDefaultModel(defModel)
      if (cfgRes?.config?.port) setGatewayPort(cfgRes.config.port)
      if (cfgRes?.config?.host) setGatewayHost(cfgRes.config.host)
      if (modelsRes?.data) setGatewayModels(modelsRes.data)

      syncDraftsFromLiveState(agList, provList, defModel)
      setActivationHints((prev) => {
        let changed = false
        const next = { ...prev }
        for (const ag of agList) {
          if (next[ag.id]) {
            const freshCount = ag.running_sessions ?? 0
            if (next[ag.id].runningCount !== freshCount) {
              next[ag.id] = { ...next[ag.id], runningCount: freshCount }
              changed = true
            }
          }
        }
        return changed ? next : prev
      })
      return agList
    } catch (e) {
      console.error(e)
      return []
    } finally {
      setAgentsLoaded(true)
      if (isManual) {
        setTimeout(() => setRefreshing(false), 400)
      }
    }
  }

  useEffect(() => {
    loadAll()
  }, [])

  const localGatewayOrigin = `http://${gatewayHost && gatewayHost !== '0.0.0.0' ? gatewayHost : '127.0.0.1'}:${gatewayPort || '8399'}`

  const pickBackendOrFallback = (rawMsg: string | undefined, fallback: string) => {
    if (!rawMsg) return fallback
    if (!isZh && /[\u4e00-\u9fff]/.test(rawMsg)) return fallback
    return rawMsg
  }

  const getRestartHintMessage = (agentId: string): string => {
    switch (agentId) {
      case 'claude':
        return t('agents.hint_restart_claude')
      case 'codex':
        return t('agents.hint_restart_codex')
      case 'opencode':
        return t('agents.hint_restart_opencode')
      case 'openclaw':
        return t('agents.hint_restart_openclaw')
      case 'hermes':
        return t('agents.hint_restart_hermes')
      case 'pi':
        return t('agents.hint_restart_pi')
      case 'agy':
        return t('agents.hint_restart_agy')
      default:
        return t('agents.hint_restart_codex')
    }
  }

  const updateActivationHint = (
    agentId: string,
    kind: 'live' | 'restart',
    freshAgents: AgentInfo[]
  ) => {
    const runningCount = freshAgents.find((a) => a.id === agentId)?.running_sessions ?? 0
    setActivationHints((prev) => ({
      ...prev,
      [agentId]: {
        kind,
        message: kind === 'live' ? t('agents.hint_live_no_restart') : getRestartHintMessage(agentId),
        runningCount,
      },
    }))
  }

  const handleApplyGateway = async (id: string, modelOverride?: string) => {
    const targetModel = (modelOverride ?? gwModelDraft[id] ?? gatewayDefaultModel ?? 'auto').trim()
    const prevLiveAg = agents.find((a) => a.id === id)
    const wasGateway =
      prevLiveAg?.active_mode === 'gateway' ||
      (!prevLiveAg?.active_mode && prevLiveAg?.status === 'configured')
    const prevModel = (prevLiveAg?.active_model || 'auto').trim()
    const nextModel = (targetModel || 'auto').trim()
    const isLiveUpdate = wasGateway && prevModel === nextModel

    setActing((prev) => ({ ...prev, [id]: 'apply' }))
    try {
      const res = await api.applyAgent(id, targetModel || undefined)
      const freshAgents = await loadAll()
      updateActivationHint(id, isLiveUpdate ? 'live' : 'restart', freshAgents)
      setViewMode((prev) => ({ ...prev, [id]: 'gateway' }))
      showToast(
        pickBackendOrFallback(res.message, t('agents.toast_gateway_applied', { id, model: targetModel || 'auto' })),
        'success'
      )
    } catch (err: any) {
      showToast(`${t('common.error')}: ${err.message}`, 'error')
    } finally {
      setActing((prev) => ({ ...prev, [id]: '' }))
    }
  }

  const handleApplyDirectProvider = async (
    agentId: string,
    providerName: string,
    modelOverride?: string,
    customBaseURL?: string
  ) => {
    const busyKey = `${agentId}:${providerName}`
    setSwitchingKey(busyKey)
    setActing((prev) => ({ ...prev, [agentId]: 'direct' }))
    try {
      const trimmedBase = (customBaseURL || '').trim()
      const res = await api.applyProviderToAgent({
        agent: agentId,
        provider: providerName,
        model: (modelOverride || '').trim() || undefined,
        base_url: trimmedBase || undefined,
      })
      const freshAgents = await loadAll()
      updateActivationHint(agentId, 'restart', freshAgents)
      setViewMode((prev) => ({ ...prev, [agentId]: 'direct' }))
      showToast(
        pickBackendOrFallback(res.message, t('agents.toast_direct_applied', { provider: providerName })),
        'success'
      )
    } catch (err: any) {
      showToast(err.message || t('agents.toast_direct_failed'), 'error')
    } finally {
      setSwitchingKey('')
      setActing((prev) => ({ ...prev, [agentId]: '' }))
    }
  }

  const handleRestore = (id: string, name: string, configPath?: string, backupExists?: boolean) => {
    setRestoreTarget({ id, name, configPath, backupExists })
  }

  const confirmRestore = async () => {
    if (!restoreTarget) return
    const { id, name } = restoreTarget
    setActing((prev) => ({ ...prev, [id]: 'restore' }))
    try {
      const res = await api.restoreAgent(id)
      const freshAgents = await loadAll()
      updateActivationHint(id, 'restart', freshAgents)
      setTestResult((prev) => {
        const next = { ...prev }
        delete next[id]
        return next
      })
      setRestoreTarget(null)
      showToast(pickBackendOrFallback(res.message, t('agents.toast_restored', { name })), 'info')
    } catch (err: any) {
      showToast(`${t('common.error')}: ${err.message}`, 'error')
    } finally {
      setActing((prev) => ({ ...prev, [id]: '' }))
    }
  }

  const renderAgentModalIcon = (id?: string) => {
    switch (id) {
      case 'codex':
        return <CodexIcon className="w-9 h-9 shrink-0" />
      case 'claude':
        return <ClaudeCodeIcon className="w-9 h-9 shrink-0" />
      case 'opencode':
        return <OpenCodeIcon className="w-9 h-9 shrink-0" />
      case 'openclaw':
        return <OpenClawIcon className="w-9 h-9 shrink-0" />
      case 'hermes':
        return <HermesIcon className="w-9 h-9 shrink-0" />
      case 'pi':
        return <PiIcon className="w-9 h-9 shrink-0" />
      case 'agy':
        return <AntigravityIcon className="w-9 h-9 shrink-0" />
      default:
        return null
    }
  }

  const handleTest = async (id: string) => {
    setActing((prev) => ({ ...prev, [id]: 'test' }))
    try {
      const res = await api.testAgent(id)
      const ok = res.success !== false
      const defaultMsg = ok ? t('agents.test_success') : t('common.error')
      setTestResult((prev) => ({
        ...prev,
        [id]: {
          ok,
          msg: pickBackendOrFallback(res.message, defaultMsg),
        },
      }))
    } catch (err: any) {
      setTestResult((prev) => ({
        ...prev,
        [id]: {
          ok: false,
          msg: t('agents.test_fail', { err: err.message }),
        },
      }))
    } finally {
      setActing((prev) => ({ ...prev, [id]: '' }))
    }
  }

  const handleLaunchTerminal = async (id: string) => {
    setActing((prev) => ({ ...prev, [id]: 'terminal' }))
    try {
      await api.launchTerminal(id)
      setTestResult((prev) => ({
        ...prev,
        [id]: { ok: true, msg: t('agents.terminal_launched') },
      }))
    } catch (err: any) {
      showToast(`${t('common.error')}: ${err.message}`, 'error')
    } finally {
      setActing((prev) => ({ ...prev, [id]: '' }))
    }
  }

  const agyOfficialProviders = getDirectCompatibleProvidersFor('agy', providers)

  const openAgyConfigModal = async () => {
    const version = ++credReadVersion.current
    setCredError('')
    setInspection(null)
    setCredModalOpen(true)
    setCredLoading(true)
    setManualApiKey('')
    setShowManualKey(false)
    try {
      const info = await api.getAgentConfigOnly('agy')
      if (version !== credReadVersion.current) return
      setInspection(info)
      setOfficialModel(info.model || '')
      const liveAgy = agents.find((a) => a.id === 'agy')
      if (liveAgy?.active_provider) {
        setSelectedSource('provider')
        setSelectedProviderName(liveAgy.active_provider)
      } else if (info.auth_mode === 'oauth-personal') {
        setSelectedSource('oauth-personal')
      } else if (agyOfficialProviders.length > 0) {
        setSelectedSource('provider')
        setSelectedProviderName(agyOfficialProviders[0].name)
      } else {
        setSelectedSource('manual-key')
      }
    } catch (err: any) {
      if (version === credReadVersion.current) setCredError(err.message || t('agents.toast_read_failed'))
    } finally {
      if (version === credReadVersion.current) setCredLoading(false)
    }
  }

  const handleSaveAgyModal = async () => {
    setCredError('')
    setCredSaving(true)
    try {
      if (selectedSource === 'provider') {
        if (!selectedProviderName) {
          setCredError(t('agents.toast_select_provider_err'))
          setCredSaving(false)
          return
        }
        const res = await api.applyProviderToAgent({
          agent: 'agy',
          provider: selectedProviderName,
          model: officialModel.trim() || undefined,
        })
        showToast(pickBackendOrFallback(res.message, t('agents.save_creds_success')), 'success')
      } else if (selectedSource === 'oauth-personal') {
        const res = await api.saveAgentConfigOnly({
          agent: 'agy',
          auth_mode: 'oauth-personal',
          model: officialModel.trim(),
        })
        showToast(pickBackendOrFallback(res.message, t('agents.save_creds_success')), 'success')
      } else {
        const res = await api.saveAgentConfigOnly({
          agent: 'agy',
          auth_mode: 'gemini-api-key',
          api_key: manualApiKey.trim(),
          model: officialModel.trim(),
        })
        showToast(pickBackendOrFallback(res.message, t('agents.save_creds_success')), 'success')
      }
      setCredModalOpen(false)
      const freshAgents = await loadAll()
      updateActivationHint('agy', 'restart', freshAgents)
    } catch (err: any) {
      setCredError(err.message || t('agents.toast_save_failed'))
    } finally {
      setCredSaving(false)
    }
  }

  const proxyAgentItems = [
    {
      id: 'codex',
      name: 'Codex',
      nativeProtocol: 'OpenAI Responses (/v1/responses)',
      gatewayEndpoint: `${localGatewayOrigin}/v1`,
      defaultOfficialBase: 'https://api.openai.com/v1',
      customBasePlaceholder: 'https://your-responses-endpoint.com/v1',
      sub: '~/.codex/config.toml',
      icon: <CodexIcon className="w-10 h-10 shrink-0" />,
    },
    {
      id: 'claude',
      name: 'Claude Code',
      nativeProtocol: 'Anthropic Messages (/v1/messages)',
      gatewayEndpoint: localGatewayOrigin,
      defaultOfficialBase: t('agents.default_official_anthropic'),
      customBasePlaceholder: t('agents.custom_base_anthropic_placeholder'),
      sub: '~/.claude/settings.json',
      icon: <ClaudeCodeIcon className="w-10 h-10 shrink-0" />,
    },
    {
      id: 'opencode',
      name: 'OpenCode',
      nativeProtocol: 'OpenAI Compatible (/v1/chat/completions)',
      gatewayEndpoint: `${localGatewayOrigin}/v1`,
      defaultOfficialBase: 'https://api.openai.com/v1',
      customBasePlaceholder: 'https://api.deepseek.com/v1',
      sub: '~/.config/opencode/opencode.json',
      icon: <OpenCodeIcon className="w-10 h-10 shrink-0" />,
    },
    {
      id: 'openclaw',
      name: 'OpenClaw',
      nativeProtocol: 'OpenAI / Anthropic',
      gatewayEndpoint: `${localGatewayOrigin}/v1`,
      defaultOfficialBase: 'https://api.openai.com/v1',
      customBasePlaceholder: 'https://api.deepseek.com/v1',
      sub: '~/.openclaw/openclaw.json',
      icon: <OpenClawIcon className="w-10 h-10 shrink-0" />,
    },
    {
      id: 'hermes',
      name: 'Hermes Agent',
      nativeProtocol: 'OpenAI / Anthropic',
      gatewayEndpoint: `${localGatewayOrigin}/v1`,
      defaultOfficialBase: 'https://api.openai.com/v1',
      customBasePlaceholder: 'https://api.deepseek.com/v1',
      sub: '~/.hermes/config.yaml',
      icon: <HermesIcon className="w-10 h-10 shrink-0" />,
    },
    {
      id: 'pi',
      name: 'Pi',
      nativeProtocol: 'OpenAI / Responses / Anthropic',
      gatewayEndpoint: `${localGatewayOrigin}/v1`,
      defaultOfficialBase: 'https://api.openai.com/v1',
      customBasePlaceholder: 'https://api.deepseek.com/v1',
      sub: '~/.pi/agent/models.json',
      icon: <PiIcon className="w-10 h-10 shrink-0" />,
    },
    {
      id: 'agy',
      name: 'Antigravity CLI (agy)',
      nativeProtocol: 'Gemini / Vertex AI (/v1beta/models)',
      gatewayEndpoint: localGatewayOrigin,
      defaultOfficialBase: 'https://generativelanguage.googleapis.com',
      customBasePlaceholder: 'https://your-gemini-endpoint.com',
      sub: '~/.gemini/antigravity-cli/settings.json',
      icon: <AntigravityIcon className="w-10 h-10 shrink-0" />,
    },
  ]

  const formatAuthModeLabel = (mode?: string) => {
    if (!mode) return ''
    if (mode === 'gemini-api-key') return 'AI Studio API Key'
    if (mode === 'oauth-personal') return 'Google OAuth'
    if (mode === 'vertex-ai') return 'GCP Vertex AI'
    return mode
  }

  const formatDisplayConfigPath = (configPath?: string, fallbackSub?: string) => {
    const raw = (configPath || '').trim()
    if (!raw) return fallbackSub || ''
    const normalized = raw.replace(/\\/g, '/')
    if (fallbackSub && fallbackSub.startsWith('~/')) {
      const suffix = fallbackSub.slice(1) // e.g. "/.codex/config.toml"
      if (normalized.endsWith(suffix)) {
        return fallbackSub
      }
    }
    const homeFolded = normalized.replace(/^(?:\/Users\/[^/]+|\/home\/[^/]+|[A-Za-z]:\/Users\/[^/]+)(?=\/|$)/, '~')
    return homeFolded
  }

  const describeProviderCredBadge = (p: ProviderConfig) => {
    if (isVertexProvider(p)) {
      const isSA = (p.auth_type || '').toLowerCase() === 'credentials_json' || Boolean(p.credentials_json && !p.api_key)
      return isSA ? t('agents.cred_gcp_sa') : t('agents.cred_gcp_key')
    }
    if (isAiStudioProvider(p)) return t('agents.cred_aistudio_key')
    if (isOpenAIResponsesProvider(p)) return t('agents.proto_responses')
    if (isOpenAIChatCompatibleProvider(p)) return t('agents.proto_openai_compat')
    if (isAnthropicProvider(p)) return t('agents.proto_anthropic')
    return p.type
  }

  const providerLabelsMap = React.useMemo(() => {
    const map: Record<string, string> = {}
    providers.forEach((p) => {
      const lbl = (p.label || '').trim()
      if (lbl && p.source !== 'freellm_curated' && !p.name.toLowerCase().includes(lbl.toLowerCase())) {
        map[p.name] = lbl
      }
    })
    return map
  }, [providers])

  const gatewaySelectableModels = React.useMemo(() => {
    const names = new Set<string>(['auto'])
    if (gatewayDefaultModel) names.add(gatewayDefaultModel)
    gatewayModels.forEach((m) => {
      if (m.id && m.available !== false) names.add(m.id)
    })
    providers.forEach((p) => {
      getAvailableModelsOfProvider(p).forEach((m) => names.add(m))
    })
    return Array.from(names)
  }, [gatewayModels, providers, gatewayDefaultModel])

  const formatHostOSLabel = (hostOS?: string) => {
    const os = (hostOS || '').toLowerCase()
    if (os === 'darwin') return 'macOS'
    if (os === 'windows') return 'Windows'
    if (os === 'linux') return 'Linux'
    const ua = typeof navigator !== 'undefined' ? navigator.userAgent.toLowerCase() : ''
    if (ua.includes('win')) return 'Windows'
    if (ua.includes('mac')) return 'macOS'
    if (ua.includes('linux')) return 'Linux'
    return 'OS'
  }

  const handleCopyInstallCmd = async (key: string, cmd: string) => {
    const ok = await copyToClipboard(cmd)
    if (ok) {
      setCopiedInstallKey(key)
      showToast(t('agents.toast_install_cmd_copied'), 'success')
      setTimeout(() => {
        setCopiedInstallKey((cur) => (cur === key ? '' : cur))
      }, 2000)
    } else {
      showToast(t('common.copy_failed'), 'error')
    }
  }

  const handleOpenExternalDocs = async (e: React.MouseEvent, url: string) => {
    e.preventDefault()
    try {
      await api.openExternal(url)
    } catch {
      window.open(url, '_blank', 'noopener,noreferrer')
    }
  }

  const renderRunningSessionsBadge = (liveAg?: AgentInfo) => {
    const count = liveAg?.running_sessions ?? 0
    if (!liveAg?.cli_installed || count <= 0) return null
    return (
      <HoverTip label={t('agents.badge_running_sessions', { count })}>
        <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full bg-emerald-50 text-label-emerald-700 border border-emerald-200/80 text-[10px] font-semibold cursor-default">
          <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse shrink-0" />
          <span>{count}</span>
        </span>
      </HoverTip>
    )
  }

  const renderActivationHint = (agentId: string, isInstalled: boolean) => {
    const hint = activationHints[agentId]
    if (!hint) return null
    const isLive = hint.kind === 'live'

    return (
      <div
        className={`flex items-center justify-between gap-2 px-3 py-1.5 rounded-xl border text-[11px] transition-all ${
          isLive
            ? 'bg-emerald-50/75 border-emerald-200/70 text-label-emerald-800'
            : 'bg-amber-50/80 border-amber-200/80 text-label-amber-900'
        }`}
      >
        <div className="flex items-center gap-2 min-w-0 flex-1">
          {isLive ? (
            <Check className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
          ) : (
            <RefreshCw className="w-3.5 h-3.5 text-label-amber-600 shrink-0" />
          )}
          <span className="font-medium truncate" title={hint.message}>
            {hint.message}
          </span>
          {!isLive && hint.runningCount > 0 && (
            <span className="inline-flex items-center px-1.5 py-0.5 rounded-md bg-amber-200/60 border border-amber-300/70 text-label-amber-950 text-[10px] font-semibold shrink-0 whitespace-nowrap">
              {t('agents.hint_running_sessions_warn', { count: hint.runningCount })}
            </span>
          )}
        </div>

        <div className="flex items-center gap-1.5 shrink-0">
          {!isLive && isInstalled && (
            <button
              type="button"
              onClick={() => handleLaunchTerminal(agentId)}
              disabled={acting[agentId] === 'terminal'}
              className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg bg-panel hover:bg-amber-100/70 border border-amber-300/80 text-label-amber-900 text-[11px] font-semibold transition-colors shadow-2xs cursor-pointer disabled:opacity-60 whitespace-nowrap"
            >
              <Terminal className="w-3 h-3 text-label-amber-700" />
              <span>{t('agents.btn_open_new_terminal')}</span>
            </button>
          )}
          <button
            type="button"
            onClick={() =>
              setActivationHints((prev) => {
                const next = { ...prev }
                delete next[agentId]
                return next
              })
            }
            title={t('common.close')}
            aria-label={t('common.close')}
            className={`p-1 rounded-md transition-colors cursor-pointer ${
              isLive
                ? 'text-label-emerald-700/70 hover:text-label-emerald-950 hover:bg-emerald-200/50'
                : 'text-label-amber-700/70 hover:text-label-amber-950 hover:bg-amber-200/50'
            }`}
          >
            <X className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>
    )
  }

  const toggleInstallExpand = (agentId: string) => {
    setExpandedInstallIds((prev) => ({ ...prev, [agentId]: !prev[agentId] }))
  }

  const renderUninstalledCard = (item: {
    id: string
    name: string
    subtitle: string
    configPath: string
    icon: React.ReactNode
    liveAg?: AgentInfo
  }) => {
    const { id, name, subtitle, configPath, icon, liveAg } = item
    const osLabel = formatHostOSLabel(liveAg?.host_os)
    const primaryCmd = liveAg?.install_command || ''
    const altCmd = liveAg?.install_alt || ''
    const docsURL = liveAg?.install_url || ''
    const primaryKey = `${id}:primary`
    const altKey = `${id}:alt`
    const expanded = Boolean(expandedInstallIds[id])
    const action = acting[id]

    return (
      <div
        key={id}
        className={`rounded-2xl border transition-all ${
          expanded
            ? 'bg-panel border-slate-300/90 shadow-xs'
            : 'bg-panel/70 border-slate-200/80 hover:border-slate-300/90 hover:bg-panel'
        }`}
      >
        <div
          role="button"
          tabIndex={0}
          onClick={() => toggleInstallExpand(id)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault()
              toggleInstallExpand(id)
            }
          }}
          className="px-4 py-3 flex items-center justify-between gap-3 cursor-pointer select-none rounded-2xl outline-none focus:outline-none focus-visible:ring-2 focus-visible:ring-violet-500/35"
        >
          <div className="flex items-center gap-3 min-w-0">
            <div className="grayscale opacity-55 shrink-0 scale-90 origin-left">{icon}</div>
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 flex-wrap">
                <span className="text-sm font-semibold text-label-slate-700 truncate">{name}</span>
              </div>
              <p className="text-[11px] text-label-slate-400 truncate mt-0.5" title={subtitle}>
                {subtitle}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-1 shrink-0" onClick={(e) => e.stopPropagation()}>
            {docsURL && (
              <HoverTip label={t('agents.btn_install_docs')} align="right">
                <a
                  href={docsURL}
                  onClick={(e) => handleOpenExternalDocs(e, docsURL)}
                  aria-label={t('agents.btn_install_docs')}
                  className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
                >
                  <ExternalLink className="w-3.5 h-3.5" />
                </a>
              </HoverTip>
            )}
            <HoverTip
              label={expanded ? t('agents.btn_hide_install') : t('agents.btn_install')}
              align="right"
            >
              <button
                type="button"
                onClick={() => toggleInstallExpand(id)}
                aria-label={expanded ? t('agents.btn_hide_install') : t('agents.btn_install')}
                className={`inline-flex items-center gap-0.5 px-2 py-1.5 rounded-lg border transition-all cursor-pointer ${
                  expanded
                    ? 'bg-slate-900 text-white border-slate-900'
                    : 'bg-slate-50 hover:bg-slate-100 text-label-slate-600 hover:text-label-slate-900 border-slate-200/90'
                }`}
              >
                <Download className="w-3.5 h-3.5" />
                <ChevronDown
                  className={`w-3 h-3 transition-transform duration-150 ${expanded ? 'rotate-180' : ''}`}
                />
              </button>
            </HoverTip>
          </div>
        </div>

        {expanded && (
          <div className="px-4 pb-3.5 pt-2.5 border-t border-slate-100 bg-slate-50/70 rounded-b-2xl space-y-2.5">
            <div className="flex items-center justify-between gap-2 text-[11px] text-label-slate-500">
              <div className="flex items-center gap-1.5 min-w-0">
                <span className="px-1.5 py-0.5 rounded bg-slate-200/80 text-label-slate-700 text-[10px] font-semibold shrink-0">
                  {osLabel}
                </span>
                <span className="font-mono text-label-slate-400 truncate" title={configPath}>
                  {configPath}
                </span>
              </div>
              {docsURL && (
                <a
                  href={docsURL}
                  onClick={(e) => handleOpenExternalDocs(e, docsURL)}
                  className="inline-flex items-center gap-1 text-label-violet-600 hover:text-label-violet-700 font-medium shrink-0 cursor-pointer"
                >
                  <span>{t('agents.btn_install_docs')}</span>
                  <ExternalLink className="w-3 h-3" />
                </a>
              )}
            </div>

            <div className="space-y-1.5">
              {primaryCmd && (
                <button
                  type="button"
                  onClick={() => handleCopyInstallCmd(primaryKey, primaryCmd)}
                  title={t('agents.tip_copy_install_cmd')}
                  className="w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-panel hover:bg-violet-50/60 border border-slate-200 hover:border-violet-300 text-[11px] font-mono text-label-slate-700 transition-all cursor-pointer text-left"
                >
                  <span className="truncate">{primaryCmd}</span>
                  {copiedInstallKey === primaryKey ? (
                    <Check className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
                  ) : (
                    <Copy className="w-3.5 h-3.5 text-label-slate-400 shrink-0" />
                  )}
                </button>
              )}

              {altCmd && (
                <div className="flex items-center gap-1.5">
                  <span className="text-[10px] text-label-slate-400 shrink-0">{t('agents.lbl_install_or')}</span>
                  <button
                    type="button"
                    onClick={() => handleCopyInstallCmd(altKey, altCmd)}
                    title={t('agents.tip_copy_install_cmd')}
                    className="flex-1 min-w-0 flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg bg-panel/80 hover:bg-violet-50/60 border border-slate-200/80 hover:border-violet-300 text-[11px] font-mono text-label-slate-600 transition-all cursor-pointer text-left"
                  >
                    <span className="truncate">{altCmd}</span>
                    {copiedInstallKey === altKey ? (
                      <Check className="w-3.5 h-3.5 text-label-emerald-600 shrink-0" />
                    ) : (
                      <Copy className="w-3.5 h-3.5 text-label-slate-400 shrink-0" />
                    )}
                  </button>
                </div>
              )}
            </div>

            {liveAg?.backup_exists && (
              <div className="pt-1 flex justify-end">
                <button
                  type="button"
                  onClick={() => handleRestore(id, name, configPath, liveAg.backup_exists)}
                  disabled={action === 'restore'}
                  className="px-2.5 py-1 rounded-lg border border-slate-200 bg-panel hover:bg-slate-50 text-[11px] font-medium text-label-slate-600 transition-colors cursor-pointer"
                >
                  {action === 'restore' ? t('common.restoring') : t('agents.btn_restore')}
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    )
  }

  const installedProxyItems = proxyAgentItems.filter((ag) => {
    const liveAg = agents.find((a) => a.id === ag.id)
    return liveAg ? liveAg.cli_installed !== false : true
  })

  const uninstalledItems: Array<{
    id: string
    name: string
    subtitle: string
    configPath: string
    icon: React.ReactNode
    liveAg?: AgentInfo
  }> = proxyAgentItems
    .filter((ag) => {
      const liveAg = agents.find((a) => a.id === ag.id)
      return liveAg ? liveAg.cli_installed === false : false
    })
    .map((ag) => {
      const liveAg = agents.find((a) => a.id === ag.id)
      return {
        id: ag.id,
        name: ag.name,
        subtitle: ag.nativeProtocol,
        configPath: liveAg?.config_path || ag.sub,
        icon: ag.icon,
        liveAg,
      }
    })

  const totalInstalledCount = installedProxyItems.length
  const totalActiveCount = installedProxyItems.filter((ag) => {
    const liveAg = agents.find((a) => a.id === ag.id)
    const isGw = liveAg?.active_mode === 'gateway' || (!liveAg?.active_mode && liveAg?.status === 'configured')
    const isDirect = !isGw && liveAg?.active_mode === 'direct_provider'
    return isGw || isDirect || Boolean(liveAg?.auth_configured)
  }).length

  return (
    <div className="space-y-6 pb-8">
      {toast && (
        <div
          className={`fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-lg border text-xs font-semibold backdrop-blur-md animate-in fade-in slide-in-from-top-2 duration-200 ${
            toast.type === 'error'
              ? 'bg-rose-50/95 border-rose-200 text-label-rose-800'
              : toast.type === 'info'
              ? 'bg-amber-50/95 border-amber-200 text-label-amber-800'
              : 'bg-emerald-50/95 border-emerald-200 text-label-emerald-800'
          }`}
        >
          {toast.type === 'error' ? (
            <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
          ) : toast.type === 'info' ? (
            <Info className="w-4 h-4 text-label-amber-600 shrink-0" />
          ) : (
            <Check className="w-4 h-4 text-label-emerald-600 shrink-0" />
          )}
          <span>{toast.text}</span>
        </div>
      )}

      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div>
          <div className="flex items-center gap-2.5 flex-wrap">
            <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('agents.title')}</h2>
            {agentsLoaded && (
              <div className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-full bg-slate-100 border border-slate-200/80 text-[11px] font-medium text-label-slate-600">
                <span>{t('agents.stats_installed', { count: totalInstalledCount })}</span>
                <span className="text-slate-300">·</span>
                <span className="text-label-emerald-700 font-semibold">
                  {t('agents.stats_active', { count: totalActiveCount })}
                </span>
              </div>
            )}
          </div>
          <p className="text-xs text-label-slate-500 mt-0.5">{t('agents.subtitle')}</p>
        </div>

        <div className="flex items-center gap-1.5">
          <HoverTip label={refreshing ? t('common.refreshing') : t('agents.tip_refresh')} align="right">
            <button
              onClick={() => loadAll(true)}
              disabled={refreshing}
              aria-label={t('common.refresh')}
              className="p-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-600 hover:text-label-slate-900 shadow-2xs transition-all cursor-pointer active:scale-95 disabled:opacity-60"
            >
              <RefreshCw className={`w-4 h-4 ${refreshing ? 'animate-spin text-label-violet-600' : ''}`} />
            </button>
          </HoverTip>

          <HoverTip label={t('agents.how_to_use')} align="right">
            <button
              onClick={() => setHelpModalOpen(true)}
              aria-label={t('agents.how_to_use')}
              className="p-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-600 hover:text-label-slate-900 shadow-2xs transition-all cursor-pointer"
            >
              <HelpCircle className="w-4 h-4" />
            </button>
          </HoverTip>
        </div>
      </div>

      {!agentsLoaded ? (
        <div className="rounded-2xl p-8 bg-panel border border-slate-200/80 shadow-xs text-center text-xs text-label-slate-400">
          {t('common.loading')}
        </div>
      ) : (
        <>
          {totalInstalledCount === 0 && (
            <div className="rounded-2xl p-5 bg-panel border border-slate-200/80 text-center text-xs text-label-slate-500">
              {t('agents.empty_installed_hint')}
            </div>
          )}

          {installedProxyItems.length > 0 && (
            <div className="space-y-3">
              <div className="flex items-center justify-between px-1">
                <div>
                  <h3 className="text-xs font-bold uppercase tracking-wider text-label-slate-700 flex items-center gap-1.5">
                    <Sparkles className="w-3.5 h-3.5 text-label-violet-600" />
                    <span>{t('agents.section_proxy_title')}</span>
                  </h3>
                  <p className="text-[11px] text-label-slate-400 mt-0.5">{t('agents.section_proxy_detail')}</p>
                </div>
              </div>

              <div className="space-y-3">
                {installedProxyItems.map((ag) => {
                  const liveAg = agents.find((a) => a.id === ag.id)
                  const isGatewayActive =
                    liveAg?.active_mode === 'gateway' ||
                    (!liveAg?.active_mode && liveAg?.status === 'configured')
                  const isDirectActive = !isGatewayActive && liveAg?.active_mode === 'direct_provider'
                  const isConfigOnlyActive =
                    !isGatewayActive && !isDirectActive && Boolean(liveAg?.auth_configured)
                  const activeDirectProv = isDirectActive ? liveAg?.active_provider || '' : ''
                  const compatProviders = getDirectCompatibleProvidersFor(ag.id, providers)
                  const hasDirectOption = compatProviders.length > 0

                  const curView: 'gateway' | 'direct' = hasDirectOption ? viewMode[ag.id] || 'gateway' : 'gateway'
                  const curGwModel = gwModelDraft[ag.id] || liveAg?.active_model || gatewayDefaultModel || 'auto'

                  const draft: DirectDraft = directDrafts[ag.id] || {
                    provider: compatProviders[0]?.name || '',
                    model: getDirectModelsOfProvider(ag.id, compatProviders[0])[0] || '',
                  }
                  const selectedProvObj = compatProviders.find((p) => p.name === draft.provider) || compatProviders[0]
                  const selectedProvModels = getDirectModelsOfProvider(ag.id, selectedProvObj)
                  const curDirectModel = draft.model || selectedProvModels[0] || ''

                  const action = acting[ag.id]
                  const feedback = testResult[ag.id]
                  const canRestore = Boolean(isGatewayActive || isDirectActive || liveAg?.backup_exists)
                  const isAgy = ag.id === 'agy'
                  const canRunOrTest = Boolean(isGatewayActive || isDirectActive || isConfigOnlyActive)

                  return (
                    <div
                      key={ag.id}
                      className={`rounded-2xl border transition-all px-4 py-3.5 ${
                        isGatewayActive
                          ? 'bg-emerald-50/35 border-emerald-300/90 shadow-xs ring-1 ring-emerald-500/10'
                          : isDirectActive
                          ? 'bg-sky-50/35 border-sky-300/90 shadow-xs ring-1 ring-sky-500/10'
                          : 'bg-panel border-slate-200/85 shadow-2xs hover:border-slate-300/90'
                      }`}
                    >
                      <div className="flex flex-col lg:flex-row lg:items-center justify-between gap-3">
                        <div className="flex items-center gap-3.5 min-w-0 flex-1">
                          <div className="shrink-0">{ag.icon}</div>
                          <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2 flex-wrap">
                              <h3 className="text-sm font-bold text-label-slate-900 leading-tight">{ag.name}</h3>

                              {isGatewayActive ? (
                                <HoverTip label={t('agents.badge_gateway_active')} align="left">
                                  <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-100/90 text-label-emerald-800 border border-emerald-300/80 text-[10px] font-semibold cursor-default">
                                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                                    <span>{t('agents.badge_short_gateway_active')}</span>
                                  </span>
                                </HoverTip>
                              ) : isDirectActive && activeDirectProv ? (
                                <HoverTip label={t('agents.badge_direct_active', { provider: activeDirectProv })} align="left">
                                  <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-sky-100/90 text-label-sky-800 border border-sky-300/80 text-[10px] font-semibold cursor-default">
                                    <span className="w-1.5 h-1.5 rounded-full bg-sky-500 shrink-0" />
                                    <span className="max-w-[96px] truncate">{activeDirectProv}</span>
                                  </span>
                                </HoverTip>
                              ) : isConfigOnlyActive ? (
                                <HoverTip
                                  label={`${t('agents.status_auth_ready')}${liveAg?.auth_mode ? ` · ${formatAuthModeLabel(liveAg.auth_mode)}` : ''}`}
                                  align="left"
                                >
                                  <span className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-50 text-label-emerald-700 border border-emerald-200/80 text-[10px] font-semibold cursor-default">
                                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
                                    <span>
                                      {liveAg?.auth_mode
                                        ? formatAuthModeLabel(liveAg.auth_mode)
                                        : t('agents.status_auth_ready')}
                                    </span>
                                  </span>
                                </HoverTip>
                              ) : (
                                <HoverTip label={t('agents.status_not_connected')} align="left">
                                  <span className="w-2 h-2 rounded-full bg-slate-300 shrink-0 cursor-default" />
                                </HoverTip>
                              )}

                              {renderRunningSessionsBadge(liveAg)}
                            </div>

                            <div className="flex items-center gap-1.5 text-[11px] text-label-slate-400 mt-1 min-w-0">
                              <span
                                className="font-mono truncate"
                                title={liveAg ? liveAg.config_path : ag.sub}
                              >
                                {formatDisplayConfigPath(liveAg?.config_path, ag.sub)}
                              </span>
                              <span className="text-slate-300 shrink-0">·</span>
                              <span
                                className="truncate shrink-0 max-w-[260px]"
                                title={t('agents.lbl_native_proto', { proto: ag.nativeProtocol })}
                              >
                                {ag.nativeProtocol}
                              </span>
                              {(isGatewayActive || isDirectActive) && liveAg?.active_base_url && (
                                <HoverTip label={t('agents.lbl_current_endpoint', { url: liveAg.active_base_url })}>
                                  <span className="inline-flex items-center text-label-slate-400 hover:text-label-slate-600 shrink-0 cursor-default">
                                    <Globe className="w-3 h-3" />
                                  </span>
                                </HoverTip>
                              )}
                            </div>
                          </div>
                        </div>

                        <div className="flex items-center justify-end gap-2 flex-wrap shrink-0">
                          {hasDirectOption && (
                            <div className="inline-flex items-center p-0.5 rounded-xl bg-slate-100 border border-slate-200/80 shrink-0">
                              <HoverTip label={t('agents.mode_gateway')}>
                                <button
                                  type="button"
                                  onClick={() => setViewMode((prev) => ({ ...prev, [ag.id]: 'gateway' }))}
                                  aria-label={t('agents.mode_gateway')}
                                  className={`inline-flex items-center justify-center px-2 py-1 rounded-lg transition-all cursor-pointer ${
                                    curView === 'gateway'
                                      ? 'bg-panel text-label-emerald-600 shadow-2xs'
                                      : 'text-label-slate-400 hover:text-label-slate-700'
                                  }`}
                                >
                                  <Zap className="w-3.5 h-3.5" />
                                </button>
                              </HoverTip>
                              <HoverTip label={t('agents.mode_direct', { count: compatProviders.length })}>
                                <button
                                  type="button"
                                  onClick={() => setViewMode((prev) => ({ ...prev, [ag.id]: 'direct' }))}
                                  aria-label={t('agents.mode_direct', { count: compatProviders.length })}
                                  className={`inline-flex items-center justify-center gap-0.5 px-2 py-1 rounded-lg text-[10px] font-bold transition-all cursor-pointer ${
                                    curView === 'direct'
                                      ? 'bg-panel text-label-sky-600 shadow-2xs'
                                      : 'text-label-slate-400 hover:text-label-slate-700'
                                  }`}
                                >
                                  <Link2 className="w-3.5 h-3.5" />
                                  <span>{compatProviders.length}</span>
                                </button>
                              </HoverTip>
                            </div>
                          )}

                          {curView === 'gateway' ? (
                            <HoverTip
                              label={
                                !hasDirectOption
                                  ? `${t('agents.lbl_gateway_model')} ${curGwModel} · ${t('agents.badge_no_direct_compat')}`
                                  : `${t('agents.lbl_gateway_model')} ${curGwModel}`
                              }
                            >
                              <button
                                type="button"
                                onClick={() =>
                                  setModelPickerState({
                                    mode: 'gateway',
                                    agentId: ag.id,
                                    agentName: ag.name,
                                    isGatewayActive,
                                  })
                                }
                                className="inline-flex items-center justify-between gap-2 px-3 py-1.5 rounded-xl bg-slate-50/80 hover:bg-purple-50/60 border border-slate-200 hover:border-purple-300 text-xs transition-all cursor-pointer group min-w-[164px] max-w-[220px]"
                              >
                                <div className="flex items-center gap-1.5 min-w-0">
                                  {curGwModel === 'auto' ? (
                                    <>
                                      <Sparkles className="w-3.5 h-3.5 text-label-purple-600 shrink-0" />
                                      <span className="font-mono font-bold text-label-purple-900">auto</span>
                                    </>
                                  ) : (
                                    <>
                                      <Cpu className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                                      <span className="font-mono font-semibold text-label-slate-800 truncate">{curGwModel}</span>
                                    </>
                                  )}
                                </div>
                                <ChevronRight className="w-3.5 h-3.5 text-label-slate-400 group-hover:text-label-purple-600 group-hover:translate-x-0.5 transition-all shrink-0" />
                              </button>
                            </HoverTip>
                          ) : (
                            <HoverTip
                              label={`${t('agents.lbl_direct_model')} ${selectedProvObj ? `${selectedProvObj.name} / ` : ''}${curDirectModel || t('models.default_model_label')}`}
                            >
                              <button
                                type="button"
                                onClick={() =>
                                  setModelPickerState({
                                    mode: 'direct',
                                    agentId: ag.id,
                                    agentName: ag.name,
                                    isGatewayActive: isDirectActive,
                                    providerName: selectedProvObj?.name || '',
                                  })
                                }
                                className="inline-flex items-center justify-between gap-2 px-3 py-1.5 rounded-xl bg-slate-50/80 hover:bg-sky-50/60 border border-slate-200 hover:border-sky-300 text-xs transition-all cursor-pointer group min-w-[172px] max-w-[240px]"
                              >
                                <div className="flex items-center gap-1.5 min-w-0">
                                  {selectedProvObj ? (
                                    getProviderIcon(selectedProvObj.name, 'w-3.5 h-3.5 shrink-0')
                                  ) : (
                                    <Cpu className="w-3.5 h-3.5 text-label-sky-600 shrink-0" />
                                  )}
                                  <span className="font-mono font-semibold text-label-slate-800 truncate">
                                    {curDirectModel || t('models.default_model_label')}
                                  </span>
                                </div>
                                <ChevronRight className="w-3.5 h-3.5 text-label-slate-400 group-hover:text-label-sky-600 group-hover:translate-x-0.5 transition-all shrink-0" />
                              </button>
                            </HoverTip>
                          )}

                          {curView === 'gateway' ? (() => {
                            const isSynced = isGatewayActive && liveAg?.active_model === curGwModel
                            const tipText =
                              action === 'apply'
                                ? t('common.configuring')
                                : isSynced
                                ? t('agents.btn_gateway_synced')
                                : isGatewayActive
                                ? t('agents.btn_update_gateway_model')
                                : t('agents.btn_enable_gateway')
                            return (
                              <HoverTip label={tipText} align="right">
                                <button
                                  type="button"
                                  data-tour="agent-connect"
                                  onClick={() => handleApplyGateway(ag.id, curGwModel)}
                                  disabled={action === 'apply'}
                                  aria-label={tipText}
                                  className={`inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-semibold transition-all shadow-2xs cursor-pointer active:scale-95 shrink-0 ${
                                    isSynced
                                      ? 'bg-emerald-600 hover:bg-emerald-700 text-white shadow-emerald-600/20'
                                      : isGatewayActive
                                      ? 'bg-violet-600 hover:bg-violet-700 text-white shadow-violet-600/20'
                                      : 'bg-panel hover:bg-emerald-600 text-label-slate-700 hover:text-white border border-slate-300/90 hover:border-emerald-600'
                                  }`}
                                >
                                  {action === 'apply' ? (
                                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                                  ) : isSynced ? (
                                    <>
                                      <Check className="w-3.5 h-3.5 stroke-[2.5]" />
                                      <span>{t('agents.btn_short_synced')}</span>
                                    </>
                                  ) : (
                                    <>
                                      <Zap className="w-3.5 h-3.5" />
                                      <span>{isGatewayActive ? t('agents.btn_short_update') : t('agents.btn_short_enable')}</span>
                                    </>
                                  )}
                                </button>
                              </HoverTip>
                            )
                          })() : (() => {
                            const isSynced =
                              isDirectActive &&
                              activeDirectProv === selectedProvObj?.name &&
                              (liveAg?.active_model || '') === (curDirectModel || '')
                            const tipText =
                              action === 'direct'
                                ? t('common.writing')
                                : isSynced
                                ? t('agents.btn_direct_synced')
                                : isDirectActive
                                ? t('agents.btn_update_direct')
                                : t('agents.btn_apply_direct')
                            return (
                              <HoverTip label={tipText} align="right">
                                <button
                                  type="button"
                                  disabled={
                                    !selectedProvObj ||
                                    switchingKey === `${ag.id}:${selectedProvObj?.name}` ||
                                    action === 'direct'
                                  }
                                  data-tour="agent-connect"
                                  onClick={() => {
                                    if (!selectedProvObj) return
                                    handleApplyDirectProvider(ag.id, selectedProvObj.name, curDirectModel)
                                  }}
                                  aria-label={tipText}
                                  className={`inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-xl text-xs font-semibold transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-60 shrink-0 ${
                                    isSynced
                                      ? 'bg-sky-600 hover:bg-sky-700 text-white shadow-sky-600/20'
                                      : isDirectActive
                                      ? 'bg-violet-600 hover:bg-violet-700 text-white shadow-violet-600/20'
                                      : 'bg-panel hover:bg-sky-600 text-label-slate-700 hover:text-white border border-slate-300/90 hover:border-sky-600'
                                  }`}
                                >
                                  {action === 'direct' ? (
                                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                                  ) : isSynced ? (
                                    <>
                                      <Check className="w-3.5 h-3.5 stroke-[2.5]" />
                                      <span>{t('agents.btn_short_synced')}</span>
                                    </>
                                  ) : (
                                    <>
                                      <Link2 className="w-3.5 h-3.5" />
                                      <span>{isDirectActive ? t('agents.btn_short_update') : t('agents.btn_short_connect')}</span>
                                    </>
                                  )}
                                </button>
                              </HoverTip>
                            )
                          })()}

                          {(canRunOrTest || canRestore || isAgy) && (
                            <>
                              <span className="w-px h-5 bg-slate-200/80 mx-0.5 hidden sm:inline-block" />
                              <div className="flex items-center gap-1.5">
                                {canRunOrTest && (
                                  <>
                                    <HoverTip label={t('agents.tooltip_terminal')} align="right">
                                      <button
                                        onClick={() => handleLaunchTerminal(ag.id)}
                                        disabled={action === 'terminal'}
                                        aria-label={t('agents.tooltip_terminal')}
                                        className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg border border-slate-200/90 bg-panel hover:bg-slate-100 hover:border-slate-300 text-label-slate-700 hover:text-label-slate-900 text-[11px] font-medium transition-all cursor-pointer active:scale-95"
                                      >
                                        <Terminal className="w-3.5 h-3.5 shrink-0" />
                                        <span className="hidden xl:inline">{t('agents.btn_short_terminal')}</span>
                                      </button>
                                    </HoverTip>

                                    <HoverTip label={action === 'test' ? t('common.testing') : t('agents.btn_test')} align="right">
                                      <button
                                        onClick={() => handleTest(ag.id)}
                                        disabled={action === 'test'}
                                        aria-label={t('agents.btn_test')}
                                        className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg border border-slate-200/90 bg-panel hover:bg-violet-50 hover:border-violet-200 text-label-slate-700 hover:text-label-violet-700 text-[11px] font-medium transition-colors cursor-pointer"
                                      >
                                        {action === 'test' ? (
                                          <Loader2 className="w-3.5 h-3.5 animate-spin text-label-violet-600 shrink-0" />
                                        ) : (
                                          <Activity className="w-3.5 h-3.5 shrink-0" />
                                        )}
                                        <span className="hidden xl:inline">{t('agents.btn_test')}</span>
                                      </button>
                                    </HoverTip>
                                  </>
                                )}

                                {isAgy && (
                                  <HoverTip label={t('agents.btn_manage_agy_creds')} align="right">
                                    <button
                                      type="button"
                                      aria-haspopup="dialog"
                                      onClick={event => { event.currentTarget.focus(); void openAgyConfigModal() }}
                                      aria-label={t('agents.btn_manage_agy_creds')}
                                      className="p-1.5 rounded-lg border border-slate-200/90 bg-panel hover:bg-violet-50 hover:border-violet-200 text-label-slate-700 hover:text-label-violet-700 transition-colors cursor-pointer active:scale-95"
                                    >
                                      <KeyRound className="w-3.5 h-3.5" />
                                    </button>
                                  </HoverTip>
                                )}

                                {canRestore && (
                                  <HoverTip label={action === 'restore' ? t('common.restoring') : t('agents.btn_restore')} align="right">
                                    <button
                                      onClick={() =>
                                        handleRestore(
                                          ag.id,
                                          ag.name,
                                          liveAg ? liveAg.config_path : ag.sub,
                                          liveAg?.backup_exists
                                        )
                                      }
                                      disabled={action === 'restore'}
                                      aria-label={t('agents.btn_restore')}
                                      className="inline-flex items-center gap-1 px-2 py-1.5 rounded-lg border border-slate-200/90 bg-panel hover:bg-rose-50 hover:border-rose-200 text-label-slate-600 hover:text-label-rose-600 text-[11px] font-medium transition-colors cursor-pointer"
                                    >
                                      {action === 'restore' ? (
                                        <Loader2 className="w-3.5 h-3.5 animate-spin shrink-0" />
                                      ) : (
                                        <RotateCcw className="w-3.5 h-3.5 shrink-0" />
                                      )}
                                      <span className="hidden xl:inline">{t('agents.btn_restore')}</span>
                                    </button>
                                  </HoverTip>
                                )}
                              </div>
                            </>
                          )}
                        </div>
                      </div>

                      {(feedback || activationHints[ag.id]) && (
                        <div className="mt-3 pt-2.5 border-t border-slate-100 space-y-2">
                          {feedback && (
                            <p className={`text-xs font-medium ${feedback.ok ? 'text-label-emerald-600' : 'text-label-rose-600'}`}>
                              {feedback.msg}
                            </p>
                          )}
                          {renderActivationHint(ag.id, true)}
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            </div>
          )}

          {uninstalledItems.length > 0 && (
            <div className="space-y-3 pt-1">
              <div className="flex items-center justify-between gap-2 px-1">
                <div>
                  <h3 className="text-xs font-bold uppercase tracking-wider text-label-slate-500 flex items-center gap-1.5">
                    <Download className="w-3.5 h-3.5 text-label-slate-400" />
                    <span>{t('agents.section_uninstalled_title')}</span>
                    <span className="px-1.5 py-0.5 rounded-full bg-slate-200/70 text-label-slate-600 text-[10px] font-semibold">
                      {uninstalledItems.length}
                    </span>
                  </h3>
                  <p className="text-[11px] text-label-slate-400 mt-0.5">
                    {t('agents.section_uninstalled_desc')}
                  </p>
                </div>

                <HoverTip label={t('agents.btn_redetect_cli')} align="right">
                  <button
                    type="button"
                    onClick={() => loadAll(true)}
                    disabled={refreshing}
                    aria-label={t('agents.btn_redetect_cli')}
                    className="p-2 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-600 hover:text-label-slate-900 transition-all shadow-2xs cursor-pointer disabled:opacity-60"
                  >
                    <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? 'animate-spin text-label-violet-600' : ''}`} />
                  </button>
                </HoverTip>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-3 items-start">
                {uninstalledItems.map((item) => renderUninstalledCard(item))}
              </div>
            </div>
          )}
        </>
      )}

      {credModalOpen && (
        <ModalSurface label={t('agents.agy_modal_title')} onDismiss={() => { if (!credSaving) setCredModalOpen(false) }}>
          <div className="flex max-h-[95dvh] w-[calc(100vw-2rem)] max-w-lg flex-col overflow-hidden rounded-2xl border border-slate-200 bg-panel shadow-2xl animate-in fade-in zoom-in-95 duration-150">
            <div className="px-6 py-4 border-b border-slate-100 flex items-center justify-between">
              <div className="flex items-center gap-3">
                <AntigravityIcon className="w-9 h-9" />
                <div>
                  <h3 className="text-sm font-bold text-label-slate-900">{t('agents.agy_modal_title')}</h3>
                  <p className="text-[11px] text-label-slate-500 mt-0.5">
                    {t('agents.agy_modal_subtitle')}
                  </p>
                </div>
              </div>
              <button
                type="button"
                aria-label={t('common.close')}
                data-initial-focus
                disabled={credSaving}
                onClick={() => setCredModalOpen(false)}
                className="p-1.5 rounded-lg hover:bg-slate-100 text-label-slate-400 hover:text-label-slate-700 transition-colors cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            {credError && <p role="alert" className="px-6 py-2 text-xs text-label-rose-700">{credError}</p>}
            {credLoading ? (
              <div className="py-12 text-center text-xs text-label-slate-400">{t('common.loading')}</div>
            ) : inspection && (
              <div className="p-6 space-y-4 min-h-0 overflow-y-auto">
                <div className="p-3.5 rounded-xl bg-slate-50 border border-slate-200/80 flex items-start gap-2.5">
                  <Info className="w-4 h-4 text-label-violet-600 shrink-0 mt-0.5" />
                  <div className="text-[11px] text-label-slate-700 leading-relaxed">
                    <div className="font-bold text-label-slate-900">{t('agents.anti_ban_notice_title')}</div>
                    <p className="text-label-slate-600 mt-0.5">
                      {t('agents.agy_anti_ban_detail')}
                    </p>
                  </div>
                </div>

                <div className="space-y-2">
                  <label className="block text-xs font-semibold text-label-slate-800">{t('agents.agy_source_label')}</label>
                  <div className="grid grid-cols-1 gap-2">
                    <button
                      type="button"
                      onClick={() => setSelectedSource('provider')}
                      className={`flex items-center justify-between p-3 rounded-xl border text-left transition-all cursor-pointer ${
                        selectedSource === 'provider'
                          ? 'border-violet-500 bg-violet-50/60 shadow-2xs'
                          : 'border-slate-200 hover:border-slate-300 bg-panel'
                      }`}
                    >
                      <div>
                        <div className="text-xs font-bold text-label-slate-900">
                          {t('agents.agy_source_provider_title')}
                        </div>
                        <div className="text-[11px] text-label-slate-500 mt-0.5">
                          {t('agents.agy_source_provider_desc')}
                        </div>
                      </div>
                      {selectedSource === 'provider' && <Check className="w-4 h-4 text-label-violet-600 shrink-0" />}
                    </button>

                    <button
                      type="button"
                      onClick={() => setSelectedSource('oauth-personal')}
                      className={`flex items-center justify-between p-3 rounded-xl border text-left transition-all cursor-pointer ${
                        selectedSource === 'oauth-personal'
                          ? 'border-violet-500 bg-violet-50/60 shadow-2xs'
                          : 'border-slate-200 hover:border-slate-300 bg-panel'
                      }`}
                    >
                      <div>
                        <div className="text-xs font-bold text-label-slate-900">{t('agents.agy_source_oauth_title')}</div>
                        <div className="text-[11px] text-label-slate-500 mt-0.5">
                          {t('agents.agy_source_oauth_desc')}
                        </div>
                      </div>
                      {selectedSource === 'oauth-personal' && <Check className="w-4 h-4 text-label-violet-600 shrink-0" />}
                    </button>

                    <button
                      type="button"
                      onClick={() => setSelectedSource('manual-key')}
                      className={`flex items-center justify-between p-3 rounded-xl border text-left transition-all cursor-pointer ${
                        selectedSource === 'manual-key'
                          ? 'border-violet-500 bg-violet-50/60 shadow-2xs'
                          : 'border-slate-200 hover:border-slate-300 bg-panel'
                      }`}
                    >
                      <div>
                        <div className="text-xs font-bold text-label-slate-900">{t('agents.agy_source_manual_title')}</div>
                        <div className="text-[11px] text-label-slate-500 mt-0.5">{t('agents.agy_source_manual_desc')}</div>
                      </div>
                      {selectedSource === 'manual-key' && <Check className="w-4 h-4 text-label-violet-600 shrink-0" />}
                    </button>
                  </div>
                </div>

                {selectedSource === 'provider' && (
                  <div className="space-y-2">
                    <div className="flex items-center justify-between">
                      <label className="text-xs font-semibold text-label-slate-800">{t('agents.agy_pick_unique_prov')}</label>
                      {onNavigateTab && (
                        <button
                          type="button"
                          disabled={credSaving}
                          onClick={() => {
                            setCredModalOpen(false)
                            onNavigateTab('providers')
                          }}
                          className="text-[11px] text-label-violet-600 hover:text-label-violet-700 font-semibold cursor-pointer"
                        >
                          {t('agents.agy_goto_add_new')}
                        </button>
                      )}
                    </div>
                    {agyOfficialProviders.length === 0 ? (
                      <div className="p-3 rounded-xl border border-dashed border-slate-200 text-xs text-label-slate-400 text-center">
                        {t('agents.agy_empty_official_box')}
                      </div>
                    ) : (
                      <div className="space-y-1.5">
                        {agyOfficialProviders.map((p) => {
                          const checked = selectedProviderName === p.name
                          return (
                            <button
                              key={p.name}
                              type="button"
                              onClick={() => setSelectedProviderName(p.name)}
                              className={`w-full flex items-center justify-between p-2.5 rounded-xl border text-left transition-all cursor-pointer ${
                                checked
                                  ? 'border-emerald-500 bg-emerald-50/50 font-semibold'
                                  : 'border-slate-200 hover:border-slate-300 bg-panel'
                              }`}
                            >
                              <div className="flex items-center gap-2.5 min-w-0">
                                {getProviderIcon(p.name, 'w-4 h-4 shrink-0')}
                                <span className="text-xs text-label-slate-900 truncate">
                                  {formatProviderLabel(p)}
                                </span>
                                <span className="px-2 py-0.5 rounded bg-slate-100 text-label-slate-600 text-[10px]">
                                  {describeProviderCredBadge(p)}
                                </span>
                              </div>
                              {checked && <Check className="w-4 h-4 text-label-emerald-600 shrink-0" />}
                            </button>
                          )
                        })}
                      </div>
                    )}
                  </div>
                )}

                {selectedSource === 'manual-key' && (
                  <div className="space-y-1.5">
                    <label className="block text-xs font-semibold text-label-slate-800">{t('agents.api_key_label')}</label>
                    <div className="relative">
                      <input
                        type={showManualKey ? 'text' : 'password'}
                        value={manualApiKey}
                        onChange={(e) => setManualApiKey(e.target.value)}
                        placeholder={
                          inspection?.has_api_key
                            ? t('agents.agy_keep_key_placeholder', { masked: inspection.masked_api_key || '••••••••' })
                            : t('agents.api_key_placeholder')
                        }
                        className="w-full pl-3.5 pr-9 py-2 rounded-xl border border-slate-200 bg-panel text-xs font-mono text-label-slate-800"
                      />
                      <button
                        type="button"
                        onClick={() => setShowManualKey((v) => !v)}
                        className="absolute right-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-700 cursor-pointer"
                      >
                        {showManualKey ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                      </button>
                    </div>
                  </div>
                )}

                <div className="space-y-1.5">
                  <label className="block text-xs font-semibold text-label-slate-800">
                    {t('agents.official_model_label')}
                  </label>
                  <input
                    type="text"
                    value={officialModel}
                    onChange={(e) => setOfficialModel(e.target.value)}
                    placeholder={t('agents.official_model_placeholder')}
                    className="w-full px-3.5 py-2 rounded-xl border border-slate-200 bg-panel text-xs font-mono text-label-slate-800"
                  />
                  <div className="flex flex-wrap items-center gap-1.5 pt-1">
                    {['gemini-3.1-pro', 'gemini-2.5-pro', 'gemini-2.5-flash'].map((preset) => (
                      <button
                        key={preset}
                        type="button"
                        onClick={() => setOfficialModel(preset)}
                        className={`px-2 py-0.5 rounded-lg text-[11px] font-mono border transition-colors cursor-pointer ${
                          officialModel === preset
                            ? 'bg-violet-600 text-white border-violet-600 font-semibold'
                            : 'bg-slate-50 text-label-slate-600 border-slate-200 hover:bg-slate-100'
                        }`}
                      >
                        {preset}
                      </button>
                    ))}
                  </div>
                </div>
              </div>
            )}

            <div className="px-6 py-4 bg-slate-50/70 border-t border-slate-100 flex items-center justify-end gap-2.5">
              <button
                type="button"
                disabled={credSaving}
                onClick={() => setCredModalOpen(false)}
                className="px-4 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-700 cursor-pointer"
              >
                {t('common.cancel')}
              </button>
              <button
                type="button"
                disabled={!inspection || credLoading || credSaving}
                onClick={handleSaveAgyModal}
                className="px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer disabled:opacity-60"
              >
                {credSaving ? t('common.saving') : t('common.save_apply')}
              </button>
            </div>
          </div>
        </ModalSurface>
      )}

      <ConfirmModal
        isOpen={Boolean(restoreTarget)}
        onClose={() => setRestoreTarget(null)}
        onConfirm={confirmRestore}
        loading={Boolean(restoreTarget && acting[restoreTarget.id] === 'restore')}
        icon={renderAgentModalIcon(restoreTarget?.id)}
        confirmIcon={<RotateCcw className="w-3.5 h-3.5" />}
        title={t('agents.restore_modal_title', { name: restoreTarget?.name || '' })}
        subtitle={t('agents.restore_modal_subtitle')}
        description={
          restoreTarget?.backupExists
            ? t('agents.restore_confirm_backup_desc', { name: restoreTarget?.name || '' })
            : t('agents.restore_confirm_detach_desc', { name: restoreTarget?.name || '' })
        }
        confirmText={
          restoreTarget && acting[restoreTarget.id] === 'restore'
            ? t('common.restoring')
            : t('agents.btn_restore_confirm')
        }
      >
        {restoreTarget?.configPath && (
          <div className="p-3 rounded-xl bg-slate-50 border border-slate-200/80 space-y-1">
            <div className="text-[11px] font-semibold text-label-slate-500">{t('agents.restore_target_file')}</div>
            <code className="block text-xs font-mono text-label-slate-800 break-all">{restoreTarget.configPath}</code>
          </div>
        )}
      </ConfirmModal>

      <ConfirmModal
        isOpen={helpModalOpen}
        onClose={() => setHelpModalOpen(false)}
        hideCancel
        maxWidthClass="max-w-lg"
        icon={
          <div className="w-9 h-9 rounded-xl bg-violet-50 border border-violet-200/80 flex items-center justify-center">
            <HelpCircle className="w-5 h-5 text-label-violet-600" />
          </div>
        }
        title={t('agents.how_to_use')}
        subtitle={t('agents.how_to_use_subtitle')}
        confirmText={t('common.close')}
      >
        <div className="space-y-2.5">
          {t('agents.how_to_use_desc')
            .split('\n')
            .filter(Boolean)
            .map((line, idx) => (
              <div
                key={idx}
                className="p-3 rounded-xl bg-slate-50/80 border border-slate-200/70 text-xs text-label-slate-700 leading-relaxed"
              >
                {line}
              </div>
            ))}
        </div>
      </ConfirmModal>

      <ModelPickerModal
        isOpen={Boolean(modelPickerState)}
        onClose={() => setModelPickerState(null)}
        closeOnSelect
        allowAuto={modelPickerState?.mode !== 'direct'}
        providerScoped={modelPickerState?.mode === 'direct'}
        allowCustomModel={modelPickerState?.mode === 'direct'}
        providerLabels={providerLabelsMap}
        providerOptionsOverride={
          modelPickerState?.mode === 'direct'
            ? getDirectCompatibleProvidersFor(modelPickerState.agentId, providers).map((p) => p.name)
            : undefined
        }
        icon={renderAgentModalIcon(modelPickerState?.agentId)}
        title={
          modelPickerState?.mode === 'direct'
            ? t('agents.select_direct_model_title', {
                name: modelPickerState.agentName,
              })
            : t('agents.select_gateway_model_title', {
                name: modelPickerState?.agentName || '',
              })
        }
        description={
          modelPickerState?.mode === 'direct'
            ? t('agents.select_direct_model_desc')
            : t('agents.select_gateway_model_desc')
        }
        actionLabel={
          modelPickerState?.isGatewayActive
            ? t('agents.btn_apply_model')
            : t('agents.btn_select_model')
        }
        selectedLabel={t('agents.badge_selected_model')}
        currentFooterLabel={t('agents.lbl_selected_model')}
        defaultProvider={
          modelPickerState?.mode === 'direct'
            ? directDrafts[modelPickerState.agentId]?.provider ||
              getDirectCompatibleProvidersFor(modelPickerState.agentId, providers)[0]?.name ||
              ''
            : undefined
        }
        defaultModel={
          modelPickerState
            ? modelPickerState.mode === 'direct'
              ? directDrafts[modelPickerState.agentId]?.model || ''
              : gwModelDraft[modelPickerState.agentId] || gatewayDefaultModel || 'auto'
            : 'auto'
        }
        models={
          modelPickerState?.mode === 'direct'
            ? (() => {
                const compat = getDirectCompatibleProvidersFor(modelPickerState.agentId, providers)
                return compat.flatMap((provObj) => {
                  const list = getDirectModelsOfProvider(modelPickerState.agentId, provObj)
                  return list.map((m) => ({
                    id: m,
                    object: 'model',
                    created: 0,
                    owned_by: provObj.name,
                    providers: [provObj.name],
                    available: true,
                    latency_ms: provObj.model_status?.[m]?.latency_ms,
                  }))
                })
              })()
            : gatewayModels.length > 0
            ? gatewayModels
            : gatewaySelectableModels
                .filter((m) => m !== 'auto')
                .map((m) => ({
                  id: m,
                  object: 'model',
                  created: 0,
                  owned_by: 'gateway',
                  providers: providers
                    .filter((p) => getAvailableModelsOfProvider(p).includes(m))
                    .map((p) => p.name),
                  available: true,
                }))
        }
        onSetDefaultModel={async (modelId, providerName) => {
          if (!modelPickerState) return
          if (modelPickerState.mode === 'direct') {
            const agId = modelPickerState.agentId
            const compat = getDirectCompatibleProvidersFor(agId, providers)
            const provName = providerName || directDrafts[agId]?.provider || compat[0]?.name || ''
            setDirectDrafts((prev) => ({
              ...prev,
              [agId]: {
                provider: provName,
                model: modelId,
              },
            }))
            if (modelPickerState.isGatewayActive && provName) {
              await handleApplyDirectProvider(agId, provName, modelId)
            }
            return
          }
          const agId = modelPickerState.agentId
          setGwModelDraft((prev) => ({ ...prev, [agId]: modelId }))
          if (modelPickerState.isGatewayActive) {
            await handleApplyGateway(agId, modelId)
          }
        }}
      />
    </div>
  )
}
