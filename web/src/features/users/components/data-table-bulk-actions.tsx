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
import type { Table } from '@tanstack/react-table'
import { Power, PowerOff, Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableBulkActions as BulkActionsToolbar } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { batchManageUsers } from '../api'
import { isUserDeleted } from '../constants'
import type { BatchUserAction, User } from '../types'
import { useUsers } from './users-provider'

const actions = [
  {
    action: 'enable',
    label: 'Enable selected users',
    description: 'Enable {{count}} selected users?',
    icon: Power,
  },
  {
    action: 'disable',
    label: 'Disable selected users',
    description: 'Disable {{count}} selected users?',
    icon: PowerOff,
  },
  {
    action: 'delete',
    label: 'Delete selected users',
    description:
      'Permanently delete {{count}} selected users? This action cannot be undone.',
    icon: Trash2,
  },
] as const

interface DataTableBulkActionsProps {
  table: Table<User>
}

export function DataTableBulkActions({ table }: DataTableBulkActionsProps) {
  const { t } = useTranslation()
  const { requestVerification, verificationActive, triggerRefresh } = useUsers()
  const currentUser = useAuthStore((state) => state.auth.user)
  const [pending, setPending] = useState<{
    action: BatchUserAction
    ids: number[]
  } | null>(null)
  const [busy, setBusy] = useState(false)
  const submitting = useRef(false)
  const selected = table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  const canManage =
    selected.length > 0 &&
    selected.length <= 100 &&
    selected.every(
      (user) =>
        !isUserDeleted(user) &&
        user.id !== currentUser?.id &&
        user.role < (currentUser?.role ?? 0)
    )
  const details = actions.find(({ action }) => action === pending?.action)

  const handleConfirm = async () => {
    if (!pending || !details || submitting.current) return
    submitting.current = true
    setBusy(true)
    try {
      const proof = await requestVerification({
        scope: 'admin.user.batch',
        context: { user_ids: pending.ids, action: pending.action },
        title: t(details.label),
        description: t(details.description, { count: pending.ids.length }),
      })
      if (!proof) return
      const result = await batchManageUsers(
        pending.ids,
        pending.action,
        proof.proof_token
      )
      if (!result.success) {
        handleServerError(result, t('Failed to process selected users'))
        return
      }
      setPending(null)
      table.resetRowSelection(true)
      triggerRefresh()
      toast.success(t('Selected users processed successfully'))
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t('Failed to process selected users')
      )
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }

  return (
    <>
      <BulkActionsToolbar table={table} entityName='user'>
        {actions.map(({ action, label, icon: Icon }) => (
          <Button
            key={action}
            variant={action === 'delete' ? 'destructive' : 'outline'}
            size='icon'
            className='size-8'
            aria-label={t(label)}
            title={t(label)}
            disabled={!canManage || busy || verificationActive}
            onClick={() =>
              setPending({
                action,
                ids: selected.map((user) => user.id).sort((a, b) => a - b),
              })
            }
          >
            <Icon aria-hidden='true' />
          </Button>
        ))}
      </BulkActionsToolbar>
      <ConfirmDialog
        open={pending !== null && !verificationActive}
        onOpenChange={(open) => {
          if (!open && !busy) setPending(null)
        }}
        title={details ? t(details.label) : ''}
        desc={
          details
            ? t(details.description, { count: pending?.ids.length ?? 0 })
            : ''
        }
        confirmText={t('Continue')}
        destructive={pending?.action === 'delete'}
        isLoading={busy}
        handleConfirm={handleConfirm}
      />
    </>
  )
}
