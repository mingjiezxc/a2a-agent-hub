import { createContext, useContext } from 'react'
import type { KubeCluster, KubeOverview } from '../../lib/kube'

export interface KubeAdminScopeValue {
  clusters: KubeCluster[]
  clustersPending: boolean
  clustersError: unknown
  refetchClusters: () => void
  selectedCluster: KubeCluster | null
  selectedClusterId: string
  selectCluster: (clusterId: string) => void
  overview: KubeOverview | null
  overviewPending: boolean
  overviewError: unknown
  refetchOverview: () => void
}

export const KubeAdminScopeContext = createContext<KubeAdminScopeValue | null>(null)

export function useKubeAdminScope(): KubeAdminScopeValue {
  const value = useContext(KubeAdminScopeContext)
  if (!value) {
    throw new Error('useKubeAdminScope must be used inside KubeAdminPage')
  }
  return value
}

export interface KubeClusterPageScope extends KubeAdminScopeValue {
  cluster: KubeCluster
  clusterId: string
  overview: KubeOverview
}

/**
 * Hook for Kube Admin pages that always operate on the selected cluster. The
 * layout only renders those pages after clusters and the scoped overview loaded.
 */
export function useKubeClusterPage(): KubeClusterPageScope {
  const value = useKubeAdminScope()
  if (!value.selectedCluster || !value.overview) {
    throw new Error('Kube cluster scope is not ready')
  }
  return {
    ...value,
    cluster: value.selectedCluster,
    clusterId: value.selectedCluster.id,
    overview: value.overview,
  }
}
