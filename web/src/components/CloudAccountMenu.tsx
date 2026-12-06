import React, { useEffect, useRef, useState } from 'react'
import { Cloud, KeyRound, RefreshCw, LogOut, Settings, ChevronUp, Loader2, HelpCircle } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { api, CloudSession } from '../api'

interface Props {
  session?: CloudSession | null
  collapsed: boolean
  onChanged: () => Promise<void>
  onOpenAccountSettings: () => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

function formatShortDate(version?: string): string {
  if (!version) return ''
  const m = version.match(/^(\d{4}-\d{2}-\d{2})/)
  return m ? m[1] : version
}

export const CloudAccountMenu: React.FC<Props> = ({
  session,
  collapsed,
  onChanged,
  onOpenAccountSettings,
  onOpenCloudImport,
  onNotify,
}) => {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const container = useRef<HTMLDivElement>(null)
  const msg = (key: string) => t(`cloud.panel_${key}`)

  const loggedIn = !!session?.logged_in
  const shortDate = formatShortDate(session?.catalog_version)

  useEffect(() => {
    if (!open) return
    const onPointerDown = (e: PointerEvent) => {
      if (!container.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false)
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
    }
  }, [open])

  const handleOpenImport = (mode: 'vault' | 'catalog') => {
    setOpen(false)
    if (onOpenCloudImport) {
      onOpenCloudImport(mode)
    } else {
      onOpenAccountSettings()
    }
  }

  const handleUnauthenticatedClick = () => {
    if (onOpenCloudImport) {
      onOpenCloudImport('catalog')
    } else {
      onOpenAccountSettings()
    }
  }

  const handleLogout = async () => {
    if (busy) return
    setOpen(false)
    setBusy(true)
    try {
      await api.cloudLogout()
      await onChanged()
      onNotify?.(msg('signed_out'), 'info')
    } catch (e: any) {
      onNotify?.(e?.message || msg('failed'), 'error')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div ref={container} className="relative">
      {!loggedIn ? (
        collapsed ? (
          <button
            type="button"
            onClick={handleUnauthenticatedClick}
            title={msg('connect')}
            className="w-full rounded-xl border border-slate-200/80 bg-slate-50/70 hover:bg-violet-50/60 hover:border-violet-200 text-label-slate-600 p-2 flex justify-center transition-all cursor-pointer"
          >
            <Cloud className="w-4 h-4 shrink-0 text-label-slate-500" />
          </button>
        ) : (
          <div
            role="button"
            tabIndex={0}
            onClick={handleUnauthenticatedClick}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault()
                handleUnauthenticatedClick()
              }
            }}
            className="w-full rounded-xl border border-slate-200/80 bg-slate-50/70 hover:bg-violet-50/60 hover:border-violet-200 text-label-slate-600 px-3 py-2.5 text-left transition-all cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-violet-500/30"
          >
            <div className="flex items-center gap-2 min-w-0">
              <Cloud className="w-4 h-4 shrink-0 text-label-slate-500" />
              <span className="truncate text-xs font-semibold text-label-slate-700">
                {msg('connect')}
              </span>
              <button
                type="button"
                title={t('cloud.sidebar_about')}
                aria-label={t('cloud.sidebar_about')}
                onClick={(e) => {
                  e.stopPropagation()
                  void api.openExternal('https://freellm.net/about?utm_source=lapwing&utm_campaign=sidebar_about#lapwing')
                }}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.stopPropagation()
                  }
                }}
                className="ml-auto shrink-0 p-0.5 rounded-md text-label-slate-400 hover:text-label-violet-600 hover:bg-slate-200/60 transition-colors cursor-pointer"
              >
                <HelpCircle className="w-3.5 h-3.5" />
              </button>
            </div>
            <p className="mt-1 text-[10px] leading-snug text-label-slate-400 truncate">
              {t('cloud.sidebar_hint')}
            </p>
          </div>
        )
      ) : (
        <button
          type="button"
          disabled={busy}
          aria-expanded={open}
          onClick={() => {
            if (!busy) setOpen((prev) => !prev)
          }}
          title={collapsed ? session?.email || 'FreeLLM' : undefined}
          className={`w-full rounded-xl border border-slate-200/80 bg-slate-50/90 hover:bg-slate-100/90 text-label-slate-700 transition-all cursor-pointer disabled:opacity-60 ${
            collapsed ? 'p-2 flex justify-center' : 'px-3 py-2.5 text-left'
          }`}
        >
          <div className={`flex items-center gap-2 min-w-0 ${collapsed ? 'justify-center' : ''}`}>
            {busy ? (
              <Loader2 className="w-4 h-4 shrink-0 animate-spin text-label-violet-600" />
            ) : (
              <Cloud className={`w-4 h-4 shrink-0 ${session?.is_pro ? 'text-label-violet-600' : 'text-label-slate-500'}`} />
            )}
            {!collapsed && (
              <>
                <span className="truncate text-xs font-semibold text-label-slate-700">
                  FreeLLM
                </span>
                <span
                  className={`ml-auto shrink-0 text-[10px] font-semibold px-1.5 py-0.5 rounded-md leading-none ${
                    session?.is_pro
                      ? 'bg-violet-100 text-label-violet-700'
                      : 'bg-slate-200/80 text-label-slate-600'
                  }`}
                >
                  {session?.is_pro ? 'Plus' : msg('free')}
                </span>
                <ChevronUp
                  className={`w-3.5 h-3.5 shrink-0 text-label-slate-400 transition-transform duration-150 ${
                    open ? '' : 'rotate-180'
                  }`}
                />
              </>
            )}
          </div>
          {!collapsed && (
            <p className="mt-1 text-[10px] leading-snug text-label-slate-400 truncate">
              {shortDate ? `${t('cloud.directory_short')} ${shortDate}` : session?.email || session?.name}
            </p>
          )}
        </button>
      )}

      {/* Compact, strictly sidebar-aligned 3-item menu */}
      {open && loggedIn && (
        <div
          role="menu"
          className={`absolute z-50 rounded-xl border border-slate-200 bg-panel shadow-lg py-1.5 animate-in fade-in duration-100 ${
            collapsed
              ? 'left-full ml-2 bottom-0 w-48'
              : 'bottom-full mb-2 left-0 right-0'
          }`}
        >
          <div className="px-3 py-1.5 border-b border-slate-100">
            <p className="text-[11px] font-medium text-label-slate-500 truncate">
              {session?.email || session?.name || 'FreeLLM'}
            </p>
          </div>
          <div className="py-1">
            <button
              type="button"
              role="menuitem"
              title={t('cloud.import_vault_desc')}
              onClick={() => handleOpenImport('vault')}
              className="w-full flex items-center gap-2 px-3 py-2 text-xs font-medium text-label-slate-700 hover:bg-violet-50 hover:text-label-violet-700 transition-colors cursor-pointer"
            >
              <KeyRound className="w-3.5 h-3.5 text-label-violet-500 shrink-0" />
              <span className="truncate">{t('cloud.panel_vault')}</span>
            </button>
            <button
              type="button"
              role="menuitem"
              title={t('cloud.import_catalog_desc')}
              onClick={() => handleOpenImport('catalog')}
              className="w-full flex items-center gap-2 px-3 py-2 text-xs font-medium text-label-slate-700 hover:bg-violet-50 hover:text-label-violet-700 transition-colors cursor-pointer"
            >
              <RefreshCw className="w-3.5 h-3.5 text-label-sky-500 shrink-0" />
              <span className="truncate">{t('cloud.panel_update')}</span>
            </button>
            <button
              type="button"
              role="menuitem"
              onClick={() => {
                setOpen(false)
                onOpenAccountSettings()
              }}
              className="w-full flex items-center gap-2 px-3 py-2 text-xs font-medium text-label-slate-700 hover:bg-slate-50 transition-colors cursor-pointer"
            >
              <Settings className="w-3.5 h-3.5 text-label-slate-400 shrink-0" />
              <span className="truncate">{t('cloud.menu_account_settings')}</span>
            </button>
          </div>
          <div className="pt-1 border-t border-slate-100">
            <button
              type="button"
              role="menuitem"
              onClick={() => void handleLogout()}
              className="w-full flex items-center gap-2 px-3 py-2 text-xs font-medium text-label-slate-600 hover:bg-rose-50 hover:text-label-rose-600 transition-colors cursor-pointer"
            >
              <LogOut className="w-3.5 h-3.5 shrink-0" />
              <span className="truncate">{msg('logout')}</span>
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
