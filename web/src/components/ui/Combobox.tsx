import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react'
import { ChevronDown } from 'lucide-react'
import { cn } from '../../lib/utils'
import { registerOpenCombobox } from './comboboxState'

export interface ComboboxOption {
  value: string
  label?: string
}

export interface ComboboxProps {
  id?: string
  value: string
  onChange: (value: string) => void
  options: readonly ComboboxOption[]
  placeholder?: string
  loading?: boolean
  loadingLabel?: string
  emptyMessage?: string
  noMatchesMessage?: string
  disabled?: boolean
  className?: string
  inputClassName?: string
  'aria-label'?: string
  'aria-labelledby'?: string
  /** Called when a candidate is chosen with the mouse or keyboard. */
  onSelect?: (value: string) => void
  /** Called on Enter when the list has no active candidate. */
  onCommit?: (value: string) => void
}

/**
 * Free-text combobox: candidates are suggestions only. Typing a value that is
 * absent from the list, or when the list is unavailable, is always allowed.
 */
export function Combobox({
  id,
  value,
  onChange,
  options,
  placeholder,
  loading = false,
  loadingLabel = '正在加载候选…',
  emptyMessage = '没有候选，可直接输入',
  noMatchesMessage = '没有匹配项，可直接输入',
  disabled = false,
  className,
  inputClassName,
  'aria-label': ariaLabel,
  'aria-labelledby': ariaLabelledBy,
  onSelect,
  onCommit,
}: ComboboxProps) {
  const generatedId = useId()
  const listboxId = `${id ?? generatedId}-listbox`
  const wrapperRef = useRef<HTMLDivElement>(null)
  const listRef = useRef<HTMLUListElement>(null)
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState<string | null>(null)
  const [activeIndex, setActiveIndex] = useState(0)
  const [navigated, setNavigated] = useState(false)
  const [hoveredIndex, setHoveredIndex] = useState<number | null>(null)

  const matches = useMemo(() => {
    if (query === null) return options
    const needle = query.trim().toLowerCase()
    if (!needle) return options
    return options.filter((option) =>
      `${option.value} ${option.label ?? ''}`.toLowerCase().includes(needle),
    )
  }, [options, query])
  const activeIndexClamped = Math.min(activeIndex, Math.max(0, matches.length - 1))
  const activeOption = open && !loading && navigated ? matches[activeIndexClamped] : undefined
  const showList = open && !loading && matches.length > 0
  const filteredMiss = query !== null && options.length > 0 && matches.length === 0

  const closeList = useCallback(() => {
    setOpen(false)
    setQuery(null)
    setNavigated(false)
    setHoveredIndex(null)
  }, [])

  useEffect(() => {
    if (!open) return
    const onPointerDown = (event: PointerEvent) => {
      if (!wrapperRef.current?.contains(event.target as Node)) {
        closeList()
      }
    }
    document.addEventListener('pointerdown', onPointerDown, true)
    return () => document.removeEventListener('pointerdown', onPointerDown, true)
  }, [closeList, open])

  useEffect(() => {
    if (!showList || !navigated) return
    const active = listRef.current?.querySelector<HTMLElement>(
      `[data-option-index="${activeIndexClamped}"]`,
    )
    active?.scrollIntoView?.({ block: 'nearest' })
  }, [activeIndexClamped, navigated, showList])

  useEffect(() => {
    if (!showList) return
    listRef.current?.scrollIntoView?.({ block: 'nearest' })
  }, [showList])

  useEffect(() => {
    if (!open) return
    const unregister = registerOpenCombobox()
    return unregister
  }, [open])

  useEffect(() => {
    if (!open) return
    const onDocumentKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing) return
      event.preventDefault()
      event.stopPropagation()
      closeList()
    }
    document.addEventListener('keydown', onDocumentKeyDown, true)
    return () => document.removeEventListener('keydown', onDocumentKeyDown, true)
  }, [closeList, open])

  const openList = () => {
    setOpen(true)
    setQuery(null)
    setNavigated(false)
    setHoveredIndex(null)
    const selectedIndex = options.findIndex((option) => option.value === value)
    setActiveIndex(selectedIndex >= 0 ? selectedIndex : 0)
  }

  const choose = (option: ComboboxOption) => {
    onChange(option.value)
    onSelect?.(option.value)
    closeList()
  }

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLInputElement>) => {
    if (disabled) return
    if (event.nativeEvent.isComposing) return
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      if (!open) {
        openList()
        if (options.length > 0) {
          setNavigated(true)
          setActiveIndex(0)
          setHoveredIndex(null)
        }
        return
      }
      if (matches.length > 0) {
        setNavigated(true)
        setHoveredIndex(null)
        if (navigated) {
          setActiveIndex(Math.min(activeIndexClamped + 1, matches.length - 1))
        } else {
          setActiveIndex(activeIndexClamped)
        }
      }
      return
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      if (!open) {
        openList()
        if (options.length > 0) {
          setNavigated(true)
          setActiveIndex(options.length - 1)
          setHoveredIndex(null)
        }
        return
      }
      if (matches.length > 0) {
        setNavigated(true)
        setHoveredIndex(null)
        if (navigated) {
          setActiveIndex(Math.max(activeIndexClamped - 1, 0))
        } else {
          setActiveIndex(matches.length - 1)
        }
      }
      return
    }
    if (event.key === 'Enter') {
      // Safari can report the confirming Enter with keyCode 229 after compositionend.
      if (event.nativeEvent.keyCode === 229) return
      if (activeOption) {
        event.preventDefault()
        choose(activeOption)
      } else if (onCommit && value.trim()) {
        event.preventDefault()
        const trimmed = value.trim()
        onChange(trimmed)
        onCommit(trimmed)
        closeList()
      }
      return
    }
    if (event.key === 'Tab' && open) {
      closeList()
    }
  }

  return (
    <div ref={wrapperRef} className={cn('relative', className)}>
      <div className="relative">
        <input
          id={id}
          type="text"
          role="combobox"
          aria-expanded={showList}
          aria-controls={showList ? listboxId : undefined}
          aria-activedescendant={
            activeOption ? `${listboxId}-option-${activeIndexClamped}` : undefined
          }
          aria-autocomplete="list"
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          autoComplete="off"
          className={cn('field-input h-9 pl-3 pr-9', inputClassName)}
          value={value}
          placeholder={placeholder}
          disabled={disabled}
          onFocus={() => {
            if (!disabled) openList()
          }}
          onClick={() => {
            if (!disabled && !open) openList()
          }}
          onChange={(event) => {
            const next = event.target.value
            onChange(next)
            setQuery(next)
            setOpen(true)
            setActiveIndex(0)
            setNavigated(false)
            setHoveredIndex(null)
          }}
          onKeyDown={handleKeyDown}
        />
        <ChevronDown
          aria-hidden
          className="pointer-events-none absolute right-3 top-1/2 h-4 w-4 -translate-y-1/2 text-subtle"
        />
      </div>
      {open && loading ? (
        <div
          role="status"
          className="mt-1 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-xs text-muted"
        >
          {loadingLabel}
        </div>
      ) : null}
      {open && !loading && matches.length === 0 ? (
        <div
          role="status"
          className="mt-1 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-xs text-muted"
        >
          {filteredMiss ? noMatchesMessage : emptyMessage}
        </div>
      ) : null}
      {showList ? (
        <ul
          ref={listRef}
          id={listboxId}
          role="listbox"
          aria-label={ariaLabel ? `${ariaLabel}候选` : '候选'}
          className="scroll-elegant mt-1 max-h-44 overflow-y-auto rounded-lg border border-line bg-surface p-1 shadow-sm"
          onMouseLeave={() => setHoveredIndex(null)}
        >
          {matches.map((option, index) => {
            const label = option.label ?? option.value
            const active = navigated ? index === activeIndexClamped : index === hoveredIndex
            const selected = option.value === value
            return (
              <li
                key={option.value}
                id={`${listboxId}-option-${index}`}
                role="option"
                aria-selected={selected}
                data-option-index={index}
                className={cn(
                  'cursor-pointer rounded-md px-2.5 py-1.5 text-xs',
                  active ? 'bg-surface-muted text-ink' : 'text-ink hover:bg-surface-muted/60',
                  selected && 'font-medium',
                )}
                onMouseDown={(event) => event.preventDefault()}
                onMouseEnter={() => setHoveredIndex(index)}
                onClick={() => choose(option)}
              >
                {label}
              </li>
            )
          })}
        </ul>
      ) : null}
    </div>
  )
}
