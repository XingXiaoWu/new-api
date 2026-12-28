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
import { afterEach, describe, expect, test, vi } from 'vitest'

import type { TaskArtifact, TaskLog } from '../../types'
import { TaskArtifactsCell } from '../task-artifacts'

function taskLog(overrides: Partial<TaskLog> = {}): TaskLog {
  return {
    id: 1,
    user_id: 7,
    platform: 'alibaba',
    task_id: 'task-public',
    action: 'text_to_image',
    channel_id: 357,
    group: 'default',
    quota: 25000,
    submit_time: 1,
    status: 'SUCCESS',
    admin_info: {
      task_plugin: {
        key: 'alibaba',
        name: 'Alibaba Bailian',
        version: '1.4.0',
      },
    },
    ...overrides,
  }
}

function renderCell(log: TaskLog, artifacts?: TaskArtifact[]) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  if (artifacts) {
    queryClient.setQueryData(['usage-logs', 'task-artifacts', log.task_id], {
      artifacts,
    })
  }
  return render(
    <QueryClientProvider client={queryClient}>
      <TaskArtifactsCell log={log} />
    </QueryClientProvider>
  )
}

describe('task artifacts cell', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  const video: TaskArtifact = {
    key: 'video',
    type: 'video',
    content_url:
      'https://gateway.example/v1/tasks/task-public/artifacts/video/content?access=mock',
  }

  test('chooses the destination before requesting video bytes and writes before the response ends', async () => {
    const user = userEvent.setup()
    let resolve!: (handle: FileSystemFileHandle) => void
    const promise = new Promise<FileSystemFileHandle>((choose) => {
      resolve = choose
    })
    const pick = vi.fn(() => promise)
    vi.stubGlobal('showSaveFilePicker', pick)
    const write = vi.fn()
    const close = vi.fn()
    const success = vi.spyOn(toast, 'success')
    const destination = new WritableStream({ write, close })
    const source = new TransformStream<Uint8Array, Uint8Array>()
    const writer = source.writable.getWriter()
    const request = vi.fn().mockResolvedValue(
      new Response(source.readable, {
        headers: { 'Content-Type': 'video/mp4' },
      })
    )
    vi.stubGlobal('fetch', request)
    renderCell(taskLog({ action: 'text_to_video' }), [video])
    await user.click(screen.getByRole('button', { name: 'Artifacts' }))
    const button = screen.getByRole('button', { name: 'Download' })
    await user.click(button)
    expect(pick).toHaveBeenCalledWith({ suggestedName: 'video.mp4' })
    expect(request).not.toHaveBeenCalled()
    resolve({ createWritable: async () => destination } as FileSystemFileHandle)
    await writer.write(new Uint8Array([1, 2, 3]))
    await waitFor(() => expect(write).toHaveBeenCalledTimes(1))
    expect(close).not.toHaveBeenCalled()
    expect(success).not.toHaveBeenCalled()
    expect(button).toBeDisabled()
    await writer.close()
    await waitFor(() => expect(button).toBeEnabled())
    expect(close).toHaveBeenCalledOnce()
    expect(success).toHaveBeenCalledWith('Download complete')
    expect(button).toHaveAccessibleName('Downloaded')
  })

  test('cancelling the save dialog makes no download request', async () => {
    const user = userEvent.setup()
    const request = vi.fn()
    vi.stubGlobal('fetch', request)
    vi.stubGlobal(
      'showSaveFilePicker',
      vi.fn().mockRejectedValue(new DOMException('Cancelled', 'AbortError'))
    )
    const error = vi.spyOn(toast, 'error')
    const success = vi.spyOn(toast, 'success')
    renderCell(taskLog({ action: 'text_to_video' }), [video])
    await user.click(screen.getByRole('button', { name: 'Artifacts' }))
    const button = screen.getByRole('button', { name: 'Download' })
    await user.click(button)
    expect(button).toBeEnabled()
    expect(request).not.toHaveBeenCalled()
    expect(error).not.toHaveBeenCalled()
    expect(success).not.toHaveBeenCalled()
    expect(button).toHaveAccessibleName('Download')
  })

  test('video preview stays in the dialog and Download saves the bytes without opening a tab', async () => {
    const user = userEvent.setup()
    const request = vi.fn().mockResolvedValue(
      new Response('video bytes', {
        headers: { 'Content-Type': 'video/mp4' },
      })
    )
    vi.stubGlobal('fetch', request)
    const createObjectURL = vi.fn(() => 'blob:video-download')
    vi.stubGlobal(
      'URL',
      Object.assign(class extends URL {}, {
        createObjectURL,
        revokeObjectURL: vi.fn(),
      })
    )
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => {})
    renderCell(taskLog({ action: 'text_to_video' }), [video])
    await user.click(screen.getByRole('button', { name: 'Artifacts' }))
    const preview = screen.getByRole('dialog').querySelector('video')
    expect(preview).toHaveAttribute('src', video.content_url)
    expect(request).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Download' }))
    await waitFor(() => expect(click).toHaveBeenCalledTimes(1))
    expect(request).toHaveBeenCalledWith(video.content_url, {
      credentials: 'omit',
      referrerPolicy: 'no-referrer',
    })
    expect(createObjectURL).toHaveBeenCalledWith(
      expect.objectContaining({ size: 11, type: 'video/mp4' })
    )
    expect(click.mock.contexts[0]).toMatchObject({
      download: 'video.mp4',
      href: 'blob:video-download',
      target: '',
    })
    expect(preview).toBeInTheDocument()
    expect(
      await screen.findByRole('button', {
        name: 'Sent to browser for download',
      })
    ).toBeEnabled()
  })

  test('a failed video download can be retried without navigating or saving an error page', async () => {
    const user = userEvent.setup()
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(new Response('expired', { status: 403 }))
    )
    const error = vi.spyOn(toast, 'error')
    const click = vi
      .spyOn(HTMLAnchorElement.prototype, 'click')
      .mockImplementation(() => {})
    renderCell(taskLog({ action: 'text_to_video' }), [video])
    await user.click(screen.getByRole('button', { name: 'Artifacts' }))
    const download = screen.getByRole('button', { name: 'Download' })
    await user.click(download)
    await waitFor(() =>
      expect(error).toHaveBeenCalledWith('Failed to load artifacts')
    )
    expect(download).toBeEnabled()
    expect(click).not.toHaveBeenCalled()
  })

  test('given a synchronous result the gateway did not retain, a hint replaces the artifacts button', () => {
    renderCell(taskLog({ result_discarded: true }))

    expect(screen.getByText('Result not retained')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: /Artifacts/ })
    ).not.toBeInTheDocument()
  })

  test('given a retained successful plugin task, the artifacts button is offered', () => {
    renderCell(taskLog())

    expect(screen.getByRole('button', { name: /Artifacts/ })).toBeVisible()
    expect(screen.queryByText('Result not retained')).not.toBeInTheDocument()
  })

  test('given an unfinished task, neither the button nor the hint is shown', () => {
    renderCell(taskLog({ status: 'IN_PROGRESS', result_discarded: true }))

    expect(screen.getByText('-')).toBeVisible()
    expect(screen.queryByText('Result not retained')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /Artifacts/ })
    ).not.toBeInTheDocument()
  })
})
