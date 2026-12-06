import React, { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../api'

interface TelemetrySettingsCardProps {
  enabled: boolean
  onToggle: (next: boolean) => Promise<void> | void
}

export const TelemetrySettingsCard: React.FC<TelemetrySettingsCardProps> = ({
  enabled,
  onToggle,
}) => {
  const { t } = useTranslation()
  const [envDisabled, setEnvDisabled] = useState(false)
  const [toggling, setToggling] = useState(false)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    void api
      .getTelemetryPreview()
      .then((data) => {
        if (!mountedRef.current) return
        setEnvDisabled(Boolean(data.env_disabled || data.disabled_reason === 'env_disabled'))
      })
      .catch(() => {
        // Silently ignore if preview endpoint is unavailable
      })
    return () => {
      mountedRef.current = false
    }
  }, [])

  const handleToggleChange = async (next: boolean) => {
    if (toggling) return
    setToggling(true)
    try {
      await onToggle(next)
    } finally {
      if (mountedRef.current) {
        setToggling(false)
      }
    }
  }

  return (
    <div className="p-4 bg-slate-50/80 rounded-2xl border border-slate-200/80">
      <div className="flex items-center justify-between gap-4">
        <div className="min-w-0">
          <span className="font-semibold text-label-slate-800 block text-xs">
            {t('settings.telemetry_title')}
          </span>
          <span className="text-[11px] text-label-slate-400 block leading-relaxed mt-0.5">
            {t('settings.telemetry_desc')}
          </span>
          {envDisabled && (
            <span className="text-[11px] text-label-slate-400/90 block mt-1">
              {t('settings.telemetry_env_disabled_hint')}
            </span>
          )}
        </div>
        <label className="relative inline-flex items-center cursor-pointer shrink-0">
          <input
            type="checkbox"
            checked={enabled}
            disabled={toggling}
            aria-label={t('settings.telemetry_toggle_label')}
            onChange={(e) => void handleToggleChange(e.target.checked)}
            className="sr-only peer"
          />
          <div className="w-9 h-5 bg-slate-200 peer-focus:outline-none peer-focus-visible:ring-2 peer-focus-visible:ring-violet-500/30 rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-slate-300 after:border after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-violet-600 peer-disabled:opacity-50" />
        </label>
      </div>
    </div>
  )
}
