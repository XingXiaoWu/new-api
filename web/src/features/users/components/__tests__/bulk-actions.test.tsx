/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { User } from '../../types'
import { DataTableBulkActions } from '../data-table-bulk-actions'
import { UsersProvider } from '../users-provider'

const users: User[] = [2, 3].map((id) => ({
  id,
  username: `user-${id}`,
  display_name: `User ${id}`,
  role: 1,
  status: 1,
  quota: 0,
  used_quota: 0,
  request_count: 0,
  group: 'default',
}))

function Harness({ data = users }: { data?: User[] }) {
  const table = useReactTable({
    data,
    columns: [],
    getCoreRowModel: getCoreRowModel(),
    getRowId: (user) => String(user.id),
    initialState: {
      rowSelection: Object.fromEntries(
        data.map((user) => [String(user.id), true])
      ),
    },
  })
  return <DataTableBulkActions table={table} />
}

function renderBulk(data = users) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <UsersProvider>
        <Harness data={data} />
      </UsersProvider>
    </QueryClientProvider>
  )
}

function mockApi(success = true) {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        scope: 'admin.user.batch',
        methods: [{ method: '2fa', available: true }],
        oauth_providers: [],
        password_encryption_enabled: false,
      },
    },
  })
  return vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: 'batch-proof',
            scope: 'admin.user.batch',
            method: '2fa',
            expires_at: Date.now() / 1000 + 60,
          },
        },
      }
    }
    if (url === '/api/user/manage/batch') {
      return {
        data: { success, message: success ? '' : 'Batch request failed' },
      }
    }
    throw new Error(`Unexpected POST ${url}`)
  })
}

async function verify() {
  await userEvent.type(
    await screen.findByLabelText('Authenticator code or backup code'),
    '123456'
  )
  await userEvent.click(screen.getByRole('button', { name: 'Verify' }))
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

it.each([
  ['enable', 'Enable selected users'],
  ['disable', 'Disable selected users'],
  ['delete', 'Delete selected users'],
])(
  '%s sends one batch request bound to the confirmed users and action',
  async (action, label) => {
    const post = mockApi()
    renderBulk()
    await userEvent.click(screen.getByRole('button', { name: label }))
    await screen.findByRole('alertdialog')
    if (action === 'delete') {
      expect(screen.getByText(/This action cannot be undone/)).toBeVisible()
    }
    expect(post).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
    await screen.findByLabelText('Authenticator code or backup code')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(post).not.toHaveBeenCalled()
    await verify()
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/user/manage/batch',
        { user_ids: [2, 3], action },
        expect.objectContaining({
          headers: { 'X-Security-Proof': 'batch-proof' },
          singleUseAuthorization: true,
        })
      )
    )
    expect(post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'admin.user.batch',
        context: { user_ids: [2, 3], action },
      }),
      expect.anything()
    )
    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: label })
      ).not.toBeInTheDocument()
    )
  }
)

it('cancelling confirmation makes no request and preserves selection', async () => {
  const post = mockApi()
  renderBulk()
  await userEvent.click(
    screen.getByRole('button', { name: 'Delete selected users' })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(post).not.toHaveBeenCalled()
  expect(
    screen.getByRole('button', { name: 'Delete selected users' })
  ).toBeEnabled()
})

it('cancelling verification returns to confirmation without changing users', async () => {
  const post = mockApi()
  renderBulk()
  await userEvent.click(
    screen.getByRole('button', { name: 'Disable selected users' })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
  await screen.findByLabelText('Authenticator code or backup code')
  await userEvent.keyboard('{Escape}')
  await screen.findByRole('alertdialog')
  expect(post).not.toHaveBeenCalled()
})

it('a failed batch keeps selection and allows a new verified attempt', async () => {
  const post = mockApi(false)
  renderBulk()
  await userEvent.click(
    screen.getByRole('button', { name: 'Enable selected users' })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Continue' }))
  await verify()
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Continue' })).toBeEnabled()
  )
  expect(
    post.mock.calls.filter(([url]) => url === '/api/user/manage/batch')
  ).toHaveLength(1)
  await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(
    screen.getByRole('button', { name: 'Enable selected users' })
  ).toBeEnabled()
})

it.each([
  ['root', { ...users[0], role: 100 }],
  ['self', { ...users[0], id: 1 }],
  ['deleted', { ...users[0], DeletedAt: '2026-12-01T00:00:00Z' }],
])('protected %s targets disable all bulk actions', (_name, target) => {
  renderBulk([target, users[1]])
  for (const label of [
    'Enable selected users',
    'Disable selected users',
    'Delete selected users',
  ]) {
    expect(screen.getByRole('button', { name: label })).toBeDisabled()
  }
})

it('no selected users hides bulk actions', () => {
  renderBulk([])
  expect(
    screen.queryByRole('button', { name: 'Enable selected users' })
  ).not.toBeInTheDocument()
})
