import React, { useEffect, useMemo, useRef, useState } from 'react'
import { Check, Copy, ExternalLink, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { copyToClipboard } from '../utils/clipboard'

interface CloudLoginFallbackProps {
  authUrl: string
  compact?: boolean
  onDismiss?: () => void
  onNotify?: (text: string, type?: 'success' | 'info' | 'error') => void
}

function sanitizeHttpUrl(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return parsed.toString()
    }
  } catch {
    // ignore invalid URL
  }
  return ''
}

export const CloudLoginFallback: React.FC<CloudLoginFallbackProps> = ({
  authUrl,
  compact = false,
  onDismiss,
  onNotify,
}) => {
  const { t } = useTranslation()
  const [copied, setCopied] = useState(false)
  const mountedRef = useRef(true)
  const copyTimerRef = useRef<number | null>(null)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current)
        copyTimerRef.current = null
      }
    }
  }, [])

  const safeUrl = useMemo(() => sanitizeHttpUrl(authUrl), [authUrl])
  if (!safeUrl) return null

  const handleCopy = async () => {
    const ok = await copyToClipboard(safeUrl)
    if (!ok) {
      onNotify?.(t('common.copy_failed'), 'error')
      return
    }
    setCopied(true)
    onNotify?.(t('cloud.login_link_copied'), 'success')
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current)
    }
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null
      if (mountedRef.current) setCopied(false)
    }, 2000)
  }

  return (
    <div
      className={`rounded-xl border border-slate-200/80 bg-slate-50/90 text-left ${
        compact ? 'px-2.5 py-2 space-y-1.5' : 'px-3 py-2.5 flex items-center justify-between gap-2.5 flex-wrap'
      }`}
    >
      <div className="flex items-center justify-between gap-2 min-w-0">
        <span className="text-[11px] text-label-slate-500 leading-snug">
          {t('cloud.login_fallback_hint')}
        </span>
        {compact && onDismiss && (
          <button
            type="button"
            onClick={onDismiss}
            aria-label={t('common.close')}
            className="p-0.5 rounded text-label-slate-400 hover:text-label-slate-700 cursor-pointer shrink-0"
          >
            <X className="w-3 h-3" />
          </button>
        )}
      </div>

      <div className="flex items-center gap-1.5 flex-wrap">
        <a
          href={safeUrl}
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel hover:border-violet-300 hover:text-label-violet-700 text-label-slate-700 text-[11px] font-medium transition-colors"
        >
          <ExternalLink className="w-3 h-3 shrink-0" />
          <span>{t('cloud.login_open_link')}</span>
        </a>
        <button
          type="button"
          onClick={() => void handleCopy()}
          className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg border border-slate-200 bg-panel hover:bg-slate-100 text-label-slate-600 text-[11px] font-medium transition-colors cursor-pointer"
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-label-emerald-600 shrink-0" />
              <span className="text-label-emerald-600">{t('common.copied')}</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3 shrink-0" />
              <span>{t('cloud.login_copy_link')}</span>
            </>
          )}
        </button>
        {!compact && onDismiss && (
          <button
            type="button"
            onClick={onDismiss}
            aria-label={t('common.close')}
            className="p-1 rounded-lg text-label-slate-400 hover:text-label-slate-700 hover:bg-slate-100 transition-colors cursor-pointer"
          >
            <X className="w-3 h-3" />
          </button>
        )}
      </div>
    </div>
  )
}
