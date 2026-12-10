import React, { useState, useEffect, useRef, useCallback } from 'react'
import { createPortal } from 'react-dom'
import { Sidebar, TabType } from './components/Sidebar'
import { DeepLinkModal } from './components/DeepLinkModal'
import { SetupTour } from './components/SetupTour'
import { CloudImportModal } from './components/CloudImportModal'
import { OverviewPage } from './pages/Overview'
import { ProvidersPage } from './pages/Providers'
import { ModelsPage } from './pages/Models'
import { RoutesPage } from './pages/Routes'
import { AgentsPage } from './pages/Agents'
import { LogsPage } from './pages/Logs'
import { PlaygroundPage } from './pages/Playground'
import { SettingsPage } from './pages/Settings'
import { api, GatewayConfig, CloudSession, DeepLinkPending, UpdateCheckResult } from './api'
import { useTranslation } from 'react-i18next'
import { Check, AlertCircle, Info } from 'lucide-react'

export const App: React.FC = () => {
  const { t } = useTranslation()
  const [currentTab, setCurrentTab] = useState<TabType>('overview')
  const [playgroundModel, setPlaygroundModel] = useState<string>('')
  const [playgroundProvider, setPlaygroundProvider] = useState<string>('')
  const [selectedProviderId, setSelectedProviderId] = useState<string>('')
  const [providerOpenAddNonce, setProviderOpenAddNonce] = useState<number>(0)
  const [providerOpenEditNonce, setProviderOpenEditNonce] = useState<number>(0)
  const [logsProviderId, setLogsProviderId] = useState<string>('all')
  const [defaultModel, setDefaultModel] = useState<string>('auto')
  const [gatewayConfig, setGatewayConfig] = useState<GatewayConfig | null>(null)
  const [appVersion, setAppVersion] = useState<string>('')
  const [updateInfo, setUpdateInfo] = useState<UpdateCheckResult | null>(null)
  const [gatewayPaused, setGatewayPaused] = useState<boolean>(false)
  const [cloudSession, setCloudSession] = useState<CloudSession | null>(null)
  const [cloudImportModal, setCloudImportModal] = useState<{
    open: boolean
    mode: 'vault' | 'catalog'
    upgrade?: boolean
  }>({
    open: false,
    mode: 'vault',
    upgrade: false,
  })
  const [cloudRefreshNonce, setCloudRefreshNonce] = useState<number>(0)
  const pendingCloudLoginRef = useRef<{ mode: 'vault' | 'catalog'; startedAt: number } | null>(null)
  const prevCloudLoggedInRef = useRef<boolean | null>(null)
  const [waitingForCloudLogin, setWaitingForCloudLogin] = useState(false)
  const [settingsSection, setSettingsSection] = useState<string>('')
  const [pendingDeepLink, setPendingDeepLink] = useState<DeepLinkPending | null>(null)
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'info' | 'error' } | null>(null)
  const toastTimerRef = useRef<number | null>(null)
  const upgradedToastShownRef = useRef<string>('')

  const showToast = useCallback((text: string, type: 'success' | 'info' | 'error' = 'success') => {
    if (toastTimerRef.current !== null) {
      window.clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = window.setTimeout(() => {
      setToastMsg(null)
      toastTimerRef.current = null
    }, 3000)
  }, [])

  useEffect(() => {
    return () => {
      if (toastTimerRef.current !== null) {
        window.clearTimeout(toastTimerRef.current)
      }
    }
  }, [])

  const openCloudImport = useCallback((mode: 'vault' | 'catalog', options?: { upgrade?: boolean }) => {
    setCloudImportModal({ open: true, mode, upgrade: Boolean(options?.upgrade) })
  }, [])

  const handleCloudLoginStarted = useCallback((mode: 'vault' | 'catalog') => {
    if (prevCloudLoggedInRef.current === null) {
      prevCloudLoggedInRef.current = false
    }
    pendingCloudLoginRef.current = { mode, startedAt: Date.now() }
    setWaitingForCloudLogin(true)
  }, [])

  // Smoothly open CloudImportModal once ONLY after an explicit user-initiated login transitions false -> true.
  useEffect(() => {
    if (!cloudSession) return
    const isNowLoggedIn = Boolean(cloudSession.logged_in)
    const wasLoggedIn = prevCloudLoggedInRef.current
    prevCloudLoggedInRef.current = isNowLoggedIn

    if (wasLoggedIn === false && isNowLoggedIn && pendingCloudLoginRef.current) {
      const pending = pendingCloudLoginRef.current
      pendingCloudLoginRef.current = null
      setWaitingForCloudLogin(false)
      if (Date.now() - pending.startedAt < 15 * 60 * 1000) {
        setCloudImportModal((prev) => (prev.open ? prev : { open: true, mode: pending.mode, upgrade: false }))
      }
    } else if (isNowLoggedIn && pendingCloudLoginRef.current) {
      pendingCloudLoginRef.current = null
      setWaitingForCloudLogin(false)
    }
  }, [cloudSession])

  // Check local /api/cloud/status while an explicit user-initiated OAuth login is in flight.
  useEffect(() => {
    if (!waitingForCloudLogin) return
    let stopped = false
    const checkLocalStatus = async () => {
      if (stopped || !pendingCloudLoginRef.current) return
      if (Date.now() - pendingCloudLoginRef.current.startedAt > 3 * 60 * 1000) {
        setWaitingForCloudLogin(false)
        return
      }
      const res = await api.getCloudStatus().catch(() => null)
      if (!stopped && res) {
        setCloudSession(res)
      }
    }
    const timer = window.setInterval(() => void checkLocalStatus(), 2500)
    const onVisibility = () => {
      if (document.visibilityState === 'visible') {
        void checkLocalStatus()
      }
    }
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      stopped = true
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [waitingForCloudLogin])

  const loadGlobalData = async () => {
    try {
      const [cfgRes, statsRes, cloudRes, dlRes] = await Promise.all([
        api.getConfig().catch(() => null),
        api.getStats().catch(() => null),
        api.getCloudStatus().catch(() => null),
        api.getPendingDeepLink().catch(() => null),
      ])

      if (cfgRes?.config) {
        setGatewayConfig(cfgRes.config)
        if (cfgRes.config.default_model) {
          setDefaultModel(cfgRes.config.default_model)
        }
      }
      if (cfgRes?.version) {
        setAppVersion(cfgRes.version)
      }
      if (cfgRes?.upgraded_from && cfgRes?.version) {
        const upgradeKey = `${cfgRes.upgraded_from}->${cfgRes.version}`
        let alreadyShown = upgradedToastShownRef.current === upgradeKey
        if (!alreadyShown) {
          try {
            alreadyShown = sessionStorage.getItem('lapwing.upgradedToastKey') === upgradeKey
          } catch {
            // sessionStorage unavailable: fall back to ref guard
          }
        }
        if (!alreadyShown) {
          upgradedToastShownRef.current = upgradeKey
          try {
            sessionStorage.setItem('lapwing.upgradedToastKey', upgradeKey)
          } catch {
            // ignore storage errors
          }
          const fmtVer = (v: string) => `v${v.replace(/^v/i, '')}`
          showToast(
            t('update_banner.upgraded_toast', {
              from: fmtVer(cfgRes.upgraded_from),
              to: fmtVer(cfgRes.version),
            }),
            'success'
          )
        }
      }

      if (statsRes && typeof statsRes.paused === 'boolean') {
        setGatewayPaused(statsRes.paused)
      }
      if (cloudRes) {
        setCloudSession(cloudRes)
      }
      if (dlRes?.pending) {
        setPendingDeepLink(dlRes.pending)
      }
    } catch (e) {
      console.error('Failed to load gateway config:', e)
    }
  }

  useEffect(() => {
    let active = true
    void api.checkForUpdates(false).then((res) => {
      if (active && res) setUpdateInfo(res)
    }).catch(() => {})
    return () => {
      active = false
    }
  }, [])

  const lastFocusRefreshRef = useRef<number>(0)

  useEffect(() => {
    loadGlobalData()
    const timer = setInterval(loadGlobalData, 15000)
    const onFocus = () => {
      void api.getPendingDeepLink().then((res) => {
        if (res?.pending) setPendingDeepLink(res.pending)
      }).catch(() => {})
      void api.getCloudStatus().then((res) => {
        if (res) setCloudSession(res)
      }).catch(() => {})
      const now = Date.now()
      if (now - lastFocusRefreshRef.current >= 3000) {
        lastFocusRefreshRef.current = now
        void loadGlobalData()
        setCloudRefreshNonce((n) => n + 1)
      }
    }
    window.addEventListener('focus', onFocus)
    return () => {
      clearInterval(timer)
      window.removeEventListener('focus', onFocus)
    }
  }, [currentTab])

  // Global shortcuts: Cmd/Ctrl+, opens Settings; Cmd/Ctrl+1-7 switches tabs; Cmd/Ctrl+K focuses search.
  useEffect(() => {
    const openSettings = () => {
      if (!document.querySelector('dialog[open], [aria-modal="true"]')) setCurrentTab('settings')
    }
    const tabOrder: TabType[] = ['overview', 'providers', 'models', 'routes', 'agents', 'logs', 'playground', 'settings']
    const onKeyDown = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey
      if (!mod || e.altKey || e.shiftKey) return

      if (document.querySelector('dialog[open], [aria-modal="true"]')) {
        if (e.key === ',' || e.key.toLowerCase() === 'k' || /^[1-8]$/.test(e.key)) e.preventDefault()
        return
      }

      if (e.key === ',') {
        e.preventDefault()
        openSettings()
        return
      }

      if (e.key.toLowerCase() === 'k') {
        const searchEl = document.querySelector<HTMLInputElement>(
          'input[data-search-input="true"], input[type="search"]'
        )
        if (searchEl) {
          e.preventDefault()
          searchEl.focus()
          searchEl.select()
        }
        return
      }

      const idx = Number(e.key) - 1
      if (idx >= 0 && idx < tabOrder.length) {
        const activeTag = (document.activeElement?.tagName || '').toLowerCase()
        if (activeTag === 'input' || activeTag === 'textarea') return
        e.preventDefault()
        setCurrentTab(tabOrder[idx])
      }
    }
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('lapwing:settings', openSettings)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('lapwing:settings', openSettings)
    }
  }, [])

  // Fetch latest config before saving default_model to avoid overwriting newly added providers.
  const handleSetDefaultModel = async (modelId: string) => {
    try {
      const cfgRes = await api.getConfig()
      const latestCfg = cfgRes?.config || gatewayConfig
      if (!latestCfg) {
        throw new Error(t('common.err_read_config'))
      }
      const updated = { ...latestCfg, default_model: modelId }
      await api.saveConfig(updated)
      setGatewayConfig(updated)
      setDefaultModel(modelId)
      showToast(
        t('models.set_default_success', { model: modelId }),
        'success'
      )
    } catch (err: any) {
      showToast(err.message || t('models.err_set_default'), 'error')
      throw err
    }
  }

  return (
    <div className="flex h-screen bg-canvas text-label-slate-800 antialiased overflow-hidden font-sans">
      <SetupTour currentTab={currentTab} onBackToOverview={() => setCurrentTab('overview')} />
      {toastMsg && createPortal(
        <div role={toastMsg.type === 'error' ? 'alert' : 'status'}
          className={`fixed top-4 left-1/2 -translate-x-1/2 z-[9999] max-w-lg w-auto pointer-events-none flex items-center gap-2 px-4 py-2.5 rounded-xl shadow-lg border text-xs font-semibold backdrop-blur-md animate-in fade-in slide-in-from-top-2 duration-200 ${
            toastMsg.type === 'error'
              ? 'bg-rose-50/95 border-rose-200 text-label-rose-800'
              : toastMsg.type === 'info'
              ? 'bg-amber-50/95 border-amber-200 text-label-amber-800'
              : 'bg-emerald-50/95 border-emerald-200 text-label-emerald-800'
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
        </div>,
        Array.from(document.querySelectorAll('dialog[open]')).pop() || document.body
      )}

      <DeepLinkModal
        key={pendingDeepLink?.id}
        pending={pendingDeepLink}
        onConfirm={async (apiKey) => {
          try {
            const res = await api.confirmDeepLink(pendingDeepLink!.id, apiKey)
            setPendingDeepLink(null)
            await loadGlobalData()
            setCloudRefreshNonce((n) => n + 1)
            showToast(t('cloud.deeplink_imported', { name: res.name }), 'success')
            setCurrentTab('providers')
          } catch (err: any) {
            showToast(err.message || t('cloud.deeplink_failed'), 'error')
          }
        }}
        onDismiss={async () => {
          await api.dismissDeepLink().catch(() => {})
          setPendingDeepLink(null)
        }}
      />

      <CloudImportModal
        open={cloudImportModal.open}
        mode={cloudImportModal.mode}
        initialUpgrade={Boolean(cloudImportModal.upgrade)}
        session={cloudSession}
        onClose={() => setCloudImportModal((prev) => ({ ...prev, open: false, upgrade: false }))}
        onSessionChanged={loadGlobalData}
        onLoginStarted={handleCloudLoginStarted}
        onNotify={showToast}
        onImported={async (msg) => {
          await loadGlobalData()
          setCloudRefreshNonce((n) => n + 1)
          showToast(msg, 'success')
        }}
      />

      <Sidebar
        currentTab={currentTab}
        onSelectTab={(tab) => {
          if (tab === 'logs') {
            setLogsProviderId('all')
          }
          if (tab === 'playground') {
            setPlaygroundModel('')
            setPlaygroundProvider('')
          }
          setCurrentTab(tab)
        }}
        status={gatewayPaused ? 'degraded' : 'online'}
        paused={gatewayPaused}
        version={appVersion}
        updateAvailable={Boolean(updateInfo?.update_available)}
        latestVersion={updateInfo?.latest_version}
        cloudSession={cloudSession}
        onCloudChanged={async () => {
          await loadGlobalData()
          setCloudRefreshNonce((n) => n + 1)
        }}
        onOpenAccountSettings={() => {
          setSettingsSection('cloud')
          setCurrentTab('settings')
        }}
        onOpenCloudImport={(mode) => openCloudImport(mode)}
        onOpenAbout={() => {
          setSettingsSection('about')
          setCurrentTab('settings')
        }}
        onNotify={showToast}
      />

      <main className="flex-1 overflow-y-auto p-4 md:p-5 min-w-0 bg-canvas">
        <div className="w-full">
          {currentTab === 'overview' && (
            <OverviewPage
              onStatusChange={(paused) => setGatewayPaused(paused)}
              onOpenCloudImport={(mode) => openCloudImport(mode)}
              updateInfo={updateInfo}
              onOpenAbout={() => {
                setSettingsSection('about')
                setCurrentTab('settings')
              }}
              cloudRefreshNonce={cloudRefreshNonce}
              onNavigateTab={(tab: string, extra?: any) => {
                if (tab === 'playground') {
                  setPlaygroundProvider(extra?.provider || '')
                  setPlaygroundModel(extra?.model || '')
                }
                if (extra?.selectedId) {
                  setSelectedProviderId(extra.selectedId)
                }
                if (tab === 'providers' && extra?.action === 'add') {
                  setProviderOpenAddNonce((n) => n + 1)
                }
                if (tab === 'providers' && extra?.action === 'edit') {
                  setProviderOpenEditNonce((n) => n + 1)
                }
                if (tab === 'logs') {
                  setLogsProviderId(extra?.provider || 'all')
                }
                if (tab === 'settings' && extra?.section) {
                  setSettingsSection(extra.section)
                }
                setCurrentTab(tab as TabType)
              }}
            />
          )}
          {currentTab === 'providers' && (
            <ProvidersPage
              initialSelectedId={selectedProviderId}
              openAddNonce={providerOpenAddNonce}
              onAddNonceConsumed={() => setProviderOpenAddNonce(0)}
              openEditNonce={providerOpenEditNonce}
              onEditNonceConsumed={() => setProviderOpenEditNonce(0)}
              cloudRefreshNonce={cloudRefreshNonce}
              onConfigSaved={loadGlobalData}
              onOpenCloudImport={(mode) => openCloudImport(mode)}
              onNotify={showToast}
              onNavigateTab={(tab, extra) => {
                if (extra?.provider) {
                  setSelectedProviderId(extra.provider)
                  if (tab === 'logs') {
                    setLogsProviderId(extra.provider)
                  }
                  if (tab === 'playground') {
                    setPlaygroundProvider(extra.provider)
                    setPlaygroundModel(extra.model || '')
                  }
                }
                setCurrentTab(tab as TabType)
              }}
            />
          )}
          {currentTab === 'models' && (
            <ModelsPage
              defaultModel={defaultModel}
              refreshNonce={cloudRefreshNonce}
              onSetDefaultModel={handleSetDefaultModel}
              onNavigateToPlayground={(modelId) => {
                setPlaygroundProvider('')
                setPlaygroundModel(modelId)
                setCurrentTab('playground')
              }}
              onNavigateToProvider={(providerId) => {
                setSelectedProviderId(providerId)
                setCurrentTab('providers')
              }}
              onNavigateTab={(tab, extra) => {
                if (extra?.selectedId) {
                  setSelectedProviderId(extra.selectedId)
                }
                if (tab === 'providers' && extra?.action === 'add') {
                  setProviderOpenAddNonce((n) => n + 1)
                }
                if (tab === 'providers' && extra?.action === 'edit') {
                  setProviderOpenEditNonce((n) => n + 1)
                }
                setCurrentTab(tab as TabType)
              }}
            />
          )}
          {currentTab === 'routes' && (
            <RoutesPage
              onConfigSaved={loadGlobalData}
              refreshNonce={cloudRefreshNonce}
              onNotify={showToast}
              onNavigateToProviders={() => setCurrentTab('providers')}
              onNavigateToPlayground={(modelId) => {
                setPlaygroundProvider('')
                setPlaygroundModel(modelId)
                setCurrentTab('playground')
              }}
            />
          )}
          {currentTab === 'agents' && (
            <AgentsPage
              onNavigateTab={(tab) => setCurrentTab(tab as TabType)}
              refreshNonce={cloudRefreshNonce}
              onAgentStateChanged={loadGlobalData}
            />
          )}
          {currentTab === 'logs' && <LogsPage initialProvider={logsProviderId} />}
          {currentTab === 'playground' && (
            <PlaygroundPage
              initialModel={playgroundModel}
              initialProvider={playgroundProvider}
              refreshNonce={cloudRefreshNonce}
              onInitialModelConsumed={() => {
                setPlaygroundModel('')
                setPlaygroundProvider('')
              }}
            />
          )}
          {currentTab === 'settings' && (
            <SettingsPage
              onConfigSaved={loadGlobalData}
              initialSection={settingsSection}
              onInitialSectionConsumed={() => setSettingsSection('')}
              cloudSession={cloudSession}
              onCloudChanged={async () => {
                await loadGlobalData()
                setCloudRefreshNonce((n) => n + 1)
              }}
              onOpenCloudImport={(mode, options) => openCloudImport(mode, options)}
              updateInfo={updateInfo}
              onUpdateChecked={setUpdateInfo}
              onNotify={showToast}
            />
          )}
        </div>
      </main>
    </div>
  )
}

export default App
