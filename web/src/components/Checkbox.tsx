import React from 'react'
import { Check, Minus } from 'lucide-react'

interface CheckboxProps {
  checked: boolean
  indeterminate?: boolean
  disabled?: boolean
  onChange: (checked: boolean) => void
  title?: string
  ariaLabel?: string
  id?: string
  className?: string
}

export const Checkbox: React.FC<CheckboxProps> = ({
  checked,
  indeterminate = false,
  disabled = false,
  onChange,
  title,
  ariaLabel,
  id,
  className = '',
}) => {
  const active = checked || indeterminate
  return (
    <button
      id={id}
      type="button"
      role="checkbox"
      aria-checked={indeterminate ? 'mixed' : checked}
      aria-label={ariaLabel}
      title={title}
      disabled={disabled}
      onClick={(e) => {
        e.stopPropagation()
        if (!disabled) onChange(!checked)
      }}
      className={`inline-flex items-center justify-center w-4 h-4 rounded-[5px] border transition-all shrink-0 align-middle ${
        active
          ? 'bg-violet-600 border-violet-600 text-white shadow-2xs'
          : 'bg-panel border-slate-300 hover:border-violet-400 text-transparent'
      } ${
        disabled
          ? 'opacity-40 cursor-not-allowed'
          : 'cursor-pointer active:scale-95 focus:outline-none focus:ring-2 focus:ring-violet-500/25'
      } ${className}`}
    >
      {indeterminate ? (
        <Minus className="w-2.5 h-2.5 stroke-[3]" />
      ) : (
        <Check className={`w-2.5 h-2.5 stroke-[3] transition-opacity ${checked ? 'opacity-100' : 'opacity-0'}`} />
      )}
    </button>
  )
}
