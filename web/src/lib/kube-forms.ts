import { normalizeAPIServerInput } from './kube'

export interface TokenTestCandidate {
  auth_type: 'api_token'
  api_server: string
  token: string
  /** Optional existing api_token cluster id: backend reuses its stored CA when ca_pem is omitted. */
  cluster_id?: string
  ca_pem?: string
}

export interface KubeconfigTestCandidate {
  auth_type: 'kubeconfig'
  kubeconfig: string
  context: string
}

export interface TokenCandidateFields {
  apiServer: string
  token: string
  caPem: string
  /** Set only when testing a rotated token for an existing api_token connection. */
  clusterId?: string
}

export interface TokenCandidateErrors {
  apiServer?: string
  token?: string
  caPem?: string
}

export function validateCAPEMInput(raw: string): string {
  const value = raw.trim()
  if (!value) return ''
  const hasPEM = (text: string) =>
    text.includes('-----BEGIN CERTIFICATE-----') && text.includes('-----END CERTIFICATE-----')
  if (hasPEM(value)) return ''
  // The API accepts base64-encoded PEM as well; accept the same shape here so
  // a CA copied from kubeconfig certificate-authority-data is not rejected.
  try {
    if (hasPEM(atob(value.replace(/\s+/g, '')))) return ''
  } catch {
    // Not base64; fall through to the validation error below.
  }
  return 'CA 证书不是有效的 PEM'
}

export function validateTokenInput(raw: string): string {
  const value = raw.trim()
  if (!value) return '请输入 API Token'
  if (/[\r\n\0]/.test(value)) return 'API Token 格式不合法'
  return ''
}

/**
 * Builds the unsaved-candidate body for POST /api/kube/clusters/test. The
 * candidate endpoint only accepts the credential subset, never names or
 * namespace allowlists, so keep this list explicit.
 */
export function buildTokenTestCandidate(fields: TokenCandidateFields): {
  body: TokenTestCandidate | null
  errors: TokenCandidateErrors
} {
  const errors: TokenCandidateErrors = {}
  const apiServer = normalizeAPIServerInput(fields.apiServer)
  if (apiServer.error) errors.apiServer = apiServer.error
  const tokenError = validateTokenInput(fields.token)
  if (tokenError) errors.token = tokenError
  const caError = validateCAPEMInput(fields.caPem)
  if (caError) errors.caPem = caError
  if (Object.keys(errors).length > 0) return { body: null, errors }
  const body: TokenTestCandidate = {
    auth_type: 'api_token',
    api_server: apiServer.value,
    token: fields.token.trim(),
  }
  if (fields.clusterId?.trim()) body.cluster_id = fields.clusterId.trim()
  if (fields.caPem.trim()) body.ca_pem = fields.caPem.trim()
  return { body, errors }
}

export function buildKubeconfigTestCandidate(
  kubeconfig: string,
  context: string,
): { body: KubeconfigTestCandidate | null; error: string } {
  if (!kubeconfig.trim()) return { body: null, error: '请粘贴或上传新的 config.yaml' }
  if (!context.trim()) return { body: null, error: '请选择新 config.yaml 中的 context' }
  return {
    body: { auth_type: 'kubeconfig', kubeconfig, context: context.trim() },
    error: '',
  }
}

export async function readFileText(file: File): Promise<string> {
  if (typeof file.text === 'function') return file.text()
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result ?? ''))
    reader.onerror = () => reject(reader.error ?? new Error('读取文件失败'))
    reader.readAsText(file)
  })
}

export function trimTrailingSlash(value: string): string {
  return value.trim().replace(/\/+$/, '')
}
