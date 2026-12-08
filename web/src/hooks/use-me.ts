import { useEffect } from 'react'
import { useQuery } from '@tanstack/react-query'
import { apiRequest } from '../lib/api'
import { setCsrfFallback } from '../lib/csrf'
import { meSchema } from '../lib/schemas'
import { queryKeys } from '../lib/query-keys'

export function useMeQuery() {
  const query = useQuery({
    queryKey: queryKeys.me,
    queryFn: ({ signal }) =>
      apiRequest('/api/me', { schema: meSchema, signal, redirectOn401: false }),
    retry: false,
    staleTime: 60_000,
  })

  const csrfToken = query.data?.csrf_token
  useEffect(() => {
    if (csrfToken) setCsrfFallback(csrfToken)
  }, [csrfToken])

  return query
}

export function useCurrentUser() {
  const query = useMeQuery()
  return { me: query.data, user: query.data?.user, isAdmin: query.data?.user.role === 'admin' }
}
