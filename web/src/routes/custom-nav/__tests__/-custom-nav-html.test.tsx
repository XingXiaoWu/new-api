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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { Route as CustomNavRoute } from '../$tabId'

vi.mock('@/components/layout', () => ({
  PublicLayout: ({ children }: { children: React.ReactNode }) => (
    <main>{children}</main>
  ),
}))

test('an HTML navigation tab renders its style rules inside its content', async () => {
  const css = '.custom-sample { color: rgb(21, 87, 149); }'
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClient.setQueryData(STATUS_QUERY_KEY, {
    HeaderNavModules: {
      customTabs: [
        {
          id: 'custom-html',
          title: 'Custom HTML',
          type: 'html',
          content: `<style>${css}</style><p class="custom-sample">Styled content</p>`,
        },
      ],
    },
  })

  const rootRoute = createRootRoute()
  const customRoute = CustomNavRoute.update({
    id: '/custom-nav/$tabId',
    path: '/custom-nav/$tabId',
    getParentRoute: () => rootRoute,
  } as never)
  const router = createRouter({
    routeTree: rootRoute.addChildren([customRoute]),
    scrollRestoration: false,
    history: createMemoryHistory({
      initialEntries: ['/custom-nav/custom-html'],
    }),
  })

  await router.load()
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  const main = screen.getByRole('main')
  const root = [...main.children].find((child) => child.shadowRoot)?.shadowRoot
  expect(root?.querySelector('.custom-sample')).toHaveTextContent(
    'Styled content'
  )
  expect(
    [...(root?.querySelectorAll('style') ?? [])].map(
      (style) => style.textContent
    )
  ).toContain(css)
  expect(main.querySelector('style')).toBeNull()
})
