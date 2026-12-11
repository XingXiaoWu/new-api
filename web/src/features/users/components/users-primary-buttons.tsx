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
import { Download, Loader2, Plus } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { downloadCsv, toCsvLine } from '@/lib/csv'
import { handleServerError } from '@/lib/handle-server-error'

import { getAllUsersForExport } from '../api'
import { getUserCsvHeader, getUserCsvRow } from '../lib/export'
import { useUsers } from './users-provider'

export function UsersPrimaryButtons() {
  const { t } = useTranslation()
  const { setOpen, setCurrentRow } = useUsers()
  const [exporting, setExporting] = useState(false)
  const abortRef = useRef<AbortController | null>(null)

  useEffect(() => () => abortRef.current?.abort(), [])

  const handleCreate = () => {
    setCurrentRow(null)
    setOpen('create')
  }

  const handleExport = async () => {
    if (abortRef.current) return
    const controller = new AbortController()
    abortRef.current = controller
    setExporting(true)
    try {
      const users = await getAllUsersForExport(controller.signal)
      const lines = [toCsvLine(getUserCsvHeader(t))]
      for (const user of users) lines.push(toCsvLine(getUserCsvRow(user, t)))
      downloadCsv(`users-${new Date().toISOString().slice(0, 10)}.csv`, lines)
      toast.success(t('Exported {{count}} users', { count: users.length }))
    } catch (error) {
      handleServerError(error, t('Failed to export users'))
    } finally {
      abortRef.current = null
      setExporting(false)
    }
  }

  return (
    <div className='flex gap-2'>
      <Button
        type='button'
        size='sm'
        variant='outline'
        onClick={handleExport}
        disabled={exporting}
        aria-busy={exporting}
      >
        {exporting ? (
          <Loader2 className='h-4 w-4 animate-spin' />
        ) : (
          <Download className='h-4 w-4' />
        )}
        {t('Export')}
      </Button>
      <Button size='sm' onClick={handleCreate}>
        <Plus className='h-4 w-4' />
        {t('Add User')}
      </Button>
    </div>
  )
}
