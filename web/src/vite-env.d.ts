/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Base URL of the Grafana instance, used for trace deep links. */
  readonly VITE_GRAFANA_BASE_URL?: string
  /** Optional template with a `{traceId}` placeholder for exact trace links. */
  readonly VITE_GRAFANA_TRACE_URL_TEMPLATE?: string
}

interface ImportMeta {
  readonly env: ImportMetaEnv
}
