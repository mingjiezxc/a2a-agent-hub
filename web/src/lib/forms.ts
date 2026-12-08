import type { ZodError } from 'zod'

export type FieldErrors = Record<string, string>

/** Flattens Zod issues to the first message per top-level field. */
export function zodFieldErrors(error: ZodError): FieldErrors {
  const result: FieldErrors = {}
  for (const issue of error.issues) {
    const key = issue.path[0]
    if (typeof key === 'string' && !result[key]) {
      result[key] = issue.message
    }
  }
  return result
}

export async function copyToClipboardText(value: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(value)
    return true
  } catch {
    return false
  }
}
