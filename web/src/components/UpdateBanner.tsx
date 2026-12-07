import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Sparkles, X } from 'lucide-react'
import type { UpdateCheckResult } from '../api'

const DISMISS_KEY = 'update.dismissedVersion'

function formatVersion(v?: string): string {
  return v ? `v${v.replace(/^v/, '')}` : ''
}

// Overview banner shown when a newer release exists. Dismissing hides the
// banner for that version only; the next release re-shows it.
export function UpdateBanner({ info, onView }: { info: UpdateCheckResult; onView: () => void }) {
  const { t } = useTranslation()
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(DISMISS_KEY) || ''
    } catch {
      return ''
    }
  })

  if (!info.update_available || !info.latest_version) return null
  if (dismissed === info.latest_version) return null

  const dismiss = () => {
    setDismissed(info.latest_version!)
    try {
      localStorage.setItem(DISMISS_KEY, info.latest_version!)
    } catch {
      // storage unavailable: the in-state dismissal still applies
    }
  }

  return (
    <section className="flex flex-wrap items-center gap-3 rounded-2xl border border-violet-200/90 bg-violet-50/70 px-4 py-3 sm:px-5" aria-label={t('update_banner.title', { version: formatVersion(info.latest_version) })}>
      <Sparkles className="h-4 w-4 shrink-0 text-label-violet-600" />
      <p className="min-w-0 flex-1 text-sm text-label-slate-700">
        <span className="font-semibold text-label-slate-900">{t('update_banner.title', { version: formatVersion(info.latest_version) })}</span>
        <span className="text-label-slate-500"> · {t('update_banner.desc', { current: formatVersion(info.current_version) })}</span>
      </p>
      <button type="button" onClick={onView} className="cursor-pointer rounded-lg bg-violet-600 px-3 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-violet-700">
        {t('update_banner.action')}
      </button>
      <button type="button" onClick={dismiss} aria-label={t('update_banner.dismiss')} className="cursor-pointer rounded-lg p-1.5 text-label-slate-400 transition-colors hover:bg-violet-100 hover:text-label-slate-600">
        <X className="h-4 w-4" />
      </button>
    </section>
  )
}
