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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { userFormSchema } from '../../lib/user-form'
import type { User } from '../../types'
import { UsersMutateDrawer } from '../users-mutate-drawer'
import { UsersProvider } from '../users-provider'

const target: User = {
  id: 2,
  username: 'usage-owner',
  display_name: 'Usage owner',
  role: 1,
  status: 1,
  quota: 5000000,
  used_quota: 1250000,
  request_count: 3,
  group: 'default',
}
const clients: QueryClient[] = []

function renderDrawer(create = false) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/authz/catalog') {
      return { data: { success: true, data: { resources: [], roles: [] } } }
    }
    if (url === '/api/group/') {
      return { data: { success: true, data: ['default'] } }
    }
    return { data: { success: true, data: target } }
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <UsersProvider>
        <UsersMutateDrawer
          open
          onOpenChange={() => undefined}
          currentRow={create ? undefined : target}
        />
      </UsersProvider>
    </QueryClientProvider>
  )
  return put
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: DEFAULT_CURRENCY_CONFIG })
})

it.each([
  ['USD', 1, 2.5, '3.25', 1625000],
  ['CNY', 7, 17.5, '21', 1500000],
  ['TOKENS', 1, 1250000, '123', 123],
] as const)(
  'editing historical usage in %s saves converted quota units',
  async (quotaDisplayType, usdExchangeRate, initial, amount, expected) => {
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...DEFAULT_CURRENCY_CONFIG,
        quotaDisplayType,
        usdExchangeRate,
      },
    })
    const put = renderDrawer()
    const input = await screen.findByRole('spinbutton', {
      name: /Historical used quota/,
    })
    await waitFor(() => expect(input).toHaveValue(initial))
    await userEvent.clear(input)
    await userEvent.type(input, amount)
    await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/user/',
        expect.objectContaining({ id: 2, used_quota: expected }),
        expect.anything()
      )
    )
  }
)

it('saving an unchanged historical quota omits it to preserve concurrent usage', async () => {
  const put = renderDrawer()
  const input = await screen.findByRole('spinbutton', {
    name: /Historical used quota/,
  })
  await waitFor(() => expect(input).toHaveValue(2.5))
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0][1]).not.toHaveProperty('used_quota')
  expect(put.mock.calls[0][1]).not.toHaveProperty('quota')
})

it('setting historical usage to zero sends an explicit zero', async () => {
  const put = renderDrawer()
  const input = await screen.findByRole('spinbutton', {
    name: /Historical used quota/,
  })
  await waitFor(() => expect(input).toHaveValue(2.5))
  await userEvent.clear(input)
  await userEvent.type(input, '0')
  await userEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0][1]).toHaveProperty('used_quota', 0)
})

it.each([-1, Number.NaN, Number.POSITIVE_INFINITY, Number.MAX_VALUE])(
  'invalid historical usage %s is rejected by the form',
  (value) => {
    expect(
      userFormSchema.safeParse({
        username: 'member',
        used_quota_dollars: value,
      }).success
    ).toBe(false)
  }
)

it('creating a user hides the historical usage field', async () => {
  renderDrawer(true)
  await screen.findByLabelText('Username')
  expect(
    screen.queryByRole('spinbutton', { name: /Historical used quota/ })
  ).not.toBeInTheDocument()
})
