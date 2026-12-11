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
import { formatQuotaWithCurrency, getCurrencyDisplay } from '@/lib/currency'

import {
  isUserDeleted,
  USER_ROLES,
  USER_STATUS,
  USER_STATUSES,
} from '../constants'
import type { User } from '../types'

type Translate = (key: string) => string

export function getUserCsvHeader(t: Translate): string[] {
  const { meta } = getCurrencyDisplay()
  const quotaUnit = meta.kind === 'tokens' ? t('Tokens') : meta.symbol

  return [
    t('User ID'),
    t('Username'),
    t('Status'),
    `${t('Available Balance')} (${quotaUnit})`,
    `${t('Total Used')} (${quotaUnit})`,
    t('User Group'),
    t('Role'),
  ]
}

export function getUserCsvRow(user: User, t: Translate): string[] {
  const status = isUserDeleted(user)
    ? USER_STATUSES[USER_STATUS.DELETED]
    : USER_STATUSES[user.status as keyof typeof USER_STATUSES]
  const role = USER_ROLES[user.role as keyof typeof USER_ROLES]

  return [
    String(user.id),
    user.username,
    status ? t(status.labelKey) : String(user.status),
    formatQuotaWithCurrency(user.quota, {
      showSymbol: false,
      abbreviate: false,
    }),
    formatQuotaWithCurrency(user.used_quota, {
      showSymbol: false,
      abbreviate: false,
    }),
    user.group,
    role ? t(role.labelKey) : String(user.role),
  ]
}
