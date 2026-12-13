import type { KagentSyncResult } from './schemas'

/** One-line Chinese summary of a sync run for toast notifications. */
export function syncSummary(sync: KagentSyncResult | null | undefined): string {
  if (!sync) {
    return '已保存'
  }
  const parts: string[] = []
  if (sync.created) parts.push(`新增 ${sync.created}`)
  if (sync.adopted) parts.push(`接管 ${sync.adopted}`)
  if (sync.updated) parts.push(`更新 ${sync.updated}`)
  if (sync.missing) parts.push(`源端缺失 ${sync.missing}`)
  if (sync.errors.length) parts.push(`${sync.errors.length} 条错误`)
  return parts.length ? parts.join('，') : '已同步，无变化'
}
