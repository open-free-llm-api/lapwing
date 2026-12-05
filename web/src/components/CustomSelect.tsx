import React, { useState, useRef, useEffect, useMemo, useCallback, useId } from 'react'
import { createPortal } from 'react-dom'
import { ChevronDown, Check, Search } from 'lucide-react'
import { useTranslation } from 'react-i18next'

export interface SelectOption {
  value: string
  label: string
  subLabel?: string
  icon?: React.ReactNode
}

export interface CustomSelectProps {
  value: string
  onChange: (value: string) => void
  options: SelectOption[]
  placeholder?: string
  searchable?: boolean
  allowCustom?: boolean
  mono?: boolean
  disabled?: boolean
  title?: string
  className?: string
  triggerClassName?: string
  menuMinWidth?: number
}

export const CustomSelect: React.FC<CustomSelectProps> = ({
  value,
  onChange,
  options,
  placeholder,
  searchable,
  allowCustom = false,
  mono = false,
  disabled = false,
  title,
  className = '',
  triggerClassName = '',
  menuMinWidth = 220,
}) => {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState('')
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const menuRef = useRef<HTMLDivElement | null>(null)
  const searchInputRef = useRef<HTMLInputElement | null>(null)
  const [pos, setPos] = useState<{
    top?: number
    bottom?: number
    left: number
    width: number
    maxHeight: number
  }>({ left: 0, width: 220, maxHeight: 280 })

  const listId = useId()
  const showSearch = searchable ?? (allowCustom || options.length > 6)

  const selectedOption = useMemo(
    () => options.find((o) => o.value === value),
    [options, value]
  )
  const trimmedSearch = search.trim()
  const showCustomOption =
    allowCustom &&
    trimmedSearch !== '' &&
    !options.some((o) => o.value.toLowerCase() === trimmedSearch.toLowerCase())

  const filteredOptions = useMemo(() => {
    if (!showSearch || !search.trim()) return options
    const q = search.trim().toLowerCase()
    return options.filter(
      (o) =>
        o.label.toLowerCase().includes(q) ||
        o.value.toLowerCase().includes(q) ||
        (o.subLabel && o.subLabel.toLowerCase().includes(q))
    )
  }, [options, search, showSearch])

  const updatePosition = useCallback(() => {
    const el = triggerRef.current
    if (!el) return
    const rect = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    const width = Math.max(rect.width, menuMinWidth)
    const left = Math.max(8, Math.min(rect.left, vw - width - 8))
    const spaceBelow = vh - rect.bottom - 12
    const spaceAbove = rect.top - 12

    if (spaceBelow < 200 && spaceAbove > spaceBelow) {
      setPos({
        bottom: vh - rect.top + 6,
        left,
        width,
        maxHeight: Math.min(320, Math.max(140, spaceAbove)),
      })
    } else {
      setPos({
        top: rect.bottom + 6,
        left,
        width,
        maxHeight: Math.min(320, Math.max(140, spaceBelow)),
      })
    }
  }, [menuMinWidth])

  useEffect(() => {
    if (!open) return
    setSearch('')
    updatePosition()
    const frame = requestAnimationFrame(() => {
      const menu = menuRef.current
      const first = menu?.querySelector<HTMLElement>('[aria-selected="true"]') || menu?.querySelector<HTMLElement>('[role="option"]')
      const target = searchInputRef.current || first
      target?.focus({ preventScroll: true })
    })

    const handlePointerDown = (e: MouseEvent) => {
      const target = e.target as Node
      if (
        triggerRef.current?.contains(target) ||
        menuRef.current?.contains(target)
      ) {
        return
      }
      setOpen(false)
    }

    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        e.stopPropagation()
        setOpen(false)
        triggerRef.current?.focus()
        return
      }
      const menu = menuRef.current
      if (!menu || !menu.contains(document.activeElement) || e.isComposing) return
      if (e.key === 'Tab') {
        triggerRef.current?.focus()
        setOpen(false)
        return
      }
      const items = Array.from(menu.querySelectorAll<HTMLButtonElement>('[role="option"]'))
      if (!items.length) return
      const current = items.indexOf(document.activeElement as HTMLButtonElement)
      const editing = document.activeElement === searchInputRef.current
      if (e.key === 'Enter' && editing) {
        e.preventDefault()
        items[0].click()
        return
      }
      let next = current
      if (e.key === 'ArrowDown') next = Math.min(current + 1, items.length - 1)
      else if (e.key === 'ArrowUp') next = current < 0 ? items.length - 1 : Math.max(current - 1, 0)
      else if (!editing && e.key === 'Home') next = 0
      else if (!editing && e.key === 'End') next = items.length - 1
      else return
      e.preventDefault()
      items[next].focus()
    }

    const handleScrollOrResize = (e: Event) => {
      if (menuRef.current && e.target instanceof Node && menuRef.current.contains(e.target)) {
        return
      }
      updatePosition()
    }

    window.addEventListener('mousedown', handlePointerDown)
    window.addEventListener('keydown', handleKeyDown, true)
    window.addEventListener('resize', handleScrollOrResize)
    window.addEventListener('scroll', handleScrollOrResize, true)
    return () => {
      cancelAnimationFrame(frame)
      window.removeEventListener('mousedown', handlePointerDown)
      window.removeEventListener('keydown', handleKeyDown, true)
      window.removeEventListener('resize', handleScrollOrResize)
      window.removeEventListener('scroll', handleScrollOrResize, true)
    }
  }, [open, showSearch, updatePosition])

  return (
    <div className={`relative ${className}`}>
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled}
        aria-expanded={open}
        aria-haspopup="listbox"
        aria-controls={open ? listId : undefined}
        onKeyDown={event => {
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault()
            setOpen(true)
          }
        }}
        title={title}
        onClick={() => !disabled && setOpen((v) => !v)}
        className={`w-full flex items-center justify-between gap-2 px-3 py-1.5 rounded-xl border bg-panel text-xs transition-all cursor-pointer select-none ${
          open
            ? 'border-violet-500 ring-2 ring-violet-500/15 text-label-slate-900'
            : 'border-slate-200 hover:border-slate-300 text-label-slate-800 shadow-2xs'
        } ${disabled ? 'opacity-50 cursor-not-allowed bg-slate-50' : ''} ${triggerClassName}`}
      >
        <span
          className={`truncate flex items-center gap-1.5 ${
            mono ? 'font-mono' : 'font-medium'
          } ${!selectedOption && !(allowCustom && value) ? 'text-label-slate-400 font-normal' : ''}`}
        >
          {selectedOption?.icon}
          <span className="truncate">
            {selectedOption ? selectedOption.label : allowCustom && value ? value : placeholder || t('common.confirm')}
          </span>
        </span>
        <ChevronDown
          className={`w-3.5 h-3.5 text-label-slate-400 shrink-0 transition-transform duration-150 ${
            open ? 'rotate-180 text-label-violet-600' : ''
          }`}
        />
      </button>

      {open &&
        createPortal(
          <div
            ref={menuRef}
            style={{
              position: 'fixed',
              top: pos.top,
              bottom: pos.bottom,
              left: pos.left,
              width: pos.width,
            }}
            className="z-[80] bg-panel rounded-2xl border border-slate-200/90 shadow-xl overflow-hidden animate-in fade-in zoom-in-95 duration-100 flex flex-col"
          >
            {showSearch && (
              <div className="p-2 border-b border-slate-100 bg-slate-50/60">
                <div className="relative">
                  <Search className="w-3.5 h-3.5 text-label-slate-400 absolute left-2.5 top-1/2 -translate-y-1/2" />
                  <input
                    ref={searchInputRef}
                    type="text"
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder={t('models.search_placeholder')}
                    className="w-full pl-8 pr-2.5 py-1.5 rounded-lg border border-slate-200 bg-panel text-xs text-label-slate-800 placeholder:text-label-slate-400 focus:outline-none focus:border-violet-500"
                  />
                </div>
              </div>
            )}

            <div
              id={listId} role="listbox" aria-label={title || placeholder || selectedOption?.label}
              style={{ maxHeight: showSearch ? Math.max(120, pos.maxHeight - 48) : pos.maxHeight }}
              className="overflow-y-auto p-1.5 space-y-0.5"
            >
              {filteredOptions.length === 0 && !showCustomOption ? (
                <div className="px-3 py-4 text-center text-xs text-label-slate-400">
                  {t('common.no_matching_options')}
                </div>
              ) : (
                <>
                  {showCustomOption && (
                    <button
                      role="option"
                      aria-selected={value === trimmedSearch}
                      tabIndex={-1}
                      type="button"
                      onClick={() => {
                        triggerRef.current?.focus()
                        onChange(trimmedSearch)
                        setOpen(false)
                      }}
                      className="w-full flex items-center justify-between gap-2 px-2.5 py-2 rounded-xl text-left text-xs text-label-violet-700 bg-violet-50/70 hover:bg-violet-100/70 font-medium transition-colors cursor-pointer"
                    >
                      <span className={`truncate ${mono ? 'font-mono' : ''}`}>{trimmedSearch}</span>
                      <span className="text-[10px] font-sans px-1.5 py-0.5 rounded bg-violet-100 text-label-violet-700 shrink-0">
                        {t('models.custom_model_badge')}
                      </span>
                    </button>
                  )}
                  {filteredOptions.map((opt) => {
                    const isSelected = opt.value === value
                    return (
                      <button
                        key={opt.value}
                        role="option"
                        aria-selected={isSelected}
                        tabIndex={-1}
                        type="button"
                        onClick={() => {
                          triggerRef.current?.focus()
                          onChange(opt.value)
                          setOpen(false)
                        }}
                        className={`w-full flex items-center justify-between gap-2 px-2.5 py-2 rounded-xl text-left text-xs transition-colors cursor-pointer ${
                          isSelected
                            ? 'bg-violet-50 text-label-violet-800 font-semibold'
                            : 'text-label-slate-700 hover:bg-slate-50'
                        }`}
                      >
                        <span className={`truncate flex items-center gap-2 min-w-0 ${mono ? 'font-mono' : ''}`}>
                          {opt.icon}
                          <span className="truncate">{opt.label}</span>
                          {opt.subLabel && (
                            <span className="text-[10px] text-label-slate-400 font-sans font-normal shrink-0">
                              {opt.subLabel}
                            </span>
                          )}
                        </span>
                        {isSelected && <Check className="w-3.5 h-3.5 text-label-violet-600 shrink-0" />}
                      </button>
                    )
                  })}
                </>
              )}
            </div>
          </div>,
          triggerRef.current?.closest('dialog') || document.body
        )}
    </div>
  )
}
