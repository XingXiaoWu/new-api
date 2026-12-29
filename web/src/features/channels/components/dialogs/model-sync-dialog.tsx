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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Markdown } from '@/components/ui/markdown'
import { modelsQueryKeys } from '@/features/models/lib/query-keys'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { syncChannelModels } from '../../api'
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
      className='grid-cols-1 data-[size=default]:sm:max-w-2xl [&_button]:h-auto [&_button]:min-h-8 [&_button]:whitespace-normal'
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
      {loading && <LoadingState />}
      {!loading && error && (
        <ErrorState
          className='min-h-32 wrap-anywhere'
          title={t('Operation failed')}
          description={getServerErrorMessage(error)}
        />
      )}
      {!loading && !error && data && (
        <div className='max-h-[52dvh] space-y-3 overflow-y-auto text-sm wrap-anywhere'>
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
