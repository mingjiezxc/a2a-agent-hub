import { Check, ShieldQuestion, X } from 'lucide-react'
import type { HitlPart, ToolApprovalRequest } from '../../lib/schemas'
import { cn } from '../../lib/utils'

function formatArgs(args: unknown): string {
  if (args === undefined || args === null) return '（无参数）'
  try {
    return JSON.stringify(args, null, 2)
  } catch {
    return String(args)
  }
}

function normalizedText(value: string): string {
  return value.replace(/\s+/g, ' ').trim()
}

function requestSummary(part: HitlPart): string {
  const request = part.request
  const candidate = request.hint.trim() || request.text.trim()
  if (!candidate) return ''
  const normalized = normalizedText(candidate)
  const repeatsQuestion = request.questions.some(
    (question) => normalizedText(question.question) === normalized,
  )
  return repeatsQuestion ? '' : candidate
}

function titleFor(part: HitlPart): string {
  switch (part.request.kind) {
    case 'tool_approval':
      return '需要你确认后执行'
    case 'ask_user':
      return 'Agent 需要你的补充信息'
    default:
      return '确认请求'
  }
}

function approvalResult(part: HitlPart, tool: ToolApprovalRequest) {
  const approval = part.decision?.approvals?.find((entry) => entry.id === tool.id)
  if (!approval) return { label: '未处理', approved: false, missing: true, reason: '' }
  return {
    label: approval.approved ? '已批准' : '已拒绝',
    approved: approval.approved,
    missing: false,
    reason: approval.rejection_reason?.trim() ?? '',
  }
}

/**
 * Persistent question + decision record rendered in the transcript for a
 * submitted HITL card, so the prompt and chosen result remain reviewable after
 * the live confirmation card closes.
 */
export function ResolvedInputCard({ part }: { part: HitlPart }) {
  const request = part.request
  const summary = requestSummary(part)
  const canceled = part.status === 'canceled'
  const decision = part.decision

  return (
    <section
      aria-label="确认记录"
      className="w-full max-w-2xl rounded-xl border border-line bg-surface px-4 py-3 text-left shadow-sm"
    >
      <div className="flex items-start gap-3">
        <span
          aria-hidden
          className="mt-0.5 flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-accent-soft text-accent"
        >
          <ShieldQuestion className="h-3.5 w-3.5" />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="text-sm font-semibold text-ink">确认记录 · {titleFor(part)}</h3>
            <span
              className={cn(
                'rounded-full px-2 py-0.5 text-[11px] font-medium',
                canceled
                  ? 'bg-surface-muted text-muted'
                  : 'bg-success-soft text-success',
              )}
            >
              {canceled ? '已取消' : '已提交'}
            </span>
          </div>
          {request.asked_by ? (
            <p className="mt-0.5 text-xs text-subtle">来自子 Agent：{request.asked_by}</p>
          ) : null}

          {summary ? (
            <p className="mt-2 whitespace-pre-wrap break-words text-sm leading-6 text-muted">
              {summary}
            </p>
          ) : null}

          {request.kind === 'tool_approval' ? (
            <div className="mt-3 space-y-3">
              {request.tools.map((tool) => {
                const result = approvalResult(part, tool)
                return (
                  <div key={tool.id} className="rounded-lg border border-line bg-surface-muted/40 p-3">
                    <div className="flex flex-wrap items-center gap-2">
                      <code className="font-mono text-xs font-medium text-ink">
                        {tool.name || tool.id}
                      </code>
                      <span
                        className={cn(
                          'inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium',
                          result.missing
                            ? 'bg-surface-muted text-muted'
                            : result.approved
                              ? 'bg-success-soft text-success'
                              : 'bg-danger-soft text-danger',
                        )}
                      >
                        {result.missing ? null : result.approved ? (
                          <Check aria-hidden className="h-3 w-3" />
                        ) : (
                          <X aria-hidden className="h-3 w-3" />
                        )}
                        {result.label}
                      </span>
                    </div>
                    {result.reason ? (
                      <p className="mt-1 text-xs text-muted">原因：{result.reason}</p>
                    ) : null}
                    <pre
                      tabIndex={0}
                      role="region"
                      aria-label="工具调用参数"
                      className="scroll-elegant mt-2 max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md bg-surface p-2 font-mono text-xs leading-5 text-muted"
                    >
                      {formatArgs(tool.args)}
                    </pre>
                  </div>
                )
              })}
            </div>
          ) : null}

          {request.kind === 'ask_user' ? (
            <ol className="mt-3 space-y-2.5">
              {request.questions.map((question, index) => {
                const answer = decision?.answers?.[index]?.filter((value) => value.trim()) ?? []
                return (
                  <li key={index} className="rounded-lg border border-line bg-surface-muted/40 p-3">
                    <p className="whitespace-pre-wrap break-words text-sm font-medium text-ink">
                      {question.question.trim() || `问题 ${index + 1}`}
                    </p>
                    <p className="mt-1 text-xs text-muted">
                      你的选择：
                      <span className="font-medium text-accent">
                        {answer.length > 0 ? answer.join('、') : canceled ? '已取消' : '（未回答）'}
                      </span>
                    </p>
                  </li>
                )
              })}
            </ol>
          ) : null}

          {request.kind === 'unknown' ? (
            <p className="mt-2 text-xs text-muted">当前版本无法识别该确认请求。</p>
          ) : null}

          {decision?.note?.trim() ? (
            <p className="mt-2 whitespace-pre-wrap break-words text-xs text-muted">
              备注：{decision.note.trim()}
            </p>
          ) : null}
          {canceled && !decision ? (
            <p className="mt-2 text-xs text-muted">已取消等待，Agent 任务不会继续执行。</p>
          ) : null}
        </div>
      </div>
    </section>
  )
}
