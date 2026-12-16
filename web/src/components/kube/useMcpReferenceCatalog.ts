import { useQuery } from '@tanstack/react-query'
import { apiRequest } from '../../lib/api'
import { configMapListSchema, kubeClusterAPI, secretListSchema } from '../../lib/kube'
import { queryKeys } from '../../lib/query-keys'

export type MCPReferenceKind = 'configmap' | 'secret'

interface MCPReferenceChoices {
  names: string[]
  loading: boolean
  failed: boolean
}

export interface MCPReferenceCatalog {
  configMaps: MCPReferenceChoices
  secrets: MCPReferenceChoices
}

/** Loads ConfigMap/Secret names for the selected cluster+namespace only. */
export function useMCPReferenceCatalog(clusterId: string, namespace: string): MCPReferenceCatalog {
  const configMaps = useQuery({
    queryKey: queryKeys.kubeConfigMaps(clusterId, namespace),
    queryFn: ({ signal }) =>
      apiRequest(
        kubeClusterAPI(clusterId, `configmaps?namespace=${encodeURIComponent(namespace)}`),
        { schema: configMapListSchema, signal },
      ),
    enabled: Boolean(clusterId && namespace),
  })
  const secrets = useQuery({
    queryKey: queryKeys.kubeSecrets(clusterId, namespace),
    queryFn: ({ signal }) =>
      apiRequest(kubeClusterAPI(clusterId, `secrets?namespace=${encodeURIComponent(namespace)}`), {
        schema: secretListSchema,
        signal,
      }),
    enabled: Boolean(clusterId && namespace),
  })
  return {
    configMaps: {
      names: (configMaps.data ?? []).map((item) => item.name),
      loading: configMaps.isLoading,
      failed: configMaps.isError,
    },
    secrets: {
      names: (secrets.data ?? []).map((item) => item.name),
      loading: secrets.isLoading,
      failed: secrets.isError,
    },
  }
}
