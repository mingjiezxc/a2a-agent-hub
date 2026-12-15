import { Route, Routes } from 'react-router-dom'
import { queryKeys } from '../lib/query-keys'
import type { Association, KubeCluster, KubeOverview } from '../lib/kube'
import { createTestQueryClient, renderWithProviders } from './harness'
import KubeAdminPage from '../pages/KubeAdminPage'
import KubeClustersPage from '../pages/KubeClustersPage'
import KubeOverviewPage from '../pages/KubeOverviewPage'
import KubeConfigPage from '../pages/KubeConfigPage'
import KubeMcpPage from '../pages/KubeMcpPage'
import KubeAssociationPage from '../pages/KubeAssociationPage'

const ADMIN_ME = {
  user: {
    id: 'u_admin',
    open_id: 'ou_admin',
    union_id: '',
    user_id: '',
    name: '管理员',
    avatar_url: '',
    email: 'admin@example.com',
    role: 'admin',
  },
  csrf_token: 'csrf',
  features: { dev_login: true, oauth_enabled: false },
  version: 'test',
}

/**
 * Renders the real Kube Admin layout with all child routes so tests exercise
 * URL-backed cluster selection, tab links and cluster-scoped pages together.
 */
export function renderKubePage(route: string) {
  const queryClient = createTestQueryClient()
  queryClient.setQueryData(queryKeys.me, ADMIN_ME)
  return renderWithProviders(
    <Routes>
      <Route path="/kube" element={<KubeAdminPage />}>
        <Route index element={<KubeOverviewPage />} />
        <Route path="clusters" element={<KubeClustersPage />} />
        <Route path="config" element={<KubeConfigPage />} />
        <Route path="mcp" element={<KubeMcpPage />} />
        <Route path="associations/:kind/:id" element={<KubeAssociationPage />} />
      </Route>
    </Routes>,
    { route, queryClient },
  )
}

export function makeCluster(overrides: Partial<KubeCluster> = {}): KubeCluster {
  return {
    id: 'incluster',
    name: '当前集群',
    auth_type: 'in_cluster',
    api_server: '',
    built_in: true,
    discovery_namespaces: [],
    write_namespaces: [],
    credential_configured: false,
    last_test_status: 'unknown',
    last_test_detail: '',
    last_tested_at: null,
    association_count: 0,
    created_at: '2026-12-15T00:00:00.000Z',
    updated_at: '2026-12-15T00:00:00.000Z',
    ...overrides,
  }
}

export function makeExternalCluster(overrides: Partial<KubeCluster> = {}): KubeCluster {
  return makeCluster({
    id: 'kcl_ext',
    name: '生产集群',
    auth_type: 'api_token',
    api_server: 'https://api.prod.example.com:6443',
    built_in: false,
    credential_configured: true,
    write_namespaces: ['team'],
    ...overrides,
  })
}

export function makeOverview(
  cluster: KubeCluster,
  overrides: Partial<KubeOverview> = {},
): KubeOverview {
  return {
    cluster_id: cluster.id,
    cluster_name: cluster.name,
    auth_type: cluster.auth_type,
    built_in: cluster.built_in,
    available: true,
    availability_error: '',
    can_write: cluster.write_namespaces.length > 0,
    write_namespaces: cluster.write_namespaces,
    discovery_namespaces: cluster.discovery_namespaces,
    ...overrides,
  }
}

export function makeAssociation(overrides: Partial<Association> = {}): Association {
  return {
    id: 'src_1',
    kind: 'kagent',
    name: 'kagent-kagent',
    cluster_id: 'incluster',
    cluster_name: '当前集群',
    namespace: 'kagent',
    status: 'ok',
    status_detail: '',
    enabled: true,
    controller_url: 'http://kagent-controller.kagent.svc.cluster.local:8083',
    console_url: '',
    gateway_name: '',
    gateway_class: '',
    sync_interval: 300,
    default_access_mode: 'restricted',
    agent_count: 2,
    missing_count: 0,
    last_synced_at: null,
    created_at: '2026-12-15T00:00:00.000Z',
    updated_at: '2026-12-15T00:00:00.000Z',
    ...overrides,
  }
}
