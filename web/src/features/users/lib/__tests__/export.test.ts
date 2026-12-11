/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or (at your
option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { afterEach, expect, test } from 'vitest'

import { toCsvLine } from '@/lib/csv'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { User } from '../../types'
import { getUserCsvHeader, getUserCsvRow } from '../export'

const user: User = {
  id: 12,
  username: 'alice',
  display_name: 'Alice',
  quota: 500000,
  used_quota: 125000,
  request_count: 7,
  group: 'default',
  status: 1,
  role: 10,
}

test('exports user fields in the same order as the user export header', () => {
  expect(getUserCsvHeader((key) => key)).toEqual([
    'User ID',
    'Username',
    'Status',
    'Available Balance ($)',
    'Total Used ($)',
    'User Group',
    'Role',
  ])
  expect(getUserCsvRow(user, (key) => key)).toEqual([
    '12',
    'alice',
    'Enabled',
    '1',
    '0.25',
    'default',
    'Admin',
  ])
})

test('quotes cells and keeps spreadsheet formulas as text', () => {
  expect(toCsvLine(['=HYPERLINK("x")', 'a"b', 'two\nlines'])).toBe(
    `"'=HYPERLINK(""x"")","a""b","two\nlines"\r\n`
  )
})

afterEach(() =>
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
)

test.each([
  { data: { status: 2, role: 100 }, status: 'Disabled', role: 'Root' },
  {
    data: { DeletedAt: '2026-01-01', role: 1 },
    status: 'Deleted',
    role: 'User',
  },
  { data: { status: 9, role: 9 }, status: '9', role: '9' },
])(
  'preserves status and role labels including deleted and unknown users (%j)',
  ({ data, status, role }) => {
    const row = getUserCsvRow({ ...user, ...data }, (key) => key)
    expect(row[2]).toBe(status)
    expect(row[6]).toBe(role)
  }
)

test.each([
  {
    currency: { quotaDisplayType: 'CNY' as const, usdExchangeRate: 7.3 },
    unit: '\u00a5',
    remaining: '7.3',
    used: '1.83',
  },
  {
    currency: { quotaDisplayType: 'TOKENS' as const },
    unit: 'Tokens',
    remaining: '500000',
    used: '125000',
  },
  {
    currency: {
      quotaDisplayType: 'CUSTOM' as const,
      customCurrencySymbol: 'credits',
      customCurrencyExchangeRate: 2,
    },
    unit: 'credits',
    remaining: '2',
    used: '0.5',
  },
])(
  'exports balances in the configured currency without compact suffixes (%j)',
  ({ currency, unit, remaining, used }) => {
    useSystemConfigStore
      .getState()
      .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG, ...currency } })
    expect(getUserCsvHeader((key) => key)[3]).toBe(
      `Available Balance (${unit})`
    )
    expect(getUserCsvRow(user, (key) => key).slice(3, 5)).toEqual([
      remaining,
      used,
    ])
  }
)

test('keeps localized headers and labels while preserving names and groups', () => {
  const translations: Record<string, string> = {
    'User ID': '\u7528\u6237 ID',
    Username: '\u7528\u6237\u540d',
    Enabled: '\u5df2\u542f\u7528',
    Admin: '\u7ba1\u7406\u5458',
  }
  const t = (key: string) => translations[key] ?? key
  expect(getUserCsvHeader(t).slice(0, 2)).toEqual([
    '\u7528\u6237 ID',
    '\u7528\u6237\u540d',
  ])
  expect(getUserCsvRow(user, t)).toEqual([
    '12',
    'alice',
    '\u5df2\u542f\u7528',
    '1',
    '0.25',
    'default',
    '\u7ba1\u7406\u5458',
  ])
})
