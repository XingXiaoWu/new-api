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
import { createFileRoute } from '@tanstack/react-router'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'
import { RichContent } from '@/components/rich-content'
import { useStatus } from '@/hooks/use-status'
import { parseHeaderNavModulesFromStatus } from '@/lib/nav-modules'

export const Route = createFileRoute('/custom-nav/$tabId')({
  component: CustomTopNavPage,
})

function CustomTopNavPage() {
  const { t } = useTranslation()
  const { tabId } = Route.useParams()
  const { status, loading } = useStatus()
  const tab = useMemo(() => {
    return parseHeaderNavModulesFromStatus(
      status as Record<string, unknown> | null
    ).customTabs.find((item) => item.id === tabId && item.type !== 'link')
  }, [status, tabId])

  if (loading) {
    return (
      <PublicLayout>
        <p role='status'>{t('Loading...')}</p>
      </PublicLayout>
    )
  }
  if (!tab) {
    return (
      <PublicLayout>
        <h1>{t('Oops! Page Not Found!')}</h1>
      </PublicLayout>
    )
  }

  return (
    <PublicLayout>
      <h1 className='mb-5 text-2xl font-semibold'>{tab.title}</h1>
      {tab.type === 'iframe' ? (
        <iframe
          src={tab.content.trim()}
          title={tab.title}
          className='h-[75svh] w-full border-0'
          sandbox='allow-forms allow-scripts'
          referrerPolicy='no-referrer'
        />
      ) : (
        <RichContent mode='html' htmlVariant='isolated' content={tab.content} />
      )}
    </PublicLayout>
  )
}
