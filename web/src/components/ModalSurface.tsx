import { useLayoutEffect, useRef, type ReactNode } from 'react'

interface Props {
  label: string
  placement?: 'center' | 'end'
  maxWidthClass?: string
  dismissOnBackdrop?: boolean
  onDismiss: () => void
  children: ReactNode
}

export function ModalSurface({ label, onDismiss, placement = 'center', maxWidthClass = 'max-w-md', dismissOnBackdrop = true, children }: Props) {
  const ref = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    dialog.querySelector<HTMLElement>('[data-initial-focus]')?.focus()
    return () => dialog.close()
  }, [])
  return (
    <dialog ref={ref} aria-label={label}
      className={`bg-transparent text-inherit backdrop:bg-slate-900/40 dark:backdrop:bg-black/60 ${placement === 'end'
        ? `fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-dvh w-full ${maxWidthClass}`
        : 'm-auto w-fit max-w-[calc(100%-2rem)] max-h-[95vh] overflow-visible'}`}
      onCancel={event => { event.preventDefault(); onDismiss() }}
      onClick={event => { if (dismissOnBackdrop && event.target === event.currentTarget) onDismiss() }}>
      {children}
    </dialog>
  )
}
