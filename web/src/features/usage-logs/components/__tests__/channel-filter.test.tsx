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
import {
  createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider,
} from '@tanstack/react-router'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { CommonLogsFilterBar } from '../common-logs-filter-bar'
import { UsageLogsProvider } from '../usage-logs-provider'

const pointerCaptureDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'setPointerCapture'
)

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: vi.fn(),
  })
})

function FilterFixture() {
  const table = useReactTable({ data: [], columns: [], getCoreRowModel: getCoreRowModel() })
  return <UsageLogsProvider><CommonLogsFilterBar table={table} /></UsageLogsProvider>
}

async function renderFilter(initialEntry = '/usage-logs/common?page=3', role = 10) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'viewer', role })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/channel') {
      const items = (config?.params as { p?: number } | undefined)?.p === 1
        ? [{ id: 9, name: 'Primary' }, { id: 12, name: 'Backup' }]
        : [{ id: 15, name: 'Disabled channel with a very long name' }]
      return { data: { success: true, data: { items, total: 3 } } }
    }
    if (url === '/api/group/') return { data: { success: true, data: ['default'] } }
    return { data: { success: true, data: { quota: 0, rpm: 0, tpm: 0 } } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth, path: '/usage-logs/$section', component: FilterFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  if (window.matchMedia('(max-width: 640px)').matches) {
    await screen.findByRole('button', { name: /^Filter$/ })
  } else {
    await screen.findByRole('button', { name: /^Search$/ })
  }
  return { router, get }
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  if (pointerCaptureDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'setPointerCapture',
      pointerCaptureDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
  }
})

it('searches channels by name, selects multiple options and applies them to statistics only after Search', async () => {
  const { router, get } = await renderFilter()
  await userEvent.click(screen.getByRole('button', { name: 'Expand' }))
  const input = screen.getByRole('combobox', { name: 'Channel' })
  await userEvent.click(input)
  await userEvent.type(input, 'primary')
  await userEvent.click(await screen.findByRole('option', { name: '#9 Primary' }))
  await screen.findByText('1 selected')
  await userEvent.type(input, 'backup')
  await userEvent.click(await screen.findByRole('option', { name: '#12 Backup' }))
  await screen.findByText('2 selected')
  expect(screen.getByText('2 selected')).toBeVisible()
  expect(router.state.location.search).not.toHaveProperty('channel')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() => expect(router.state.location.search).toMatchObject({ channel: '9,12', page: 1 }))
  await waitFor(() => expect(get.mock.calls.some(([url]) =>
    String(url).startsWith('/api/log/stat?') &&
    new URL(String(url), 'http://localhost').searchParams.get('channel') === '9,12'
  )).toBe(true))
  expect(get).toHaveBeenCalledWith('/api/channel', { params: { p: 2, page_size: 100 } })
  await userEvent.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() => expect(router.state.location.search).not.toHaveProperty('channel'))
})

it('preserves and applies a historical channel missing from the current options', async () => {
  const { router } = await renderFilter('/usage-logs/common?channel=999')
  await userEvent.click(screen.getByRole('button', { name: /Expand/ }))
  expect(screen.getByText('1 selected')).toBeVisible()
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() => expect(router.state.location.search).toMatchObject({ channel: '999', page: 1 }))
})

it('keeps the multi-select inside the mobile filter dialog and submits selected channels', async () => {
  const original = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...original(query), matches: query === '(max-width: 640px)',
  }))
  const { router } = await renderFilter()
  await userEvent.click(screen.getByRole('button', { name: /^Filter$/ }))
  const dialog = screen.getByRole('dialog')
  const input = within(dialog).getByRole('combobox', { name: 'Channel' })
  await userEvent.click(input)
  await userEvent.click(await within(dialog).findByRole('option', { name: '#9 Primary' }))
  await userEvent.click(await within(dialog).findByRole('option', { name: '#15 Disabled channel with a very long name' }))
  await userEvent.tab()
  await screen.findByRole('button', { name: 'Search' })
  await userEvent.click(within(dialog).getByRole('button', { name: 'Search' }))
  await waitFor(() => expect(router.state.location.search).toMatchObject({ channel: '9,15', page: 1 }))
  await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
})

it('does not load or show administrator channel options in the personal view', async () => {
  const { get } = await renderFilter('/usage-logs/common', 1)
  await userEvent.click(screen.getByRole('button', { name: 'Expand' }))
  expect(screen.queryByRole('combobox', { name: 'Channel' })).not.toBeInTheDocument()
  expect(get.mock.calls.some(([url]) => url === '/api/channel')).toBe(false)
})

