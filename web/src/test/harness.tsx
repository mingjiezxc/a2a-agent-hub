import type { ReactElement } from 'react'
import { render, type RenderResult } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'
import { ThemeProvider } from '../components/theme/ThemeProvider'
import { ToastProvider } from '../components/ui/Toast'
import { TooltipProvider } from '../components/ui/Tooltip'

export function createTestQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false, gcTime: 0, staleTime: 0, refetchOnWindowFocus: false },
      mutations: { retry: false },
    },
  })
}

export interface RenderOptions {
  route?: string
  queryClient?: QueryClient
}

export function renderWithProviders(
  ui: ReactElement,
  options: RenderOptions = {},
): RenderResult & { queryClient: QueryClient } {
  const queryClient = options.queryClient ?? createTestQueryClient()
  const result = render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[options.route ?? '/']}>
        <ThemeProvider>
          <ToastProvider>
            <TooltipProvider>
              {ui}
            </TooltipProvider>
          </ToastProvider>
        </ThemeProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return { ...result, queryClient }
}

export function urlOf(input: RequestInfo | URL): string {
  if (typeof input === 'string') return input
  if (input instanceof URL) return input.toString()
  return input.url
}

export function jsonResponse(
  data: unknown,
  status = 200,
  meta: { code?: number; message?: string; trace_id?: string } = {},
): Response {
  return new Response(
    JSON.stringify({
      code: meta.code ?? 0,
      data,
      message: meta.message ?? 'ok',
      trace_id: meta.trace_id ?? 'trace-test',
    }),
    { status, headers: { 'content-type': 'application/json' } },
  )
}

export function errorResponse(
  code: number,
  status: number,
  message: string,
  traceId = 'trace-error',
): Response {
  return jsonResponse(null, status, { code, message, trace_id: traceId })
}
