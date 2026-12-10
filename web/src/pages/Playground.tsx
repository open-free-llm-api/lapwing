import React, { useState, useEffect, useMemo, useRef } from 'react'
import { api } from '../api'
import { Send, Sparkles, Cpu, Search, Check, Square, Copy, X, ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { getProviderIcon } from '../components/ProviderIcons'
import { copyToClipboard } from '../utils/clipboard'

interface PlaygroundPageProps {
  initialModel?: string
  initialProvider?: string
  onInitialModelConsumed?: () => void
  refreshNonce?: number
}

interface ModelOption {
  id: string
  providers: string[]
  status?: 'available' | 'offline'
  latency_ms?: number
  isRoute?: boolean
  isAuto?: boolean
}

export const PlaygroundPage: React.FC<PlaygroundPageProps> = ({
  initialModel,
  initialProvider,
  onInitialModelConsumed,
  refreshNonce,
}) => {
  const { t } = useTranslation()
  const [activeApiTab, setActiveApiTab] = useState<'chat' | 'responses' | 'models'>('chat')
  const [model, setModel] = useState(initialModel || '')
  const [modelsList, setModelsList] = useState<ModelOption[]>([])
  const [selectedProvider, setSelectedProvider] = useState<string>(initialProvider || 'auto')
  const [temperature, setTemperature] = useState(0.7)
  const [maxTokens, setMaxTokens] = useState(4096)
  const [streaming, setStreaming] = useState(true)
  const [copiedOutput, setCopiedOutput] = useState(false)
  const abortControllerRef = useRef<AbortController | null>(null)
  const userAbortedRef = useRef<boolean>(false)
  const requestStartRef = useRef<number>(0)
  const onConsumedRef = useRef(onInitialModelConsumed)
  onConsumedRef.current = onInitialModelConsumed

  useEffect(() => {
    return () => {
      userAbortedRef.current = true
      abortControllerRef.current?.abort()
    }
  }, [])

  const [filterProvider, setFilterProvider] = useState<string>(initialProvider || 'all')
  const [providerPickerOpen, setProviderPickerOpen] = useState(false)
  const [providerPickerQuery, setProviderPickerQuery] = useState('')
  const providerPickerRef = useRef<HTMLDivElement | null>(null)
  const [paramsExpanded, setParamsExpanded] = useState(false)
  const [filterStatus, setFilterStatus] = useState<'available' | 'all' | 'offline'>('available')
  const [modelSearch, setModelSearch] = useState<string>('')
  const [providerOptions, setProviderOptions] = useState<string[]>([])
  const [providerLabels, setProviderLabels] = useState<Record<string, string>>({})
  const [catalogLoaded, setCatalogLoaded] = useState(false)

  useEffect(() => {
    if (!providerPickerOpen) return
    const handlePointerDown = (e: MouseEvent) => {
      if (providerPickerRef.current && !providerPickerRef.current.contains(e.target as Node)) {
        setProviderPickerOpen(false)
      }
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setProviderPickerOpen(false)
    }
    document.addEventListener('mousedown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
    return () => {
      document.removeEventListener('mousedown', handlePointerDown)
      document.removeEventListener('keydown', handleKeyDown)
    }
  }, [providerPickerOpen])

  useEffect(() => {
    let active = true
    Promise.all([api.getModels(true).catch(() => null), api.getConfig().catch(() => null)])
      .then(([mRes, cRes]) => {
        if (!active) return
        const provMap: Record<string, boolean> = {}
        const labelMap: Record<string, string> = {}
        const cfgProviders = cRes?.config?.providers || []
        const activeList = cRes?.config?.active_providers
        const activeLowerSet = activeList ? new Set(activeList.map((n: string) => n.toLowerCase())) : null
        if (cRes?.config?.providers) {
          cfgProviders.forEach((p: any) => {
            provMap[p.name] = true
            if (p.label) labelMap[p.name] = p.label
          })
          setProviderOptions(cfgProviders.map((p: any) => p.name))
          setProviderLabels(labelMap)
        }

        if (mRes && Array.isArray(mRes.data)) {
          const list: ModelOption[] = mRes.data.map((m: any) => {
            const isAuto = Boolean(m.is_auto || m.id === 'auto')
            const isRoute = Boolean(m.is_route || isAuto)
            const provs = m.providers && m.providers.length > 0 ? m.providers : isAuto ? ['auto'] : [m.owned_by || 'auto']
            if (!isAuto) {
              provs.forEach((p: string) => {
                if (p && p !== 'auto') provMap[p] = true
              })
            }

            const isAvail = m.available !== false
            let minLatency = m.latency_ms && m.latency_ms > 0 ? m.latency_ms : undefined

            for (const p of cfgProviders) {
              const provActive =
                activeLowerSet === null ? true : activeLowerSet.has(String(p.name || '').toLowerCase())
              if (!provActive) continue
              if (provs.includes(p.name) && p.model_status?.[m.id] !== undefined) {
                const st = p.model_status[m.id]
                if (st.available !== false && st.latency_ms && st.latency_ms > 0) {
                  if (minLatency === undefined || st.latency_ms < minLatency) {
                    minLatency = st.latency_ms
                  }
                }
              }
            }

            return {
              id: m.id,
              providers: provs,
              status: isAvail ? 'available' : 'offline',
              latency_ms: minLatency,
              isRoute,
              isAuto,
            }
          })

          setModelsList(list)
          if (!cRes?.config?.providers?.length) {
            setProviderOptions(Object.keys(provMap))
          }

          const cfgDefault = cRes?.config?.default_model
          if (initialProvider) {
            setSelectedProvider(initialProvider)
            setFilterProvider(initialProvider)
            if (initialModel && initialModel !== 'auto') {
              setModel(initialModel)
            } else {
              const provModel =
                list.find((m) => !m.isRoute && m.providers.includes(initialProvider) && m.status === 'available') ||
                list.find((m) => !m.isRoute && m.providers.includes(initialProvider))
              if (provModel) {
                setModel(provModel.id)
              }
            }
            onConsumedRef.current?.()
          } else if (initialModel) {
            setModel(initialModel)
            setSelectedProvider('auto')
            onConsumedRef.current?.()
          } else if (cfgDefault && cfgDefault !== 'auto' && list.some((m) => m.id === cfgDefault)) {
            // Keep an explicitly navigated-to model (e.g. from the setup
            // guide): this effect re-runs after the initial props are
            // consumed, and the config default must not clobber that pick.
            setModel((prev) => (prev && list.some((m) => m.id === prev) ? prev : cfgDefault))
          } else {
            setModel((prev) => {
              if (prev && list.some((m) => m.id === prev)) {
                return prev
              }
              const firstAvail =
                list.find((m) => !m.isAuto && m.status === 'available') ||
                list.find((m) => m.status === 'available') ||
                list[0]
              return firstAvail ? firstAvail.id : ''
            })
          }
        }
      })
      .finally(() => {
        if (active) setCatalogLoaded(true)
      })
    return () => {
      active = false
    }
  }, [initialModel, initialProvider, refreshNonce])

  const statusCounts = useMemo(() => {
    const countable = modelsList.filter((m) => !m.isAuto)
    const available = countable.filter((m) => m.status === 'available').length
    const offline = countable.filter((m) => m.status === 'offline').length
    return { available, all: countable.length, offline }
  }, [modelsList])

  const statusFilteredModels = useMemo(() => {
    return modelsList.filter((m) => filterStatus === 'all' || (m.status || 'available') === filterStatus)
  }, [modelsList, filterStatus])

  const providerCounts = useMemo(() => {
    const map: Record<string, number> = {}
    statusFilteredModels.forEach((m) => {
      if (m.isRoute) return
      m.providers.forEach((p) => {
        if (p && p !== 'auto') {
          map[p] = (map[p] || 0) + 1
        }
      })
    })
    return map
  }, [statusFilteredModels])

  const currentModelObj = useMemo(() => {
    return modelsList.find((m) => m.id === model)
  }, [modelsList, model])

  const currentProviders = useMemo(() => {
    return currentModelObj?.providers || ['auto']
  }, [currentModelObj])

  // Reset provider to auto for virtual routes or when the newly selected model is not served by the previous provider.
  useEffect(() => {
    if (selectedProvider !== 'auto' && (currentModelObj?.isRoute || !currentProviders.includes(selectedProvider))) {
      setSelectedProvider(
        filterProvider !== 'all' && !currentModelObj?.isRoute && currentProviders.includes(filterProvider)
          ? filterProvider
          : 'auto'
      )
    }
  }, [model, currentModelObj, currentProviders, selectedProvider, filterProvider])

  const matchesProviderQuery = (provName: string, q: string): boolean => {
    if (!q) return false
    const lowerProv = provName.toLowerCase()
    const lowerLabel = (providerLabels[provName] || '').toLowerCase()
    return lowerProv.includes(q) || (lowerLabel !== '' && lowerLabel.includes(q))
  }

  const filteredModels = useMemo(() => {
    const q = modelSearch.trim().toLowerCase()
    const scopedToChannel = filterProvider !== 'all'
    return statusFilteredModels.filter((m) => {
      if (scopedToChannel && m.isRoute) return false
      const matchProv = !scopedToChannel || m.providers.includes(filterProvider)
      if (!matchProv) return false
      if (!q) return true
      const matchModelName = m.id.toLowerCase().includes(q)
      const matchChannelName = !m.isRoute && m.providers.some((p) => matchesProviderQuery(p, q))
      return matchModelName || matchChannelName
    })
  }, [statusFilteredModels, modelSearch, filterProvider, providerLabels])

  const handleSelectFilterProvider = (nextProvider: string) => {
    setFilterProvider(nextProvider)
    setProviderPickerOpen(false)
    if (nextProvider === 'all') {
      setSelectedProvider('auto')
      return
    }
    setSelectedProvider(nextProvider)
    const curValid = currentModelObj && !currentModelObj.isRoute && currentModelObj.providers.includes(nextProvider)
    if (!curValid) {
      const nextModel =
        statusFilteredModels.find((m) => !m.isRoute && m.providers.includes(nextProvider)) ||
        modelsList.find((m) => !m.isRoute && m.providers.includes(nextProvider))
      if (nextModel) {
        setModel(nextModel.id)
      }
    }
  }

  const handleSelectModelItem = (m: ModelOption) => {
    setModel(m.id)
    if (m.isRoute) {
      setSelectedProvider('auto')
      return
    }
    if (filterProvider !== 'all') {
      setSelectedProvider(filterProvider)
      return
    }
    const q = modelSearch.trim().toLowerCase()
    if (q && !m.id.toLowerCase().includes(q)) {
      const matchedProvs = m.providers.filter((p) => matchesProviderQuery(p, q))
      if (matchedProvs.length > 0) {
        if (!matchedProvs.includes(selectedProvider)) {
          setSelectedProvider(matchedProvs[0])
        }
        return
      }
    }
    if (selectedProvider !== 'auto' && !m.providers.includes(selectedProvider)) {
      setSelectedProvider('auto')
    }
  }

  const [prompt, setPrompt] = useState('hi')
  const [output, setOutput] = useState('')
  const [loading, setLoading] = useState(false)
  const [metaInfo, setMetaInfo] = useState<{
    provider: string
    latency: string
    tokens: string
  }>({
    provider: selectedProvider === 'auto' ? currentProviders.join(' / ') : selectedProvider,
    latency: '-',
    tokens: '-',
  })

  useEffect(() => {
    if (!loading) {
      setMetaInfo((prev) => ({
        ...prev,
        provider:
          selectedProvider === 'auto'
            ? currentProviders.length > 1
              ? t('playground.auto_routing_with', { providers: currentProviders.join(' / ') })
              : currentProviders[0]
            : selectedProvider,
      }))
    }
  }, [model, selectedProvider, currentProviders, loading, t])

  const handleStop = () => {
    if (!abortControllerRef.current) return
    userAbortedRef.current = true
    abortControllerRef.current.abort()
    abortControllerRef.current = null
    setLoading(false)
    const elapsed = requestStartRef.current
      ? `${((Date.now() - requestStartRef.current) / 1000).toFixed(1)}s`
      : '-'
    setMetaInfo((prev) => ({
      ...prev,
      latency: elapsed,
    }))
  }

  const handleSend = async () => {
    if (loading) return
    if (activeApiTab !== 'models' && !prompt.trim()) return

    setLoading(true)
    setOutput('')
    const startTime = Date.now()
    requestStartRef.current = startTime

    if (activeApiTab === 'models') {
      setMetaInfo({
        provider: 'gateway (/v1/models)',
        latency: t('playground.requesting'),
        tokens: '-',
      })
      try {
        const res = await api.getModels(false)
        const dur = ((Date.now() - startTime) / 1000).toFixed(2) + 's'
        setOutput(JSON.stringify(res, null, 2))
        setMetaInfo({
          provider: 'gateway (/v1/models)',
          latency: dur,
          tokens: `${res?.data?.length || 0} ${t('playground.models_unit')}`,
        })
      } catch (err: any) {
        const dur = ((Date.now() - startTime) / 1000).toFixed(2) + 's'
        setOutput(t('playground.err_request', { msg: err.message || t('playground.err_fetch_models') }))
        setMetaInfo({
          provider: 'gateway (/v1/models)',
          latency: dur,
          tokens: '0',
        })
      } finally {
        setLoading(false)
      }
      return
    }

    let effectiveProvider = selectedProvider === 'auto' ? currentProviders[0] || 'gateway' : selectedProvider

    setMetaInfo({
      provider: effectiveProvider,
      latency: t('playground.requesting'),
      tokens: '...',
    })

    const controller = new AbortController()
    abortControllerRef.current = controller
    userAbortedRef.current = false
    const timer = setTimeout(() => controller.abort(), 120000)

    try {
      const targetUrl = activeApiTab === 'responses' ? '/api/playground/responses' : '/api/playground/chat'

      const reqBody: any = {
        model: model || 'auto',
        stream: streaming,
        temperature: temperature,
        max_tokens: maxTokens,
      }

      if (activeApiTab === 'responses') {
        reqBody.input = prompt
      } else {
        reqBody.messages = [{ role: 'user', content: prompt }]
      }

      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
      }
      if (selectedProvider !== 'auto' && !currentModelObj?.isRoute) {
        headers['X-Gateway-Provider'] = selectedProvider
      }

      const res = await fetch(targetUrl, {
        method: 'POST',
        headers,
        body: JSON.stringify(reqBody),
        signal: controller.signal,
      })

      const upstreamHdr = res.headers.get('X-Gateway-Upstream') || res.headers.get('X-Provider')
      if (upstreamHdr) {
        effectiveProvider = upstreamHdr
      }

      if (!res.ok) {
        const text = await res.text()
        setOutput(`${t('playground.err_upstream_http', { status: res.status })}\n${text}`)
        const dur = ((Date.now() - startTime) / 1000).toFixed(1) + 's'
        setMetaInfo({
          provider: effectiveProvider,
          latency: dur,
          tokens: '0',
        })
        return
      }

      if (streaming && res.body) {
        const reader = res.body.getReader()
        const decoder = new TextDecoder()
        let fullReasoning = ''
        let fullContent = ''
        let totalTokensEstimate = 0
        let actualTotalTokens = 0
        let sseBuffer = ''

        const renderCombined = () => {
          if (fullReasoning && fullContent) {
            return `${t('playground.lbl_reasoning')}\n${fullReasoning}\n\n${fullContent}`
          }
          if (fullReasoning) {
            return `${t('playground.lbl_reasoning_stream')}\n${fullReasoning}`
          }
          return fullContent
        }

        const processLine = (rawLine: string) => {
          const trimmed = rawLine.trim()
          if (!trimmed.startsWith('data:')) return
          const dataStr = trimmed.slice(5).trim()
          if (!dataStr || dataStr === '[DONE]') return

          try {
            const parsed = JSON.parse(dataStr)
            const sseUsage = parsed.usage || parsed.response?.usage
            if (sseUsage && typeof sseUsage.total_tokens === 'number' && sseUsage.total_tokens > 0) {
              actualTotalTokens = sseUsage.total_tokens
            }

            let deltaReasoning = ''
            let deltaText = ''
            if (parsed.choices && parsed.choices[0]?.delta) {
              const d = parsed.choices[0].delta
              if (d.reasoning_content) deltaReasoning = d.reasoning_content
              if (d.content) deltaText = d.content
            } else if (
              (parsed.type === 'response.reasoning_summary_text.delta' ||
                parsed.type === 'response.reasoning_text.delta') &&
              parsed.delta
            ) {
              deltaReasoning = parsed.delta
            } else if (parsed.type === 'response.output_text.delta' && parsed.delta) {
              deltaText = parsed.delta
            } else if (parsed.output?.text) {
              deltaText = parsed.output.text
            } else if (parsed.error?.message) {
              deltaText = t('playground.err_upstream', { msg: parsed.error.message })
            } else if (parsed.type === 'response.failed' && parsed.response?.error?.message) {
              deltaText = t('playground.err_upstream', { msg: parsed.response.error.message })
            }

            if (deltaReasoning || deltaText) {
              fullReasoning += deltaReasoning
              fullContent += deltaText
              setOutput(renderCombined())
              totalTokensEstimate += Math.ceil((deltaReasoning.length + deltaText.length) / 3)
            }
          } catch {
            // ignore incomplete JSON line
          }
        }

        while (true) {
          const { done, value } = await reader.read()
          if (done) {
            sseBuffer += decoder.decode()
            if (sseBuffer.trim()) {
              for (const line of sseBuffer.split('\n')) {
                processLine(line)
              }
            }
            break
          }

          sseBuffer += decoder.decode(value, { stream: true })
          const lines = sseBuffer.split('\n')
          sseBuffer = lines.pop() || ''

          for (const line of lines) {
            processLine(line)
          }
        }

        const dur = ((Date.now() - startTime) / 1000).toFixed(1) + 's'
        setMetaInfo({
          provider: effectiveProvider,
          latency: dur,
          tokens:
            actualTotalTokens > 0
              ? actualTotalTokens.toLocaleString()
              : `~${totalTokensEstimate + Math.ceil(prompt.length / 3)}`,
        })
      } else {
        const data = await res.json()
        let resultText = ''
        const msg = data.choices?.[0]?.message
        if (msg && (msg.content || msg.reasoning_content)) {
          if (msg.reasoning_content && msg.content) {
            resultText = `${t('playground.lbl_reasoning')}\n${msg.reasoning_content}\n\n${msg.content}`
          } else {
            resultText = msg.content || `${t('playground.lbl_reasoning')}\n${msg.reasoning_content}`
          }
        } else if (Array.isArray(data.output)) {
          const texts: string[] = []
          for (const item of data.output) {
            if (Array.isArray(item.content)) {
              for (const part of item.content) {
                if (part.text) texts.push(part.text)
              }
            }
          }
          resultText = texts.length > 0 ? texts.join('\n') : JSON.stringify(data, null, 2)
        } else if (data.output?.text) {
          resultText = data.output.text
        } else {
          resultText = JSON.stringify(data, null, 2)
        }
        setOutput(resultText)

        const dur = ((Date.now() - startTime) / 1000).toFixed(1) + 's'
        const totalTok = data.usage?.total_tokens || Math.ceil((prompt.length + resultText.length) / 3)
        setMetaInfo({
          provider: effectiveProvider,
          latency: dur,
          tokens: totalTok.toLocaleString(),
        })
      }
    } catch (err: any) {
      if (err.name === 'AbortError' && userAbortedRef.current) {
        return
      }
      const dur = ((Date.now() - startTime) / 1000).toFixed(1) + 's'
      if (err.name === 'AbortError') {
        setOutput(t('playground.err_timeout'))
      } else {
        setOutput(t('playground.err_request', { msg: err.message || t('playground.err_network_lost') }))
      }
      setMetaInfo({
        provider: effectiveProvider,
        latency: dur,
        tokens: '0',
      })
    } finally {
      clearTimeout(timer)
      if (abortControllerRef.current === controller) {
        abortControllerRef.current = null
      }
      setLoading(false)
    }
  }

  const handleClear = () => {
    if (abortControllerRef.current) {
      userAbortedRef.current = true
      abortControllerRef.current.abort()
      abortControllerRef.current = null
      setLoading(false)
    }
    setPrompt('')
    setOutput('')
  }

  const handleCopyOutput = async () => {
    if (!output) return
    const ok = await copyToClipboard(output)
    if (ok) {
      setCopiedOutput(true)
      setTimeout(() => setCopiedOutput(false), 2000)
    }
  }

  return (
    <div className="space-y-4 pb-8">
      <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('playground.title')}</h2>
          <p className="text-xs text-label-slate-500 mt-0.5">{t('playground.subtitle')}</p>
        </div>

        <div className="flex items-center p-0.5 rounded-xl bg-slate-100 border border-slate-200/60 text-xs">
          <button
            type="button"
            onClick={() => setActiveApiTab('chat')}
            className={`px-3 py-1.5 rounded-lg font-medium transition-all cursor-pointer ${
              activeApiTab === 'chat'
                ? 'bg-violet-600 text-white shadow-xs font-semibold'
                : 'text-label-slate-500 hover:text-label-slate-800'
            }`}
          >
            Chat Completions
          </button>
          <button
            type="button"
            onClick={() => setActiveApiTab('responses')}
            className={`px-3 py-1.5 rounded-lg font-medium transition-all cursor-pointer ${
              activeApiTab === 'responses'
                ? 'bg-violet-600 text-white shadow-xs font-semibold'
                : 'text-label-slate-500 hover:text-label-slate-800'
            }`}
          >
            Responses
          </button>
          <button
            type="button"
            onClick={() => setActiveApiTab('models')}
            className={`px-3 py-1.5 rounded-lg font-medium transition-all cursor-pointer ${
              activeApiTab === 'models'
                ? 'bg-violet-600 text-white shadow-xs font-semibold'
                : 'text-label-slate-500 hover:text-label-slate-800'
            }`}
          >
            Models
          </button>
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
        {activeApiTab !== 'models' && (
          <div className="lg:col-span-5 bg-panel rounded-2xl border border-slate-200/80 p-4 shadow-xs space-y-4">
            <div>
              {(() => {
                const routeLabel =
                  currentProviders.length > 1
                    ? selectedProvider === 'auto'
                      ? t('playground.auto_routing')
                      : `${t('playground.direct')}: ${selectedProvider}`
                    : `${t('playground.provider')}: ${currentProviders[0]}`
                return (
                  <div className="flex items-center justify-between gap-2 text-xs mb-1.5">
                    <span className="font-bold text-label-slate-800 text-xs flex items-center gap-1.5 whitespace-nowrap shrink-0">
                      <Cpu className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                      <span>{t('playground.select_model_title')}</span>
                    </span>
                    <span
                      title={routeLabel}
                      className="text-[11px] text-label-violet-700 bg-violet-50 border border-violet-100 px-2 py-0.5 rounded-md font-mono font-medium truncate min-w-0"
                    >
                      {routeLabel}
                    </span>
                  </div>
                )
              })()}

              <div className="flex items-center gap-1 bg-slate-100/90 p-0.5 rounded-xl border border-slate-200/60 mb-2">
                <button
                  type="button"
                  onClick={() => setFilterStatus('available')}
                  className={`flex-1 flex items-center justify-center gap-1.5 py-1 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                    filterStatus === 'available'
                      ? 'bg-panel text-label-emerald-700 shadow-2xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-700'
                  }`}
                >
                  <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                  <span>{t('models.tab_available')} ({statusCounts.available})</span>
                </button>
                <button
                  type="button"
                  onClick={() => setFilterStatus('all')}
                  className={`flex-1 py-1 rounded-lg text-[11px] font-medium transition-all cursor-pointer text-center ${
                    filterStatus === 'all'
                      ? 'bg-panel text-label-slate-900 shadow-2xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-700'
                  }`}
                >
                  <span>{t('models.tab_all')} ({statusCounts.all})</span>
                </button>
                <button
                  type="button"
                  onClick={() => setFilterStatus('offline')}
                  className={`flex-1 flex items-center justify-center gap-1.5 py-1 rounded-lg text-[11px] font-medium transition-all cursor-pointer ${
                    filterStatus === 'offline'
                      ? 'bg-panel text-label-rose-700 shadow-2xs font-semibold'
                      : 'text-label-slate-500 hover:text-label-slate-700'
                  }`}
                >
                  <span className="w-1.5 h-1.5 rounded-full bg-rose-500" />
                  <span>{t('models.tab_disabled')} ({statusCounts.offline})</span>
                </button>
              </div>

              {(() => {
                const MAX_INLINE_PROVIDERS = 4
                const activeProviderList = providerOptions.filter(
                  (p) => (providerCounts[p] || 0) > 0 || filterProvider === p
                )
                const hasOverflow = activeProviderList.length > MAX_INLINE_PROVIDERS + 1
                const visibleLimit = hasOverflow ? MAX_INLINE_PROVIDERS : activeProviderList.length
                const topProviders = activeProviderList.slice(0, visibleLimit)
                const selectedExtra =
                  filterProvider !== 'all' && !topProviders.includes(filterProvider)
                    ? activeProviderList.find((p) => p === filterProvider) || null
                    : null
                const inlineProviders = selectedExtra
                  ? [selectedExtra, ...topProviders.slice(0, Math.max(0, visibleLimit - 1))]
                  : topProviders
                const overflowCount = activeProviderList.filter((p) => !inlineProviders.includes(p)).length
                const q = providerPickerQuery.trim().toLowerCase()
                const matchedProviders = activeProviderList.filter((p) => !q || matchesProviderQuery(p, q))
                const allCountableCount = statusFilteredModels.filter((m) => !m.isAuto).length
                return (
                  <div ref={providerPickerRef} className="relative mb-2">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => handleSelectFilterProvider('all')}
                        className={`inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap transition-all cursor-pointer ${
                          filterProvider === 'all'
                            ? 'bg-violet-600 text-white shadow-2xs font-semibold'
                            : 'bg-slate-100/90 text-label-slate-600 hover:bg-slate-200/75 hover:text-label-slate-800 border border-slate-200/70'
                        }`}
                      >
                        <span>{t('models.tab_all_providers')}</span>
                        <span
                          className={`text-[10px] font-mono px-1 rounded-full ${
                            filterProvider === 'all' ? 'bg-white/20 text-white' : 'bg-panel/80 text-label-slate-500'
                          }`}
                        >
                          {allCountableCount}
                        </span>
                      </button>

                      {inlineProviders.map((p) => {
                        const isSel = filterProvider === p
                        const count = providerCounts[p] || 0
                        return (
                          <button
                            key={p}
                            type="button"
                            onClick={() => handleSelectFilterProvider(isSel ? 'all' : p)}
                            title={t('models.tip_status_count', { name: p, count })}
                            className={`inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap transition-all cursor-pointer ${
                              isSel
                                ? 'bg-violet-600 text-white shadow-2xs font-semibold'
                                : 'bg-slate-100/90 text-label-slate-600 hover:bg-slate-200/75 hover:text-label-slate-800 border border-slate-200/70'
                            }`}
                          >
                            <span className="shrink-0">{getProviderIcon(p, 'w-3.5 h-3.5')}</span>
                            <span className="max-w-[96px] truncate">{p}</span>
                            <span
                              className={`text-[10px] font-mono px-1 rounded-full shrink-0 ${
                                isSel ? 'bg-white/20 text-white' : 'bg-panel/80 text-label-slate-500'
                              }`}
                            >
                              {count}
                            </span>
                            {isSel && selectedExtra === p && <X className="w-3 h-3 shrink-0 opacity-85" />}
                          </button>
                        )
                      })}

                      {overflowCount > 0 && (
                        <button
                          type="button"
                          onClick={() => {
                            setProviderPickerOpen((v) => !v)
                            setProviderPickerQuery('')
                          }}
                          className={`inline-flex items-center gap-1 px-2 py-1 rounded-lg text-[11px] font-medium whitespace-nowrap transition-all cursor-pointer border ${
                            providerPickerOpen
                              ? 'bg-violet-50 text-label-violet-700 border-violet-200'
                              : 'bg-panel text-label-slate-600 hover:bg-slate-100 hover:text-label-slate-800 border-slate-200/80'
                          }`}
                        >
                          <span>
                            {t('playground.more_providers')} (+{overflowCount})
                          </span>
                          <ChevronDown
                            className={`w-3 h-3 text-label-slate-400 transition-transform ${
                              providerPickerOpen ? 'rotate-180' : ''
                            }`}
                          />
                        </button>
                      )}
                    </div>

                    {providerPickerOpen && overflowCount > 0 && (
                      <div className="absolute left-0 right-0 mt-1.5 bg-panel rounded-xl shadow-xl border border-slate-200/80 p-2 z-30 animate-in fade-in duration-100">
                        <div className="relative mb-1.5">
                          <Search className="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 text-label-slate-400" />
                          <input
                            type="text"
                            autoFocus
                            value={providerPickerQuery}
                            onChange={(e) => setProviderPickerQuery(e.target.value)}
                            placeholder={t('models.search_provider_placeholder')}
                            className="w-full pl-8 pr-2.5 py-1.5 rounded-lg border border-slate-200 bg-slate-50/70 text-xs text-label-slate-700 focus:outline-none focus:bg-panel focus:border-violet-400"
                          />
                        </div>
                        <div className="max-h-56 overflow-y-auto divide-y divide-slate-50">
                          {!q && (
                            <button
                              type="button"
                              onClick={() => handleSelectFilterProvider('all')}
                              className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-xs text-left transition-colors cursor-pointer ${
                                filterProvider === 'all'
                                  ? 'bg-violet-50 text-label-violet-700 font-semibold'
                                  : 'text-label-slate-700 hover:bg-slate-50'
                              }`}
                            >
                              <span>{t('models.tab_all_providers')}</span>
                              <span className="flex items-center gap-1.5 shrink-0">
                                <span className="text-[10px] font-mono px-1.5 py-0.2 rounded-full bg-slate-100 text-label-slate-500">
                                  {allCountableCount}
                                </span>
                                {filterProvider === 'all' && <Check className="w-3.5 h-3.5 text-label-violet-600" />}
                              </span>
                            </button>
                          )}
                          {matchedProviders.length === 0 ? (
                            <div className="py-4 text-center text-[11px] text-label-slate-400">
                              {t('models.no_matching_providers')}
                            </div>
                          ) : (
                            matchedProviders.map((p) => {
                              const isSel = filterProvider === p
                              const count = providerCounts[p] || 0
                              return (
                                <button
                                  key={p}
                                  type="button"
                                  onClick={() => handleSelectFilterProvider(p)}
                                  title={p}
                                  className={`w-full flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-lg text-xs text-left transition-colors cursor-pointer ${
                                    isSel
                                      ? 'bg-violet-50 text-label-violet-700 font-semibold'
                                      : 'text-label-slate-700 hover:bg-slate-50'
                                  }`}
                                >
                                  <span className="flex items-center gap-2 min-w-0">
                                    <span className="shrink-0">{getProviderIcon(p)}</span>
                                    <span className="truncate">{p}</span>
                                  </span>
                                  <span className="flex items-center gap-1.5 shrink-0">
                                    <span className="text-[10px] font-mono px-1.5 py-0.2 rounded-full bg-slate-100 text-label-slate-500">
                                      {count}
                                    </span>
                                    {isSel && <Check className="w-3.5 h-3.5 text-label-violet-600" />}
                                  </span>
                                </button>
                              )
                            })
                          )}
                        </div>
                      </div>
                    )}
                  </div>
                )
              })()}

              <div className="space-y-2">
                <div className="relative">
                  <Search className="w-3.5 h-3.5 absolute left-3 top-1/2 -translate-y-1/2 text-label-slate-400" />
                  <input
                    type="text"
                    data-search-input="true"
                    placeholder={t('playground.search_model_placeholder')}
                    value={modelSearch}
                    onChange={(e) => setModelSearch(e.target.value)}
                    className="w-full pl-8 pr-8 py-1.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-1 focus:ring-violet-500 focus:bg-panel transition-all shadow-2xs"
                  />
                  {modelSearch && (
                    <button
                      type="button"
                      onClick={() => setModelSearch('')}
                      className="absolute right-2.5 top-1/2 -translate-y-1/2 text-label-slate-400 hover:text-label-slate-600 p-0.5 rounded cursor-pointer"
                      title={t('common.clear_search')}
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>

                <div className="border border-slate-200/80 rounded-xl overflow-hidden bg-slate-50/30">
                  <div className="max-h-56 overflow-y-auto divide-y divide-slate-100 p-1 space-y-1 font-mono">
                    {filteredModels.length === 0 ? (
                      <div className="py-6 px-3 text-center text-xs text-label-slate-400 font-sans">
                        {!catalogLoaded
                          ? t('common.loading')
                          : providerOptions.length === 0 && modelsList.length === 0
                          ? t('models.empty_no_providers')
                          : modelsList.length === 0
                          ? t('models.empty_no_models')
                          : t('playground.no_matching_models')}
                      </div>
                    ) : (
                      filteredModels.map((m) => {
                        const isSelected = model === m.id
                        return (
                          <button
                            key={m.id}
                            type="button"
                            onClick={() => handleSelectModelItem(m)}
                            className={`w-full flex items-center justify-between p-2 rounded-lg text-left transition-all cursor-pointer ${
                              isSelected
                                ? 'bg-violet-100/90 border border-violet-300 text-label-violet-950 font-bold shadow-2xs'
                                : 'bg-panel hover:bg-slate-100/80 text-label-slate-800 border border-transparent'
                            }`}
                          >
                            <div className="flex items-center gap-2 min-w-0 flex-1 pr-2">
                              {m.isRoute ? (
                                <Sparkles className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                              ) : (
                                <div className="flex items-center gap-1 shrink-0">
                                  {m.providers.slice(0, 2).map((p) => (
                                    <span key={p} title={p}>
                                      {getProviderIcon(p)}
                                    </span>
                                  ))}
                                  {m.providers.length > 2 && (
                                    <span className="text-[10px] font-mono text-label-slate-400">
                                      +{m.providers.length - 2}
                                    </span>
                                  )}
                                </div>
                              )}
                              <span className="text-xs truncate min-w-0">{m.id}</span>
                            </div>

                            <div className="flex items-center gap-2 shrink-0 font-sans">
                              {m.isRoute && (
                                <span className="text-[10px] px-1.5 py-0.5 rounded-md bg-violet-50 text-label-violet-700 border border-violet-200/70 font-medium">
                                  {t('nav.short_routes')}
                                </span>
                              )}
                              {m.latency_ms && m.latency_ms > 0 ? (
                                <span
                                  className={`text-[10px] font-mono px-1.5 py-0.2 rounded-md ${
                                    m.latency_ms < 1000
                                      ? 'bg-emerald-50 text-label-emerald-700'
                                      : 'bg-amber-50 text-label-amber-700'
                                  }`}
                                >
                                  {m.latency_ms >= 1000 ? `${(m.latency_ms / 1000).toFixed(1)}s` : `${m.latency_ms}ms`}
                                </span>
                              ) : null}
                              {isSelected && <Check className="w-3.5 h-3.5 text-label-violet-600" />}
                            </div>
                          </button>
                        )
                      })
                    )}
                  </div>
                </div>
              </div>

              {(() => {
                if (filterProvider !== 'all' || currentModelObj?.isRoute || currentProviders.length <= 1) {
                  return null
                }
                const q = modelSearch.trim().toLowerCase()
                const isChannelSearchMatch =
                  q !== '' &&
                  Boolean(currentModelObj) &&
                  !currentModelObj!.id.toLowerCase().includes(q)
                const matchedSearchProviders = isChannelSearchMatch
                  ? currentProviders.filter((p) => matchesProviderQuery(p, q))
                  : []
                const channelScoped = isChannelSearchMatch && matchedSearchProviders.length > 0
                const displayProviders = channelScoped ? matchedSearchProviders : currentProviders
                if (channelScoped && displayProviders.length <= 1) {
                  return null
                }
                return (
                  <div className="flex flex-col gap-1.5 text-[11px] bg-slate-50/80 p-2.5 rounded-xl border border-slate-200/60 mt-2">
                    <span className="text-label-slate-500 font-medium">{t('playground.lbl_target_channel')}</span>
                    <div className="flex flex-wrap items-center gap-1 font-mono">
                      {!channelScoped && (
                        <button
                          type="button"
                          onClick={() => setSelectedProvider('auto')}
                          className={`px-2 py-1 rounded-lg transition-all cursor-pointer text-[11px] whitespace-nowrap ${
                            selectedProvider === 'auto'
                              ? 'bg-violet-600 text-white font-semibold shadow-2xs'
                              : 'bg-panel text-label-slate-600 hover:text-label-slate-900 border border-slate-200/80'
                          }`}
                          title={t('playground.tip_auto_failover')}
                        >
                          {t('playground.auto_routing')}
                        </button>
                      )}
                      {displayProviders.map((p) => (
                        <button
                          key={p}
                          type="button"
                          onClick={() => setSelectedProvider(p)}
                          className={`px-2 py-1 rounded-lg transition-all cursor-pointer text-[11px] whitespace-nowrap max-w-[170px] truncate ${
                            selectedProvider === p
                              ? 'bg-violet-600 text-white font-semibold shadow-2xs'
                              : 'bg-panel text-label-slate-600 hover:text-label-slate-900 border border-slate-200/80'
                          }`}
                          title={t('playground.tip_force_provider', { name: p })}
                        >
                          {p}
                        </button>
                      ))}
                    </div>
                  </div>
                )
              })()}
            </div>

            <div className="pt-2.5 border-t border-slate-100">
              <button
                type="button"
                onClick={() => setParamsExpanded((v) => !v)}
                className="w-full flex items-center justify-between gap-2 text-xs text-label-slate-700 hover:text-label-slate-900 cursor-pointer"
              >
                <span className="font-semibold shrink-0">{t('playground.lbl_parameters')}</span>
                <span className="flex items-center gap-1.5 text-[11px] font-mono text-label-slate-400 truncate">
                  <span>Temp {temperature}</span>
                  <span>·</span>
                  <span>Max {maxTokens}</span>
                  <span>·</span>
                  <span>{streaming ? 'Stream' : 'Sync'}</span>
                  <ChevronDown className={`w-3.5 h-3.5 text-label-slate-400 shrink-0 transition-transform ${paramsExpanded ? 'rotate-180' : ''}`} />
                </span>
              </button>

              {paramsExpanded && (
                <div className="mt-3 space-y-3">
                  <div>
                    <div className="flex items-center justify-between text-xs mb-1">
                      <span className="text-label-slate-500">{t('playground.param_temperature')}</span>
                      <span className="font-mono font-semibold text-label-slate-800">{temperature}</span>
                    </div>
                    <input
                      type="range"
                      min="0"
                      max="1"
                      step="0.1"
                      value={temperature}
                      onChange={(e) => setTemperature(parseFloat(e.target.value))}
                      className="w-full accent-violet-600 cursor-pointer"
                    />
                  </div>

                  <div>
                    <div className="flex items-center justify-between text-xs mb-1">
                      <span className="text-label-slate-500">{t('playground.param_max_tokens')}</span>
                      <span className="font-mono font-semibold text-label-slate-800">{maxTokens}</span>
                    </div>
                    <input
                      type="range"
                      min="256"
                      max="32768"
                      step="256"
                      value={maxTokens}
                      onChange={(e) => setMaxTokens(parseInt(e.target.value, 10))}
                      className="w-full accent-violet-600 cursor-pointer"
                    />
                  </div>

                  <div className="flex items-center justify-between text-xs pt-1">
                    <span className="text-label-slate-500">{t('playground.param_streaming')}</span>
                    <label className="relative inline-flex items-center cursor-pointer">
                      <input
                        type="checkbox"
                        checked={streaming}
                        onChange={(e) => setStreaming(e.target.checked)}
                        className="sr-only peer"
                      />
                      <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                    </label>
                  </div>
                </div>
              )}
            </div>
          </div>
        )}

        <div
          className={`${
            activeApiTab === 'models' ? 'lg:col-span-12' : 'lg:col-span-7'
          } bg-panel rounded-2xl border border-slate-200/80 p-5 shadow-xs flex flex-col justify-between space-y-4`}
        >
          <div>
            <div className="flex items-center justify-between gap-2.5 pb-3">
              {activeApiTab !== 'models' ? (
                <span className="text-[11px] text-label-slate-400">
                  {t('playground.shortcut_send_hint')}
                </span>
              ) : (
                <span />
              )}

              <div className="flex items-center gap-2.5">
                <button
                  type="button"
                  onClick={handleClear}
                  className="px-3.5 py-1.5 rounded-xl border border-slate-200 hover:bg-slate-50 text-xs font-medium text-label-slate-700 transition-colors shadow-xs cursor-pointer"
                >
                  {t('playground.btn_clear')}
                </button>
                {loading && activeApiTab !== 'models' ? (
                  <button
                    type="button"
                    onClick={handleStop}
                    className="flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-rose-600 hover:bg-rose-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                  >
                    <Square className="w-3 h-3 fill-current" />
                    <span>{t('playground.btn_stop')}</span>
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={handleSend}
                    disabled={loading}
                    className="flex items-center gap-1.5 px-4 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-50"
                  >
                    <Send className="w-3.5 h-3.5" />
                    <span>{loading ? t('common.sending') : t('playground.btn_send')}</span>
                  </button>
                )}
              </div>
            </div>

            {activeApiTab === 'models' ? (
              <div className="mb-4 p-3.5 rounded-xl border border-slate-200 bg-slate-50/70 text-xs text-label-slate-600 font-mono flex items-center justify-between gap-3 flex-wrap">
                <span>GET /v1/models</span>
                <span className="text-[11px] text-label-slate-400 font-sans">{t('playground.models_endpoint_hint')}</span>
              </div>
            ) : (
              <div className="mb-4">
                <textarea
                  data-tour="playground-hint"
                  value={prompt}
                  onChange={(e) => setPrompt(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                      e.preventDefault()
                      void handleSend()
                    }
                  }}
                  placeholder={t('playground.input_placeholder')}
                  rows={3}
                  className="w-full p-3.5 rounded-xl border border-slate-200 bg-slate-50/50 text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 resize-none font-sans"
                />
              </div>
            )}

            <div className="p-4 rounded-xl bg-violet-50/30 border border-violet-100 space-y-3">
              <div className="flex items-start gap-3">
                <div className="w-7 h-7 rounded-lg bg-violet-600 text-white flex items-center justify-center shrink-0 shadow-xs">
                  <Sparkles className="w-3.5 h-3.5" />
                </div>
                <div className="space-y-1.5 flex-1 overflow-hidden">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      <span className="font-bold text-label-slate-800 text-xs font-mono truncate">
                        {activeApiTab === 'models' ? '/v1/models' : model || 'auto'}
                      </span>
                      <span className="text-[10px] text-label-slate-400 font-sans font-medium">
                        {t('playground.role_assistant')}
                      </span>
                    </div>
                    {output && (
                      <button
                        type="button"
                        onClick={handleCopyOutput}
                        className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border border-slate-200 bg-panel hover:bg-slate-50 text-[11px] font-medium text-label-slate-600 transition-colors cursor-pointer shrink-0"
                        title={t('playground.btn_copy_output')}
                      >
                        {copiedOutput ? (
                          <>
                            <Check className="w-3 h-3 text-label-emerald-600" />
                            <span className="text-label-emerald-600">{t('common.copied')}</span>
                          </>
                        ) : (
                          <>
                            <Copy className="w-3 h-3 text-label-slate-400" />
                            <span>{t('playground.btn_copy_output')}</span>
                          </>
                        )}
                      </button>
                    )}
                  </div>
                  <div className="text-xs text-label-slate-700 leading-relaxed font-sans whitespace-pre-wrap select-text max-h-72 overflow-y-auto pr-2">
                    {output || (
                      <span className="text-label-slate-400 italic">
                        {loading ? t('playground.thinking') : t('playground.empty_output')}
                      </span>
                    )}
                  </div>
                </div>
              </div>
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-slate-100 text-[11px] text-label-slate-400 font-mono">
            <div className="flex items-center gap-1.5 min-w-0 flex-1">
              <span className="shrink-0 whitespace-nowrap">{t('playground.meta_provider')}:</span>
              <span
                className="font-semibold text-label-violet-700 bg-violet-50 px-2 py-0.5 rounded-md border border-violet-100 truncate min-w-0"
                title={metaInfo.provider}
              >
                {metaInfo.provider}
              </span>
            </div>
            <div className="flex items-center gap-4">
              <div>
                <span>{t('playground.meta_latency')}: </span>
                <span className="font-semibold text-label-slate-700">{metaInfo.latency}</span>
              </div>
              <div>
                <span>{t('playground.meta_tokens')}: </span>
                <span className="font-semibold text-label-slate-700">{metaInfo.tokens}</span>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  )
}
