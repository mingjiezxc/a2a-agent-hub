import { useState } from 'react'
import { Filter, RotateCcw, Search } from 'lucide-react'
import { AUDIT_ACTION_OPTIONS } from '../../lib/labels'
import {
  auditFiltersActive,
  EMPTY_AUDIT_FILTERS,
  type AuditFilterValues,
} from '../../lib/audit'
import { Button } from '../ui/Button'
import { Input, Select } from '../ui/Field'

const OUTCOME_OPTIONS = [
  { value: 'all', label: '全部结果' },
  { value: 'success', label: '成功' },
  { value: 'failure', label: '失败' },
]

const ACTION_OPTIONS = [
  { value: 'all', label: '全部动作' },
  ...AUDIT_ACTION_OPTIONS.map((option) => ({ value: option.value, label: option.label })),
]

/**
 * Controlled audit filter form. Kept as a separate component (and exported)
 * so the filter state can be exercised directly in tests.
 */
export function AuditFilterBar({
  value,
  onApply,
  onReset,
  loading = false,
}: {
  value: AuditFilterValues
  onApply: (values: AuditFilterValues) => void
  onReset: () => void
  loading?: boolean
}) {
  const [draft, setDraft] = useState<AuditFilterValues>(value)

  function update<K extends keyof AuditFilterValues>(key: K, next: AuditFilterValues[K]) {
    setDraft((current) => ({ ...current, [key]: next }))
  }

  function handleReset() {
    setDraft(EMPTY_AUDIT_FILTERS)
    onReset()
  }

  return (
    <form
      onSubmit={(event) => {
        event.preventDefault()
        onApply(draft)
      }}
      className="surface-card p-3"
      aria-label="审计日志筛选"
    >
      <div className="grid gap-2 sm:grid-cols-2 xl:grid-cols-12">
        <div className="xl:col-span-3">
          <label htmlFor="audit-action" className="mb-1 block text-xs text-subtle">
            动作
          </label>
          <Select
            id="audit-action"
            value={draft.action}
            onChange={(event) => update('action', event.target.value)}
            options={ACTION_OPTIONS}
          />
        </div>
        <div className="xl:col-span-2">
          <label htmlFor="audit-outcome" className="mb-1 block text-xs text-subtle">
            结果
          </label>
          <Select
            id="audit-outcome"
            value={draft.outcome}
            onChange={(event) => update('outcome', event.target.value)}
            options={OUTCOME_OPTIONS}
          />
        </div>
        <div className="xl:col-span-2">
          <label htmlFor="audit-actor" className="mb-1 block text-xs text-subtle">
            操作者
          </label>
          <Input
            id="audit-actor"
            type="search"
            value={draft.actor}
            onChange={(event) => update('actor', event.target.value)}
            placeholder="用户 ID 或名称"
          />
        </div>
        <div className="xl:col-span-2">
          <label htmlFor="audit-from" className="mb-1 block text-xs text-subtle">
            开始日期
          </label>
          <Input
            id="audit-from"
            type="date"
            value={draft.from}
            max={draft.to || undefined}
            onChange={(event) => update('from', event.target.value)}
          />
        </div>
        <div className="xl:col-span-2">
          <label htmlFor="audit-to" className="mb-1 block text-xs text-subtle">
            结束日期
          </label>
          <Input
            id="audit-to"
            type="date"
            value={draft.to}
            min={draft.from || undefined}
            onChange={(event) => update('to', event.target.value)}
          />
        </div>
        <div className="flex items-end gap-2 xl:col-span-1">
          <Button type="submit" variant="primary" size="sm" loading={loading} className="w-full">
            <Search aria-hidden className="h-3.5 w-3.5" />
            查询
          </Button>
        </div>
      </div>

      <div className="mt-2 flex flex-wrap items-center gap-2">
        <span className="flex items-center gap-1 text-xs text-subtle">
          <Filter aria-hidden className="h-3.5 w-3.5" />
          {auditFiltersActive(value) ? '已应用筛选条件' : '当前显示全部审计事件'}
        </span>
        <Button type="button" variant="ghost" size="sm" onClick={handleReset}>
          <RotateCcw aria-hidden className="h-3.5 w-3.5" />
          重置
        </Button>
      </div>
    </form>
  )
}
