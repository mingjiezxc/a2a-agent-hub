import { useEffect, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { X } from 'lucide-react'
import { ApiError, apiRequest } from '../../lib/api'
import { configMapKeysSchema, kubeClusterAPI, secretDetailSchema } from '../../lib/kube'
import { queryKeys } from '../../lib/query-keys'
import { Button } from '../ui/Button'
import { Combobox } from '../ui/Combobox'
import type { MCPReferenceCatalog, MCPReferenceKind } from './useMcpReferenceCatalog'

function choicesFor(catalog: MCPReferenceCatalog, kind: MCPReferenceKind) {
  return kind === 'secret' ? catalog.secrets : catalog.configMaps
}

function referenceLabel(kind: MCPReferenceKind) {
  return kind === 'secret' ? 'Secret' : 'ConfigMap'
}

function validKubeObjectName(name: string) {
  if (name.length === 0 || name.length > 253) return false
  return name
    .split('.')
    .every(
      (label) =>
        label.length > 0 && label.length <= 63 && /^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$/.test(label),
    )
}

function useDebouncedValue(value: string, delay = 250) {
  const [debounced, setDebounced] = useState(value)
  useEffect(() => {
    const timer = window.setTimeout(() => setDebounced(value), delay)
    return () => window.clearTimeout(timer)
  }, [delay, value])
  return debounced
}

function keysQueryKey(kind: MCPReferenceKind, clusterId: string, namespace: string, name: string) {
  return kind === 'secret'
    ? queryKeys.kubeSecretKeys(clusterId, namespace, name)
    : queryKeys.kubeConfigMapKeys(clusterId, namespace, name)
}

function keysRequest(
  kind: MCPReferenceKind,
  clusterId: string,
  namespace: string,
  name: string,
  signal: AbortSignal,
) {
  if (kind === 'secret') {
    return apiRequest(
      kubeClusterAPI(
        clusterId,
        `secrets/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/keys`,
      ),
      { schema: secretDetailSchema, signal },
    )
  }
  return apiRequest(
    kubeClusterAPI(
      clusterId,
      `configmaps/${encodeURIComponent(namespace)}/${encodeURIComponent(name)}/keys`,
    ),
    { schema: configMapKeysSchema, signal },
  )
}

export function MCPReferenceNameCombobox({
  kind,
  value,
  onChange,
  catalog,
  ariaLabel,
  placeholder,
}: {
  kind: MCPReferenceKind
  value: string
  onChange: (value: string) => void
  catalog: MCPReferenceCatalog
  ariaLabel: string
  placeholder?: string
}) {
  const choices = choicesFor(catalog, kind)
  const label = referenceLabel(kind)
  return (
    <Combobox
      aria-label={ariaLabel}
      value={value}
      onChange={onChange}
      options={choices.names.map((name) => ({ value: name }))}
      loading={choices.loading}
      emptyMessage={
        choices.failed
          ? `无法加载 ${label} 列表，可直接输入名称`
          : `当前命名空间没有可列出的 ${label}，可直接输入名称`
      }
      placeholder={placeholder}
    />
  )
}

export function MCPReferenceKeyCombobox({
  clusterId,
  namespace,
  kind,
  name,
  value,
  onChange,
  ariaLabel,
  placeholder,
}: {
  clusterId: string
  namespace: string
  kind: MCPReferenceKind
  name: string
  value: string
  onChange: (value: string) => void
  ariaLabel: string
  placeholder?: string
}) {
  const debouncedName = useDebouncedValue(name)
  const settled = debouncedName === name
  const validName = validKubeObjectName(debouncedName)
  const [keyFocused, setKeyFocused] = useState(false)
  const keysQuery = useQuery({
    queryKey: keysQueryKey(kind, clusterId, namespace, debouncedName),
    queryFn: ({ signal }) => keysRequest(kind, clusterId, namespace, debouncedName, signal),
    enabled: Boolean(clusterId && namespace && validName && settled && keyFocused),
    retry: false,
  })
  const keys = settled ? (keysQuery.data?.keys ?? []) : []
  const loading = !settled || keysQuery.isLoading
  let emptyMessage = '没有候选，可直接输入 key'
  if (settled && !validName) {
    emptyMessage = debouncedName
      ? '名称不符合 ConfigMap/Secret 命名规则，无法加载 key 候选'
      : '先填写资源名称以加载 key 候选'
  } else if (
    keysQuery.isError &&
    !(keysQuery.error instanceof ApiError && keysQuery.error.isNotFound)
  ) {
    emptyMessage = '无法加载 key 列表，可直接输入 key'
  }
  return (
    <div onFocusCapture={() => setKeyFocused(true)} onBlurCapture={() => setKeyFocused(false)}>
      <Combobox
        aria-label={ariaLabel}
        value={value}
        onChange={onChange}
        options={keys.map((key) => ({ value: key }))}
        loading={loading}
        emptyMessage={emptyMessage}
        placeholder={placeholder}
      />
    </div>
  )
}

/** Multi-value imagePullSecrets input with Secret-name suggestions. */
export function MCPSecretNamesInput({
  id,
  value,
  onChange,
  catalog,
  ariaLabel,
  placeholder,
}: {
  id?: string
  value: string[]
  onChange: (next: string[]) => void
  catalog: MCPReferenceCatalog
  ariaLabel: string
  placeholder?: string
}) {
  const [draft, setDraft] = useState('')
  const [draftError, setDraftError] = useState('')
  const containerRef = useRef<HTMLDivElement>(null)
  const pointerDownInsideRef = useRef(false)
  const choices = catalog.secrets
  const remaining = choices.names.filter((name) => !value.includes(name))
  const add = (raw: string) => {
    const name = raw.trim()
    if (!name) return
    if (!validKubeObjectName(name)) {
      setDraftError('名称不符合 ConfigMap/Secret 命名规则')
      return
    }
    setDraftError('')
    if (!value.includes(name)) onChange([...value, name])
    setDraft('')
  }
  useEffect(() => {
    const resetPointer = () => {
      pointerDownInsideRef.current = false
    }
    document.addEventListener('pointerup', resetPointer, true)
    document.addEventListener('pointercancel', resetPointer, true)
    return () => {
      document.removeEventListener('pointerup', resetPointer, true)
      document.removeEventListener('pointercancel', resetPointer, true)
    }
  }, [])
  return (
    <div
      ref={containerRef}
      className="space-y-2"
      onPointerDownCapture={() => {
        pointerDownInsideRef.current = true
      }}
      onBlur={(event) => {
        if (
          containerRef.current &&
          event.relatedTarget instanceof Node &&
          containerRef.current.contains(event.relatedTarget)
        ) {
          return
        }
        if (pointerDownInsideRef.current) return
        const name = draft.trim()
        if (name) add(name)
      }}
    >
      {value.length > 0 ? (
        <div className="flex flex-wrap gap-1.5">
          {value.map((name) => (
            <span
              key={name}
              className="inline-flex max-w-full items-center gap-1 rounded-md border border-line bg-surface-muted px-2 py-1 font-mono text-[11px] text-ink"
            >
              <span className="truncate">{name}</span>
              <button
                type="button"
                aria-label={`移除 imagePullSecret ${name}`}
                className="rounded text-muted hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
                onClick={() => onChange(value.filter((item) => item !== name))}
              >
                <X aria-hidden className="h-3 w-3" />
              </button>
            </span>
          ))}
        </div>
      ) : null}
      <div className="flex gap-2">
        <Combobox
          id={id}
          className="min-w-0 flex-1"
          aria-label={ariaLabel}
          value={draft}
          onChange={(next) => {
            setDraft(next)
            if (draftError) setDraftError('')
          }}
          options={remaining.map((name) => ({ value: name }))}
          loading={choices.loading}
          emptyMessage={
            choices.failed
              ? '无法加载 Secret 列表，可直接输入名称'
              : '没有 Secret 候选，可直接输入名称'
          }
          placeholder={placeholder}
          onSelect={add}
          onCommit={add}
        />
        <Button size="sm" variant="secondary" disabled={!draft.trim()} onClick={() => add(draft)}>
          添加
        </Button>
      </div>
      {draftError ? (
        <p role="alert" className="text-xs text-danger">
          {draftError}
        </p>
      ) : null}
      {choices.failed ? (
        <p className="text-xs text-muted">Secret 列表加载失败，仍可直接输入名称并添加。</p>
      ) : null}
    </div>
  )
}
