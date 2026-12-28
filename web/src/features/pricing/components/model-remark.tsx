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
import { RichContent } from '@/components/rich-content'
import { cn } from '@/lib/utils'

export function ModelRemark(props: { remark?: string; compact?: boolean }) {
  if (!props.remark?.trim()) return null

  return (
    <div
      role='note'
      className={cn(
        'border-primary/40 bg-muted/50 mt-2 min-w-0 overflow-auto rounded-md border-l-2 px-3 py-2 whitespace-normal',
        props.compact && 'max-h-24'
      )}
    >
      <RichContent
        breaks
        content={props.remark}
        className={props.compact ? 'text-xs' : undefined}
      />
    </div>
  )
}
