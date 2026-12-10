import { useQuery } from '@tanstack/react-query'
import { apiRequest } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { groupListSchema, groupSchema } from '../lib/schemas'

/** Admin group directory: the editor page and the agent ACL panel both use it. */
export function useGroupsQuery() {
  return useQuery({
    queryKey: queryKeys.groups,
    queryFn: ({ signal }) => apiRequest('/api/groups', { schema: groupListSchema, signal }),
    staleTime: 15_000,
  })
}

/** One group with its resolved members. */
export function useGroupQuery(id: string, enabled = true) {
  return useQuery({
    queryKey: queryKeys.group(id),
    queryFn: ({ signal }) =>
      apiRequest(`/api/groups/${encodeURIComponent(id)}`, { schema: groupSchema, signal }),
    enabled: enabled && id.length > 0,
    staleTime: 15_000,
  })
}
