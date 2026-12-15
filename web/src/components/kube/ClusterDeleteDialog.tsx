import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { apiRequest, describeApiError } from '../../lib/api'
import { queryKeys } from '../../lib/query-keys'
import type { KubeCluster } from '../../lib/kube'
import { Button } from '../ui/Button'
import { Modal } from '../ui/Dialog'
import { InlineAlert } from '../ui/Feedback'
import { useToast } from '../ui/Toast'
import { useKubeAdminScope } from './KubeClusterContext'

export function ClusterDeleteDialog({
  cluster,
  onClose,
}: {
  cluster: KubeCluster
  onClose: () => void
}) {
  const queryClient = useQueryClient()
  const scope = useKubeAdminScope()
  const { notify } = useToast()
  const [error, setError] = useState('')
  const blocked = cluster.built_in || cluster.association_count > 0

  const remove = useMutation({
    mutationFn: () =>
      apiRequest<null>(`/api/kube/clusters/${encodeURIComponent(cluster.id)}`, { method: 'DELETE' }),
    onSuccess: () => {
      if (scope.selectedClusterId === cluster.id) {
        scope.selectCluster('')
      }
      void queryClient.cancelQueries({ queryKey: queryKeys.kubeCluster(cluster.id) })
      queryClient.removeQueries({ queryKey: queryKeys.kubeCluster(cluster.id) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.kubeClusters })
      notify({
        title: '集群已删除',
        description: `已删除连接「${cluster.name}」；不会删除远端集群资源。`,
        variant: 'success',
      })
      onClose()
    },
    onError: (mutationError) => setError(describeApiError(mutationError)),
  })

  return (
    <Modal
      open
      onOpenChange={(open) => {
        if (!open && !remove.isPending) onClose()
      }}
      title="删除集群？"
      description={`将删除连接「${cluster.name}」。Hub 不会删除远端集群资源、Agent、会话或 ACL。`}
      size="md"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={remove.isPending}>
            取消
          </Button>
          <Button
            variant="danger"
            loading={remove.isPending}
            disabled={blocked}
            onClick={() => remove.mutate()}
          >
            删除集群
          </Button>
        </>
      }
    >
      <div className="space-y-3">
        {cluster.built_in ? (
          <InlineAlert tone="warning" title="内置集群不可删除">
            内置集群连接由 Hub 部署提供并使用 Pod 的 ServiceAccount，不能删除；可编辑其名称与命名空间。
          </InlineAlert>
        ) : null}
        {cluster.association_count > 0 ? (
          <InlineAlert tone="warning" title={`仍有 ${cluster.association_count} 个关联`}>
            该集群仍有 {cluster.association_count} 个 Kagent/Agentgateway 关联，无法删除。请先在「总览与关联」中解除这些关联，再回来删除集群。
          </InlineAlert>
        ) : null}
        {!blocked ? (
          <InlineAlert tone="warning" title="此操作不可撤销">
            删除后需要重新添加凭据才能再次连接；远端集群内的资源不受影响。
          </InlineAlert>
        ) : null}
        {error ? (
          <InlineAlert tone="danger" title="删除失败">
            {error}
          </InlineAlert>
        ) : null}
      </div>
    </Modal>
  )
}
