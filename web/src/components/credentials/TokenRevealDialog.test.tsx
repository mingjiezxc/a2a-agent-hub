import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import CredentialsPage from '../../pages/CredentialsPage'
import { TokenRevealDialog } from './TokenRevealDialog'
import { jsonResponse, renderWithProviders, urlOf } from '../../test/harness'
import type { CreatedCredential } from '../../lib/schemas'

const TOKEN = 'ahub_ab12cd34_super-secret-value'
const PREFIX = 'ahub_ab12cd34'

const createdCredential: CreatedCredential = {
  id: 'pat_1',
  name: 'Claude MCP',
  prefix: PREFIX,
  scopes: ['agents:read', 'mcp:tools'],
  agent_ids: [],
  created_at: '2026-12-09T00:00:00Z',
  expires_at: null,
  last_used_at: null,
  revoked_at: null,
  token: TOKEN,
}

const maskedCredential = { ...createdCredential, token: undefined }

function stubCredentialsAPI() {
  let created = false
  const mock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = urlOf(input)
    const method = init?.method ?? 'GET'
    if (method === 'GET' && url.includes('/api/credentials')) {
      return jsonResponse(created ? [maskedCredential] : [])
    }
    if (method === 'GET' && url.includes('/api/agents')) {
      return jsonResponse([])
    }
    if (method === 'POST' && url.includes('/api/credentials')) {
      created = true
      return jsonResponse(createdCredential)
    }
    throw new Error(`Unhandled fetch ${method} ${url}`)
  })
  vi.stubGlobal('fetch', mock)
  return mock
}

afterEach(() => {
  vi.mocked(navigator.clipboard.writeText).mockClear()
})

describe('TokenRevealDialog', () => {
  it('shows the token once and copies it from the reveal input', async () => {
    const onClose = vi.fn()
    renderWithProviders(<TokenRevealDialog credential={createdCredential} onClose={onClose} />)

    const input = screen.getByLabelText('完整访问令牌')
    expect(input).toHaveValue(TOKEN)
    expect(screen.getAllByText(/仅显示一次|无法再次查看/).length).toBeGreaterThan(0)

    fireEvent.click(screen.getByRole('button', { name: '复制完整令牌' }))
    await waitFor(() =>
      expect(navigator.clipboard.writeText).toHaveBeenCalledWith(TOKEN),
    )

    fireEvent.click(screen.getByRole('button', { name: '我已安全保存，关闭' }))
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('never exposes the raw token in the credentials list and cannot be reopened', async () => {
    stubCredentialsAPI()
    renderWithProviders(<CredentialsPage />)

    expect(await screen.findByRole('heading', { name: '访问令牌' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '创建令牌' }))

    const createDialog = await screen.findByRole('dialog')
    fireEvent.change(within(createDialog).getByRole('textbox', { name: /名称/ }), {
      target: { value: 'Claude MCP' },
    })
    fireEvent.click(within(createDialog).getByRole('button', { name: '创建令牌' }))

    const tokenInput = await screen.findByLabelText('完整访问令牌')
    expect(tokenInput).toHaveValue(TOKEN)
    expect(window.localStorage.getItem('a2a.secret')).toBeNull()

    const revealDialog = tokenInput.closest('[role="dialog"]') as HTMLElement
    fireEvent.click(within(revealDialog).getByRole('button', { name: '复制完整令牌' }))
    await waitFor(() =>
      expect(navigator.clipboard.writeText).toHaveBeenCalledWith(TOKEN),
    )

    fireEvent.click(screen.getByRole('button', { name: '我已安全保存，关闭' }))
    await waitFor(() => {
      expect(screen.queryByLabelText('完整访问令牌')).not.toBeInTheDocument()
    })
    expect(document.body).not.toHaveTextContent(TOKEN)

    // The list only ever receives the masked prefix from this point on.
    expect(await screen.findByText(`${PREFIX}…`)).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(TOKEN)

    // Reopening the create dialog must not resurrect the token.
    fireEvent.click(screen.getByRole('button', { name: '创建令牌' }))
    const reopened = await screen.findByRole('dialog')
    expect(within(reopened).queryByLabelText('完整访问令牌')).not.toBeInTheDocument()
    expect(document.body).not.toHaveTextContent(TOKEN)
  })
})
