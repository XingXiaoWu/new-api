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
import type { Row } from '@tanstack/react-table'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { channelSchema, type Channel } from '../../types'
import { ChannelsDialogs } from '../channels-dialogs'
import { ChannelsProvider } from '../channels-provider'
import { DataTableRowActions } from '../data-table-row-actions'
import { ModelSyncDialog } from '../dialogs/model-sync-dialog'

const originalAuth = useAuthStore.getState().auth
const channel = channelSchema.parse({
  id: 3,
  name: 'Sample channel',
  type: 61,
  key: '',
  status: 1,
  created_time: 1,
  test_time: 0,
  response_time: 0,
  balance_updated_time: 0,
  setting: JSON.stringify({ task_plugin_key: 'sample' }),
})
const item = {
  alias: 'image-alias',
  upstream_id: 'upstream-123',
  billing_expr: 'tier("example", 2)',
  description: '<b>Sample price</b>',
}
const preview = { version: 'v1', items: [item], conflicts: [] }
const success = { data: { success: true, data: preview } }
const sync = { name: 'Sync Upstream Models' }
const apply = { name: 'Apply Sync' }
const retry = { name: 'Preview again' }

const scheduleResponse = (enabled: boolean, interval_minutes: number) => ({
  data: { success: true, data: { enabled, interval_minutes } },
})

beforeEach(() => {
  vi.spyOn(api, 'get').mockImplementation(async (url) =>
    url.endsWith('/model_sync/schedule')
      ? scheduleResponse(false, 60)
      : { data: { success: true, data: [] } }
  )
})

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

async function openMenu(row: Channel, root: boolean, modelSync?: boolean) {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 1,
        username: 'tester',
        role: root ? ROLE.SUPER_ADMIN : ROLE.ADMIN,
      },
    },
  })
  const client = new QueryClient()
  client.setQueryData(
    ['task-plugin-options'],
    [
      { key: 'sample', name: 'Sample', models: [], modelSync },
      { key: 'other', name: 'Other', models: [], modelSync: true },
    ]
  )
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <TooltipProvider>
          <DataTableRowActions row={{ original: row } as Row<Channel>} />
          <ChannelsDialogs />
        </TooltipProvider>
      </ChannelsProvider>
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Open menu' }))
  expect(
    await screen.findByRole('menuitem', { name: 'Fetch Models' })
  ).toBeVisible()
  return { client, user }
}

test.each([
  {
    name: 'ordinary channel',
    row: { ...channel, type: 1 },
    root: true,
    modelSync: true,
  },
  {
    name: 'unsaved channel',
    row: { ...channel, id: 0 },
    root: true,
    modelSync: true,
  },
  { name: 'non-root admin', row: channel, root: false, modelSync: true },
  { name: 'unsupported plugin', row: channel, root: true, modelSync: false },
  {
    name: 'missing capability',
    row: channel,
    root: true,
    modelSync: undefined,
  },
])(
  'hides sync for $name even with cached plugin options',
  async ({ row, root, modelSync }) => {
    await openMenu(row, root, modelSync)
    expect(screen.queryByRole('menuitem', sync)).not.toBeInTheDocument()
  }
)

test('root reviews the exact mapping, then applies only its version once', async () => {
  let finish!: () => void
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce(success)
    .mockImplementationOnce(async () => {
      await pending
      return success
    })
  const { user, client } = await openMenu(channel, true, true)
  const invalidate = vi.spyOn(client, 'invalidateQueries')
  await user.click(await screen.findByRole('menuitem', sync))
  const button = await screen.findByRole('button', apply)
  expect(screen.getByText(/image-alias/)).toBeVisible()
  expect(screen.getByText(item.upstream_id)).toBeVisible()
  expect(screen.getByText(item.billing_expr)).toBeVisible()
  expect(screen.getByText(item.description)).toBeVisible()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/3/model_sync/preview',
    undefined,
    expect.objectContaining({ signal: expect.any(AbortSignal) })
  )
  await user.dblClick(button)
  expect(button).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
  expect(post).toHaveBeenCalledTimes(2)
  expect(post).toHaveBeenLastCalledWith(
    '/api/channel/3/model_sync/apply',
    { version: 'v1' },
    expect.anything()
  )
  finish()
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ['channels'] })
})

function renderDialog() {
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ModelSyncDialog channel={channel} onClose={vi.fn()} />
    </QueryClientProvider>
  )
  return user
}

test.each([
  {
    data: { ...preview, conflicts: ['Manual mapping'] },
    message: 'Manual mapping',
  },
  {
    data: { ...preview, items: [] },
    message: 'No models returned by the upstream',
  },
  { data: { ...preview, version: ' ' }, message: 'Invalid response' },
  {
    data: { ...preview, items: [{ alias: 'incomplete' }] },
    message: 'Invalid response',
  },
])(
  'blocks apply and allows a fresh preview: $message',
  async ({ data, message }) => {
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValueOnce({ data: { success: true, data } })
      .mockResolvedValueOnce(success)
    const user = renderDialog()
    expect(await screen.findByText(message)).toBeVisible()
    expect(screen.queryByRole('button', apply)).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', retry))
    expect(await screen.findByRole('button', apply)).toBeEnabled()
    expect(post.mock.calls.map(([url]) => url)).toEqual(
      Array(2).fill('/api/channel/3/model_sync/preview')
    )
  }
)

test('network failure and rejected apply require re-preview, never auto-retry', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(new Error('Offline'))
    .mockResolvedValueOnce(success)
    .mockResolvedValueOnce({
      data: { success: false, message: 'Version changed' },
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { ...preview, version: 'v2' } },
    })
    .mockResolvedValueOnce(success)
  const user = renderDialog()
  expect(await screen.findByText('Offline')).toBeVisible()
  await user.click(screen.getByRole('button', retry))
  await user.click(await screen.findByRole('button', apply))
  expect(await screen.findByText('Version changed')).toBeVisible()
  expect(screen.queryByRole('button', apply)).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', retry))
  await user.click(await screen.findByRole('button', apply))
  expect(post).toHaveBeenCalledTimes(5)
  expect(post).toHaveBeenLastCalledWith(
    '/api/channel/3/model_sync/apply',
    { version: 'v2' },
    expect.anything()
  )
})

test('saves a per-channel schedule without applying the preview', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue(success)
  const put = vi.spyOn(api, 'put').mockResolvedValue(scheduleResponse(true, 15))
  const user = renderDialog()
  const toggle = await screen.findByRole('switch', {
    name: 'Auto Sync Upstream Models',
  })
  expect(toggle).not.toBeChecked()
  await user.click(toggle)
  const minutes = screen.getByRole('spinbutton', {
    name: 'Sync interval (minutes)',
  })
  const save = screen.getByRole('button', { name: 'Save Settings' })
  expect(minutes).toHaveValue(60)
  for (const bad of ['0', '1.5', '525601']) {
    await user.clear(minutes)
    await user.type(minutes, bad)
    expect(save).toBeDisabled()
  }
  await user.clear(minutes)
  await user.type(minutes, '15')
  await user.click(save)
  await waitFor(() =>
    expect(put).toHaveBeenCalledExactlyOnceWith(
      '/api/channel/3/model_sync/schedule',
      { enabled: true, interval_minutes: 15 },
      expect.anything()
    )
  )
  expect(post).toHaveBeenCalledTimes(1)
  expect(save).toBeDisabled()
  expect(minutes).toHaveValue(15)
})

test('can turn off a schedule even when preview fails', async () => {
  vi.mocked(api.get).mockResolvedValueOnce(scheduleResponse(true, 7))
  vi.spyOn(api, 'post').mockRejectedValue(new Error('Offline'))
  const put = vi.spyOn(api, 'put').mockResolvedValue(scheduleResponse(false, 7))
  const user = renderDialog()
  expect(await screen.findByText('Offline')).toBeVisible()
  await user.click(await screen.findByRole('switch'))
  await user.click(screen.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/3/model_sync/schedule',
      { enabled: false, interval_minutes: 7 },
      expect.anything()
    )
  )
})
