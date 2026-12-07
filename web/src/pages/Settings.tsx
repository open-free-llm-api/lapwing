import React, { useEffect, useState, useMemo, useRef } from 'react'
import { api, BackupPreviewResponse, CloudAccountState, CloudSession, GatewayConfig, UpdateCheckResult } from '../api'
import {
  Copy,
  Check,
  Save,
  Sparkles,
  RefreshCw,
  Eye,
  EyeOff,
  Globe,
  Database,
  Sliders,
  Key,
  Network,
  Server,
  HardDrive,
  Cpu,
  Trash2,
  CheckCircle2,
  AlertCircle,
  ChevronRight,
  X,
  ShieldCheck,
  Download,
  Upload,
  Lock,
  Unlock,
  FileText,
  Cloud,
  LogOut,
  ExternalLink,
  Loader2,
  KeyRound,
  Info,
  Star,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { setLanguage } from '../i18n'
import { getProviderIcon } from '../components/ProviderIcons'
import { ConfirmModal } from '../components/ConfirmModal'
import { CustomSelect } from '../components/CustomSelect'
import { TelemetrySettingsCard } from '../components/TelemetrySettingsCard'
import { CloudLoginFallback } from '../components/CloudLoginFallback'
import { MarkdownNotes } from '../components/MarkdownNotes'
import { copyToClipboard } from '../utils/clipboard'
import { formatProviderLabel } from '../utils/providerDisplay'

interface SettingsPageProps {
  onConfigSaved?: () => Promise<void> | void
  initialSection?: string
  onInitialSectionConsumed?: () => void
  cloudSession?: CloudSession | null
  onCloudChanged?: () => Promise<void>
  onOpenCloudImport?: (mode: 'vault' | 'catalog', options?: { upgrade?: boolean }) => void
  updateInfo?: UpdateCheckResult | null
  onUpdateChecked?: (res: UpdateCheckResult) => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

export const SettingsPage: React.FC<SettingsPageProps> = ({
  onConfigSaved,
  initialSection,
  onInitialSectionConsumed,
  cloudSession,
  onCloudChanged,
  onOpenCloudImport,
  updateInfo,
  onUpdateChecked,
  onNotify,
}) => {
  const { t, i18n } = useTranslation()
  const [activeSection, setActiveSection] = useState(initialSection || 'general')
  const [cloudAccount, setCloudAccount] = useState<CloudAccountState | null>(null)
  const [cloudBusy, setCloudBusy] = useState(false)
  const [cloudLiveSession, setCloudLiveSession] = useState<CloudSession | null>(cloudSession || null)
  const [cloudPendingAuthUrl, setCloudPendingAuthUrl] = useState('')

  useEffect(() => {
    setCloudLiveSession(cloudSession || null)
    if (cloudSession?.logged_in) {
      setCloudPendingAuthUrl('')
    }
  }, [cloudSession])

  useEffect(() => {
    if (initialSection) {
      setActiveSection(initialSection)
      onInitialSectionConsumed?.()
    }
  }, [initialSection, onInitialSectionConsumed])

  const refreshCloudAccount = async () => {
    setCloudBusy(true)
    try {
      const res = await api.cloudAccount()
      setCloudLiveSession(res.session)
      setCloudAccount(res.account_state)
      await onCloudChanged?.()
    } catch (e: any) {
      onNotify?.(e?.message || t('cloud.panel_failed'), 'error')
    } finally {
      setCloudBusy(false)
    }
  }

  useEffect(() => {
    if (activeSection === 'cloud' && cloudSession?.logged_in) {
      void refreshCloudAccount()
    }
  }, [activeSection, cloudSession?.logged_in, cloudSession?.user_id, cloudSession?.last_sync_at])
  const [config, setConfig] = useState<GatewayConfig | null>(null)

  const [port, setPort] = useState('8399')
  const [gatewayUrl, setGatewayUrl] = useState('http://127.0.0.1:8399')

  const [proxyUrl, setProxyUrl] = useState('')
  const [testingProxy, setTestingProxy] = useState(false)
  const [proxyTestResult, setProxyTestResult] = useState<{ ok: boolean; msg: string } | null>(null)

  const [apiKey, setApiKey] = useState('')
  const [showApiKey, setShowApiKey] = useState(false)
  const [allowLan, setAllowLan] = useState(false)
  const [lanIp, setLanIp] = useState('127.0.0.1')
  const [lanUrl, setLanUrl] = useState('http://127.0.0.1:8399')

  const [logRetentionDays, setLogRetentionDays] = useState(365)

  const [runtimeInfo, setRuntimeInfo] = useState<{
    host_os?: string
    host_arch?: string
    version?: string
    commit?: string
    build_time?: string
    go_version?: string
    paused?: boolean
    pending_restart?: boolean
  }>({})
  const [copiedAbout, setCopiedAbout] = useState(false)
  const [localUpdateInfo, setLocalUpdateInfo] = useState<UpdateCheckResult | null>(updateInfo || null)
  const [checkingUpdate, setCheckingUpdate] = useState(false)
  const [showRecentUpdates, setShowRecentUpdates] = useState(false)
  const [starBannerDismissed, setStarBannerDismissed] = useState<boolean>(() => {
    try {
      return localStorage.getItem('lapwing_about_star_dismissed') === '1'
    } catch {
      return false
    }
  })

  useEffect(() => {
    if (updateInfo) setLocalUpdateInfo(updateInfo)
  }, [updateInfo])

  const handleCheckForUpdates = async (force = true) => {
    setCheckingUpdate(true)
    if (force && localUpdateInfo?.status === 'error') {
      setLocalUpdateInfo(null)
    }
    try {
      const res = await api.checkForUpdates(force)
      setLocalUpdateInfo(res)
      onUpdateChecked?.(res)
      if (force) {
        if (res.status === 'update_available' && res.latest_version) {
          onNotify?.(t('settings.about_update_available_short', { version: res.latest_version }), 'info')
        } else if (res.status === 'up_to_date') {
          onNotify?.(t('settings.about_up_to_date'), 'success')
        } else if (res.status === 'error') {
          onNotify?.(res.error || t('settings.about_update_failed'), 'error')
        }
      }
      return res
    } catch (e: any) {
      if (force) {
        onNotify?.(e?.message || t('settings.about_update_failed'), 'error')
      }
      return null
    } finally {
      setCheckingUpdate(false)
    }
  }

  const handleToggleRecentUpdates = async () => {
    if (localUpdateInfo?.release_notes) {
      setShowRecentUpdates((prev) => !prev)
      return
    }
    const res = await handleCheckForUpdates(false)
    if (res?.release_notes) {
      setShowRecentUpdates(true)
    } else {
      void api.openExternal(res?.release_url || 'https://github.com/open-free-llm-api/lapwing/releases')
    }
  }

  const [dbPath, setDbPath] = useState('~/.lapwing/gateway.db')
  const [totalLogs, setTotalLogs] = useState(0)
  const [cleaningLogs, setCleaningLogs] = useState(false)

  const [launchAtLogin, setLaunchAtLogin] = useState(false)
  const [minimizeToTray, setMinimizeToTray] = useState(true)
  const [verboseLogging, setVerboseLogging] = useState(false)
  const [telemetryEnabled, setTelemetryEnabled] = useState(true)

  const [copied, setCopied] = useState(false)
  const [copiedKey, setCopiedKey] = useState(false)
  const [copiedLanKey, setCopiedLanKey] = useState<string>('')
  const [copiedDb, setCopiedDb] = useState(false)
  const [saving, setSaving] = useState(false)
  const [saveMsg, setSaveMsg] = useState('')

  const loadConfig = async (): Promise<boolean> => {
    try {
      const [res, healthRes] = await Promise.all([
        api.getConfig(),
        api.getGatewayHealth().catch(() => null),
      ])
      if (res && res.config) {
        setConfig(res.config)
        if (res.config.port) {
          setPort(res.config.port.toString())
          setGatewayUrl(`http://127.0.0.1:${res.config.port}`)
        }
        if (res.config.proxy_url !== undefined) {
          setProxyUrl(res.config.proxy_url)
        }
        if (res.config.api_key !== undefined) {
          setApiKey(res.config.api_key)
        }
        if (res.config.db_path) {
          setDbPath(res.config.db_path)
        }
        if (res.config.allow_lan !== undefined) {
          setAllowLan(res.config.allow_lan)
        }
        if (res.config.log_retention_days !== undefined) {
          setLogRetentionDays(res.config.log_retention_days)
        } else {
          setLogRetentionDays(365)
        }
        if (res.config.verbose_logging !== undefined) {
          setVerboseLogging(res.config.verbose_logging)
        }
        if (res.config.launch_at_login !== undefined) {
          setLaunchAtLogin(res.config.launch_at_login)
        }
        if (res.config.minimize_to_tray !== undefined) {
          setMinimizeToTray(res.config.minimize_to_tray)
        }
        setTelemetryEnabled(res.config.telemetry_enabled ?? true)
      }

      if (res && res.lan) {
        setAllowLan(res.lan.allow_lan)
        setLanIp(res.lan.local_ip || '127.0.0.1')
        setLanUrl(res.lan.lan_url || `http://${res.lan.local_ip || '127.0.0.1'}:${res.lan.port || '8399'}`)
      }

      setRuntimeInfo({
        host_os: res?.host_os || healthRes?.host_os,
        host_arch: res?.host_arch || healthRes?.host_arch,
        version: res?.version || healthRes?.version,
        commit: healthRes?.commit,
        build_time: healthRes?.build_time,
        go_version: healthRes?.go_version,
        paused: healthRes?.paused,
        pending_restart: res?.pending_restart ?? healthRes?.pending_restart,
      })
      return Boolean(res?.config)
    } catch (e) {
      console.error('Failed to load config:', e)
      return false
    }
  }

  const loadModelsAndStats = async () => {
    try {
      const logsRes = await api.getLogs({ page: 1, page_size: 1 })
      if (logsRes && logsRes.total !== undefined) {
        setTotalLogs(logsRes.total)
      }
    } catch (e) {
      console.error('Failed to load log stats:', e)
    }
  }

  useEffect(() => {
    loadConfig()
    loadModelsAndStats()
  }, [])

  const resolvePlainGatewayKey = async (): Promise<string> => {
    if (!apiKey || !apiKey.includes('•')) {
      return apiKey
    }
    try {
      const sec = await api.getProviderSecret('__gateway__')
      if (sec?.api_key) {
        setApiKey(sec.api_key)
        return sec.api_key
      }
    } catch {
      // ignore fallback
    }
    return apiKey
  }

  const handleToggleShowApiKey = async () => {
    if (!showApiKey && apiKey.includes('•')) {
      await resolvePlainGatewayKey()
    }
    setShowApiKey((prev) => !prev)
  }

  const handleCopy = async (text: string, type: 'url' | 'key' | 'db') => {
    let valToCopy = text
    if (type === 'key' && text.includes('•')) {
      valToCopy = await resolvePlainGatewayKey()
    }
    const ok = await copyToClipboard(valToCopy)
    if (!ok) {
      setErrorDialogMsg(t('common.copy_failed'))
      return
    }
    if (type === 'url') {
      setCopied(true)
      setSaveMsg(t('settings.toast_url_copied'))
      setTimeout(() => setCopied(false), 2000)
      setTimeout(() => setSaveMsg(''), 2500)
    } else if (type === 'key') {
      setCopiedKey(true)
      setTimeout(() => setCopiedKey(false), 2000)
    } else if (type === 'db') {
      setCopiedDb(true)
      setTimeout(() => setCopiedDb(false), 2000)
    }
  }

  const handleGenerateRandomKey = () => {
    const bytes = new Uint8Array(16)
    crypto.getRandomValues(bytes)
    const rand = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
    const newKey = `sk-gw-${rand}`
    setApiKey(newKey)
    setShowApiKey(true)
    setSaveMsg(t('settings.generated_key_hint'))
    setTimeout(() => setSaveMsg(''), 4000)
  }

  const handleTestProxy = async () => {
    setTestingProxy(true)
    setProxyTestResult(null)
    try {
      const res = await api.testProxy(proxyUrl)
      const hasRawZh = !i18n.language.startsWith('zh') && /[\u4e00-\u9fff]/.test(res.message || '')
      const msg =
        !hasRawZh && res.message
          ? res.message
          : res.success
          ? t('settings.proxy_test_ok', { ms: res.latency_ms ?? 0 })
          : t('settings.proxy_test_failed')
      setProxyTestResult({
        ok: res.success,
        msg,
      })
    } catch (err: any) {
      setProxyTestResult({
        ok: false,
        msg: t('settings.proxy_test_err', { error: err.message }),
      })
    } finally {
      setTestingProxy(false)
    }
  }

  const [clearLogsConfirmOpen, setClearLogsConfirmOpen] = useState(false)
  const [errorDialogMsg, setErrorDialogMsg] = useState<string | null>(null)

  const [includeSecrets, setIncludeSecrets] = useState(true)
  const [exportPassphrase, setExportPassphrase] = useState('')
  const [showExportPassphrase, setShowExportPassphrase] = useState(false)
  const [exportingBackup, setExportingBackup] = useState(false)
  const [exportBackupError, setExportBackupError] = useState<string | null>(null)

  const backupFileInputRef = useRef<HTMLInputElement | null>(null)
  const [importFileName, setImportFileName] = useState('')
  const [importFileContent, setImportFileContent] = useState('')
  const [importNeedsPassphrase, setImportNeedsPassphrase] = useState(false)
  const [importPassphrase, setImportPassphrase] = useState('')
  const [showImportPassphrase, setShowImportPassphrase] = useState(false)
  const [previewingBackup, setPreviewingBackup] = useState(false)
  const [previewData, setPreviewData] = useState<BackupPreviewResponse | null>(null)
  const [importMode, setImportMode] = useState<'merge' | 'replace'>('merge')
  const [applyDeviceSettings, setApplyDeviceSettings] = useState(false)
  const [importingBackup, setImportingBackup] = useState(false)
  const [importBackupError, setImportBackupError] = useState<string | null>(null)
  const [replaceConfirmOpen, setReplaceConfirmOpen] = useState(false)

  const resolveBackupErrorMessage = (err: any, fallbackKey: string) => {
    const code = err?.code
    if (code === 'passphrase_required') return t('settings.backup_err_passphrase_required')
    if (code === 'invalid_passphrase') return t('settings.backup_err_invalid_passphrase')
    if (code === 'invalid_backup') return t('settings.backup_err_invalid_backup')
    return err?.message || t(fallbackKey)
  }

  const formatBackupDate = (iso?: string) => {
    if (!iso) return '-'
    const d = new Date(iso)
    return Number.isNaN(d.getTime()) ? iso : d.toLocaleString()
  }

  const resetImportState = () => {
    setImportFileName('')
    setImportFileContent('')
    setImportNeedsPassphrase(false)
    setImportPassphrase('')
    setShowImportPassphrase(false)
    setPreviewData(null)
    setImportMode('merge')
    setApplyDeviceSettings(false)
    setImportBackupError(null)
    if (backupFileInputRef.current) {
      backupFileInputRef.current.value = ''
    }
  }

  const handleExportBackup = async () => {
    setExportBackupError(null)
    if (includeSecrets && exportPassphrase.length < 4) {
      setExportBackupError(t('settings.backup_passphrase_min_len'))
      return
    }
    if (!includeSecrets && exportPassphrase.length > 0 && exportPassphrase.length < 4) {
      setExportBackupError(t('settings.backup_passphrase_min_len_opt'))
      return
    }

    setExportingBackup(true)
    try {
      const res = await api.exportBackup({
        passphrase: exportPassphrase,
        include_secrets: includeSecrets,
      })
      const blob = new Blob([res.content], { type: 'application/json;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = res.filename || 'lapwing-backup.lapwing-backup'
      document.body.appendChild(anchor)
      anchor.click()
      document.body.removeChild(anchor)
      URL.revokeObjectURL(url)

      setExportPassphrase('')
      setShowExportPassphrase(false)
      setSaveMsg(
        t('settings.backup_export_success', {
          filename: res.filename || 'lapwing-backup.lapwing-backup',
          count: res.provider_count,
        })
      )
      setTimeout(() => setSaveMsg(''), 4000)
    } catch (err: any) {
      setExportBackupError(resolveBackupErrorMessage(err, 'common.error'))
    } finally {
      setExportingBackup(false)
    }
  }

  const runPreviewBackup = async (content: string, passphrase?: string) => {
    setPreviewingBackup(true)
    setImportBackupError(null)
    try {
      const res = await api.previewBackup({
        content,
        ...(passphrase ? { passphrase } : {}),
      })
      setPreviewData(res)
    } catch (err: any) {
      setPreviewData(null)
      setImportBackupError(resolveBackupErrorMessage(err, 'settings.backup_err_preview_failed'))
    } finally {
      setPreviewingBackup(false)
    }
  }

  const handleBackupFileSelect = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return

    setImportBackupError(null)
    setPreviewData(null)
    setImportPassphrase('')
    setShowImportPassphrase(false)
    setImportMode('merge')
    setApplyDeviceSettings(false)

    try {
      const text = await file.text()
      if (!text.trim()) {
        setImportFileName(file.name)
        setImportFileContent('')
        setImportNeedsPassphrase(false)
        setImportBackupError(t('settings.backup_err_invalid_file'))
        return
      }

      let parsed: any
      try {
        parsed = JSON.parse(text)
      } catch {
        setImportFileName(file.name)
        setImportFileContent('')
        setImportNeedsPassphrase(false)
        setImportBackupError(t('settings.backup_err_invalid_file'))
        return
      }

      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        setImportFileName(file.name)
        setImportFileContent('')
        setImportNeedsPassphrase(false)
        setImportBackupError(t('settings.backup_err_invalid_file'))
        return
      }

      setImportFileName(file.name)
      setImportFileContent(text)

      if (parsed.encrypted === true) {
        setImportNeedsPassphrase(true)
      } else {
        setImportNeedsPassphrase(false)
        await runPreviewBackup(text)
      }
    } catch {
      setImportBackupError(t('settings.backup_err_invalid_file'))
    }
  }

  const handleDecryptPreview = async () => {
    if (!importFileContent) return
    if (!importPassphrase) {
      setImportBackupError(t('settings.backup_err_passphrase_required'))
      return
    }
    await runPreviewBackup(importFileContent, importPassphrase)
  }

  const executeBackupImport = async () => {
    if (!importFileContent) return
    setImportingBackup(true)
    setImportBackupError(null)
    try {
      const res = await api.importBackup({
        content: importFileContent,
        ...(importNeedsPassphrase && importPassphrase ? { passphrase: importPassphrase } : {}),
        mode: importMode,
        apply_device_settings: applyDeviceSettings,
      })
      setReplaceConfirmOpen(false)
      resetImportState()
      await Promise.all([loadConfig(), loadModelsAndStats()])
      await onConfigSaved?.()

      const msg = res.restart_required
        ? t('settings.backup_import_success_restart', { count: res.provider_count })
        : t('settings.backup_import_success', { count: res.provider_count })
      setSaveMsg(msg)
      setTimeout(() => setSaveMsg(''), res.restart_required ? 5000 : 4000)
    } catch (err: any) {
      setReplaceConfirmOpen(false)
      setImportBackupError(resolveBackupErrorMessage(err, 'settings.backup_err_import_failed'))
    } finally {
      setImportingBackup(false)
    }
  }

  const handleImportSubmit = async () => {
    if (!previewData) return
    if (importMode === 'replace') {
      setReplaceConfirmOpen(true)
      return
    }
    await executeBackupImport()
  }

  const handleClearLogs = () => {
    setClearLogsConfirmOpen(true)
  }

  const confirmClearLogs = async () => {
    setCleaningLogs(true)
    try {
      await api.clearLogs()
      setTotalLogs(0)
      setClearLogsConfirmOpen(false)
      setSaveMsg(t('settings.clear_logs_success'))
      setTimeout(() => setSaveMsg(''), 3000)
    } catch (e: any) {
      setClearLogsConfirmOpen(false)
      setErrorDialogMsg(e.message || t('settings.clear_logs_failed'))
    } finally {
      setCleaningLogs(false)
    }
  }

  const handleChangeLanguage = (lang: 'en' | 'zh') => {
    setLanguage(lang, true)
  }

  const handleSave = async () => {
    const trimmedPort = port.trim() || '8399'
    if (!/^\d+$/.test(trimmedPort) || Number(trimmedPort) < 1 || Number(trimmedPort) > 65535) {
      setErrorDialogMsg(t('settings.err_invalid_port'))
      return
    }

    setSaving(true)
    setSaveMsg('')
    try {
      let msg = t('settings.saved_success')
      let timeoutMs = 3000
      const fresh = await api.getConfig().catch(() => null)
      const baseCfg = fresh?.config || config
      if (baseCfg) {
        const updated: GatewayConfig = {
          ...baseCfg,
          port: trimmedPort,
          proxy_url: proxyUrl,
          api_key: apiKey,
          allow_lan: allowLan,
          log_retention_days: logRetentionDays,
          verbose_logging: verboseLogging,
          launch_at_login: launchAtLogin,
          minimize_to_tray: minimizeToTray,
          telemetry_enabled: telemetryEnabled,
        }
        const res = await api.saveConfig(updated)
        setShowApiKey(false)
        await loadConfig()
        await onConfigSaved?.()
        if (res.restart_required) {
          const hasRawZh = !i18n.language.startsWith('zh') && /[\u4e00-\u9fff]/.test(res.message || '')
          msg = (!hasRawZh && res.message) || t('settings.restart_required_msg')
          timeoutMs = 5000
        }
      }
      if (onNotify) {
        onNotify(msg, 'success')
      } else {
        setSaveMsg(msg)
        setTimeout(() => setSaveMsg(''), timeoutMs)
      }
    } catch (err: any) {
      setErrorDialogMsg(t('common.error') + ': ' + err.message)
    } finally {
      setSaving(false)
    }
  }

  const notify = (text: string, type: 'success' | 'info' | 'error' = 'success') => {
    if (onNotify) {
      onNotify(text, type)
    } else if (type === 'error') {
      setErrorDialogMsg(text)
    } else {
      setSaveMsg(text)
      setTimeout(() => setSaveMsg(''), 3000)
    }
  }

  // Persist toggles and selects immediately without requiring the Save button.
  const saveInstantPatch = async (patch: Partial<GatewayConfig>): Promise<'saved' | 'reloaded' | 'failed'> => {
    try {
      const fresh = await api.getConfig().catch(() => null)
      const baseCfg = fresh?.config || config
      if (!baseCfg) {
        notify(t('common.err_read_config'), 'error')
        const reloaded = await loadConfig()
        return reloaded ? 'reloaded' : 'failed'
      }
      const updated: GatewayConfig = { ...baseCfg, ...patch }
      const res = await api.saveConfig(updated)
      setConfig(updated)
      await onConfigSaved?.()
      if (res.restart_required) {
        const hasRawZh = !i18n.language.startsWith('zh') && /[\u4e00-\u9fff]/.test(res.message || '')
        const msg = (!hasRawZh && res.message) || t('settings.restart_required_msg')
        notify(msg, 'info')
      } else {
        notify(t('settings.saved_success'), 'success')
      }
      return 'saved'
    } catch (err: any) {
      notify(err?.message || t('common.error'), 'error')
      const reloaded = await loadConfig()
      return reloaded ? 'reloaded' : 'failed'
    }
  }

  // Cmd/Ctrl + S saves settings.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault()
        if (!saving) void handleSave()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [saving, port, proxyUrl, apiKey, allowLan, logRetentionDays, verboseLogging, launchAtLogin, minimizeToTray, telemetryEnabled, config])

  const isDirty = useMemo(() => {
    if (!config) return false
    return (
      (port.trim() || '8399') !== (config.port || '8399').toString() ||
      proxyUrl !== (config.proxy_url ?? '') ||
      apiKey !== (config.api_key ?? '') ||
      allowLan !== Boolean(config.allow_lan) ||
      logRetentionDays !== (config.log_retention_days ?? 365) ||
      verboseLogging !== Boolean(config.verbose_logging) ||
      launchAtLogin !== Boolean(config.launch_at_login) ||
      minimizeToTray !== (config.minimize_to_tray ?? true) ||
      telemetryEnabled !== (config.telemetry_enabled ?? true)
    )
  }, [
    config,
    port,
    proxyUrl,
    apiKey,
    allowLan,
    logRetentionDays,
    verboseLogging,
    launchAtLogin,
    minimizeToTray,
    telemetryEnabled,
  ])

  const formatHostOS = (os?: string) => {
    const val = (os || '').toLowerCase()
    if (val === 'darwin') return 'macOS'
    if (val === 'windows') return 'Windows'
    if (val === 'linux') return 'Linux'
    return os || ''
  }

  const sections = [
    { id: 'general', label: t('settings.sec_general'), icon: Sliders },
    { id: 'network', label: t('settings.sec_network'), icon: Network },
    { id: 'storage', label: t('settings.sec_storage'), icon: HardDrive },
    { id: 'cloud', label: t('cloud.sec_cloud'), icon: Cloud },
    { id: 'about', label: t('settings.sec_about'), icon: Info },
  ]

  const formattedVersion = runtimeInfo.version
    ? `v${runtimeInfo.version.replace(/^v/, '')}`
    : 'v0.1.0'
  const platformLabel = [formatHostOS(runtimeInfo.host_os), runtimeInfo.host_arch].filter(Boolean).join(' / ') || '-'
  const handleCopyAboutInfo = async () => {
    const parts = [
      `Lapwing ${formattedVersion}`,
      runtimeInfo.commit ? `commit=${runtimeInfo.commit}` : '',
      platformLabel !== '-' ? `platform=${platformLabel}` : '',
      runtimeInfo.go_version ? `runtime=${runtimeInfo.go_version}` : '',
      runtimeInfo.build_time ? `built=${runtimeInfo.build_time}` : '',
      `endpoint=${gatewayUrl}`,
    ].filter(Boolean)
    const ok = await copyToClipboard(parts.join(' | '))
    if (ok) {
      setCopiedAbout(true)
      setTimeout(() => setCopiedAbout(false), 2000)
    }
  }

  return (
    <div className="space-y-5 pb-8">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-2xl font-bold text-label-slate-900 tracking-tight">{t('settings.title')}</h2>
          <p className="text-xs text-label-slate-500 mt-0.5">{t('settings.subtitle')}</p>
        </div>

        <div className="flex items-center gap-3 flex-wrap">
          {saveMsg && <span className="text-xs text-label-emerald-600 font-medium animate-in fade-in">{saveMsg}</span>}
          {isDirty && !saveMsg && (
            <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg bg-amber-50 border border-amber-200/80 text-[11px] font-semibold text-label-amber-700 animate-in fade-in">
              <span className="w-1.5 h-1.5 rounded-full bg-amber-500" />
              <span>{t('settings.unsaved_changes')}</span>
            </span>
          )}
          <button
            onClick={handleSave}
            disabled={saving}
            className={`flex items-center gap-1.5 px-4 py-1.5 rounded-xl text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 ${
              isDirty ? 'bg-violet-600 hover:bg-violet-700 ring-2 ring-violet-500/25' : 'bg-violet-600 hover:bg-violet-700'
            }`}
          >
            <Save className="w-3.5 h-3.5" />
            <span>{saving ? t('common.saving') : t('settings.save_settings')}</span>
          </button>
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5">
        <div className="lg:col-span-3 space-y-1">
          {sections.map((sec) => {
            const isActive = activeSection === sec.id
            const IconComp = sec.icon
            return (
              <button
                key={sec.id}
                onClick={() => setActiveSection(sec.id)}
                className={`w-full flex items-center gap-2.5 px-4 py-2.5 rounded-xl text-xs font-medium transition-all text-left cursor-pointer ${
                  isActive
                    ? 'bg-violet-50 text-label-violet-700 font-bold shadow-xs'
                    : 'text-label-slate-600 hover:text-label-slate-900 hover:bg-slate-50'
                }`}
              >
                <IconComp className={`w-4 h-4 ${isActive ? 'text-label-violet-600' : 'text-label-slate-400'}`} />
                <span className="flex-1 truncate">{sec.label}</span>
                {sec.id === 'about' && (
                  <span className="text-[10px] font-mono text-label-slate-400 shrink-0">{formattedVersion}</span>
                )}
              </button>
            )
          })}
        </div>

        <div className="lg:col-span-9 bg-panel rounded-2xl border border-slate-200/80 p-6 shadow-xs">
          <h3 className="text-sm font-bold text-label-slate-900 mb-5 pb-3 border-b border-slate-100 flex items-center justify-between">
            <span>{sections.find((s) => s.id === activeSection)?.label || t('settings.sec_general')}</span>
            {activeSection !== 'about' && (
              <span className="text-[11px] font-normal text-label-slate-400">
                {activeSection === 'cloud'
                  ? t('cloud.instant_effect_tip')
                  : activeSection === 'general'
                  ? t('settings.general_instant_effect_tip')
                  : t('settings.auto_save_tip')}
              </span>
            )}
          </h3>

          {activeSection === 'cloud' && (() => {
            const loggedIn = !!cloudLiveSession?.logged_in
            const isPro = !!cloudLiveSession?.is_pro
            const claimed = !!cloudAccount?.catalog_claimed || !!cloudLiveSession?.catalog_claimed
            const catalogDate = (cloudAccount?.catalog_version || cloudLiveSession?.catalog_version || '').replace(/^(\d{4}-\d{2}-\d{2}).*$/, '$1')
            const hasCatalogChanges = cloudAccount?.has_catalog_changes
            const freeProviderCount =
              cloudAccount?.free_provider_count ??
              (cloudAccount?.free_catalog_slugs?.length ? cloudAccount.free_catalog_slugs.length : 2)

            return (
              <div className="space-y-5 max-w-2xl text-xs">
                {!loggedIn ? (
                  <div className="rounded-2xl border border-slate-200/80 bg-slate-50/60 p-6 space-y-4">
                    <div className="flex flex-col sm:flex-row sm:items-center gap-4">
                      <div className="w-11 h-11 rounded-2xl bg-violet-100/80 text-label-violet-600 flex items-center justify-center shrink-0">
                        <Cloud className="w-5 h-5" />
                      </div>
                      <div className="flex-1 min-w-0 space-y-1">
                        <h4 className="text-sm font-bold text-label-slate-800">{t('cloud.panel_title')}</h4>
                        <p className="text-xs text-label-slate-500 leading-relaxed">{t('cloud.panel_intro')}</p>
                        <p className="text-[11px] text-label-slate-500 flex items-center gap-1">
                          <Lock className="w-3 h-3 text-label-emerald-600 shrink-0" />
                          <span>{t('cloud.local_only_privacy_note')}</span>
                        </p>
                        <p className="text-[11px] text-label-slate-400 flex items-center gap-1.5 flex-wrap">
                          <span>{t('cloud.panel_local_free')}</span>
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
                      <button
                        type="button"
                        disabled={cloudBusy}
                        onClick={async () => {
                          setCloudBusy(true)
                          try {
                            const res = await api.cloudLogin(true)
                            if (res?.auth_url) {
                              setCloudPendingAuthUrl(res.auth_url)
                            }
                            notify(t('cloud.panel_login_opened'), 'info')
                          } catch (e: any) {
                            notify(e?.message || t('cloud.panel_failed'), 'error')
                          } finally {
                            setCloudBusy(false)
                          }
                        }}
                        className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer shrink-0 disabled:opacity-50"
                      >
                        {cloudBusy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <ExternalLink className="w-3.5 h-3.5" />}
                        <span>{t('cloud.panel_login')}</span>
                      </button>
                    </div>
                    {cloudPendingAuthUrl && (
                      <CloudLoginFallback
                        authUrl={cloudPendingAuthUrl}
                        onDismiss={() => setCloudPendingAuthUrl('')}
                        onNotify={notify}
                      />
                    )}
                  </div>
                ) : (
                  <>
                    <div className="rounded-2xl border border-slate-200/80 bg-slate-50/70 p-4 flex flex-wrap items-center justify-between gap-3">
                      <div className="flex items-center gap-3 min-w-0">
                        <div className={`w-10 h-10 rounded-xl flex items-center justify-center shrink-0 ${isPro ? 'bg-violet-100 text-label-violet-600' : 'bg-slate-200/80 text-label-slate-600'}`}>
                          <Cloud className="w-5 h-5" />
                        </div>
                        <div className="min-w-0">
                          <div className="flex items-center gap-2">
                            <span className="font-semibold text-label-slate-900 truncate">
                              {cloudLiveSession?.email || cloudLiveSession?.name || 'FreeLLM'}
                            </span>
                            <span
                              className={`text-[10px] font-semibold px-2 py-0.5 rounded-full ${
                                isPro ? 'bg-violet-100 text-label-violet-700' : 'bg-slate-200/80 text-label-slate-600'
                              }`}
                            >
                              {isPro ? 'Plus' : t('cloud.panel_free')}
                            </span>
                          </div>
                          <p className="text-[11px] text-label-slate-400 mt-0.5">
                            {catalogDate
                              ? `${t('cloud.panel_directory_updated')} ${catalogDate}`
                              : t('cloud.panel_claim_hint')}
                          </p>
                        </div>
                      </div>
                      <div className="flex items-center gap-2 flex-wrap">
                        {!isPro && (
                          <button
                            type="button"
                            onClick={() => void api.openExternal('https://freellm.net/pricing?utm_source=lapwing&utm_campaign=settings_upgrade')}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer"
                          >
                            <span>{t('cloud.panel_pricing')}</span>
                            <ExternalLink className="w-3 h-3" />
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => void api.openExternal('https://freellm.net/dashboard?utm_source=lapwing&utm_campaign=settings_vault')}
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-600 text-xs font-medium transition-colors cursor-pointer"
                        >
                          <span>{t('cloud.panel_manage_vault')}</span>
                          <ExternalLink className="w-3 h-3 text-label-slate-400" />
                        </button>
                        <button
                          type="button"
                          disabled={cloudBusy}
                          onClick={() => void refreshCloudAccount()}
                          title={t('cloud.panel_refresh')}
                          className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-600 text-xs font-medium transition-colors cursor-pointer disabled:opacity-50"
                        >
                          <RefreshCw className={`w-3.5 h-3.5 ${cloudBusy ? 'animate-spin' : ''}`} />
                          <span>{t('common.refresh')}</span>
                        </button>
                      </div>
                    </div>

                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <button
                        type="button"
                        onClick={() => onOpenCloudImport?.('vault')}
                        className="group text-left p-4 rounded-2xl border border-slate-200/80 bg-panel hover:border-violet-300 hover:bg-violet-50/30 transition-all cursor-pointer flex items-start gap-3"
                      >
                        <div className="w-9 h-9 rounded-xl bg-violet-50 text-label-violet-600 flex items-center justify-center shrink-0">
                          <KeyRound className="w-4 h-4" />
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center justify-between gap-2">
                            <span className="font-semibold text-label-slate-800 group-hover:text-label-violet-700 transition-colors">
                              {t('cloud.panel_vault')}
                            </span>
                            <ChevronRight className="w-4 h-4 text-slate-300 group-hover:text-label-violet-500 transition-colors shrink-0" />
                          </div>
                          <p className="text-[11px] text-label-slate-400 mt-1 leading-relaxed">
                            {isPro
                              ? t('cloud.panel_vault_hint_pro')
                              : cloudAccount && typeof cloudAccount.vault_imported_count === 'number'
                              ? t('cloud.panel_vault_hint_quota', {
                                  used: cloudAccount.vault_imported_count,
                                  limit: cloudAccount.vault_free_limit ?? 5,
                                })
                              : t('cloud.panel_vault_hint', { limit: cloudAccount?.vault_free_limit ?? 5 })}
                          </p>
                        </div>
                      </button>

                      <button
                        type="button"
                        onClick={() => onOpenCloudImport?.('catalog')}
                        className="group text-left p-4 rounded-2xl border border-slate-200/80 bg-panel hover:border-violet-300 hover:bg-violet-50/30 transition-all cursor-pointer flex items-start gap-3"
                      >
                        <div className="w-9 h-9 rounded-xl bg-sky-50 text-label-sky-600 flex items-center justify-center shrink-0">
                          <Download className="w-4 h-4" />
                        </div>
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex items-center gap-1.5 min-w-0">
                              <span className="font-semibold text-label-slate-800 group-hover:text-label-violet-700 transition-colors truncate">
                                {isPro || claimed ? t('cloud.panel_update') : t('cloud.panel_claim')}
                              </span>
                              {!isPro && !claimed && (
                                <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 shrink-0">
                                  {t('cloud.settings_badge_free_count', { count: freeProviderCount })}
                                </span>
                              )}
                              {claimed && hasCatalogChanges === false && (
                                <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-emerald-50 text-label-emerald-700 border border-emerald-200/70 shrink-0">
                                  {t('cloud.settings_badge_up_to_date')}
                                </span>
                              )}
                              {!isPro && claimed && hasCatalogChanges === true && (
                                <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-violet-50 text-label-violet-600 shrink-0">
                                  Plus
                                </span>
                              )}
                              {isPro && hasCatalogChanges === true && (
                                <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-sky-50 text-label-sky-700 border border-sky-200/70 shrink-0">
                                  {t('cloud.settings_badge_updates')}
                                </span>
                              )}
                            </div>
                            <ChevronRight className="w-4 h-4 text-slate-300 group-hover:text-label-violet-500 transition-colors shrink-0" />
                          </div>
                          <p className="text-[11px] text-label-slate-400 mt-1 leading-relaxed">
                            {!isPro && !claimed ? (
                              t('cloud.settings_catalog_free_initial', { count: freeProviderCount })
                            ) : claimed && hasCatalogChanges === false ? (
                              <span>
                                <span className="text-label-emerald-700 font-medium">
                                  {t('cloud.settings_catalog_up_to_date')}
                                </span>
                                {catalogDate ? ` · ${catalogDate}` : ''}
                              </span>
                            ) : !isPro && claimed && hasCatalogChanges === true ? (
                              <span className="text-label-slate-500">
                                {t('cloud.settings_catalog_updates_plus')}
                              </span>
                            ) : isPro && hasCatalogChanges === true ? (
                              <span>
                                <span className="text-label-sky-700 font-medium">
                                  {t('cloud.settings_catalog_pro_update')}
                                </span>
                                {catalogDate ? ` · ${catalogDate}` : ''}
                              </span>
                            ) : isPro ? (
                              <span>
                                {t('cloud.settings_catalog_pro_full')}
                                {catalogDate ? ` · ${catalogDate}` : ''}
                              </span>
                            ) : catalogDate ? (
                              `${t('cloud.panel_directory_updated')} ${catalogDate}`
                            ) : (
                              t('cloud.panel_claim_hint')
                            )}
                          </p>
                        </div>
                      </button>
                    </div>

                    <div className="rounded-2xl border border-slate-200/80 bg-panel p-4 space-y-3">
                      <div className="flex items-start justify-between gap-4">
                        <div className="space-y-1">
                          <div className="flex items-center gap-2">
                            <span className="font-semibold text-label-slate-800">{t('cloud.panel_auto')}</span>
                            {!isPro && (
                              <span className="text-[10px] font-semibold px-1.5 py-0.5 rounded bg-violet-50 text-label-violet-600">
                                Plus
                              </span>
                            )}
                          </div>
                          <p className="text-[11px] text-label-slate-400 leading-relaxed">{t('cloud.panel_auto_hint')}</p>
                        </div>
                        <button
                          type="button"
                          role="switch"
                          aria-checked={!!cloudLiveSession?.auto_sync}
                          disabled={cloudBusy}
                          onClick={async () => {
                            const next = !cloudLiveSession?.auto_sync
                            if (next && !isPro) {
                              onOpenCloudImport?.('catalog', { upgrade: true })
                              return
                            }
                            setCloudBusy(true)
                            try {
                              const updated = await api.cloudPreferences(next)
                              setCloudLiveSession(updated)
                              await onCloudChanged?.()
                            } catch (e: any) {
                              onNotify?.(e?.message || t('cloud.panel_failed'), 'error')
                            } finally {
                              setCloudBusy(false)
                            }
                          }}
                          className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full transition-colors cursor-pointer disabled:opacity-50 ${
                            cloudLiveSession?.auto_sync ? 'bg-violet-600' : 'bg-slate-200'
                          }`}
                        >
                          <span
                            className={`inline-block h-3.5 w-3.5 transform rounded-full bg-panel shadow-xs transition-transform ${
                              cloudLiveSession?.auto_sync ? 'translate-x-4.5' : 'translate-x-1'
                            }`}
                          />
                        </button>
                      </div>

                      <div className="pt-2.5 border-t border-slate-100 flex flex-wrap items-center justify-between gap-2">
                        <span className="text-[11px] text-label-slate-400">
                          {cloudLiveSession?.last_sync_at
                            ? `${t('cloud.panel_last_sync')}: ${new Date(cloudLiveSession.last_sync_at * 1000).toLocaleString()}`
                            : t('cloud.panel_keep_local')}
                        </span>
                        {isPro && (
                          <button
                            type="button"
                            disabled={cloudBusy}
                            onClick={async () => {
                              setCloudBusy(true)
                              try {
                                const syncRes = await api.cloudSync()
                                await refreshCloudAccount()
                                const parts: string[] = []
                                if ((syncRes.added_count ?? 0) > 0) {
                                  parts.push(t('cloud.toast_part_added_providers', { count: syncRes.added_count }))
                                }
                                if ((syncRes.added_models_count ?? 0) > 0) {
                                  parts.push(t('cloud.toast_part_added_models', { count: syncRes.added_models_count }))
                                }
                                if ((syncRes.deprecated_models_count ?? 0) > 0) {
                                  parts.push(t('cloud.toast_part_deprecated_models', { count: syncRes.deprecated_models_count }))
                                }
                                if ((syncRes.deprecated_providers_count ?? 0) > 0) {
                                  parts.push(t('cloud.toast_part_deprecated_providers', { count: syncRes.deprecated_providers_count }))
                                }
                                onNotify?.(
                                  parts.length > 0
                                    ? t('cloud.toast_catalog_synced_summary', { summary: parts.join(t('cloud.toast_part_sep')) })
                                    : t('cloud.panel_synced'),
                                  'success'
                                )
                              } catch (e: any) {
                                onNotify?.(e?.message || t('cloud.panel_failed'), 'error')
                              } finally {
                                setCloudBusy(false)
                              }
                            }}
                            className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-violet-50 hover:bg-violet-100 text-label-violet-700 text-xs font-semibold transition-colors cursor-pointer disabled:opacity-50"
                          >
                            <RefreshCw className={`w-3.5 h-3.5 ${cloudBusy ? 'animate-spin' : ''}`} />
                            <span>{t('cloud.sync_now')}</span>
                          </button>
                        )}
                      </div>
                    </div>

                    <div className="pt-2 border-t border-slate-100 flex flex-wrap items-center justify-between gap-3">
                      <p className="text-[11px] text-label-slate-400">{t('cloud.panel_keep_local')}</p>
                      <button
                        type="button"
                        disabled={cloudBusy}
                        onClick={async () => {
                          setCloudBusy(true)
                          try {
                            await api.cloudLogout()
                            setCloudLiveSession(null)
                            setCloudAccount(null)
                            await onCloudChanged?.()
                            onNotify?.(t('cloud.panel_signed_out'), 'info')
                          } catch (e: any) {
                            onNotify?.(e?.message || t('cloud.panel_failed'), 'error')
                          } finally {
                            setCloudBusy(false)
                          }
                        }}
                        className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:border-rose-200 hover:bg-rose-50 text-label-slate-600 hover:text-label-rose-600 text-xs font-medium transition-colors cursor-pointer disabled:opacity-50"
                      >
                        <LogOut className="w-3.5 h-3.5" />
                        <span>{t('cloud.panel_logout')}</span>
                      </button>
                    </div>
                  </>
                )}
              </div>
            )
          })()}

          {activeSection === 'network' && (
            <div className="space-y-6 max-w-2xl text-xs">
              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-4">
                <div className="flex items-center gap-1.5 font-semibold text-label-slate-800">
                  <Server className="w-3.5 h-3.5 text-label-violet-600" />
                  <span>{t('settings.network_gateway_title')}</span>
                </div>
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  <div>
                    <label className="block text-label-slate-700 font-semibold mb-1.5">{t('settings.lbl_port')}</label>
                    <input
                      type="text"
                      value={port}
                      onChange={(e) => setPort(e.target.value)}
                      placeholder="8399"
                      className="w-full px-3.5 py-2 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
                    />
                    <p className="text-[11px] text-label-slate-400 mt-1">{t('settings.port_hint')}</p>
                  </div>

                  <div>
                    <label className="block text-label-slate-700 font-semibold mb-1.5">{t('settings.lbl_gateway_url')}</label>
                    <div className="relative">
                      <input
                        type="text"
                        readOnly
                        value={gatewayUrl}
                        className="w-full pl-3.5 pr-10 py-2 rounded-xl border border-slate-200 bg-panel font-mono text-label-slate-700 text-xs"
                      />
                      <button
                        type="button"
                        onClick={() => handleCopy(gatewayUrl, 'url')}
                        className="absolute right-2.5 top-1/2 -translate-y-1/2 p-1 text-label-slate-400 hover:text-label-slate-600 transition-colors cursor-pointer"
                      >
                        {copied ? <Check className="w-4 h-4 text-label-emerald-600" /> : <Copy className="w-4 h-4" />}
                      </button>
                    </div>
                    <p className="text-[11px] text-label-slate-400 mt-1">{t('settings.url_hint')}</p>
                  </div>
                </div>
              </div>

              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-4">
                <div>
                  <label className="block text-label-slate-800 font-semibold mb-1.5">
                    {t('settings.lbl_proxy_url')}
                  </label>
                  <div className="flex items-center gap-2">
                    <input
                      type="text"
                      value={proxyUrl}
                      onChange={(e) => setProxyUrl(e.target.value)}
                      placeholder={t('settings.proxy_placeholder')}
                      className="flex-1 px-3.5 py-2 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
                    />
                    <button
                      type="button"
                      onClick={handleTestProxy}
                      disabled={testingProxy}
                      className="px-3.5 py-2 rounded-xl border border-slate-200 hover:border-violet-300 bg-panel hover:bg-violet-50 text-label-slate-700 hover:text-label-violet-700 font-semibold text-xs transition-all shadow-2xs cursor-pointer flex items-center gap-1.5"
                    >
                      <RefreshCw className={`w-3.5 h-3.5 ${testingProxy ? 'animate-spin text-label-violet-600' : ''}`} />
                      <span>{testingProxy ? t('common.testing') : t('settings.btn_test_proxy')}</span>
                    </button>
                  </div>
                  <p className="text-[11px] text-label-slate-400 mt-1.5">
                    {t('settings.proxy_desc')}
                  </p>
                </div>

                <div>
                  <span className="text-[11px] text-label-slate-500 font-medium block mb-1.5">
                    {t('settings.quick_fill')}:
                  </span>
                  <div className="flex items-center gap-2 flex-wrap">
                    {[
                      { label: 'Clash / Mihomo (7890)', val: 'http://127.0.0.1:7890' },
                      { label: 'v2ray / Xray (10808)', val: 'http://127.0.0.1:10808' },
                      { label: 'Shadowsocks (1080)', val: 'socks5://127.0.0.1:1080' },
                      { label: t('settings.clear_direct'), val: '' },
                    ].map((item) => (
                      <button
                        key={item.label}
                        type="button"
                        onClick={() => setProxyUrl(item.val)}
                        className={`px-2.5 py-1 rounded-lg text-[11px] font-mono border transition-all cursor-pointer ${
                          proxyUrl === item.val
                            ? 'bg-violet-100 text-label-violet-800 border-violet-300 font-bold'
                            : 'bg-panel text-label-slate-600 hover:bg-slate-100 border-slate-200'
                        }`}
                      >
                        {item.label}
                      </button>
                    ))}
                  </div>
                </div>

                {proxyTestResult && (
                  <div
                    className={`p-3 rounded-xl border flex items-center gap-2 ${
                      proxyTestResult.ok
                        ? 'bg-emerald-50 border-emerald-200 text-label-emerald-800'
                        : 'bg-rose-50 border-rose-200 text-label-rose-800'
                    }`}
                  >
                    {proxyTestResult.ok ? (
                      <CheckCircle2 className="w-4 h-4 text-label-emerald-600 shrink-0" />
                    ) : (
                      <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
                    )}
                    <span className="font-medium text-xs">{proxyTestResult.msg}</span>
                  </div>
                )}
              </div>

              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-3.5">
                <div className="flex items-center justify-between">
                  <label className="text-label-slate-800 font-semibold flex items-center gap-1.5">
                    <Key className="w-3.5 h-3.5 text-label-violet-600" />
                    <span>{t('settings.lbl_api_key')}</span>
                  </label>
                  <button
                    type="button"
                    onClick={handleGenerateRandomKey}
                    className="inline-flex items-center gap-1 text-[11px] font-semibold text-label-violet-600 hover:text-label-violet-800 transition-colors cursor-pointer"
                  >
                    <Sparkles className="w-3 h-3 text-label-violet-500" />
                    <span>{t('settings.btn_generate_key')}</span>
                  </button>
                </div>

                <div className="relative">
                  <input
                    type={showApiKey ? 'text' : 'password'}
                    value={apiKey}
                    onChange={(e) => setApiKey(e.target.value)}
                    placeholder={t('settings.api_key_placeholder')}
                    className="w-full pl-3.5 pr-20 py-2 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500 shadow-2xs"
                  />
                  <div className="absolute right-2 top-1/2 -translate-y-1/2 flex items-center gap-1">
                    <button
                      type="button"
                      onClick={handleToggleShowApiKey}
                      className="p-1 text-label-slate-400 hover:text-label-slate-600 transition-colors cursor-pointer"
                      title={showApiKey ? t('settings.hide_key') : t('settings.show_key')}
                    >
                      {showApiKey ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                    </button>
                    {apiKey && (
                      <button
                        type="button"
                        onClick={() => handleCopy(apiKey, 'key')}
                        className="p-1 text-label-slate-400 hover:text-label-slate-600 transition-colors cursor-pointer"
                        title={t('common.copy')}
                      >
                        {copiedKey ? <Check className="w-4 h-4 text-label-emerald-600" /> : <Copy className="w-4 h-4" />}
                      </button>
                    )}
                  </div>
                </div>

                <div className="text-[11px] text-label-slate-500 space-y-1 bg-panel p-3 rounded-xl border border-slate-200/60">
                  <p className="font-medium text-label-slate-700">{t('settings.key_instructions_title')}:</p>
                  <p>{t('settings.key_instructions_1')}</p>
                  <p>{t('settings.key_instructions_2')}</p>
                </div>
              </div>

              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-3.5">
                <div className="flex items-center justify-between">
                  <div>
                    <label className="text-label-slate-800 font-semibold flex items-center gap-1.5">
                      <Globe className="w-3.5 h-3.5 text-label-violet-600" />
                      <span>{t('settings.lbl_allow_lan')}</span>
                    </label>
                    <p className="text-[11px] text-label-slate-400 mt-0.5">
                      {t('settings.allow_lan_hint')}
                    </p>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input
                      type="checkbox"
                      checked={allowLan}
                      onChange={(e) => {
                        const next = e.target.checked
                        setAllowLan(next)
                        void saveInstantPatch({ allow_lan: next })
                      }}
                      className="sr-only peer"
                    />
                    <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                  </label>
                </div>

                {allowLan && (
                  <div className="bg-panel p-3.5 rounded-xl border border-purple-200 shadow-2xs space-y-2.5 animate-in fade-in">
                    <span className="text-[11px] font-semibold text-label-purple-900 block">
                      {t('settings.lan_endpoints_title')}:
                    </span>

                    <div className="space-y-2">
                      {[
                        {
                          key: 'openai',
                          badges: [
                            {
                              label: 'OpenAI Chat / Responses',
                              cls: 'bg-emerald-50 text-label-emerald-700 border-emerald-200/80',
                            },
                          ],
                          agents: 'Codex · OpenCode · OpenClaw · Hermes · Pi · Cursor',
                          envHint: 'OPENAI_BASE_URL',
                          url: `${lanUrl}/v1`,
                        },
                        {
                          key: 'root',
                          badges: [
                            {
                              label: 'Anthropic Messages',
                              cls: 'bg-amber-50 text-label-amber-700 border-amber-200/80',
                            },
                            {
                              label: 'Google Gemini',
                              cls: 'bg-sky-50 text-label-sky-700 border-sky-200/80',
                            },
                          ],
                          agents: 'Claude Code · Antigravity CLI (agy) · Gemini CLI',
                          envHint: 'ANTHROPIC_BASE_URL / GOOGLE_GEMINI_BASE_URL',
                          url: lanUrl,
                        },
                      ].map((ep) => {
                        const isCopied = copiedLanKey === ep.key
                        return (
                          <div
                            key={ep.key}
                            className="p-2.5 rounded-xl border border-slate-200/80 bg-slate-50/50 space-y-1.5"
                          >
                            <div className="flex items-center justify-between gap-2 flex-wrap">
                              <div className="flex items-center gap-1.5 flex-wrap">
                                {ep.badges.map((b) => (
                                  <span
                                    key={b.label}
                                    className={`px-1.5 py-0.5 rounded-md border text-[10px] font-semibold ${b.cls}`}
                                  >
                                    {b.label}
                                  </span>
                                ))}
                                <span className="text-[11px] text-label-slate-500">{ep.agents}</span>
                              </div>
                              <span className="text-[10px] font-mono text-label-slate-400">{ep.envHint}</span>
                            </div>

                            <div className="relative">
                              <input
                                type="text"
                                readOnly
                                value={ep.url}
                                className="w-full pl-3 pr-9 py-1.5 rounded-lg border border-purple-200/80 bg-panel font-mono text-label-purple-950 text-xs"
                              />
                              <button
                                type="button"
                                onClick={async () => {
                                  const ok = await copyToClipboard(ep.url)
                                  if (!ok) {
                                    setErrorDialogMsg(t('common.copy_failed'))
                                    return
                                  }
                                  setCopiedLanKey(ep.key)
                                  setSaveMsg(t('settings.toast_url_copied'))
                                  setTimeout(() => setCopiedLanKey((cur) => (cur === ep.key ? '' : cur)), 2000)
                                  setTimeout(() => setSaveMsg(''), 2500)
                                }}
                                className="absolute right-1.5 top-1/2 -translate-y-1/2 p-1 text-label-purple-500 hover:text-label-purple-700 transition-colors cursor-pointer"
                                title={t('common.copy')}
                              >
                                {isCopied ? (
                                  <Check className="w-3.5 h-3.5 text-label-emerald-600" />
                                ) : (
                                  <Copy className="w-3.5 h-3.5" />
                                )}
                              </button>
                            </div>
                          </div>
                        )
                      })}
                    </div>

                    <p className="text-[11px] text-label-slate-500">
                      {t('settings.lan_client_hint')}
                    </p>
                  </div>
                )}
              </div>
            </div>
          )}

          {activeSection === 'storage' && (
            <div className="space-y-6 max-w-2xl text-xs">
              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-4">
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <h4 className="text-label-slate-800 font-semibold flex items-center gap-1.5">
                      <Database className="w-3.5 h-3.5 text-label-violet-600" />
                      <span>{t('settings.lbl_db_path')}</span>
                    </h4>
                    <button
                      type="button"
                      onClick={() => handleCopy(dbPath, 'db')}
                      title={t('common.copy')}
                      className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-lg bg-panel border border-slate-200/80 text-[11px] font-mono text-label-slate-600 hover:text-label-slate-900 hover:border-slate-300 transition-colors cursor-pointer max-w-[320px]"
                    >
                      <span className="truncate">{dbPath}</span>
                      {copiedDb ? (
                        <Check className="w-3 h-3 text-label-emerald-600 shrink-0" />
                      ) : (
                        <Copy className="w-3 h-3 text-label-slate-400 shrink-0" />
                      )}
                    </button>
                  </div>
                  <p className="text-[11px] text-label-slate-400 mt-1.5">
                    {t('settings.db_desc')}
                  </p>
                </div>

                <div className="grid grid-cols-2 gap-3 pt-1">
                  <div className="p-3 bg-panel rounded-xl border border-slate-200/60 shadow-2xs">
                    <span className="text-[11px] text-label-slate-400 block mb-0.5">{t('settings.total_logged_requests')}</span>
                    <span className="text-base font-bold text-label-slate-800 font-mono">{totalLogs.toLocaleString()}</span>
                  </div>
                  <div className="p-3 bg-panel rounded-xl border border-slate-200/60 shadow-2xs">
                    <span className="text-[11px] text-label-slate-400 block mb-0.5">{t('settings.db_driver')}</span>
                    <span className="text-xs font-bold text-label-emerald-700 font-mono">SQLite 3 (WAL Mode)</span>
                  </div>
                </div>

                <div className="pt-2 border-t border-slate-200/60 flex items-center justify-between gap-3">
                  <div>
                    <span className="font-semibold text-label-slate-800 block text-xs">
                      {t('settings.log_retention_title')}
                    </span>
                    <span className="text-[11px] text-label-slate-400">
                      {t('settings.log_retention_desc')}
                    </span>
                  </div>
                  <select
                    value={logRetentionDays}
                    onChange={(e) => {
                      const next = Number(e.target.value)
                      setLogRetentionDays(next)
                      void saveInstantPatch({ log_retention_days: next })
                    }}
                    className="px-3 py-1.5 rounded-xl border border-slate-200 bg-panel text-xs font-medium text-label-slate-700 shadow-2xs focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-400 cursor-pointer"
                  >
                    <option value={30}>{t('settings.retention_30d')}</option>
                    <option value={90}>{t('settings.retention_90d')}</option>
                    <option value={180}>{t('settings.retention_180d')}</option>
                    <option value={365}>{t('settings.retention_365d')}</option>
                    <option value={0}>{t('settings.retention_forever')}</option>
                  </select>
                </div>

                <div className="pt-2 border-t border-slate-200/60 flex items-center justify-between">
                  <div>
                    <span className="font-semibold text-label-slate-800 block text-xs">{t('settings.maintain_logs')}</span>
                    <span className="text-[11px] text-label-slate-400">
                      {t('settings.maintain_logs_desc')}
                    </span>
                  </div>
                  <button
                    type="button"
                    onClick={handleClearLogs}
                    disabled={cleaningLogs}
                    className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-rose-200 hover:bg-rose-50 text-label-rose-700 font-semibold text-xs transition-all shadow-2xs cursor-pointer active:scale-95"
                  >
                    <Trash2 className="w-3.5 h-3.5 text-label-rose-600" />
                    <span>{cleaningLogs ? t('common.cleaning') : t('settings.btn_clear_logs')}</span>
                  </button>
                </div>
              </div>

              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-4">
                <div>
                  <h4 className="text-label-slate-800 font-semibold flex items-center gap-1.5">
                    <ShieldCheck className="w-4 h-4 text-label-violet-600" />
                    <span>{t('settings.backup_title')}</span>
                  </h4>
                  <p className="text-[11px] text-label-slate-400 mt-1">{t('settings.backup_desc')}</p>
                </div>

                <div className="p-4 bg-panel rounded-xl border border-slate-200/60 shadow-2xs space-y-3.5">
                  <div>
                    <div className="flex items-center gap-1.5 font-semibold text-label-slate-800 text-xs">
                      <Download className="w-3.5 h-3.5 text-label-violet-600" />
                      <span>{t('settings.backup_export_title')}</span>
                    </div>
                    <p className="text-[11px] text-label-slate-400 mt-0.5">{t('settings.backup_export_desc')}</p>
                  </div>

                  <div className="p-3 rounded-xl bg-slate-50/80 border border-slate-200/60 space-y-1.5">
                    <div className="flex items-center justify-between gap-3">
                      <label htmlFor="backupIncludeSecrets" className="font-medium text-label-slate-700 text-xs cursor-pointer select-none">
                        {t('settings.backup_include_secrets')}
                      </label>
                      <label className="relative inline-flex items-center cursor-pointer shrink-0">
                        <input
                          id="backupIncludeSecrets"
                          type="checkbox"
                          checked={includeSecrets}
                          onChange={(e) => {
                            setIncludeSecrets(e.target.checked)
                            setExportBackupError(null)
                          }}
                          className="sr-only peer"
                        />
                        <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                      </label>
                    </div>
                    <p className="text-[11px] text-label-slate-400 flex items-center gap-1">
                      <Lock className="w-3 h-3 text-label-emerald-600 shrink-0" />
                      <span>{t('settings.backup_security_note')}</span>
                    </p>
                  </div>

                  <div>
                    <div className="flex items-center justify-between mb-1.5">
                      <label htmlFor="exportPassphrase" className="text-label-slate-700 font-semibold text-xs">
                        {t('settings.backup_passphrase_label')}
                      </label>
                      <span
                        className={`px-2 py-0.5 rounded-full text-[10px] font-semibold ${
                          includeSecrets
                            ? 'bg-violet-50 text-label-violet-700 border border-violet-200/70'
                            : 'bg-slate-100 text-label-slate-500 border border-slate-200/70'
                        }`}
                      >
                        {includeSecrets
                          ? t('settings.backup_passphrase_required_tag')
                          : t('settings.backup_passphrase_optional_tag')}
                      </span>
                    </div>
                    <div className="relative">
                      <input
                        id="exportPassphrase"
                        type={showExportPassphrase ? 'text' : 'password'}
                        value={exportPassphrase}
                        onChange={(e) => {
                          setExportPassphrase(e.target.value)
                          if (exportBackupError) setExportBackupError(null)
                        }}
                        placeholder={
                          includeSecrets
                            ? t('settings.backup_passphrase_placeholder_req')
                            : t('settings.backup_passphrase_placeholder_opt')
                        }
                        autoComplete="new-password"
                        className="w-full pl-3.5 pr-10 py-2 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
                      />
                      <button
                        type="button"
                        onClick={() => setShowExportPassphrase((prev) => !prev)}
                        className="absolute right-2.5 top-1/2 -translate-y-1/2 p-1 text-label-slate-400 hover:text-label-slate-600 transition-colors cursor-pointer"
                        title={showExportPassphrase ? t('settings.hide_key') : t('settings.show_key')}
                      >
                        {showExportPassphrase ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                      </button>
                    </div>
                  </div>

                  {exportBackupError && (
                    <div className="p-2.5 rounded-xl bg-rose-50 border border-rose-200 text-label-rose-700 text-[11px] flex items-center gap-2">
                      <AlertCircle className="w-3.5 h-3.5 text-label-rose-600 shrink-0" />
                      <span>{exportBackupError}</span>
                    </div>
                  )}

                  <div className="flex justify-end">
                    <button
                      type="button"
                      onClick={handleExportBackup}
                      disabled={exportingBackup}
                      className="inline-flex items-center gap-1.5 px-4 py-1.5 rounded-full bg-violet-600 hover:bg-violet-700 disabled:opacity-60 text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95"
                    >
                      <Download className="w-3.5 h-3.5" />
                      <span>{exportingBackup ? t('settings.backup_exporting') : t('settings.backup_export_btn')}</span>
                    </button>
                  </div>
                </div>

                <div className="p-4 bg-panel rounded-xl border border-slate-200/60 shadow-2xs space-y-3.5">
                  <div>
                    <div className="flex items-center gap-1.5 font-semibold text-label-slate-800 text-xs">
                      <Upload className="w-3.5 h-3.5 text-label-violet-600" />
                      <span>{t('settings.backup_import_title')}</span>
                    </div>
                    <p className="text-[11px] text-label-slate-400 mt-0.5">{t('settings.backup_import_desc')}</p>
                  </div>

                  <div className="flex flex-wrap items-center gap-2.5">
                    <input
                      ref={backupFileInputRef}
                      type="file"
                      accept=".lapwing-backup,.json"
                      onChange={handleBackupFileSelect}
                      className="hidden"
                    />
                    <button
                      type="button"
                      onClick={() => backupFileInputRef.current?.click()}
                      disabled={previewingBackup || importingBackup}
                      className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-full border border-slate-200 hover:border-violet-300 bg-panel hover:bg-violet-50 text-label-slate-700 hover:text-label-violet-700 font-semibold text-xs transition-all shadow-2xs cursor-pointer active:scale-95 disabled:opacity-60"
                    >
                      <Upload className="w-3.5 h-3.5" />
                      <span>{importFileName ? t('settings.backup_change_file') : t('settings.backup_select_file')}</span>
                    </button>

                    {importFileName && (
                      <div className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full bg-slate-100 border border-slate-200/80 text-[11px] font-mono text-label-slate-700 max-w-full">
                        <FileText className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                        <span className="truncate max-w-[220px]">{importFileName}</span>
                        <button
                          type="button"
                          onClick={resetImportState}
                          disabled={previewingBackup || importingBackup}
                          title={t('settings.backup_clear_file')}
                          className="p-0.5 text-label-slate-400 hover:text-label-slate-700 rounded-full cursor-pointer disabled:opacity-50"
                        >
                          <X className="w-3 h-3" />
                        </button>
                      </div>
                    )}
                  </div>

                  {importNeedsPassphrase && importFileContent && (
                    <div className="p-3.5 rounded-xl bg-slate-50/90 border border-slate-200/80 space-y-2.5">
                      <div className="flex items-center gap-1.5 text-[11px] font-medium text-label-slate-700">
                        <Lock className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />
                        <span>{t('settings.backup_encrypted_detected')}</span>
                      </div>
                      <div className="flex flex-col sm:flex-row items-stretch sm:items-center gap-2">
                        <div className="relative flex-1">
                          <input
                            type={showImportPassphrase ? 'text' : 'password'}
                            value={importPassphrase}
                            onChange={(e) => {
                              setImportPassphrase(e.target.value)
                              if (previewData) setPreviewData(null)
                              if (importBackupError) setImportBackupError(null)
                            }}
                            onKeyDown={(e) => {
                              if (e.key === 'Enter') {
                                e.preventDefault()
                                void handleDecryptPreview()
                              }
                            }}
                            placeholder={t('settings.backup_decrypt_passphrase_placeholder')}
                            aria-label={t('settings.backup_decrypt_passphrase_label')}
                            className="w-full pl-3.5 pr-10 py-2 rounded-xl border border-slate-200 bg-panel text-xs text-label-slate-800 font-mono focus:outline-none focus:ring-2 focus:ring-violet-500/20 focus:border-violet-500"
                          />
                          <button
                            type="button"
                            onClick={() => setShowImportPassphrase((prev) => !prev)}
                            className="absolute right-2.5 top-1/2 -translate-y-1/2 p-1 text-label-slate-400 hover:text-label-slate-600 transition-colors cursor-pointer"
                            title={showImportPassphrase ? t('settings.hide_key') : t('settings.show_key')}
                          >
                            {showImportPassphrase ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
                          </button>
                        </div>
                        <button
                          type="button"
                          onClick={handleDecryptPreview}
                          disabled={previewingBackup || !importPassphrase}
                          className="inline-flex items-center justify-center gap-1.5 px-4 py-2 rounded-full bg-slate-900 hover:bg-slate-800 disabled:opacity-50 text-white text-xs font-semibold transition-all cursor-pointer active:scale-95 shrink-0"
                        >
                          <Unlock className="w-3.5 h-3.5" />
                          <span>
                            {previewingBackup ? t('settings.backup_previewing') : t('settings.backup_decrypt_preview_btn')}
                          </span>
                        </button>
                      </div>
                    </div>
                  )}

                  {previewingBackup && !importNeedsPassphrase && (
                    <div className="p-3 rounded-xl bg-slate-50 border border-slate-200/70 text-[11px] text-label-slate-500 flex items-center gap-2">
                      <RefreshCw className="w-3.5 h-3.5 animate-spin text-label-violet-600" />
                      <span>{t('settings.backup_previewing')}</span>
                    </div>
                  )}

                  {importBackupError && (
                    <div className="p-3 rounded-xl bg-rose-50 border border-rose-200 text-label-rose-700 text-[11px] flex items-center gap-2">
                      <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
                      <span>{importBackupError}</span>
                    </div>
                  )}

                  {previewData && previewData.valid && (
                    <div className="space-y-4 pt-1">
                      <div className="p-3.5 rounded-xl bg-slate-50/90 border border-slate-200/80 space-y-3">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-1.5 font-semibold text-label-slate-800 text-xs">
                            <CheckCircle2 className="w-4 h-4 text-label-emerald-600" />
                            <span>{t('settings.backup_preview_title')}</span>
                          </div>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span
                              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-semibold border ${
                                previewData.encrypted
                                  ? 'bg-emerald-50 text-label-emerald-700 border-emerald-200'
                                  : 'bg-slate-100 text-label-slate-600 border-slate-200'
                              }`}
                            >
                              {previewData.encrypted ? <Lock className="w-3 h-3" /> : <Unlock className="w-3 h-3" />}
                              <span>
                                {previewData.encrypted
                                  ? t('settings.backup_badge_encrypted')
                                  : t('settings.backup_badge_unencrypted')}
                              </span>
                            </span>
                            <span
                              className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-semibold border ${
                                previewData.include_secrets
                                  ? 'bg-violet-50 text-label-violet-700 border-violet-200'
                                  : 'bg-amber-50 text-label-amber-700 border-amber-200'
                              }`}
                            >
                              <Key className="w-3 h-3" />
                              <span>
                                {previewData.include_secrets
                                  ? t('settings.backup_badge_with_secrets')
                                  : t('settings.backup_badge_no_secrets')}
                              </span>
                            </span>
                          </div>
                        </div>

                        <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
                          <div className="p-2.5 rounded-lg bg-panel border border-slate-200/60">
                            <span className="text-[10px] text-label-slate-400 block">{t('settings.backup_preview_created_at')}</span>
                            <span className="text-[11px] font-mono font-semibold text-label-slate-700">
                              {formatBackupDate(previewData.created_at)}
                            </span>
                          </div>
                          <div className="p-2.5 rounded-lg bg-panel border border-slate-200/60">
                            <span className="text-[10px] text-label-slate-400 block">{t('settings.backup_preview_providers_count')}</span>
                            <span className="text-[11px] font-mono font-bold text-label-slate-800">{previewData.provider_count}</span>
                          </div>
                          <div className="p-2.5 rounded-lg bg-panel border border-slate-200/60">
                            <span className="text-[10px] text-label-slate-400 block">{t('settings.backup_preview_default_model')}</span>
                            <span className="text-[11px] font-mono font-semibold text-label-violet-700 truncate block">
                              {previewData.default_model || 'auto'}
                            </span>
                          </div>
                        </div>

                        <div className="space-y-1.5">
                          <span className="text-[11px] font-semibold text-label-slate-600 block">
                            {t('settings.backup_preview_providers_list')}
                          </span>
                          {previewData.providers && previewData.providers.length > 0 ? (
                            <div className="flex flex-wrap gap-1.5">
                              {previewData.providers.map((p) => {
                                const isActive = previewData.active_providers?.includes(p.name)
                                return (
                                  <span
                                    key={p.name}
                                    className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-panel border border-slate-200/80 text-[11px] text-label-slate-700 shadow-2xs"
                                  >
                                    {getProviderIcon(p.type || p.name)}
                                    <span className="font-semibold text-label-slate-800">
                                      {formatProviderLabel(p)}
                                    </span>
                                    <span className="text-[10px] font-mono text-label-slate-400">{p.type}</span>
                                    <span className="px-1.5 py-0.2 rounded-full bg-slate-100 text-[10px] text-label-slate-600 font-medium">
                                      {t('settings.backup_models_count', { count: p.models_count })}
                                    </span>
                                    {p.has_secret && (
                                      <span
                                        title={t('settings.backup_badge_has_secret')}
                                        className="text-label-emerald-600 inline-flex items-center"
                                      >
                                        <Key className="w-3 h-3" />
                                      </span>
                                    )}
                                    {isActive && (
                                      <span
                                        title={t('settings.backup_badge_active')}
                                        className="w-1.5 h-1.5 rounded-full bg-emerald-500"
                                      />
                                    )}
                                  </span>
                                )
                              })}
                            </div>
                          ) : (
                            <p className="text-[11px] text-label-slate-400">{t('settings.backup_preview_no_providers')}</p>
                          )}
                        </div>
                      </div>

                      <div className="space-y-2">
                        <span className="text-label-slate-700 font-semibold text-xs block">
                          {t('settings.backup_import_mode_label')}
                        </span>
                        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                          <label
                            className={`p-3 rounded-xl border cursor-pointer transition-all flex items-start gap-2.5 ${
                              importMode === 'merge'
                                ? 'bg-violet-50/70 border-violet-300 ring-1 ring-violet-500/20'
                                : 'bg-panel border-slate-200 hover:bg-slate-50'
                            }`}
                          >
                            <input
                              type="radio"
                              name="backupImportMode"
                              value="merge"
                              checked={importMode === 'merge'}
                              onChange={() => setImportMode('merge')}
                              className="mt-0.5 text-label-violet-600 focus:ring-violet-500"
                            />
                            <div>
                              <span className="font-semibold text-label-slate-800 block text-xs">
                                {t('settings.backup_mode_merge_title')}
                              </span>
                              <span className="text-[11px] text-label-slate-500 leading-snug block mt-0.5">
                                {t('settings.backup_mode_merge_desc')}
                              </span>
                            </div>
                          </label>

                          <label
                            className={`p-3 rounded-xl border cursor-pointer transition-all flex items-start gap-2.5 ${
                              importMode === 'replace'
                                ? 'bg-rose-50/60 border-rose-300 ring-1 ring-rose-500/20'
                                : 'bg-panel border-slate-200 hover:bg-slate-50'
                            }`}
                          >
                            <input
                              type="radio"
                              name="backupImportMode"
                              value="replace"
                              checked={importMode === 'replace'}
                              onChange={() => setImportMode('replace')}
                              className="mt-0.5 text-label-rose-600 focus:ring-rose-500"
                            />
                            <div>
                              <span className="font-semibold text-label-slate-800 block text-xs">
                                {t('settings.backup_mode_replace_title')}
                              </span>
                              <span className="text-[11px] text-label-slate-500 leading-snug block mt-0.5">
                                {t('settings.backup_mode_replace_desc')}
                              </span>
                            </div>
                          </label>
                        </div>
                      </div>

                      <div className="p-3 rounded-xl bg-slate-50/80 border border-slate-200/60 space-y-1">
                        <label htmlFor="applyDeviceSettings" className="flex items-center gap-2 cursor-pointer select-none">
                          <input
                            id="applyDeviceSettings"
                            type="checkbox"
                            checked={applyDeviceSettings}
                            onChange={(e) => setApplyDeviceSettings(e.target.checked)}
                            className="rounded text-label-violet-600 focus:ring-violet-500 w-3.5 h-3.5"
                          />
                          <span className="font-medium text-label-slate-700 text-xs">
                            {t('settings.backup_apply_device_settings')}
                          </span>
                        </label>
                        <p className="text-[11px] text-label-slate-400 pl-5">{t('settings.backup_apply_device_settings_hint')}</p>
                      </div>

                      <div className="flex justify-end">
                        <button
                          type="button"
                          onClick={handleImportSubmit}
                          disabled={importingBackup}
                          className={`inline-flex items-center gap-1.5 px-4 py-1.5 rounded-full text-white text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-60 ${
                            importMode === 'replace'
                              ? 'bg-rose-600 hover:bg-rose-700'
                              : 'bg-violet-600 hover:bg-violet-700'
                          }`}
                        >
                          <Upload className="w-3.5 h-3.5" />
                          <span>
                            {importingBackup ? t('settings.backup_importing') : t('settings.backup_import_confirm_btn')}
                          </span>
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            </div>
          )}

          {activeSection === 'general' && (
            <div className="space-y-5 max-w-2xl text-xs">
              <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80 space-y-4">
                <div className="flex items-center justify-between pb-3 border-b border-slate-200/60">
                  <div>
                    <span className="font-semibold text-label-slate-800 block text-xs flex items-center gap-1.5">
                      <Globe className="w-3.5 h-3.5 text-label-violet-600" />
                      <span>{t('settings.lbl_language')}</span>
                    </span>
                    <span className="text-[11px] text-label-slate-400">
                      {t('settings.language_desc')}
                    </span>
                  </div>
                  <div className="flex items-center gap-1 bg-panel p-1 rounded-xl border border-slate-200/80 shadow-2xs">
                    <button
                      type="button"
                      onClick={() => handleChangeLanguage('en')}
                      className={`px-3 py-1 rounded-lg text-xs font-semibold transition-all cursor-pointer ${
                        i18n.language.startsWith('en')
                          ? 'bg-violet-600 text-white shadow-2xs'
                          : 'text-label-slate-600 hover:text-label-slate-900'
                      }`}
                    >
                      English
                    </button>
                    <button
                      type="button"
                      onClick={() => handleChangeLanguage('zh')}
                      className={`px-3 py-1 rounded-lg text-xs font-semibold transition-all cursor-pointer ${
                        i18n.language.startsWith('zh')
                          ? 'bg-violet-600 text-white shadow-2xs'
                          : 'text-label-slate-600 hover:text-label-slate-900'
                      }`}
                    >
                      {t('settings.lang_zh')}
                    </button>
                  </div>
                </div>

                <div className="flex items-center justify-between pb-3 border-b border-slate-200/60">
                  <div>
                    <span className="font-semibold text-label-slate-800 block text-xs">{t('settings.lbl_autostart')}</span>
                    <span className="text-[11px] text-label-slate-400">
                      {t('settings.autostart_desc')}
                    </span>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input
                      type="checkbox"
                      checked={launchAtLogin}
                      onChange={(e) => {
                        const next = e.target.checked
                        setLaunchAtLogin(next)
                        void saveInstantPatch({ launch_at_login: next })
                      }}
                      className="sr-only peer"
                    />
                    <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                  </label>
                </div>

                <div className="flex items-center justify-between pb-3 border-b border-slate-200/60">
                  <div>
                    <span className="font-semibold text-label-slate-800 block text-xs">
                      {t('settings.lbl_minimize_tray')}
                    </span>
                    <span className="text-[11px] text-label-slate-400">
                      {t('settings.minimize_tray_desc')}
                    </span>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input
                      type="checkbox"
                      checked={minimizeToTray}
                      onChange={(e) => {
                        const next = e.target.checked
                        setMinimizeToTray(next)
                        void saveInstantPatch({ minimize_to_tray: next })
                      }}
                      className="sr-only peer"
                    />
                    <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                  </label>
                </div>

                <div className="flex items-center justify-between">
                  <div>
                    <span className="font-semibold text-label-slate-800 block text-xs">
                      {t('settings.lbl_verbose_log')}
                    </span>
                    <span className="text-[11px] text-label-slate-400">
                      {t('settings.verbose_log_desc')}
                    </span>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input
                      type="checkbox"
                      checked={verboseLogging}
                      onChange={(e) => {
                        const next = e.target.checked
                        setVerboseLogging(next)
                        void saveInstantPatch({ verbose_logging: next })
                      }}
                      className="sr-only peer"
                    />
                    <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600"></div>
                  </label>
                </div>
              </div>

              <TelemetrySettingsCard
                enabled={telemetryEnabled}
                onToggle={async (next) => {
                  const prev = telemetryEnabled
                  setTelemetryEnabled(next)
                  const outcome = await saveInstantPatch({ telemetry_enabled: next })
                  if (outcome === 'failed') {
                    setTelemetryEnabled(prev)
                  }
                }}
              />
            </div>
          )}

          {activeSection === 'about' && (
            <div className="space-y-3.5 max-w-3xl text-xs">
              <div className="p-3.5 bg-slate-50/80 rounded-2xl border border-slate-200/80 flex items-center justify-between gap-3 flex-wrap sm:flex-nowrap">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <img
                    src="/icon.png"
                    alt="Lapwing"
                    className="w-10 h-10 rounded-xl shadow-md shadow-violet-500/20 shrink-0 object-cover"
                  />
                  <div className="min-w-0">
                    <div className="flex items-center gap-2 flex-wrap">
                      <h4 className="text-sm font-bold text-label-slate-900 tracking-tight">Lapwing</h4>
                      <span className="px-2 py-0.5 rounded-full bg-violet-50 border border-violet-200/80 text-label-violet-700 font-mono text-[11px] font-semibold">
                        {formattedVersion}
                      </span>
                    </div>
                    <p className="text-[11px] text-label-slate-500 mt-0.5 truncate" title={t('settings.about_desc')}>
                      {t('settings.about_desc')}
                    </p>
                  </div>
                </div>

                {runtimeInfo.pending_restart ? (
                  <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-amber-50 border border-amber-200/80 text-label-amber-700 font-medium text-[11px] shrink-0 whitespace-nowrap">
                    <span className="w-1.5 h-1.5 rounded-full bg-amber-500" />
                    <span>{t('settings.runtime_pending_restart')}</span>
                  </span>
                ) : runtimeInfo.paused ? (
                  <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-amber-50 border border-amber-200/80 text-label-amber-700 font-medium text-[11px] shrink-0 whitespace-nowrap">
                    <span className="w-1.5 h-1.5 rounded-full bg-amber-500" />
                    <span>{t('nav.paused')}</span>
                  </span>
                ) : (
                  <span className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-emerald-50 border border-emerald-200/80 text-label-emerald-700 font-medium text-[11px] shrink-0 whitespace-nowrap">
                    <span className="w-1.5 h-1.5 rounded-full bg-emerald-500" />
                    <span>{t('settings.runtime_online')}</span>
                  </span>
                )}
              </div>

              <div className="grid grid-cols-2 sm:grid-cols-3 gap-2.5">
                <div className="px-3 py-2 bg-slate-50/70 rounded-xl border border-slate-200/70 min-w-0">
                  <span className="text-[11px] text-label-slate-400 block">{t('settings.about_version')}</span>
                  <span className="font-mono font-semibold text-label-slate-800 block truncate" title={formattedVersion}>
                    {formattedVersion}
                  </span>
                </div>
                <div className="px-3 py-2 bg-slate-50/70 rounded-xl border border-slate-200/70 min-w-0">
                  <span className="text-[11px] text-label-slate-400 block">{t('settings.about_platform')}</span>
                  <span className="font-mono font-semibold text-label-slate-800 block truncate" title={platformLabel}>
                    {platformLabel}
                  </span>
                </div>
                {runtimeInfo.commit && (
                  <div className="px-3 py-2 bg-slate-50/70 rounded-xl border border-slate-200/70 min-w-0">
                    <span className="text-[11px] text-label-slate-400 block">{t('settings.about_commit')}</span>
                    <span className="font-mono font-semibold text-label-slate-800 block truncate" title={runtimeInfo.commit}>
                      {runtimeInfo.commit}
                    </span>
                  </div>
                )}
                {runtimeInfo.go_version && (
                  <div className="px-3 py-2 bg-slate-50/70 rounded-xl border border-slate-200/70 min-w-0">
                    <span className="text-[11px] text-label-slate-400 block">{t('settings.about_runtime')}</span>
                    <span className="font-mono font-semibold text-label-slate-800 block truncate" title={runtimeInfo.go_version}>
                      {runtimeInfo.go_version}
                    </span>
                  </div>
                )}
                {runtimeInfo.build_time && (
                  <div className="px-3 py-2 bg-slate-50/70 rounded-xl border border-slate-200/70 min-w-0">
                    <span className="text-[11px] text-label-slate-400 block">{t('settings.about_build_time')}</span>
                    <span className="font-mono font-semibold text-label-slate-800 block truncate" title={runtimeInfo.build_time}>
                      {runtimeInfo.build_time}
                    </span>
                  </div>
                )}
                <div className="px-3 py-2 bg-slate-50/70 rounded-xl border border-slate-200/70 min-w-0">
                  <span className="text-[11px] text-label-slate-400 block">{t('settings.about_endpoint')}</span>
                  <span className="font-mono font-semibold text-label-slate-800 block truncate" title={gatewayUrl}>
                    {gatewayUrl}
                  </span>
                </div>
              </div>

              {localUpdateInfo && (
                <div
                  className={`p-3.5 rounded-2xl border space-y-2 ${
                    localUpdateInfo.status === 'update_available'
                      ? 'bg-violet-50/70 border-violet-200/90'
                      : localUpdateInfo.status === 'up_to_date'
                      ? 'bg-emerald-50/60 border-emerald-200/80'
                      : localUpdateInfo.status === 'error'
                      ? 'bg-rose-50/60 border-rose-200/80'
                      : 'bg-slate-50/80 border-slate-200/80'
                  }`}
                >
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2 min-w-0">
                      {localUpdateInfo.status === 'update_available' ? (
                        <Sparkles className="w-4 h-4 text-label-violet-600 shrink-0" />
                      ) : localUpdateInfo.status === 'up_to_date' ? (
                        <CheckCircle2 className="w-4 h-4 text-label-emerald-600 shrink-0" />
                      ) : localUpdateInfo.status === 'error' ? (
                        <AlertCircle className="w-4 h-4 text-label-rose-600 shrink-0" />
                      ) : (
                        <Info className="w-4 h-4 text-label-slate-500 shrink-0" />
                      )}
                      <span className="font-semibold text-label-slate-900">
                        {localUpdateInfo.status === 'update_available'
                          ? t('settings.about_update_available_title', {
                              version: `v${(localUpdateInfo.latest_version || '').replace(/^v/, '')}`,
                            })
                          : localUpdateInfo.status === 'up_to_date'
                          ? t('settings.about_up_to_date')
                          : localUpdateInfo.status === 'no_releases'
                          ? t('settings.about_no_releases')
                          : t('settings.about_update_failed')}
                      </span>
                    </div>
                    {localUpdateInfo.status === 'error' && (
                      <button
                        type="button"
                        onClick={() =>
                          void api.openExternal(
                            localUpdateInfo.release_url || 'https://github.com/open-free-llm-api/lapwing/releases'
                          )
                        }
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-rose-200 bg-white/80 hover:bg-white text-label-rose-700 text-xs font-medium transition-colors cursor-pointer"
                      >
                        <span>{t('settings.about_view_releases')}</span>
                        <ExternalLink className="w-3 h-3" />
                      </button>
                    )}
                    {localUpdateInfo.status === 'update_available' && (localUpdateInfo.download_url || localUpdateInfo.release_url) && (
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          onClick={() =>
                            void api.openExternal(localUpdateInfo.download_url || localUpdateInfo.release_url!)
                          }
                          className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg bg-violet-600 hover:bg-violet-700 text-white text-xs font-semibold shadow-xs transition-colors cursor-pointer"
                        >
                          <Download className="w-3.5 h-3.5" />
                          <span>{t('settings.about_download_update')}</span>
                        </button>
                        {localUpdateInfo.release_url && localUpdateInfo.download_url !== localUpdateInfo.release_url && (
                          <button
                            type="button"
                            onClick={() => void api.openExternal(localUpdateInfo.release_url!)}
                            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-violet-200 bg-white/80 hover:bg-white text-label-violet-700 text-xs font-medium transition-colors cursor-pointer"
                          >
                            <span>{t('settings.about_release_notes')}</span>
                            <ExternalLink className="w-3 h-3" />
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                  {(localUpdateInfo.status === 'update_available' || showRecentUpdates) && localUpdateInfo.release_notes && (
                    <div className="notes-scroll bg-white/70 border border-slate-200/70 rounded-xl px-3 py-2 max-h-96 overflow-y-auto">
                      <MarkdownNotes source={localUpdateInfo.release_notes} />
                    </div>
                  )}
                  {localUpdateInfo.status === 'error' && localUpdateInfo.error && (
                    <p className="text-[11px] text-label-rose-600 font-mono break-all">{localUpdateInfo.error}</p>
                  )}
                </div>
              )}

              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  disabled={checkingUpdate}
                  onClick={() => void handleCheckForUpdates(true)}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl bg-violet-600 hover:bg-violet-700 disabled:opacity-60 text-white text-xs font-semibold shadow-xs transition-colors cursor-pointer"
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${checkingUpdate ? 'animate-spin' : ''}`} />
                  <span>{checkingUpdate ? t('settings.about_checking_update') : t('settings.about_check_update')}</span>
                </button>
                <button
                  type="button"
                  onClick={() =>
                    void api.openExternal(
                      localUpdateInfo?.release_url || 'https://github.com/open-free-llm-api/lapwing/releases'
                    )
                  }
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-semibold text-label-slate-700 transition-colors cursor-pointer"
                >
                  <ExternalLink className="w-3.5 h-3.5 text-label-slate-500" />
                  <span>{t('settings.about_release_notes')}</span>
                </button>
                <button
                  type="button"
                  disabled={checkingUpdate}
                  onClick={() => void handleToggleRecentUpdates()}
                  className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border text-xs font-semibold transition-colors cursor-pointer disabled:opacity-60 ${
                    showRecentUpdates && localUpdateInfo?.release_notes
                      ? 'border-violet-200 bg-violet-50 text-label-violet-700'
                      : 'border-slate-200 bg-panel hover:bg-slate-50 text-label-slate-700'
                  }`}
                >
                  <Sparkles className="w-3.5 h-3.5 text-label-violet-500" />
                  <span>{t('settings.about_recent_updates')}</span>
                </button>
                <button
                  type="button"
                  onClick={() => void handleCopyAboutInfo()}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-semibold text-label-slate-700 transition-colors cursor-pointer"
                >
                  {copiedAbout ? (
                    <>
                      <Check className="w-3.5 h-3.5 text-label-emerald-600" />
                      <span className="text-label-emerald-600">{t('common.copied')}</span>
                    </>
                  ) : (
                    <>
                      <Copy className="w-3.5 h-3.5 text-label-slate-500" />
                      <span>{t('settings.about_copy_info')}</span>
                    </>
                  )}
                </button>
                <button
                  type="button"
                  onClick={() => void api.openExternal('https://freellm.net/?utm_source=lapwing&utm_campaign=about')}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-semibold text-label-slate-700 transition-colors cursor-pointer"
                >
                  <Globe className="w-3.5 h-3.5 text-label-slate-500" />
                  <span>{t('settings.about_website')}</span>
                </button>
              </div>

              {!starBannerDismissed && (
                <div className="flex items-center justify-between gap-3 rounded-2xl border border-amber-200/80 bg-amber-50/75 px-3.5 py-2.5 flex-wrap sm:flex-nowrap">
                  <div className="flex items-center gap-2 min-w-0 flex-1">
                    <Star className="w-4 h-4 text-amber-500 fill-amber-400 shrink-0" />
                    <p className="text-xs font-medium text-label-slate-700 leading-snug">
                      {t('settings.about_star_prompt')}
                    </p>
                  </div>
                  <div className="flex items-center gap-1.5 shrink-0">
                    <button
                      type="button"
                      onClick={() => void api.openExternal('https://github.com/open-free-llm-api/lapwing')}
                      className="inline-flex items-center gap-1.5 px-3 py-1 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-semibold text-label-slate-800 shadow-2xs transition-colors cursor-pointer whitespace-nowrap"
                    >
                      <Star className="w-3.5 h-3.5 text-amber-500" />
                      <span>{t('settings.about_star_cta')}</span>
                      <ExternalLink className="w-3 h-3 text-label-slate-400" />
                    </button>
                    <button
                      type="button"
                      aria-label={t('settings.about_star_dismiss')}
                      onClick={() => {
                        setStarBannerDismissed(true)
                        try {
                          localStorage.setItem('lapwing_about_star_dismissed', '1')
                        } catch {
                          // ignore storage errors
                        }
                      }}
                      className="p-1 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-amber-100/70 transition-colors cursor-pointer"
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      </div>

      <ConfirmModal
        isOpen={replaceConfirmOpen}
        onClose={() => setReplaceConfirmOpen(false)}
        onConfirm={executeBackupImport}
        loading={importingBackup}
        variant="danger"
        icon={
          <div className="w-9 h-9 rounded-xl bg-rose-50 border border-rose-200/80 flex items-center justify-center">
            <Upload className="w-4 h-4 text-label-rose-600" />
          </div>
        }
        confirmIcon={<Upload className="w-3.5 h-3.5" />}
        title={t('settings.backup_confirm_replace_title')}
        description={t('settings.backup_confirm_replace_desc', { count: previewData?.provider_count ?? 0 })}
        confirmText={importingBackup ? t('settings.backup_importing') : t('settings.backup_confirm_replace_btn')}
      />

      <ConfirmModal
        isOpen={clearLogsConfirmOpen}
        onClose={() => setClearLogsConfirmOpen(false)}
        onConfirm={confirmClearLogs}
        loading={cleaningLogs}
        variant="danger"
        icon={
          <div className="w-9 h-9 rounded-xl bg-rose-50 border border-rose-200/80 flex items-center justify-center">
            <Trash2 className="w-4 h-4 text-label-rose-600" />
          </div>
        }
        confirmIcon={<Trash2 className="w-3.5 h-3.5" />}
        title={t('settings.confirm_clear_logs_title')}
        description={t('settings.confirm_clear_logs')}
        confirmText={cleaningLogs ? t('common.cleaning') : t('settings.btn_clear_logs')}
      />

      <ConfirmModal
        isOpen={Boolean(errorDialogMsg)}
        onClose={() => setErrorDialogMsg(null)}
        hideCancel
        variant="danger"
        icon={
          <div className="w-9 h-9 rounded-xl bg-rose-50 border border-rose-200/80 flex items-center justify-center">
            <AlertCircle className="w-5 h-5 text-label-rose-600" />
          </div>
        }
        title={t('common.error')}
        description={errorDialogMsg || ''}
        confirmText={t('common.close')}
      />
    </div>
  )
}
