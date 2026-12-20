import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { apiRequest } from '@/lib/api'
import type { Account, DataResponse } from '@/lib/types'

export function useSession() {
  return useQuery({
    queryKey: ['auth', 'me'],
    queryFn: ({ signal }) => apiRequest<DataResponse<Account>>('/auth/me', { signal }),
    retry: false,
  })
}

export function useDevLogin() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (email: string) =>
      apiRequest<DataResponse<Account & { csrf_token: string }>>('/auth/dev-login', {
        method: 'POST',
        body: { email },
      }),
    onSuccess: async () => {
      await queryClient.invalidateQueries()
    },
  })
}

export function useLogout() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: () => apiRequest<void>('/auth/logout', { method: 'POST' }),
    onSuccess: async () => {
      queryClient.clear()
    },
  })
}
