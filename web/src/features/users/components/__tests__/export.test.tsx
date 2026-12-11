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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import type { User } from '../../types'
import { UsersPrimaryButtons } from '../users-primary-buttons'
import { UsersProvider } from '../users-provider'

const user: User = {
  id: 1,
  username: 'alice',
  display_name: 'Alice',
  quota: 500000,
  used_quota: 125000,
  request_count: 1,
  group: 'default',
  status: 1,
  role: 1,
}

function renderButtons() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <UsersProvider>
        <UsersPrimaryButtons />
      </UsersProvider>
    </QueryClientProvider>
  )
}

function captureDownloads() {
  const downloads: { filename: string; blob: Blob }[] = []
  let currentBlob: Blob
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: vi.fn((blob: Blob) => {
        currentBlob = blob
        return 'blob:user-export'
      }),
      revokeObjectURL: vi.fn(),
    })
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (
    this: HTMLAnchorElement
  ) {
    downloads.push({ filename: this.download, blob: currentBlob })
  })
  return downloads
}

function readBlob(blob: Blob): Promise<ArrayBuffer> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener(
      'load',
      () => resolve(reader.result as ArrayBuffer),
      { once: true }
    )
    reader.addEventListener('error', () => reject(reader.error), { once: true })
    reader.readAsArrayBuffer(blob)
  })
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

test('export downloads every page with only the seven requested columns and a UTF-8 BOM', async () => {
  const downloads = captureDownloads()
  const success = vi.spyOn(toast, 'success').mockImplementation(() => 1)
  const users = Array.from({ length: 101 }, (_, index) => ({
    ...user,
    id: index + 1,
    username: `user-${index + 1}`,
  }))
  const get = vi.spyOn(api, 'get').mockImplementation(async (_url, config) => {
    const params = config?.params as { p?: number } | undefined
    const p = params?.p ?? 1
    return {
      data: {
        success: true,
        data: { items: users.slice((p - 1) * 100, p * 100), total: 101 },
      },
    }
  })
  renderButtons()
  await userEvent.click(screen.getByRole('button', { name: 'Export' }))
  await waitFor(() => expect(downloads).toHaveLength(1))
  expect(get).toHaveBeenCalledTimes(2)
  expect(get).toHaveBeenNthCalledWith(
    2,
    '/api/user/',
    expect.objectContaining({
      params: { p: 2, page_size: 100, sort_by: 'id', sort_order: 'asc' },
    })
  )
  const bytes = new Uint8Array(await readBlob(downloads[0].blob))
  expect(bytes.slice(0, 3)).toEqual(new Uint8Array([0xef, 0xbb, 0xbf]))
  const content = new TextDecoder().decode(bytes)
  const rows = content.trimEnd().split('\r\n')
  expect(rows).toHaveLength(102)
  expect(rows[0]).toBe(
    '"User ID","Username","Status","Available Balance ($)","Total Used ($)","User Group","Role"'
  )
  expect(rows.at(-1)).toBe(
    '"101","user-101","Enabled","1","0.25","default","User"'
  )
  expect(downloads[0].filename).toMatch(/^users-\d{4}-\d{2}-\d{2}\.csv$/)
  expect(success).toHaveBeenCalledWith('Exported 101 users')
})

test('disables export while loading and aborts the request on navigation', async () => {
  captureDownloads()
  let signal: AbortSignal | undefined
  vi.spyOn(api, 'get').mockImplementation((_url, config) => {
    signal = config?.signal as AbortSignal
    return new Promise(() => {})
  })
  const view = renderButtons()
  const button = screen.getByRole('button', { name: 'Export' })
  await userEvent.click(button)
  expect(button).toBeDisabled()
  expect(button).toHaveAttribute('aria-busy', 'true')
  view.unmount()
  expect(signal?.aborted).toBe(true)
})

test.each([
  { success: false, message: 'Not authorized' },
  { success: true },
  { success: true, data: { items: [], total: 101 } },
])(
  'a failed or missing page never downloads a partial CSV (%j)',
  async (response) => {
    const downloads = captureDownloads()
    const error = vi.spyOn(toast, 'error').mockImplementation(() => 1)
    const get = vi.spyOn(api, 'get')
    get.mockResolvedValueOnce({
      data: { success: true, data: { items: [user], total: 101 } },
    })
    get.mockResolvedValueOnce({ data: response })
    renderButtons()
    await userEvent.click(screen.getByRole('button', { name: 'Export' }))
    await waitFor(() => expect(error).toHaveBeenCalledTimes(1))
    expect(downloads).toHaveLength(0)
    expect(screen.getByRole('button', { name: 'Export' })).toBeEnabled()
  }
)

test('an empty user list exports a header with no invented users', async () => {
  const downloads = captureDownloads()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [], total: 0 } },
  })
  renderButtons()
  await userEvent.click(screen.getByRole('button', { name: 'Export' }))
  await waitFor(() => expect(downloads).toHaveLength(1))
  const content = new TextDecoder().decode(await readBlob(downloads[0].blob))
  expect(content.trimEnd().split('\r\n')).toHaveLength(1)
})
