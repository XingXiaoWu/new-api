import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Markdown } from '@/components/ui/markdown'
import { Switch } from '@/components/ui/switch'
import { modelsQueryKeys } from '@/features/models/lib/query-keys'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  channelModelSyncSchedule,
  syncChannelModels,
  type ModelSyncSchedule,
} from '../../api'
import { channelsQueryKeys } from '../../lib'
import type { Channel } from '../../types'

type ModelSyncDialogProps = {
  channel: Pick<Channel, 'id' | 'name'>
  onClose: () => void
}

export function ModelSyncDialog(props: ModelSyncDialogProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const client = useQueryClient()
  const id = props.channel.id
  // Keep the reviewed snapshot fixed until the user requests a new preview.
  const preview = useQuery({
    queryKey: ['channel-model-sync', id],
    queryFn: ({ signal }) => syncChannelModels(id, { signal }),
    gcTime: 0,
    refetchOnMount: 'always',
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
    meta: { errorToast: false },
  })
  const mutationKey = ['apply-channel-model-sync', id]
  const apply = useMutation({
    mutationKey,
    mutationFn: (version: string) => syncChannelModels(id, { version }),
    retry: false,
    meta: { errorToast: false },
    onSuccess: (result) => {
      toast.success(
        t('Synced models: {{total}}', {
          total: formatNumber(result.items.length, locale),
        })
      )
      for (const queryKey of [
        channelsQueryKeys.all,
        modelsQueryKeys.all,
        ['pricing'],
        ['model-pricing-config'],
      ]) {
        void client.invalidateQueries({ queryKey })
      }
      props.onClose()
    },
  })

  const error = apply.error ?? preview.error
  const data = preview.data
  const loading = preview.isPending || preview.isFetching
  const canApply =
    data && data.items.length > 0 && !data.conflicts.length && !error
  let action = canApply ? t('Apply Sync') : t('Preview again')
  if (loading) action = t('Loading...')
  if (apply.isPending) action = t('Applying...')

  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => !open && !apply.isPending && props.onClose()}
      title={t('Sync Upstream Models')}
      desc={
        <span className='wrap-anywhere'>
          {t(
            'Review the mappings, pricing and model descriptions for {{channel}} before applying them together.',
            { channel: props.channel.name }
          )}
        </span>
      }
      className='max-h-[90dvh] grid-cols-1 overflow-y-auto data-[size=default]:sm:max-w-2xl [&_button]:h-auto [&_button]:min-h-8 [&_button]:whitespace-normal'
      confirmText={action}
      isLoading={apply.isPending}
      disabled={loading}
      handleConfirm={() => {
        if (loading || client.isMutating({ mutationKey })) return
        if (canApply) {
          apply.mutate(data.version)
          return
        }
        apply.reset()
        void preview.refetch({ cancelRefetch: false })
      }}
    >
      <ScheduleSettings key={id} id={id} disabled={apply.isPending} />
      {loading && <LoadingState />}
      {!loading && error && (
        <ErrorState
          className='min-h-32 wrap-anywhere'
          title={t('Operation failed')}
          description={getServerErrorMessage(error)}
        />
      )}
      {!loading && !error && data && (
        <div className='max-h-[40dvh] space-y-3 overflow-y-auto text-sm wrap-anywhere'>
          {data.conflicts.length > 0 && (
            <Alert variant='destructive'>
              <AlertTitle>{t('Resolve conflicts before syncing.')}</AlertTitle>
              <AlertDescription>
                <ul className='list-inside list-disc'>
                  {[...new Set(data.conflicts)].map((conflict) => (
                    <li key={conflict}>{conflict}</li>
                  ))}
                </ul>
              </AlertDescription>
            </Alert>
          )}
          {!!data.removed?.length && (
            <Alert variant='destructive'>
              <AlertTitle>
                {t('Offline models to remove ({{total}})', {
                  total: data.removed.length,
                })}
              </AlertTitle>
              <AlertDescription>{data.removed.join(', ')}</AlertDescription>
            </Alert>
          )}
          {!!data.repaired?.length && (
            <details className='rounded-md border p-3'>
              <summary className='cursor-pointer'>
                {t('Missing routes to restore ({{total}})', {
                  total: data.repaired.length,
                })}
              </summary>
              <p className='mt-2'>{data.repaired.join(', ')}</p>
            </details>
          )}
          {!data.items.length && !data.conflicts.length && (
            <EmptyState
              className='min-h-32'
              title={t('No models returned by the upstream')}
            />
          )}
          {data.items.length > 0 && (
            <ul className='divide-y rounded-md border'>
              {data.items.map((item) => (
                <li
                  key={`${item.alias}:${item.upstream_id}`}
                  className='space-y-1 p-3'
                >
                  <p className='font-medium'>
                    {item.alias} →{' '}
                    <code className='text-muted-foreground text-xs'>
                      {item.upstream_id}
                    </code>
                  </p>
                  <p className='text-muted-foreground'>
                    {t('Billing expression')}:{' '}
                    <code className='text-xs'>{item.billing_expr}</code>
                  </p>
                  {item.description &&
                    (/^\*\*[^\n]+\*\*\r?\n\r?\n/.test(item.description) ? (
                      <Markdown className='mt-2 min-w-0 text-sm leading-relaxed [&_table]:my-2 [&_td]:py-1 [&_th]:py-1'>
                        {item.description}
                      </Markdown>
                    ) : (
                      <p className='whitespace-pre-wrap'>{item.description}</p>
                    ))}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </ConfirmDialog>
  )
}

function ScheduleSettings({ id, disabled }: { id: number; disabled: boolean }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const fieldId = useId()
  const queryKey = ['channel-model-sync-schedule', id]
  const schedule = useQuery({
    queryKey,
    queryFn: ({ signal }) => channelModelSyncSchedule(id, { signal }),
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
    meta: { errorToast: false },
  })
  const [draft, setDraft] = useState<{ enabled: boolean; minutes: string }>()
  const save = useMutation({
    mutationFn: (settings: ModelSyncSchedule) =>
      channelModelSyncSchedule(id, settings),
    retry: false,
    meta: { errorToast: false },
    onSuccess: (value) => {
      client.setQueryData(queryKey, value)
      setDraft(undefined)
      toast.success(t('Saved successfully'))
    },
    onError: (error) => toast.error(getServerErrorMessage(error)),
  })
  if (schedule.isPending) {
    return <span className='text-sm'>{t('Loading...')}</span>
  }
  if (schedule.isError) {
    return (
      <div className='flex items-center gap-3 text-sm'>
        {t('Failed to load settings')}
        <Button
          size='sm'
          variant='outline'
          onClick={() => void schedule.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }
  const saved = schedule.data
  const enabled = draft?.enabled ?? saved.enabled
  const minutes = draft?.minutes ?? String(saved.interval_minutes)
  const interval = enabled ? Number(minutes) : saved.interval_minutes
  const invalid =
    !Number.isInteger(interval) || interval < 1 || interval > 525600
  const changed =
    enabled !== saved.enabled || interval !== saved.interval_minutes
  const busy = disabled || save.isPending
  return (
    <div className='space-y-2 rounded-md border p-3 text-sm'>
      <div className='flex flex-wrap items-center gap-3'>
        <Label htmlFor={fieldId} className='me-auto'>
          {t('Auto Sync Upstream Models')}
        </Label>
        <Switch
          id={fieldId}
          checked={enabled}
          disabled={busy}
          onCheckedChange={(checked) => setDraft({ enabled: checked, minutes })}
        />
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={busy || !changed || invalid}
          onClick={() => save.mutate({ enabled, interval_minutes: interval })}
        >
          {t('Save Settings')}
        </Button>
      </div>
      {enabled && (
        <>
          <div className='flex flex-wrap items-center gap-2'>
            <Label htmlFor={`${fieldId}-minutes`}>
              {t('Sync interval (minutes)')}
            </Label>
            <Input
              className='w-28'
              id={`${fieldId}-minutes`}
              type='number'
              min={1}
              max={525600}
              step={1}
              value={minutes}
              aria-invalid={invalid}
              disabled={busy}
              onChange={(event) =>
                setDraft({ enabled, minutes: event.target.value })
              }
            />
            {invalid && (
              <span role='alert' className='text-destructive'>
                {t('Enter a whole number from 1 to 525600.')}
              </span>
            )}
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'After the first interval, sync automatically applies changes, including model removals.'
            )}
          </p>
        </>
      )}
    </div>
  )
}
