import { useId, useMemo, useState } from 'react'
import { Check, CircleAlert, ShieldQuestion, X } from 'lucide-react'
import type {
  AskUserQuestion,
  InputDecisionPayload,
  PendingInput,
  ToolApprovalRequest,
} from '../../lib/schemas'
import { Button } from '../ui/Button'
import { InlineAlert } from '../ui/Feedback'
import { Input, Label, Textarea } from '../ui/Field'
import { ChatMarkdown } from './Markdown'

function formatArgs(args: unknown): string {
  if (args === undefined || args === null) return '（无参数）'
  try {
    return JSON.stringify(args, null, 2)
  } catch {
    return String(args)
  }
}

function questionText(question: AskUserQuestion, index: number): string {
  return question.question.trim() || `问题 ${index + 1}`
}

function normalizedText(value: string): string {
  return value.replace(/\s+/g, ' ').trim()
}

// The A2A status message, the request text and the first ask_user question are
// frequently the same content. Prefer the explicit hint, and drop a summary
// that would only repeat one of the questions.
function requestSummary(request: PendingInput): string {
  const candidate = request.hint.trim() || request.text.trim()
  if (!candidate) return ''
  const normalized = normalizedText(candidate)
  const repeatsQuestion = request.questions.some(
    (question) => normalizedText(question.question) === normalized,
  )
  return repeatsQuestion ? '' : candidate
}

export interface InputRequestCardProps {
  request: PendingInput
  busy?: boolean
  onSubmit: (decision: InputDecisionPayload) => void | Promise<void>
  onCancel: () => void | Promise<void>
}

/**
 * One paused A2A task rendered as a form. Nothing is sent until the reader
 * explicitly submits; the request id is the Hub record id, never a value the
 * agent chose.
 */
export function InputRequestCard({
  request,
  busy = false,
  onSubmit,
  onCancel,
}: InputRequestCardProps) {
  const [toolChoices, setToolChoices] = useState<Record<string, boolean>>({})
  const [reasons, setReasons] = useState<Record<string, string>>({})
  const [note, setNote] = useState('')
  const noteId = useId()
  const [answers, setAnswers] = useState<string[][]>(() => request.questions.map(() => []))
  const [submitting, setSubmitting] = useState(false)

  const disabled = busy || submitting

  const toolReady =
    request.kind === 'tool_approval' &&
    request.tools.length > 0 &&
    request.tools.every((tool) => typeof toolChoices[tool.id] === 'boolean')

  const questionsReady =
    request.kind === 'ask_user' &&
    request.questions.length > 0 &&
    request.questions.every((question, index) => {
      const answer = answers[index] ?? []
      if (question.choices.length > 0) return answer.length > 0
      return Boolean(answer[0]?.trim())
    })

  const ready = toolReady || questionsReady
  const title =
    request.kind === 'tool_approval'
      ? '需要你确认后执行'
      : request.kind === 'ask_user'
        ? 'Agent 需要你的补充信息'
        : 'Agent 正在等待确认'

  const summary = requestSummary(request)

  function setAllTools(approved: boolean) {
    const next: Record<string, boolean> = {}
    for (const tool of request.tools) next[tool.id] = approved
    setToolChoices(next)
  }

  function setToolChoice(id: string, approved: boolean) {
    setToolChoices((current) => ({ ...current, [id]: approved }))
  }

  function setAnswer(index: number, value: string[]) {
    setAnswers((current) => current.map((entry, at) => (at === index ? value : entry)))
  }

  function toggleChoice(index: number, choice: string, multiple: boolean) {
    const current = answers[index] ?? []
    if (!multiple) {
      setAnswer(index, [choice])
      return
    }
    setAnswer(
      index,
      current.includes(choice) ? current.filter((item) => item !== choice) : [...current, choice],
    )
  }

  async function submit() {
    if (!ready || disabled) return
    let decision: InputDecisionPayload
    if (request.kind === 'tool_approval') {
      decision = {
        kind: 'tool_approval',
        approvals: request.tools.map((tool) => {
          const approved = toolChoices[tool.id] === true
          const reason = (reasons[tool.id] ?? '').trim()
          return {
            id: tool.id,
            approved,
            ...(!approved && reason ? { rejection_reason: reason } : {}),
          }
        }),
      }
    } else if (request.kind === 'ask_user') {
      decision = {
        kind: 'ask_user',
        answers: request.questions.map((question, index) => {
          const value = answers[index] ?? []
          if (question.choices.length > 0) return value
          const text = value[0]?.trim() ?? ''
          return text ? [text] : []
        }),
      }
    } else {
      return
    }
    const trimmedNote = note.trim()
    if (trimmedNote) decision = { ...decision, note: trimmedNote }
    setSubmitting(true)
    try {
      await onSubmit(decision)
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <section
      aria-label="等待你的确认"
      className="flex max-h-[65dvh] flex-col rounded-xl border border-accent/30 bg-accent-soft/40 p-4 shadow-sm"
    >
      <div className="flex min-h-0 flex-1 items-start gap-3">
        <span
          aria-hidden
          className="mt-0.5 flex h-8 w-8 shrink-0 items-center justify-center rounded-lg bg-accent-soft text-accent"
        >
          {request.kind === 'unknown' ? (
            <CircleAlert className="h-4 w-4" />
          ) : (
            <ShieldQuestion className="h-4 w-4" />
          )}
        </span>
        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          <div className="shrink-0">
            <h3 className="text-sm font-semibold text-ink">{title}</h3>
            {request.asked_by ? (
              <p className="mt-0.5 text-xs text-subtle">来自子 Agent：{request.asked_by}</p>
            ) : null}
          </div>

          <div
            className="scroll-elegant mt-2 min-h-0 max-h-[45dvh] overflow-y-auto pr-1.5"
            data-input-scroll="true"
          >
            {summary ? (
              <p className="whitespace-pre-wrap break-words text-sm leading-6 text-muted">
                {summary}
              </p>
            ) : null}

            {request.kind === 'tool_approval' ? (
              <div className={summary ? 'mt-3 space-y-3' : 'space-y-3'}>
                <InlineAlert tone="warning" title="提交前不会执行这些操作">
                  <p className="text-xs">请核对每个工具及其完整参数。</p>
                </InlineAlert>
                <div className="flex flex-wrap gap-2">
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={disabled}
                    onClick={() => setAllTools(true)}
                  >
                    <Check aria-hidden className="h-3.5 w-3.5" />
                    全部批准
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={disabled}
                    onClick={() => setAllTools(false)}
                  >
                    <X aria-hidden className="h-3.5 w-3.5" />
                    全部拒绝
                  </Button>
                </div>
                {request.tools.map((tool) => (
                  <ToolDecision
                    key={tool.id}
                    tool={tool}
                    choice={toolChoices[tool.id]}
                    reason={reasons[tool.id] ?? ''}
                    disabled={disabled}
                    onChoice={(approved) => setToolChoice(tool.id, approved)}
                    onReason={(value) =>
                      setReasons((current) => ({ ...current, [tool.id]: value }))
                    }
                  />
                ))}
              </div>
            ) : null}

            {request.kind === 'ask_user' ? (
              <div className={summary ? 'mt-3 space-y-3' : 'space-y-3'}>
                {request.questions.map((question, index) => (
                  <QuestionAnswer
                    key={index}
                    index={index}
                    question={question}
                    value={answers[index] ?? []}
                    disabled={disabled}
                    onSingle={(value) => setAnswer(index, [value])}
                    onMultiple={(value) => toggleChoice(index, value, true)}
                    onText={(value) => setAnswer(index, value ? [value] : [])}
                  />
                ))}
              </div>
            ) : null}

            {request.kind !== 'unknown' ? (
              <div className="mt-3">
                <Label htmlFor={noteId}>备注（可选）</Label>
                <Textarea
                  id={noteId}
                  value={note}
                  onChange={(event) => setNote(event.target.value)}
                  disabled={disabled}
                  maxLength={2000}
                  placeholder="补充说明，会随确认一起发送给 Agent"
                  className="mt-1 min-h-20"
                />
              </div>
            ) : null}

            {request.kind === 'unknown' ? (
              <InlineAlert tone="warning" title="当前版本无法识别该请求" className="mt-3">
                <p className="text-xs">
                  Agent 等待的确认类型暂不受支持。请取消该任务，或升级 Hub 后重新发起。
                </p>
              </InlineAlert>
            ) : null}
          </div>

          <div className="mt-3 flex shrink-0 flex-wrap items-center gap-2">
            {request.kind !== 'unknown' ? (
              <Button
                size="sm"
                variant="primary"
                loading={submitting}
                disabled={!ready || disabled}
                onClick={() => void submit()}
              >
                提交决定
              </Button>
            ) : null}
            <Button size="sm" variant="ghost" disabled={submitting} onClick={() => void onCancel()}>
              取消任务
            </Button>
            {request.kind !== 'unknown' && !ready ? (
              <span className="text-xs text-subtle">
                {request.kind === 'tool_approval' ? '请为每个工具选择批准或拒绝' : '请回答全部问题'}
              </span>
            ) : null}
          </div>
        </div>
      </div>
    </section>
  )
}

function ToolDecision({
  tool,
  choice,
  reason,
  disabled,
  onChoice,
  onReason,
}: {
  tool: ToolApprovalRequest
  choice: boolean | undefined
  reason: string
  disabled: boolean
  onChoice: (approved: boolean) => void
  onReason: (value: string) => void
}) {
  const name = tool.name || tool.id || '工具'
  const args = formatArgs(tool.args)
  return (
    <div className="rounded-lg border border-line bg-surface p-3">
      <div className="flex items-center gap-2">
        <code className="min-w-0 break-all font-mono text-xs font-medium text-ink">{name}</code>
        {tool.call_id ? (
          <span className="truncate text-[11px] text-subtle">call {tool.call_id}</span>
        ) : null}
      </div>
      <details className="mt-2 rounded-md border border-line bg-surface-muted/60">
        <summary className="cursor-pointer px-2.5 py-1.5 text-xs font-medium text-muted hover:text-ink">
          查看完整参数
        </summary>
        <pre
          tabIndex={0}
          role="region"
          aria-label="工具调用完整参数"
          className="max-h-56 overflow-auto whitespace-pre-wrap break-words border-t border-line px-2.5 py-2 font-mono text-[11px] leading-5 text-muted"
        >
          {args}
        </pre>
      </details>
      <div className="mt-2 flex flex-wrap gap-2">
        <button
          type="button"
          aria-pressed={choice === true}
          disabled={disabled}
          onClick={() => onChoice(true)}
          className={`h-8 rounded-lg border px-3 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent disabled:cursor-not-allowed disabled:opacity-55 ${
            choice === true
              ? 'border-success bg-success-soft text-success'
              : 'border-line-strong bg-surface text-muted hover:bg-surface-muted hover:text-ink'
          }`}
        >
          批准
        </button>
        <button
          type="button"
          aria-pressed={choice === false}
          disabled={disabled}
          onClick={() => onChoice(false)}
          className={`h-8 rounded-lg border px-3 text-xs font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent disabled:cursor-not-allowed disabled:opacity-55 ${
            choice === false
              ? 'border-danger bg-danger-soft text-danger'
              : 'border-line-strong bg-surface text-muted hover:bg-surface-muted hover:text-ink'
          }`}
        >
          拒绝
        </button>
      </div>
      {choice === false ? (
        <div className="mt-2 space-y-1">
          <Label htmlFor={`tool-${tool.id}-reason`}>拒绝原因（可选）</Label>
          <Input
            id={`tool-${tool.id}-reason`}
            value={reason}
            maxLength={2000}
            disabled={disabled}
            placeholder="告诉 Agent 为什么拒绝"
            onChange={(event) => onReason(event.target.value)}
          />
        </div>
      ) : null}
    </div>
  )
}

function QuestionAnswer({
  index,
  question,
  value,
  disabled,
  onSingle,
  onMultiple,
  onText,
}: {
  index: number
  question: AskUserQuestion
  value: string[]
  disabled: boolean
  onSingle: (value: string) => void
  onMultiple: (value: string) => void
  onText: (value: string) => void
}) {
  const labelId = useId()
  const inputId = useId()
  const label = questionText(question, index)
  const multiple = question.multiple
  const choices = question.choices
  const selected = useMemo(() => new Set(value), [value])

  if (choices.length === 0) {
    return (
      <div className="space-y-1.5">
        <div id={labelId}>
          <ChatMarkdown content={label} />
        </div>
        <Textarea
          id={inputId}
          aria-labelledby={labelId}
          aria-required="true"
          value={value[0] ?? ''}
          disabled={disabled}
          maxLength={4000}
          placeholder="请填写回答"
          onChange={(event) => onText(event.target.value)}
        />
      </div>
    )
  }

  return (
    <fieldset disabled={disabled} aria-labelledby={labelId} className="space-y-1.5">
      <div id={labelId}>
        <ChatMarkdown content={label} />
      </div>
      <div className="space-y-1">
        {choices.map((choice) => (
          <label
            key={choice}
            className="flex cursor-pointer items-start gap-2.5 rounded-lg px-1 py-1.5 text-sm hover:bg-surface-muted/60"
          >
            <input
              type={multiple ? 'checkbox' : 'radio'}
              name={`question-${index}`}
              value={choice}
              checked={selected.has(choice)}
              disabled={disabled}
              className="mt-0.5 h-4 w-4 shrink-0 accent-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
              onChange={() => {
                if (multiple) onMultiple(choice)
                else onSingle(choice)
              }}
            />
            <span className="min-w-0 break-words">{choice}</span>
          </label>
        ))}
      </div>
      {multiple ? <p className="text-xs text-subtle">可多选</p> : null}
    </fieldset>
  )
}
