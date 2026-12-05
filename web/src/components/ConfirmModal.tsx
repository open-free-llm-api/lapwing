import React from 'react'
import { ModalSurface } from './ModalSurface'
import { X, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

export interface ConfirmModalProps {
  isOpen: boolean
  onClose: () => void
  onConfirm?: () => Promise<void> | void
  title: string
  subtitle?: string
  description?: string
  children?: React.ReactNode
  icon?: React.ReactNode
  confirmIcon?: React.ReactNode
  confirmText?: string
  cancelText?: string
  hideCancel?: boolean
  variant?: 'primary' | 'warning' | 'danger'
  loading?: boolean
  maxWidthClass?: string
}

export const ConfirmModal: React.FC<ConfirmModalProps> = ({
  isOpen,
  onClose,
  onConfirm,
  title,
  subtitle,
  description,
  children,
  icon,
  confirmIcon,
  confirmText,
  cancelText,
  hideCancel = false,
  variant = 'primary',
  loading = false,
  maxWidthClass = 'max-w-md',
}) => {
  const { t } = useTranslation()

  if (!isOpen) return null

  const confirmBtnClass =
    variant === 'danger'
      ? 'bg-rose-600 hover:bg-rose-700 text-white'
      : variant === 'warning'
      ? 'bg-amber-600 hover:bg-amber-700 text-white'
      : 'bg-violet-600 hover:bg-violet-700 text-white'

  return (
    <ModalSurface label={title} onDismiss={() => { if (!loading) onClose() }}>
      <div
        className={`bg-panel rounded-2xl border border-slate-200 shadow-2xl w-[calc(100vw-2rem)] ${maxWidthClass} overflow-hidden animate-in zoom-in-95 duration-150`}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="px-6 py-4 border-b border-slate-100 flex items-center justify-between gap-3">
          <div className="flex items-center gap-3 min-w-0">
            {icon && <div className="shrink-0">{icon}</div>}
            <div className="min-w-0">
              <h3 className="text-sm font-bold text-label-slate-900 truncate">{title}</h3>
              {subtitle && <p className="text-[11px] text-label-slate-500 mt-0.5 truncate">{subtitle}</p>}
            </div>
          </div>
          <button
            type="button"
            disabled={loading}
            aria-label={t('common.close')}
            onClick={onClose}
            className="p-1.5 rounded-lg hover:bg-slate-100 text-label-slate-400 hover:text-label-slate-700 transition-colors cursor-pointer disabled:opacity-50 shrink-0"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="px-6 py-5 space-y-3.5 max-h-[70vh] overflow-y-auto">
          {description && <p className="text-xs text-label-slate-600 leading-relaxed">{description}</p>}
          {children}
        </div>

        <div className="px-6 py-3.5 bg-slate-50/70 border-t border-slate-100 flex items-center justify-end gap-2.5">
          {!hideCancel && (
            <button
              type="button"
              data-initial-focus
              disabled={loading}
              onClick={onClose}
              className="px-4 py-1.5 rounded-xl border border-slate-200 bg-panel hover:bg-slate-50 text-xs font-medium text-label-slate-700 transition-colors cursor-pointer disabled:opacity-50"
            >
              {cancelText || t('common.cancel')}
            </button>
          )}
          <button
            type="button"
            disabled={loading}
            onClick={() => {
              if (onConfirm) {
                void onConfirm()
              } else {
                onClose()
              }
            }}
            className={`inline-flex items-center gap-1.5 px-4 py-1.5 rounded-xl text-xs font-semibold shadow-xs transition-all cursor-pointer active:scale-95 disabled:opacity-60 ${confirmBtnClass}`}
          >
            {loading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : confirmIcon}
            <span>{confirmText || t('common.confirm')}</span>
          </button>
        </div>
      </div>
    </ModalSurface>
  )
}
