import { useQuery } from '@tanstack/react-query'
import { apiRequest } from '../lib/api'
import { queryKeys } from '../lib/query-keys'
import { userListSchema } from '../lib/schemas'

/**
 * Admin user picker for ACL lists. The endpoint only allows admin callers, so
 * queries stay disabled until the admin starts typing a name or email.
 */
export function useUsersQuery(search: string, limit = 50) {
  const keyword = search.trim()
  return useQuery({
    queryKey: queryKeys.users(keyword),
    queryFn: ({ signal }) =>
      apiRequest('/api/users', {
        schema: userListSchema,
        query: { q: keyword, limit },
        signal,
      }),
    enabled: keyword.length > 0,
    staleTime: 30_000,
  })
}

/**
 * Full user directory for the admin user-management page. The picker above stays
 * disabled until a keyword is typed, so both can share the ['users', ''] key
 * without racing: only this query fetches the unfiltered list.
 */
export function useUserDirectoryQuery(limit = 500) {
  return useQuery({
    queryKey: queryKeys.users(''),
    queryFn: ({ signal }) =>
      apiRequest('/api/users', {
        schema: userListSchema,
        query: { limit },
        signal,
      }),
    staleTime: 30_000,
  })
}
