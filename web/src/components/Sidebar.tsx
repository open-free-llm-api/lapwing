import React, { useState } from 'react'
import {
  LayoutDashboard,
  Layers,
  Box,
  GitBranch,
  Terminal,
  FileText,
  PlayCircle,
  Settings,
  PanelLeftClose,
  PanelLeftOpen,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { CloudSession } from '../api'
import { CloudAccountMenu } from './CloudAccountMenu'

export type TabType = 'overview' | 'providers' | 'models' | 'routes' | 'agents' | 'logs' | 'playground' | 'settings'

interface SidebarProps {
  currentTab: TabType
  onSelectTab: (tab: TabType) => void
  status?: 'online' | 'degraded' | 'offline'
  paused?: boolean
  version?: string
  updateAvailable?: boolean
  latestVersion?: string
  cloudSession?: CloudSession | null
  onCloudChanged: () => Promise<void>
  onOpenAccountSettings: () => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  onOpenAbout?: () => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

const SIDEBAR_COLLAPSED_KEY = 'sidebar_collapsed'

export const Sidebar: React.FC<SidebarProps> = ({
  currentTab,
  onSelectTab,
  paused = false,
  version,
  updateAvailable = false,
  latestVersion,
  cloudSession,
  onCloudChanged,
  onOpenAccountSettings,
  onOpenCloudImport,
  onOpenAbout,
  onNotify,
}) => {
  const { t } = useTranslation()
  const versionLabel = version ? `v${version.replace(/^v/, '')}` : ''
  const [collapsed, setCollapsed] = useState<boolean>(() => {
    try {
      return localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === '1'
    } catch {
      return false
    }
  })

  const toggleCollapsed = () => {
    setCollapsed((prev) => {
      const next = !prev
      try {
        localStorage.setItem(SIDEBAR_COLLAPSED_KEY, next ? '1' : '0')
      } catch {
        // ignore storage errors
      }
      return next
    })
  }

  const menuItems: { id: TabType; labelKey: string; shortKey: string; icon: React.ElementType }[] = [
    { id: 'overview', labelKey: 'nav.overview', shortKey: 'nav.short_overview', icon: LayoutDashboard },
    { id: 'providers', labelKey: 'nav.providers', shortKey: 'nav.short_providers', icon: Layers },
    { id: 'models', labelKey: 'nav.models', shortKey: 'nav.short_models', icon: Box },
    { id: 'routes', labelKey: 'nav.routes', shortKey: 'nav.short_routes', icon: GitBranch },
    { id: 'agents', labelKey: 'nav.agents', shortKey: 'nav.short_agents', icon: Terminal },
    { id: 'logs', labelKey: 'nav.logs', shortKey: 'nav.short_logs', icon: FileText },
    { id: 'playground', labelKey: 'nav.playground', shortKey: 'nav.short_playground', icon: PlayCircle },
    { id: 'settings', labelKey: 'nav.settings', shortKey: 'nav.short_settings', icon: Settings },
  ]

  return (
    <aside
      className={`${
        collapsed ? 'w-[76px]' : 'w-56 xl:w-64'
      } bg-panel border-r border-slate-200/80 flex flex-col h-screen select-none shrink-0 sticky top-0 relative z-30 transition-all duration-200`}
    >
      {collapsed ? (
        <div className="pt-4 pb-2.5 flex flex-col items-center gap-2 border-b border-slate-100/80">
          <button
            type="button"
            onClick={onOpenAbout}
            className="relative cursor-pointer"
            title={
              updateAvailable && latestVersion
                ? `Lapwing ${versionLabel} · ${t('settings.about_update_available_short', { version: latestVersion })}`
                : `Lapwing${versionLabel ? ` ${versionLabel}` : ''} · ${paused ? t('nav.paused') : t('nav.running')}`
            }
          >
            <img
              src="/icon.png"
              alt="Lapwing"
              className="w-9 h-9 rounded-xl shadow-md shadow-violet-500/25 shrink-0 object-cover"
            />
            {updateAvailable && (
              <span
                className="absolute -top-0.5 -right-0.5 w-2.5 h-2.5 rounded-full bg-rose-500 ring-2 ring-white"
                aria-label={t('settings.about_update_available_short', { version: latestVersion || '' })}
              />
            )}
            <span
              className={`absolute -bottom-0.5 -right-0.5 w-2.5 h-2.5 rounded-full ring-2 ring-white ${
                paused ? 'bg-amber-500' : 'bg-emerald-500'
              }`}
            />
          </button>
          <button
            type="button"
            onClick={toggleCollapsed}
            title={t('nav.expand_sidebar')}
            aria-label={t('nav.expand_sidebar')}
            className="p-1 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
          >
            <PanelLeftOpen className="w-3.5 h-3.5" />
          </button>
        </div>
      ) : (
        <div className="px-4 xl:px-5 pt-5 pb-3 flex items-center justify-between gap-2">
          <div className="flex items-center gap-3 min-w-0">
            <img
              src="/icon.png"
              alt="Lapwing"
              className="w-9 h-9 rounded-xl shadow-md shadow-violet-500/25 shrink-0 object-cover"
            />
            <div className="min-w-0">
              <div className="flex items-center gap-1.5 min-w-0">
                <h1 className="font-bold text-label-slate-900 text-sm tracking-tight leading-tight shrink-0">
                  Lapwing
                </h1>
                {versionLabel && (
                  <button
                    type="button"
                    onClick={onOpenAbout}
                    title={
                      updateAvailable && latestVersion
                        ? t('settings.about_update_available_short', { version: latestVersion })
                        : t('settings.sec_about')
                    }
                    className={`relative inline-flex items-center gap-1 text-[10px] font-mono font-medium px-1.5 py-0.5 rounded-md border leading-none transition-colors min-w-0 max-w-full cursor-pointer ${
                      updateAvailable
                        ? 'bg-violet-50 hover:bg-violet-100 text-label-violet-700 border-violet-200/90'
                        : 'bg-slate-100/90 hover:bg-violet-50 text-label-slate-500 hover:text-label-violet-700 border-slate-200/70 hover:border-violet-200'
                    }`}
                  >
                    <span className="truncate">{versionLabel}</span>
                    {updateAvailable && (
                      <span className="w-1.5 h-1.5 rounded-full bg-rose-500 shrink-0" />
                    )}
                  </button>
                )}
              </div>
              <p className="flex items-center gap-1.5 text-[11px] text-label-slate-400 font-medium leading-tight mt-0.5">
                <span
                  className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                    paused ? 'bg-amber-500' : 'bg-emerald-500'
                  }`}
                  title={paused ? t('nav.paused') : t('nav.running')}
                />
                <span className="truncate">{t('nav.title_sub')}</span>
              </p>
            </div>
          </div>

          <button
            type="button"
            onClick={toggleCollapsed}
            title={t('nav.collapse_sidebar')}
            aria-label={t('nav.collapse_sidebar')}
            className="p-1.5 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors shrink-0 cursor-pointer"
          >
            <PanelLeftClose className="w-4 h-4" />
          </button>
        </div>
      )}

      <nav className={`flex-1 ${collapsed ? 'px-2' : 'px-3'} py-2 space-y-1 overflow-y-auto`}>
        {menuItems.map((item) => {
          const Icon = item.icon
          const isActive = currentTab === item.id
          const fullLabel = t(item.labelKey)
          const shortLabel = t(item.shortKey)

          return (
            <button
              key={item.id}
              aria-current={isActive ? 'page' : undefined}
              onClick={() => onSelectTab(item.id)}
              title={collapsed ? fullLabel : undefined}
              className={`w-full flex transition-all duration-150 cursor-pointer ${
                collapsed
                  ? 'flex-col items-center justify-center gap-1 py-2 px-1 rounded-xl'
                  : 'items-center gap-3 px-3.5 py-2.5 rounded-xl text-xs font-medium'
              } ${
                isActive
                  ? 'bg-violet-100 text-label-violet-900 font-semibold'
                  : 'text-label-slate-600 hover:text-label-slate-900 hover:bg-slate-50'
              }`}
            >
              <Icon
                className={`shrink-0 ${
                  collapsed ? 'w-[18px] h-[18px]' : 'w-4 h-4'
                } ${isActive ? 'text-label-violet-800 stroke-[2.2]' : 'text-label-slate-400'}`}
              />
              <span
                className={
                  collapsed
                    ? 'text-[10px] leading-tight tracking-tight truncate max-w-full'
                    : 'truncate'
                }
              >
                {collapsed ? shortLabel : fullLabel}
              </span>
            </button>
          )
        })}
      </nav>

      <div className={`${collapsed ? 'p-2.5' : 'p-3.5'} border-t border-slate-100`}>
        <CloudAccountMenu
          session={cloudSession}
          collapsed={collapsed}
          onChanged={onCloudChanged}
          onOpenAccountSettings={onOpenAccountSettings}
          onOpenCloudImport={onOpenCloudImport}
          onNotify={onNotify}
        />
      </div>
    </aside>
  )
}
