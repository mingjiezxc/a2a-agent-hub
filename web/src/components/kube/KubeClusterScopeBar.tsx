import { Link } from 'react-router-dom'
import { Server } from 'lucide-react'
import {
  discoveryNamespacesSummary,
  kubeAuthTypeLabel,
  writeNamespacesSummary,
  type KubeCluster,
  type KubeOverview,
} from '../../lib/kube'
import { Badge } from '../ui/Badge'
import { buttonClasses } from '../ui/Button'
import { Field, Select } from '../ui/Field'

export function KubeClusterScopeBar({
  clusters,
  selectedCluster,
  overview,
  onSelect,
}: {
  clusters: KubeCluster[]
  selectedCluster: KubeCluster | null
  overview: KubeOverview | null
  onSelect: (clusterId: string) => void
}) {
  const writeNamespaces = overview?.write_namespaces ?? selectedCluster?.write_namespaces ?? []
  const discoveryNamespaces = overview?.discovery_namespaces ?? selectedCluster?.discovery_namespaces ?? []
  const search = selectedCluster ? `?cluster=${encodeURIComponent(selectedCluster.id)}` : ''

  return (
    <section aria-label="集群选择" className="surface-card flex flex-wrap items-end gap-x-5 gap-y-3 p-4">
      <Field label="当前集群" htmlFor="kube-cluster-selector" className="w-64 max-w-full">
        <Select
          id="kube-cluster-selector"
          value={selectedCluster?.id ?? ''}
          placeholder={selectedCluster ? undefined : '选择集群'}
          onChange={(event) => onSelect(event.target.value)}
          options={clusters.map((cluster) => ({
            value: cluster.id,
            label: cluster.built_in ? `${cluster.name}（内置）` : cluster.name,
          }))}
        />
      </Field>
      {selectedCluster ? (
        <div className="min-w-0 flex-1 space-y-1.5 pb-0.5">
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant={selectedCluster.built_in ? 'accent' : 'outline'}>
              {kubeAuthTypeLabel(selectedCluster.auth_type)}
            </Badge>
            {selectedCluster.built_in ? <Badge variant="outline">内置</Badge> : null}
            {!selectedCluster.built_in && selectedCluster.api_server ? (
              <span className="break-all font-mono text-xs text-muted">{selectedCluster.api_server}</span>
            ) : null}
          </div>
          <p className="text-xs text-muted">
            写入：{writeNamespacesSummary(writeNamespaces)} · 发现：{discoveryNamespacesSummary(discoveryNamespaces)}
          </p>
        </div>
      ) : (
        <p className="flex-1 pb-2 text-xs text-muted">
          请选择要管理的集群；选择会保留在 URL 的 <code className="font-mono">?cluster=</code> 中，可直接分享或收藏。
        </p>
      )}
      <Link
        to={{ pathname: '/kube/clusters', search }}
        className={buttonClasses('ghost', 'sm') + ' mb-0.5'}
      >
        <Server aria-hidden className="h-3.5 w-3.5" />
        管理集群
      </Link>
    </section>
  )
}
