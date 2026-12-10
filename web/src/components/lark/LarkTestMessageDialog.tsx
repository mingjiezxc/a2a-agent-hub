import { useState } from 'react'
import { useMutation } from '@tanstack/react-query'
import { Send } from 'lucide-react'
import { apiRequest, describeApiError } from '../../lib/api'
import { larkTestMessageSchema } from '../../lib/schemas'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { Field, Input } from '../ui/Field'
import { InlineAlert } from '../ui/Feedback'

interface LarkTestMessageDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  appId: string
  appName?: string
}

interface Result {
  messageId: string
}

/** Mounted only while open so the chat id and result start clean. */
export function LarkTestMessageDialog(props: LarkTestMessageDialogProps) {
  if (!props.open) return null
  return <LarkTestMessageForm key={props.appId} {...props} />
}

function LarkTestMessageForm({ open, onOpenChange, appId, appName }: LarkTestMessageDialogProps) {
  const [chatId, setChatId] = useState('')
  const [fieldError, setFieldError] = useState('')
  const [result, setResult] = useState<Result | null>(null)
  const [serverError, setServerError] = useState('')

  const mutation = useMutation({
    mutationFn: (value: string) =>
      apiRequest(`/api/lark/apps/${encodeURIComponent(appId)}/test-message`, {
        method: 'POST',
        body: { chat_id: value },
        schema: larkTestMessageSchema,
      }),
    onSuccess: (data) => {
      setServerError('')
      setResult({ messageId: data.message_id })
    },
    onError: (error) => {
      setResult(null)
      setServerError(describeApiError(error, '发送测试消息失败'))
    },
  })

  function handleSend() {
    const value = chatId.trim()
    if (!value) {
      setFieldError('请输入接收测试消息的 chat_id')
      return
    }
    setFieldError('')
    setServerError('')
    setResult(null)
    mutation.mutate(value)
  }

  return (
    <Modal
      open={open}
      onOpenChange={onOpenChange}
      title="发送测试消息"
      description={
        appName
          ? `用「${appName}」向指定会话发送一张交互卡片，验证消息权限与卡片权限。`
          : '向指定会话发送一张交互卡片，验证消息权限与卡片权限。'
      }
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={() => onOpenChange(false)} disabled={mutation.isPending}>
            关闭
          </Button>
          <Button variant="primary" onClick={handleSend} loading={mutation.isPending}>
            <Send aria-hidden className="h-4 w-4" />
            发送测试消息
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field
          label="chat_id"
          htmlFor="lark-test-chat-id"
          required
          error={fieldError}
          hint="飞书会话 ID（oc_ 开头）或用户 open_id（ou_ 开头）。可先用「测试连接」确认凭证，再从飞书调试工具获取 chat_id。"
        >
          <Input
            id="lark-test-chat-id"
            value={chatId}
            onChange={(event) => {
              setChatId(event.target.value)
              setFieldError('')
            }}
            placeholder="oc_xxx"
            aria-invalid={Boolean(fieldError)}
          />
        </Field>

        {serverError ? <InlineAlert tone="danger">{serverError}</InlineAlert> : null}

        {result ? (
          <InlineAlert tone="success" title="测试消息已发送">
            <p className="flex flex-wrap items-center gap-1.5">
              <span>message_id：</span>
              <code className="font-mono">{result.messageId || '—'}</code>
            </p>
            <p className="mt-1">
              如果飞书里收到的是卡片而不是纯文本，说明卡片与消息权限都正常。
            </p>
          </InlineAlert>
        ) : null}
      </div>
    </Modal>
  )
}
