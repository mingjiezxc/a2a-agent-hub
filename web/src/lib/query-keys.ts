/** Central query keys so invalidations never drift. */
export const queryKeys = {
  me: ['me'] as const,
  authConfig: ['auth-config'] as const,
  agents: ['agents'] as const,
  agent: (id: string) => ['agents', id] as const,
  kubeClusters: ['kube-clusters'] as const,
  kubeCluster: (clusterId: string) => ['kube', clusterId] as const,
  kubeOverview: (clusterId: string) => ['kube', clusterId, 'overview'] as const,
  kubeDiscovery: (clusterId: string) => ['kube', clusterId, 'discovery'] as const,
  kubeAssociations: (clusterId: string) => ['kube', clusterId, 'associations'] as const,
  kubeAssociation: (clusterId: string, kind: string, id: string) =>
    ['kube', clusterId, 'associations', kind, id] as const,
  kubeScheduledRuns: (clusterId: string, associationId: string) =>
    ['kube', clusterId, 'associations', 'kagent', associationId, 'scheduled-runs'] as const,
  kubeCatalog: (clusterId: string, type: string) => ['kube', clusterId, 'catalog', type] as const,
  kubeResources: (clusterId: string, type: string, association: string) =>
    ['kube', clusterId, 'resources', type, association] as const,
  kubeResource: (clusterId: string, type: string, association: string, namespace: string, name: string) =>
    ['kube', clusterId, 'resources', type, association, namespace, name] as const,
  kubeConfigMaps: (clusterId: string, namespace: string) =>
    ['kube', clusterId, 'configmaps', namespace] as const,
  kubeConfigMap: (clusterId: string, namespace: string, name: string) =>
    ['kube', clusterId, 'configmaps', namespace, name] as const,
  kubeConfigMapKeys: (clusterId: string, namespace: string, name: string) =>
    ['kube', clusterId, 'configmaps', namespace, name, 'keys'] as const,
  kubeSecrets: (clusterId: string, namespace: string) =>
    ['kube', clusterId, 'secrets', namespace] as const,
  kubeSecretKeys: (clusterId: string, namespace: string, name: string) =>
    ['kube', clusterId, 'secrets', namespace, name, 'keys'] as const,
  kubeMcpTemplates: ['kube-mcp-templates'] as const,
  kubeMcpList: (clusterId: string) => ['kube', clusterId, 'mcp-services'] as const,
  kubeMcp: (clusterId: string, namespace: string, name: string) =>
    ['kube', clusterId, 'mcp-services', namespace, name] as const,
  agentAccess: (agentId: string) => ['agents', agentId, 'access'] as const,
  a2aCli: (agentId: string) => ['agents', agentId, 'a2a-cli'] as const,
  groups: ['groups'] as const,
  group: (id: string) => ['groups', id] as const,
  mcpServers: (agentId: string) => ['agents', agentId, 'mcp-servers'] as const,
  conversations: (agentId: string) => ['conversations', agentId || 'all'] as const,
  conversation: (id: string) => ['conversation', id] as const,
  larkApps: ['lark-apps'] as const,
  credentials: ['credentials'] as const,
  virtualTokens: ['virtual-tokens'] as const,
  users: (query: string) => ['users', query] as const,
  audit: (query: string) => ['audit', query] as const,
  usageSummary: (query: string) => ['usage-summary', query] as const,
  usageEvents: (query: string) => ['usage-events', query] as const,
  health: ['health'] as const,
  ready: ['ready'] as const,
}
