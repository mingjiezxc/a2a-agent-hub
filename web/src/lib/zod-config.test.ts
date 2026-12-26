import { describe, expect, it, vi } from 'vitest'

type GlobalWithZodConfig = typeof globalThis & {
  __zod_globalConfig?: { jitless?: boolean }
}

async function withStrictCsp<T>(run: () => Promise<T>): Promise<{ result: T; probes: number }> {
  vi.resetModules()
  const currentConfig = (globalThis as GlobalWithZodConfig).__zod_globalConfig
  if (currentConfig) delete currentConfig.jitless

  const originalFunction = globalThis.Function
  let probes = 0
  globalThis.Function = function cspBlockedFunction() {
    probes += 1
    throw new EvalError('blocked by Content Security Policy')
  } as unknown as FunctionConstructor

  try {
    return { result: await run(), probes }
  } finally {
    globalThis.Function = originalFunction
  }
}

describe('zod CSP configuration', () => {
  it('disables JIT compilation so strict CSP pages do not probe eval', async () => {
    const { result: z } = await withStrictCsp(async () => {
      await import('./zod-config')
      return import('zod')
    })

    expect(z.z.config().jitless).toBe(true)
  })

  it.each([
    ['schemas', () => import('./schemas')],
    ['kube', () => import('./kube')],
    ['api', () => import('./api')],
  ])('imports %s without invoking Function under a strict CSP', async (_name, load) => {
    const { probes } = await withStrictCsp(async () => {
      await load()
    })

    expect(probes).toBe(0)
  })
})
